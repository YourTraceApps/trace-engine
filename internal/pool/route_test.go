package pool

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"aigate/internal/proxy"
	"aigate/internal/store"
	"aigate/internal/testupstream"
)

// chanWriter is a ResponseWriter that reports each body write on a channel,
// so a test can see chunks arrive while the stream is still open.
type chanWriter struct {
	mu      sync.Mutex
	header  http.Header
	status  int
	headers int // WriteHeader calls
	body    bytes.Buffer
	chunks  chan string
}

func newChanWriter() *chanWriter {
	return &chanWriter{header: http.Header{}, chunks: make(chan string, 64)}
}

func (c *chanWriter) Header() http.Header { return c.header }

func (c *chanWriter) WriteHeader(code int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.headers++
	if c.status == 0 {
		c.status = code
	}
}

func (c *chanWriter) Write(b []byte) (int, error) {
	c.mu.Lock()
	if c.status == 0 {
		c.status = http.StatusOK
		c.headers++
	}
	c.body.Write(b)
	c.mu.Unlock()
	c.chunks <- string(b)
	return len(b), nil
}

func (c *chanWriter) Flush() {}

func (c *chanWriter) snapshot() (status, headers int, body string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.status, c.headers, c.body.String()
}

// recvUntil reads chunks from c until the body so far contains want.
func (c *chanWriter) recvUntil(t *testing.T, want string) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		_, _, body := c.snapshot()
		if strings.Contains(body, want) {
			return
		}
		select {
		case <-c.chunks:
		case <-deadline:
			t.Fatalf("waited for %q, have %q", want, body)
		}
	}
}

// localChatSpy records what reached a node's local chat handler.
type localChatSpy struct {
	mu     sync.Mutex
	calls  int
	header http.Header
	body   []byte
	path   string
}

func (s *localChatSpy) wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.calls++
		s.header, s.body, s.path = r.Header.Clone(), b, r.URL.Path
		s.mu.Unlock()
		r.Body = io.NopCloser(bytes.NewReader(b))
		next.ServeHTTP(w, r)
	})
}

func (s *localChatSpy) seen() (int, http.Header, []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls, s.header, s.body
}

// upstreamChat makes b's local chat a proxy to a fake model server.
func upstreamChat(t *testing.T, b *Node) (*testupstream.Upstream, *localChatSpy) {
	t.Helper()
	up := testupstream.New(t)
	u, _ := url.Parse(up.URL())
	spy := &localChatSpy{}
	b.SetLocalChat(spy.wrap(proxy.New(u)))
	return up, spy
}

const chatBody = `{"model":"m:1b","stream":true,"messages":[{"role":"user","content":"hi"}]}`

func TestForwardStreamsAnswer(t *testing.T) {
	a, b := newTestNode(t, "Mac mini"), newTestNode(t, "Back office PC")
	pair(t, a, b)
	up, _ := upstreamChat(t, b)
	chunks := []string{"data: {\"n\":1}\n\n", "data: {\"n\":2}\n\n", "data: [DONE]\n\n"}
	release := up.ReplySSE(chunks)
	up.ReplyHeader("X-Request-Id", "kept")

	w := newChanWriter()
	type result struct {
		wrote bool
		err   error
	}
	done := make(chan result, 1)
	go func() {
		wrote, err := a.Forward(ctx, memberNamed(t, a, "Back office PC"), []byte(chatBody), w)
		done <- result{wrote, err}
	}()

	// Each chunk reaches w before the next one is even sent.
	w.recvUntil(t, chunks[0])
	release()
	w.recvUntil(t, chunks[0]+chunks[1])
	release()
	res := <-done
	if !res.wrote || res.err != nil {
		t.Fatalf("forward: wrote=%v err=%v", res.wrote, res.err)
	}
	status, headers, body := w.snapshot()
	if status != 200 || headers != 1 || body != strings.Join(chunks, "") {
		t.Fatalf("got %d (%d header writes) %q", status, headers, body)
	}
	if ct := w.Header().Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content type %q", ct)
	}
	if w.Header().Get("X-Request-Id") != "kept" {
		t.Fatalf("headers not copied: %v", w.Header())
	}
	if got := string(up.Last().Body); got != chatBody {
		t.Fatalf("upstream got %q", got)
	}
}

func TestForwardPassesThroughAnswerErrors(t *testing.T) {
	a, b := newTestNode(t, "Mac mini"), newTestNode(t, "Back office PC")
	pair(t, a, b)
	up, _ := upstreamChat(t, b)
	up.ReplyJSON(http.StatusNotFound, []byte(`{"error":{"code":"no_such_thing"}}`))

	w := newChanWriter()
	wrote, err := a.Forward(ctx, memberNamed(t, a, "Back office PC"), []byte(chatBody), w)
	if !wrote || err != nil {
		t.Fatalf("wrote=%v err=%v", wrote, err)
	}
	if status, _, body := w.snapshot(); status != 404 || !strings.Contains(body, "no_such_thing") {
		t.Fatalf("got %d %q", status, body)
	}
}

// A member that no longer has the model says so before anything is
// written, so the caller can ask another computer.
func TestForwardModelNotFoundNotWritten(t *testing.T) {
	a, b := newTestNode(t, "Mac mini"), newTestNode(t, "Back office PC")
	pair(t, a, b)
	up, _ := upstreamChat(t, b)
	up.ReplyJSON(http.StatusNotFound, []byte(`{"error":{"message":"gone","type":"invalid_request_error","code":"model_not_found"}}`))

	w := newChanWriter()
	wrote, err := a.Forward(ctx, memberNamed(t, a, "Back office PC"), []byte(chatBody), w)
	if wrote || !errors.Is(err, ErrModelNotFound) {
		t.Fatalf("wrote=%v err=%v", wrote, err)
	}
	if status, _, _ := w.snapshot(); status != 0 {
		t.Fatalf("written %d", status)
	}
}

func TestForwardServerErrorNotWritten(t *testing.T) {
	a, b := newTestNode(t, "Mac mini"), newTestNode(t, "Back office PC")
	pair(t, a, b)
	up, _ := upstreamChat(t, b)
	up.ReplyJSON(http.StatusServiceUnavailable, []byte(`{"error":{"code":"ollama_not_running"}}`))

	w := newChanWriter()
	wrote, err := a.Forward(ctx, memberNamed(t, a, "Back office PC"), []byte(chatBody), w)
	if wrote || err == nil {
		t.Fatalf("wrote=%v err=%v", wrote, err)
	}
	if status, headers, body := w.snapshot(); status != 0 || headers != 0 || body != "" {
		t.Fatalf("w touched: %d %d %q", status, headers, body)
	}
}

func TestForwardReportsNothingWritten(t *testing.T) {
	a, b := newTestNode(t, "Mac mini"), newTestNode(t, "Back office PC")
	pair(t, a, b)
	m := memberNamed(t, a, "Back office PC")

	// Nothing listens at this address any more.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require(t, err == nil, err)
	m.Addr = l.Addr().String()
	l.Close()

	w := newChanWriter()
	wrote, err := a.Forward(ctx, m, []byte(chatBody), w)
	if wrote || err == nil {
		t.Fatalf("wrote=%v err=%v", wrote, err)
	}
	if status, headers, body := w.snapshot(); status != 0 || headers != 0 || body != "" || len(w.Header()) != 0 {
		t.Fatalf("w touched: %d %d %q %v", status, headers, body, w.Header())
	}
}

func TestForwardStrangerRefused(t *testing.T) {
	a, b, c := newTestNode(t, "Mac mini"), newTestNode(t, "Back office PC"), newTestNode(t, "Stranger")
	pair(t, a, b)
	_, spy := upstreamChat(t, a)

	w := newChanWriter()
	stranger := store.Member{ID: a.id.ID, Name: "Mac mini", Fingerprint: a.id.Fingerprint, Addr: addrOf(a)}
	wrote, err := c.Forward(ctx, stranger, []byte(chatBody), w)
	if wrote || !errors.Is(err, ErrNotMember) {
		t.Fatalf("wrote=%v err=%v", wrote, err)
	}
	if status, headers, body := w.snapshot(); status != 0 || headers != 0 || body != "" {
		t.Fatalf("w touched: %d %d %q", status, headers, body)
	}
	if calls, _, _ := spy.seen(); calls != 0 {
		t.Fatalf("local chat ran for a stranger: %d", calls)
	}
}

func TestForwardWrongCertificateRefused(t *testing.T) {
	a, b, c := newTestNode(t, "Mac mini"), newTestNode(t, "Back office PC"), newTestNode(t, "Stranger")
	pair(t, a, b)
	_, spy := upstreamChat(t, c)
	m := memberNamed(t, a, "Back office PC")
	m.Addr = addrOf(c) // someone else answers at b's address

	wrote, err := a.Forward(ctx, m, []byte(chatBody), newChanWriter())
	if wrote || err == nil {
		t.Fatalf("wrote=%v err=%v", wrote, err)
	}
	if calls, _, _ := spy.seen(); calls != 0 {
		t.Fatalf("question sent to the wrong computer")
	}
}

func TestForwardedBodyCapped(t *testing.T) {
	old := chatMaxBody
	chatMaxBody = 1 << 10
	t.Cleanup(func() { chatMaxBody = old })

	a, b := newTestNode(t, "Mac mini"), newTestNode(t, "Back office PC")
	pair(t, a, b)
	_, spy := upstreamChat(t, b)
	m := memberNamed(t, a, "Back office PC")

	big := `{"model":"m:1b","messages":[{"role":"user","content":"` + strings.Repeat("x", 2<<10) + `"}]}`
	w := newChanWriter()
	wrote, err := a.Forward(ctx, m, []byte(big), w)
	if !wrote || err != nil {
		t.Fatalf("wrote=%v err=%v", wrote, err)
	}
	if status, _, body := w.snapshot(); status != http.StatusRequestEntityTooLarge || !strings.Contains(body, "body_too_large") {
		t.Fatalf("got %d %q", status, body)
	}
	if calls, _, _ := spy.seen(); calls != 0 {
		t.Fatalf("oversize body reached local chat")
	}

	// Exactly at the cap is fine.
	ok := `{"model":"m:1b","pad":"` + strings.Repeat("x", int(chatMaxBody)-len(`{"model":"m:1b","pad":""}`)) + `"}`
	require(t, int64(len(ok)) == chatMaxBody, len(ok))
	w = newChanWriter()
	wrote, err = a.Forward(ctx, m, []byte(ok), w)
	if !wrote || err != nil {
		t.Fatalf("at cap: wrote=%v err=%v", wrote, err)
	}
	if calls, _, body := spy.seen(); calls != 1 || string(body) != ok {
		t.Fatalf("at cap: calls=%d", calls)
	}
}

func TestForwardStripsAuthorization(t *testing.T) {
	a, b := newTestNode(t, "Mac mini"), newTestNode(t, "Back office PC")
	pair(t, a, b)
	_, spy := upstreamChat(t, b)
	m := memberNamed(t, a, "Back office PC")

	// Forward itself sends only the body and its type.
	wrote, err := a.Forward(ctx, m, []byte(chatBody), newChanWriter())
	require(t, wrote && err == nil, err)
	_, h, _ := spy.seen()
	if h.Get("Authorization") != "" || h.Get("X-Trace-Forwarded") != "1" || h.Get("Content-Type") != "application/json" {
		t.Fatalf("local chat saw headers %v", h)
	}

	// A member that sends its own Authorization and X-Trace-Forwarded has
	// both replaced by the route.
	client := &http.Client{Transport: a.forwardTransport(m.Fingerprint)}
	req, _ := http.NewRequest(http.MethodPost, "https://"+m.Addr+"/pool/v1/chat", strings.NewReader(chatBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer tg_secret")
	req.Header.Set("X-Trace-Forwarded", "evil")
	req.Header.Set("X-Grant", "g1")
	resp, err := client.Do(req)
	require(t, err == nil, err)
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	require(t, resp.StatusCode == 200, resp.StatusCode)
	_, h, _ = spy.seen()
	if h.Get("Authorization") != "" || h.Get("X-Grant") != "" || h.Values("X-Trace-Forwarded")[0] != "1" || len(h.Values("X-Trace-Forwarded")) != 1 {
		t.Fatalf("local chat saw headers %v", h)
	}
}

func TestForwardNoHeaderBeforeFirstByte(t *testing.T) {
	a, b := newTestNode(t, "Mac mini"), newTestNode(t, "Back office PC")
	pair(t, a, b)
	// b sends headers, stalls, then breaks the connection before any body.
	b.SetLocalChat(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		http.NewResponseController(w).Flush()
		time.Sleep(200 * time.Millisecond)
		panic(http.ErrAbortHandler)
	}))

	w := newChanWriter()
	wrote, err := a.Forward(ctx, memberNamed(t, a, "Back office PC"), []byte(chatBody), w)
	if wrote || err == nil {
		t.Fatalf("wrote=%v err=%v", wrote, err)
	}
	if status, headers, body := w.snapshot(); status != 0 || headers != 0 || body != "" || len(w.Header()) != 0 {
		t.Fatalf("w touched: %d %d %q %v", status, headers, body, w.Header())
	}
}

func TestForwardEndsWithAppRequest(t *testing.T) {
	a, b := newTestNode(t, "Mac mini"), newTestNode(t, "Back office PC")
	pair(t, a, b)
	up, _ := upstreamChat(t, b)
	up.ReplySSE([]string{"data: 1\n\n", "data: 2\n\n"}) // never released

	cctx, cancel := context.WithCancel(ctx)
	w := newChanWriter()
	done := make(chan error, 1)
	go func() {
		_, err := a.Forward(cctx, memberNamed(t, a, "Back office PC"), []byte(chatBody), w)
		done <- err
	}()
	w.recvUntil(t, "data: 1")
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("forward did not end with the app's request")
	}
	select {
	case <-up.Canceled():
	case <-time.After(5 * time.Second):
		t.Fatal("member's model server never saw the request end")
	}
}

func TestForwardNoLocalChat(t *testing.T) {
	a, b := newTestNode(t, "Mac mini"), newTestNode(t, "Back office PC")
	pair(t, a, b)
	w := newChanWriter()
	wrote, err := a.Forward(ctx, memberNamed(t, a, "Back office PC"), []byte(chatBody), w)
	if wrote || err == nil {
		t.Fatalf("wrote=%v err=%v", wrote, err)
	}
}

// Only an allowlist of the member's response headers reaches the app: no
// CORS headers, no cookies, nothing else the member's model server sent.
func TestForwardDropsMemberCORSHeaders(t *testing.T) {
	a, b := newTestNode(t, "Mac mini"), newTestNode(t, "Back office PC")
	pair(t, a, b)
	b.SetLocalChat(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Type", "application/json")
		h.Set("Cache-Control", "no-store")
		h.Set("X-Request-Id", "r1")
		h.Set("Access-Control-Allow-Origin", "*")
		h.Set("Access-Control-Allow-Headers", "Authorization")
		h.Set("Set-Cookie", "s=1")
		h.Set("X-Other", "x")
		io.WriteString(w, `{}`)
	}))
	w := newChanWriter()
	wrote, err := a.Forward(ctx, memberNamed(t, a, "Back office PC"), []byte(chatBody), w)
	require(t, wrote && err == nil, err)
	for k := range w.Header() {
		switch k {
		case "Content-Type", "Cache-Control", "X-Request-Id", "Content-Length":
		default:
			t.Errorf("member header %s reached the app", k)
		}
	}
	if w.Header().Get("X-Request-Id") != "r1" || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("allowed headers missing: %v", w.Header())
	}
}

// A 5xx from the member comes back as a *ForwardError naming it.
func TestForwardErrorIsTyped(t *testing.T) {
	a, b := newTestNode(t, "Mac mini"), newTestNode(t, "Back office PC")
	pair(t, a, b)
	up, _ := upstreamChat(t, b)
	up.ReplyJSON(http.StatusBadGateway, []byte(`{}`))
	_, err := a.Forward(ctx, memberNamed(t, a, "Back office PC"), []byte(chatBody), newChanWriter())
	var fe *ForwardError
	if !errors.As(err, &fe) || fe.Member != "Back office PC" || fe.Status != http.StatusBadGateway {
		t.Fatalf("err %#v", err)
	}
}
