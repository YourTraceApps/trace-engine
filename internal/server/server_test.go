package server_test

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aigate/internal/ollama"
	"aigate/internal/server"
	"aigate/internal/store"
	"aigate/internal/testupstream"
)

const port = 47631

// stubModels passes every model through and lists a fixed set.
type stubModels struct{ list []ollama.Model }

func (s *stubModels) Check(context.Context) error { return nil }
func (s *stubModels) Recheck()                    {}
func (s *stubModels) Models(context.Context) ([]ollama.Model, error) {
	return s.list, nil
}
func (s *stubModels) Resolve(_ context.Context, m string) (string, error)           { return m, nil }
func (s *stubModels) ResolveFor(_ context.Context, m string, _ int) (string, error) { return m, nil }

type rig struct {
	h   http.Handler
	up  *testupstream.Upstream
	key string
	st  *store.Store
	log *bytes.Buffer
}

func newRig(t *testing.T) *rig {
	t.Helper()
	up := testupstream.New(t)
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	key, _, _ := st.CreateGrant("Ledger")
	u, _ := url.Parse(up.URL())
	buf := &bytes.Buffer{}
	h := server.New(server.Config{Port: port, Upstream: u, Store: st, Log: slog.New(slog.NewTextHandler(buf, nil)),
		Models: &stubModels{list: []ollama.Model{{Name: "m:1b"}}}})
	return &rig{h: h, up: up, key: key, st: st, log: buf}
}

func (r *rig) do(method, path, body string, hdr map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host = "127.0.0.1:47631"
	for k, v := range hdr {
		if k == "Host" {
			req.Host = v
		} else {
			req.Header.Set(k, v)
		}
	}
	rec := httptest.NewRecorder()
	r.h.ServeHTTP(rec, req)
	return rec
}

func (r *rig) auth() map[string]string { return map[string]string{"Authorization": "Bearer " + r.key} }

func TestRoutes(t *testing.T) {
	r := newRig(t)
	if rec := r.do("POST", "/v1/chat/completions", `{"model":"m:1b"}`, r.auth()); rec.Code != 200 || r.up.Last().Path != "/v1/chat/completions" {
		t.Fatalf("chat: %d %s", rec.Code, r.up.Last().Path)
	}
	calls := r.up.Calls()
	rec := r.do("GET", "/v1/models", "", r.auth())
	if rec.Code != 200 || r.up.Calls() != calls {
		t.Fatalf("models should be answered by the gateway: %d", rec.Code)
	}
	if want := `{"object":"list","data":[{"id":"m:1b","object":"model","created":0,"owned_by":"local"}]}`; strings.TrimSpace(rec.Body.String()) != want {
		t.Fatalf("models body %s", rec.Body.String())
	}
	before := r.up.Calls()
	for _, c := range [][2]string{
		{"GET", "/api/tags"}, {"POST", "/api/pull"}, {"GET", "/"}, {"POST", "/v1/embeddings"},
		{"GET", "/v1/chat/completions"}, {"POST", "/v1/models"}, {"DELETE", "/api/delete"},
		{"POST", "/v1/chat/completions/"}, {"POST", "/v1/../api/pull"},
	} {
		rec := r.do(c[0], c[1], `{}`, r.auth())
		if rec.Code != 404 || !strings.Contains(rec.Body.String(), `"code":"unknown_route"`) || !strings.Contains(rec.Body.String(), `"type":"not_found"`) {
			t.Errorf("%s %s: %d %s", c[0], c[1], rec.Code, rec.Body.String())
		}
	}
	if r.up.Calls() != before {
		t.Fatalf("an unknown route reached the upstream")
	}
}

func TestOrderGuardBeforeAuth(t *testing.T) {
	r := newRig(t)
	h := r.auth()
	h["Host"] = "evil.example"
	if rec := r.do("GET", "/v1/models", "", h); rec.Code != 403 {
		t.Fatalf("bad Host with valid key: %d", rec.Code)
	}
	if rec := r.do("GET", "/v1/models", "", map[string]string{"Origin": "https://example.com"}); rec.Code != 403 {
		t.Fatalf("Origin without key: %d", rec.Code)
	}
}

func TestNoKeyNeverReachesUpstream(t *testing.T) {
	r := newRig(t)
	if rec := r.do("POST", "/v1/chat/completions", `{"model":"m:1b"}`, nil); rec.Code != 401 {
		t.Fatal(rec.Code)
	}
	if r.up.Calls() != 0 {
		t.Fatal("a request without a key reached the upstream")
	}
}

func TestLogsCarryNoContent(t *testing.T) {
	r := newRig(t)
	r.up.ReplyJSON(200, []byte(`{"choices":[{"message":{"content":"ZEBRA-MARKER-93 reply"}}]}`))
	rec := r.do("POST", "/v1/chat/completions?q=ZEBRA-MARKER-93", `{"model":"m:1b","messages":[{"role":"user","content":"ZEBRA-MARKER-93"}]}`, r.auth())
	if rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	body, _ := io.ReadAll(rec.Body)
	if !bytes.Contains(body, []byte("ZEBRA-MARKER-93")) {
		t.Fatal("reply did not pass through")
	}
	logged := r.log.String()
	if !strings.Contains(logged, "/v1/chat/completions") || !strings.Contains(logged, "status=200") {
		t.Fatalf("access log missing path or status: %q", logged)
	}
	if strings.Contains(logged, "ZEBRA-MARKER-93") {
		t.Fatalf("content leaked into the log: %q", logged)
	}
	if strings.Contains(logged, r.key) || strings.Contains(logged, strings.TrimPrefix(r.key, "sk-local-")) {
		t.Fatal("the key leaked into the log")
	}
	grants, _ := r.st.List()
	if !strings.Contains(logged, grants[0].ID) {
		t.Fatalf("access log should name the grant: %q", logged)
	}
}

// The access-log wrapper sits around the proxy; it must not hold back
// streamed chunks.
func TestStreamsThroughFullStack(t *testing.T) {
	up := testupstream.New(t)
	release := up.ReplySSE([]string{"data: 1\n\n", "data: [DONE]\n\n"})
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	key, _, _ := st.CreateGrant("Ledger")
	u, _ := url.Parse(up.URL())

	var h http.Handler
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { h.ServeHTTP(w, r) }))
	defer srv.Close()
	su, _ := url.Parse(srv.URL)
	var p int
	for _, c := range su.Port() {
		p = p*10 + int(c-'0')
	}
	h = server.New(server.Config{Port: p, Upstream: u, Store: st, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Models: &stubModels{}})

	req, _ := http.NewRequest("POST", srv.URL+"/v1/chat/completions", strings.NewReader(`{"model":"m:1b","stream":true}`))
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatal(resp.StatusCode)
	}
	first := make(chan string, 1)
	buf := make([]byte, 64)
	go func() { n, _ := resp.Body.Read(buf); first <- string(buf[:n]) }()
	select {
	case s := <-first:
		if s != "data: 1\n\n" {
			t.Fatalf("first chunk %q", s)
		}
	case <-time.After(time.Second):
		t.Fatal("first chunk was held back by the gateway")
	}
	release()
	rest, _ := io.ReadAll(resp.Body)
	if string(rest) != "data: [DONE]\n\n" {
		t.Fatalf("rest %q", rest)
	}
}

// trackedBody records whether anything read it.
type trackedBody struct {
	r    io.Reader
	read bool
}

func (b *trackedBody) Read(p []byte) (int, error) { b.read = true; return b.r.Read(p) }
func (b *trackedBody) Close() error               { return nil }

// A caller without a key must be turned away before the gateway spends any
// memory on its request body.
func TestNoKeyBodyIsNeverRead(t *testing.T) {
	r := newRig(t)
	for _, authz := range []string{"", "Bearer sk-local-unknown"} {
		body := &trackedBody{r: bytes.NewReader(make([]byte, 1<<20))}
		req := httptest.NewRequest("POST", "/v1/chat/completions", body)
		req.Host = "127.0.0.1:47631"
		if authz != "" {
			req.Header.Set("Authorization", authz)
		}
		rec := httptest.NewRecorder()
		r.h.ServeHTTP(rec, req)
		if rec.Code != 401 {
			t.Fatalf("%q: status %d", authz, rec.Code)
		}
		if body.read {
			t.Fatalf("%q: the body was read before the key was checked", authz)
		}
	}
	// With a key, an oversize body is still refused cleanly.
	req := httptest.NewRequest("POST", "/v1/chat/completions", bytes.NewReader(nil))
	req.Host = "127.0.0.1:47631"
	req.ContentLength = 65 << 20
	req.Header.Set("Authorization", "Bearer "+r.key)
	rec := httptest.NewRecorder()
	r.h.ServeHTTP(rec, req)
	if rec.Code != 413 {
		t.Fatalf("oversize with key: %d", rec.Code)
	}
}
