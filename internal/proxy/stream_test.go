package proxy_test

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"net/http"
	"testing"
	"time"

	"aigate/internal/proxy"
	"aigate/internal/testupstream"
)

type chunkResult struct {
	s   string
	err error
}

// nextChunk reads one SSE event (ending in a blank line) in the background.
func nextChunk(r *bufio.Reader) <-chan chunkResult {
	ch := make(chan chunkResult, 1)
	go func() {
		var out string
		for {
			line, err := r.ReadString('\n')
			out += line
			if err != nil || line == "\n" {
				ch <- chunkResult{out, err}
				return
			}
		}
	}()
	return ch
}

func mustChunk(t *testing.T, r *bufio.Reader, want string) {
	t.Helper()
	select {
	case got := <-nextChunk(r):
		if got.err != nil || got.s != want {
			t.Fatalf("chunk: got %q err %v, want %q", got.s, got.err, want)
		}
	case <-time.After(time.Second):
		t.Fatalf("chunk %q did not arrive within 1s", want)
	}
}

func TestChunksArriveBeforeNextIsSent(t *testing.T) {
	up := testupstream.New(t)
	chunks := []string{
		"data: {\"choices\":[{\"delta\":{\"role\":\"assistant\",\"content\":\"a\"}}]}\n\n",
		"data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_1\",\"function\":{\"name\":\"list_files\",\"arguments\":\"{\\\"path\\\":\\\"~\\\"}\"}}]}}]}\n\n",
		"data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\n",
		"data: [DONE]\n\n",
	}
	release := up.ReplySSE(chunks)
	gw := serve(t, up.URL())
	resp := post(t, gw.URL+"/v1/chat/completions", []byte(`{"stream":true}`), nil)
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatal(ct)
	}
	if ce := resp.Header.Get("Content-Encoding"); ce != "" {
		t.Fatal(ce)
	}
	r := bufio.NewReader(resp.Body)
	mustChunk(t, r, chunks[0]) // arrives before anything else is released
	for _, c := range chunks[1:] {
		release()
		mustChunk(t, r, c)
	}
	rest, _ := io.ReadAll(r)
	if len(rest) != 0 {
		t.Fatalf("extra bytes after [DONE]: %q", rest)
	}
}

func TestSlowStartIsNotCutOff(t *testing.T) {
	up := testupstream.New(t)
	up.ReplyAfter(3 * time.Second)
	up.ReplyJSON(200, []byte(`{"ok":true}`))
	gw := serve(t, up.URL())
	resp := post(t, gw.URL+"/v1/chat/completions", []byte(`{}`), nil)
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || !bytes.Equal(body, []byte(`{"ok":true}`)) {
		t.Fatalf("%d %q", resp.StatusCode, body)
	}
	tr := proxy.NewTransport()
	if tr.ResponseHeaderTimeout != 0 {
		t.Fatalf("ResponseHeaderTimeout %v would cut off a cold model", tr.ResponseHeaderTimeout)
	}
	if tr.IdleConnTimeout != 0 && tr.IdleConnTimeout < 300*time.Second {
		t.Fatalf("IdleConnTimeout %v is shorter than 300s", tr.IdleConnTimeout)
	}
}

func TestClientDisconnectCancelsUpstream(t *testing.T) {
	up := testupstream.New(t)
	up.ReplySSE([]string{"data: 1\n\n", "data: 2\n\n"})
	gw := serve(t, up.URL())
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "POST", gw.URL+"/v1/chat/completions", bytes.NewReader([]byte(`{"stream":true}`)))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	mustChunk(t, bufio.NewReader(resp.Body), "data: 1\n\n")
	cancel()
	select {
	case <-up.Canceled():
	case <-time.After(time.Second):
		t.Fatal("upstream request was not cancelled within 1s of the app disconnecting")
	}
}

func TestUpstreamDropMidStreamEndsClient(t *testing.T) {
	up := testupstream.New(t)
	up.ReplySSE([]string{"data: 1\n\n", "data: 2\n\n"})
	up.DropMidStream(1)
	gw := serve(t, up.URL())
	resp := post(t, gw.URL+"/v1/chat/completions", []byte(`{"stream":true}`), nil)
	r := bufio.NewReader(resp.Body)
	mustChunk(t, r, "data: 1\n\n")
	select {
	case got := <-nextChunk(r):
		if got.err == nil {
			t.Fatalf("expected the stream to end, got %q", got.s)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("app connection hung after the upstream died mid-reply")
	}
}
