package testupstream_test

import (
	"bufio"
	"bytes"
	"context"
	"net/http"
	"testing"
	"time"

	"aigate/internal/testupstream"
)

func TestRecordsRequestBytes(t *testing.T) {
	up := testupstream.New(t)
	body := []byte("abc\x00def")
	resp, err := http.Post(up.URL()+"/v1/x", "application/octet-stream", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	got := up.Last()
	if !bytes.Equal(got.Body, body) {
		t.Fatalf("body %q", got.Body)
	}
	if got.Path != "/v1/x" || got.Method != "POST" {
		t.Fatalf("%s %s", got.Method, got.Path)
	}
	if up.Calls() != 1 {
		t.Fatalf("calls %d", up.Calls())
	}
}

// readChunk reads one SSE event (terminated by a blank line) or times out.
func readChunk(t *testing.T, r *bufio.Reader, within time.Duration) (string, bool) {
	t.Helper()
	type res struct {
		s   string
		err error
	}
	ch := make(chan res, 1)
	go func() {
		var out string
		for {
			line, err := r.ReadString('\n')
			out += line
			if err != nil || line == "\n" {
				ch <- res{out, err}
				return
			}
		}
	}()
	select {
	case v := <-ch:
		return v.s, v.err == nil
	case <-time.After(within):
		return "", false
	}
}

func TestSSEWaitsForRelease(t *testing.T) {
	up := testupstream.New(t)
	release := up.ReplySSE([]string{"data: 1\n\n", "data: 2\n\n"})
	resp, err := http.Get(up.URL() + "/s")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatal(ct)
	}
	r := bufio.NewReader(resp.Body)
	if s, ok := readChunk(t, r, time.Second); !ok || s != "data: 1\n\n" {
		t.Fatalf("chunk 1: %q %v", s, ok)
	}
	done := make(chan string, 1)
	go func() { s, _ := readChunk(t, r, 5*time.Second); done <- s }()
	select {
	case s := <-done:
		t.Fatalf("chunk 2 arrived before release: %q", s)
	case <-time.After(100 * time.Millisecond):
	}
	release()
	select {
	case s := <-done:
		if s != "data: 2\n\n" {
			t.Fatalf("chunk 2: %q", s)
		}
	case <-time.After(time.Second):
		t.Fatal("chunk 2 never arrived")
	}
}

func TestCanceledFires(t *testing.T) {
	up := testupstream.New(t)
	up.ReplySSE([]string{"data: 1\n\n", "data: 2\n\n"})
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "GET", up.URL()+"/s", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if _, ok := readChunk(t, bufio.NewReader(resp.Body), time.Second); !ok {
		t.Fatal("no first chunk")
	}
	cancel()
	select {
	case <-up.Canceled():
	case <-time.After(time.Second):
		t.Fatal("upstream did not see the cancel")
	}
}
