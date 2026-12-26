// Package testupstream is a fake model server for tests. It records what it
// receives and plays back a scripted reply, so gateway tests need no model.
package testupstream

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// Recorded is one request as the upstream saw it.
type Recorded struct {
	Method string
	Path   string
	Header http.Header
	Body   []byte
}

// Upstream is a scriptable fake server.
type Upstream struct {
	srv *httptest.Server

	mu         sync.Mutex
	last       Recorded
	calls      int
	status     int
	body       []byte
	header     http.Header
	chunks     []string
	gate       chan struct{}
	delay      time.Duration
	dropAfter  int
	canceled   chan struct{}
	cancelOnce sync.Once
}

// New starts a fake upstream that is closed when the test ends.
func New(t *testing.T) *Upstream {
	t.Helper()
	u := &Upstream{status: 200, body: []byte("{}"), header: http.Header{}, canceled: make(chan struct{}), dropAfter: -1}
	u.srv = httptest.NewServer(http.HandlerFunc(u.handle))
	t.Cleanup(u.Close)
	return u
}

// URL is the base URL of the fake upstream.
func (u *Upstream) URL() string { return u.srv.URL }

// Close stops the server.
func (u *Upstream) Close() {
	u.srv.CloseClientConnections()
	u.srv.Close()
}

// Drop breaks every connection open now, as a server that stops does,
// and keeps serving new ones.
func (u *Upstream) Drop() { u.srv.CloseClientConnections() }

// Port is the port the fake upstream listens on.
func (u *Upstream) Port() int { return u.srv.Listener.Addr().(*net.TCPAddr).Port }

// Last returns the most recent request.
func (u *Upstream) Last() Recorded {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.last
}

// Calls returns how many requests have arrived.
func (u *Upstream) Calls() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.calls
}

// ReplyJSON makes the upstream answer with status and body.
func (u *Upstream) ReplyJSON(status int, body []byte) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.status, u.body, u.chunks = status, body, nil
}

// ReplyHeader adds a header to every reply.
func (u *Upstream) ReplyHeader(key, value string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.header.Set(key, value)
}

// ReplySSE makes the upstream stream chunks verbatim. The first chunk is
// sent at once; each later chunk waits for one call to release.
func (u *Upstream) ReplySSE(chunks []string) (release func()) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.chunks = chunks
	gate := make(chan struct{}, len(chunks))
	u.gate = gate
	return func() { gate <- struct{}{} }
}

// ReplyAfter delays the response headers by d.
func (u *Upstream) ReplyAfter(d time.Duration) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.delay = d
}

// DropMidStream makes a streamed reply break the connection after that many
// chunks have been sent.
func (u *Upstream) DropMidStream(afterChunks int) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.dropAfter = afterChunks
}

// Canceled is closed when the upstream sees a request end before its
// scripted reply was finished.
func (u *Upstream) Canceled() <-chan struct{} { return u.canceled }

func (u *Upstream) markCanceled() { u.cancelOnce.Do(func() { close(u.canceled) }) }

func (u *Upstream) handle(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	u.mu.Lock()
	u.calls++
	u.last = Recorded{Method: r.Method, Path: r.URL.Path, Header: r.Header.Clone(), Body: body}
	status, reply, chunks, gate, delay, dropAfter := u.status, u.body, u.chunks, u.gate, u.delay, u.dropAfter
	header := u.header.Clone()
	u.mu.Unlock()

	if delay > 0 {
		select {
		case <-time.After(delay):
		case <-r.Context().Done():
			u.markCanceled()
			return
		}
	}
	for k, v := range header {
		w.Header()[k] = v
	}
	if chunks == nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write(reply)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	flusher := w.(http.Flusher)
	for i, c := range chunks {
		if i == dropAfter {
			panic(http.ErrAbortHandler) // break the connection mid-stream
		}
		if i > 0 {
			select {
			case <-gate:
			case <-r.Context().Done():
				u.markCanceled()
				return
			}
		}
		_, _ = io.WriteString(w, c)
		flusher.Flush()
	}
}
