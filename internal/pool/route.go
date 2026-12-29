package pool

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"time"

	"aigate/internal/guard"
	"aigate/internal/store"
)

// ForwardedHeader marks a chat request that another member sent here. The
// /pool/v1/chat route sets it itself; whatever the caller sent is dropped.
const ForwardedHeader = "X-Trace-Forwarded"

const (
	// forwardConnectTimeout bounds the dial and the TLS handshake.
	forwardConnectTimeout = 10 * time.Second
	// forwardHeaderTimeout bounds the wait for the member's response
	// headers. A cold model can take minutes before its first byte.
	forwardHeaderTimeout = 5 * time.Minute
	// forwardChunk is the copy buffer for streamed answers.
	forwardChunk = 32 << 10
)

// chatMaxBody caps a forwarded question, as guard.MaxBody caps an app's.
// A variable so tests can shrink it.
var chatMaxBody = guard.MaxBody

// SetLocalChat sets the handler that answers an OpenAI chat request with
// this computer's own model server. It must not check an app key or count
// usage against a grant: the computer the app asked counts it. It is only
// reached through the member-checked /pool/v1/chat route.
func (n *Node) SetLocalChat(h http.Handler) {
	n.mu.Lock()
	n.localChat = h
	n.mu.Unlock()
}

// SetAccept sets the check /pool/v1/chat makes before it reads a forwarded
// question: whether this computer's rules let it take work for the others
// now. While it returns false, new questions are refused with 503
// {"error":"not_sharing"}, which the asking computer takes as "ask another
// computer". Answers already running are not touched. Nil accepts all.
func (n *Node) SetAccept(f func() bool) {
	n.mu.Lock()
	n.accept = f
	n.mu.Unlock()
}

// serveChat answers POST /pool/v1/chat for a member: the body, capped,
// goes to the local chat handler with only its Content-Type and
// X-Trace-Forwarded: 1, and the answer streams back with every write
// flushed. A member is checked first (and may be refused by an
// extension), then an extension's pause and this computer's rules (SetAccept),
// all before the body is read.
func (n *Node) serveChat(w http.ResponseWriter, r *http.Request, peer []byte) {
	m, ok, err := n.st.MemberByFingerprint(Fingerprint(peer))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "store"})
		return
	}
	if !ok {
		writeError(w, "not_a_member")
		return
	}
	if n.refuseMember(w, m.ID, true) {
		return
	}
	n.mu.Lock()
	local, accept := n.localChat, n.accept
	n.mu.Unlock()
	// The rules are checked before the body is read: a computer that has
	// stopped sharing takes in nothing of the question. While an extension
	// has paused the answer is the same, so the asking computer looks
	// elsewhere and, all being paused, finds no one.
	if n.ext.Paused() || (accept != nil && !accept()) {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "not_sharing"})
		return
	}
	if local == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "no_local_chat"})
		return
	}
	guard.BodyCap(chatMaxBody, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		out := r.Clone(r.Context())
		// Nothing the caller sent in its headers is passed on: no
		// Authorization, no grant, no forwarded flag of its own.
		out.Header = http.Header{}
		if ct := r.Header.Get("Content-Type"); ct != "" {
			out.Header.Set("Content-Type", ct)
		}
		out.Header.Set(ForwardedHeader, "1")
		local.ServeHTTP(&flushWriter{ResponseWriter: w, rc: http.NewResponseController(w)}, out)
	})).ServeHTTP(w, r)
}

// flushWriter flushes after every write, so stream chunks are never held
// back on their way to the asking computer.
type flushWriter struct {
	http.ResponseWriter
	rc *http.ResponseController
}

func (f *flushWriter) Write(b []byte) (int, error) {
	n, err := f.ResponseWriter.Write(b)
	if err == nil {
		_ = f.rc.Flush()
	}
	return n, err
}

func (f *flushWriter) Flush() { _ = f.rc.Flush() }

func (f *flushWriter) Unwrap() http.ResponseWriter { return f.ResponseWriter }

// forwardTransport reaches one member over mutual TLS, presenting this
// node's certificate and accepting only the certificate with fingerprint fp.
// It has no overall timeout: answers can take minutes.
func (n *Node) forwardTransport(fp string) *http.Transport {
	return &http.Transport{
		TLSClientConfig:       n.clientTLS(pinMember(fp)),
		DialContext:           (&net.Dialer{Timeout: forwardConnectTimeout}).DialContext,
		TLSHandshakeTimeout:   forwardConnectTimeout,
		ResponseHeaderTimeout: forwardHeaderTimeout,
		DisableKeepAlives:     true, // the pin is checked on every request
		DisableCompression:    true, // never re-encode the stream
	}
}

// endWhenGone calls gone once m has said nothing for AwayAfter and its
// Trace Engine doesn't answer either. A computer that fell asleep leaves
// its connection open and silent, and some still accept new ones while
// every program on them is frozen, so only a finished handshake counts.
func (n *Node) endWhenGone(ctx context.Context, m store.Member, gone func()) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	d := &tls.Dialer{NetDialer: &net.Dialer{}, Config: n.clientTLS(pinMember(m.Fingerprint))}
	for misses := 0; misses < 2; {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		away := false
		for _, x := range n.Live() {
			away = away || x.Member.ID == m.ID && x.Away
		}
		if !away {
			misses = 0
			continue
		}
		try, done := context.WithTimeout(ctx, 6*time.Second)
		c, err := d.DialContext(try, "tcp", m.Addr)
		done()
		if err != nil {
			misses++
			continue
		}
		_ = c.Close()
		misses = 0
	}
	gone()
}

// Forward sends an app's chat request body to member m and copies the
// answer's status, headers and body to w, flushing every write. Only the
// body and its Content-Type are sent: never the app's key or grant.
//
// Nothing is written to w until the member's first body byte has arrived
// (or its answer has ended with an empty body), so on wroteAny == false the
// caller may still answer the app itself or ask another member. That
// happens when m cannot be reached, is not the computer pinned, does not
// count this computer as a member (ErrNotMember), does not have the model
// (404 model_not_found, ErrModelNotFound), is not sharing now under its
// owner's rules (503 not_sharing, ErrNotSharing), answers 5xx, or fails
// before its first byte. Any other status is the member's answer and is
// passed on unchanged. With wroteAny == true, err reports a stream that
// broke part way.
//
// The request ends when ctx ends; the member sees it end too.
func (n *Node) Forward(ctx context.Context, m store.Member, body []byte, w http.ResponseWriter) (wroteAny bool, err error) {
	ctx, gone := context.WithCancel(ctx)
	defer gone()
	go n.endWhenGone(ctx, m, gone)
	tr := n.forwardTransport(m.Fingerprint)
	defer tr.CloseIdleConnections()
	client := &http.Client{
		Transport:     tr,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	u := url.URL{Scheme: "https", Host: m.Addr, Path: "/pool/v1/chat"}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body))
	if err != nil {
		return false, &ForwardError{Member: m.Name, Msg: err.Error(), Err: err}
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return false, &ForwardError{Member: m.Name, Msg: err.Error(), Err: err}
	}
	defer resp.Body.Close()

	var src io.Reader = resp.Body
	switch {
	case resp.StatusCode == http.StatusForbidden:
		peek, _ := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(peek, &e) == nil && e.Error == "not_a_member" {
			return false, &ForwardError{Member: m.Name, Status: resp.StatusCode, Msg: "not a member", Err: ErrNotMember}
		}
		src = io.MultiReader(bytes.NewReader(peek), resp.Body)
	case resp.StatusCode == http.StatusNotFound:
		// A member whose last status listed the model may have removed it
		// since; then another computer may still have it.
		peek, _ := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
		var e struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if json.Unmarshal(peek, &e) == nil && e.Error.Code == "model_not_found" {
			return false, &ForwardError{Member: m.Name, Status: resp.StatusCode, Msg: "model not found", Err: ErrModelNotFound}
		}
		src = io.MultiReader(bytes.NewReader(peek), resp.Body)
	case resp.StatusCode == http.StatusServiceUnavailable:
		peek, _ := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(peek, &e) == nil && e.Error == "not_sharing" {
			return false, &ForwardError{Member: m.Name, Status: resp.StatusCode, Msg: "not sharing now", Err: ErrNotSharing}
		}
		return false, &ForwardError{Member: m.Name, Status: resp.StatusCode, Msg: http.StatusText(resp.StatusCode)}
	case resp.StatusCode >= 500:
		return false, &ForwardError{Member: m.Name, Status: resp.StatusCode, Msg: http.StatusText(resp.StatusCode)}
	}

	buf := make([]byte, forwardChunk)
	nr, rerr := readSome(src, buf)
	if nr == 0 && rerr != io.EOF {
		return false, &ForwardError{Member: m.Name, Status: resp.StatusCode, Msg: rerr.Error(), Err: rerr}
	}
	copyHeader(w.Header(), resp.Header)
	w.WriteHeader(resp.StatusCode)
	rc := http.NewResponseController(w)
	for nr > 0 {
		if _, err := w.Write(buf[:nr]); err != nil {
			return true, err // the app went away; closing the body ends the member's side
		}
		_ = rc.Flush()
		if rerr == io.EOF {
			return true, nil
		}
		if rerr != nil {
			return true, &ForwardError{Member: m.Name, Status: resp.StatusCode, Msg: rerr.Error(), Err: rerr}
		}
		nr, rerr = readSome(src, buf)
	}
	_ = rc.Flush()
	if rerr != io.EOF {
		return true, &ForwardError{Member: m.Name, Status: resp.StatusCode, Msg: rerr.Error(), Err: rerr}
	}
	return true, nil
}

// ForwardError is why Forward could not get, or finish, a member's answer:
// the member could not be reached, refused this computer, answered 5xx or
// broke off. Status is the member's HTTP status, 0 if none arrived. Msg never
// holds any part of the question or answer.
type ForwardError struct {
	Member string
	Status int
	Msg    string
	Err    error
}

func (e *ForwardError) Error() string {
	if e.Status != 0 {
		return fmt.Sprintf("pool: forward to %s: status %d: %s", e.Member, e.Status, e.Msg)
	}
	return fmt.Sprintf("pool: forward to %s: %s", e.Member, e.Msg)
}

func (e *ForwardError) Unwrap() error { return e.Err }

// readSome reads until it has at least one byte or an error.
func readSome(r io.Reader, buf []byte) (int, error) {
	for {
		n, err := r.Read(buf)
		if n > 0 || err != nil {
			return n, err
		}
	}
}

// answerHeaders are the only member response headers passed on to the app.
// Everything else, such as Access-Control-* and Set-Cookie, is dropped.
var answerHeaders = map[string]bool{
	"Content-Type":     true,
	"Content-Length":   true,
	"Cache-Control":    true,
	"X-Request-Id":     true,
	"Request-Id":       true,
	"X-Correlation-Id": true,
}

func copyHeader(dst, src http.Header) {
	for k, vs := range src {
		if !answerHeaders[http.CanonicalHeaderKey(k)] {
			continue
		}
		for _, v := range vs {
			dst.Add(k, v)
		}
	}
}
