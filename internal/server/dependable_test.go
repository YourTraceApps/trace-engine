package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"aigate/internal/models"
	"aigate/internal/ollama"
	"aigate/internal/ollama/ollamatest"
	"aigate/internal/server"
	"aigate/internal/store"
)

// liveRig runs the real models manager against a fake Ollama whose /v1
// routes record the request and play back reply.
type liveRig struct {
	h     http.Handler
	f     *ollamatest.Fake
	st    *store.Store
	key   string
	grant string
	dir   string
	log   *bytes.Buffer

	mu       sync.Mutex
	lastBody []byte
	reply    string
	sse      bool
}

func newLiveRig(t *testing.T) *liveRig {
	t.Helper()
	r := &liveRig{f: ollamatest.New(t), dir: t.TempDir(), log: &bytes.Buffer{},
		reply: `{"choices":[],"usage":{"prompt_tokens":11,"completion_tokens":3}}`}
	r.f.Fallback(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		b, _ := io.ReadAll(req.Body)
		r.mu.Lock()
		r.lastBody = b
		reply, sse := r.reply, r.sse
		r.mu.Unlock()
		if sse {
			w.Header().Set("Content-Type", "text/event-stream")
		} else {
			w.Header().Set("Content-Type", "application/json")
		}
		io.WriteString(w, reply)
	}))
	st, err := store.Open(filepath.Join(r.dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	key, g, _ := st.CreateGrant("Ledger")
	r.st, r.key, r.grant = st, key, g.ID
	u, _ := url.Parse(r.f.URL())
	m := models.New(ollama.New(u))
	m.Installed = func() bool { return true }
	r.h = server.New(server.Config{Port: port, Upstream: u, Store: st, Models: m,
		Log: slog.New(slog.NewTextHandler(r.log, nil))})
	return r
}

func (r *liveRig) post(body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(body))
	req.Host = "127.0.0.1:47631"
	req.Header.Set("Authorization", "Bearer "+r.key)
	rec := httptest.NewRecorder()
	r.h.ServeHTTP(rec, req)
	return rec
}

func (r *liveRig) get(path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("GET", path, nil)
	req.Host = "127.0.0.1:47631"
	req.Header.Set("Authorization", "Bearer "+r.key)
	rec := httptest.NewRecorder()
	r.h.ServeHTTP(rec, req)
	return rec
}

func (r *liveRig) sent() []byte { r.mu.Lock(); defer r.mu.Unlock(); return r.lastBody }

func errCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var v struct{ Error struct{ Code string } }
	_ = json.Unmarshal(rec.Body.Bytes(), &v)
	return v.Error.Code
}

var chatCaps = []string{"completion", "tools"}

func TestContextGuardRewritesOnlyTheModel(t *testing.T) {
	r := newLiveRig(t)
	r.f.Add(ollamatest.Model{Name: "small:3b", Capabilities: chatCaps, TrainedCtx: 131072, LoadCtx: 4096})
	body := `{"model":"small:3b",  "messages":[{"role":"user","content":"hi"}],"tools":[{"type":"function"}]}`
	if rec := r.post(body); rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	want := strings.Replace(body, `"small:3b"`, `"small:3b-te-ctx16384"`, 1)
	if got := string(r.sent()); got != want {
		t.Fatalf("upstream got\n%s\nwant\n%s", got, want)
	}
	// The made model is not listed.
	if b := r.get("/v1/models").Body.String(); strings.Contains(b, "te-ctx") || !strings.Contains(b, `"small:3b"`) {
		t.Fatalf("models list %s", b)
	}
}

func TestLargeEnoughModelBodyUntouched(t *testing.T) {
	r := newLiveRig(t)
	r.f.Add(ollamatest.Model{Name: "big:20b", Capabilities: chatCaps, LoadCtx: 32768})
	body := `{"model":"big:20b","stream":false,"messages":[]}`
	r.post(body)
	if string(r.sent()) != body {
		t.Fatalf("body changed: %s", r.sent())
	}
}

func TestStreamAsksForUsageOnce(t *testing.T) {
	r := newLiveRig(t)
	r.f.Add(ollamatest.Model{Name: "big:20b", Capabilities: chatCaps, LoadCtx: 32768})
	r.sse = true
	r.reply = "data: {\"choices\":[]}\n\ndata: {\"choices\":[],\"usage\":{\"prompt_tokens\":40,\"completion_tokens\":2}}\n\ndata: [DONE]\n\n"

	r.post(`{"model":"big:20b","stream":true}`)
	if got := string(r.sent()); got != `{"model":"big:20b","stream":true,"stream_options":{"include_usage":true}}` {
		t.Fatalf("added: %s", got)
	}
	asked := `{"model":"big:20b","stream":true,"stream_options":{"include_usage":false}}`
	r.post(asked)
	if string(r.sent()) != asked {
		t.Fatalf("an app's own choice was changed: %s", r.sent())
	}
	u, _ := r.st.UsageTotal(r.grant)
	if u.Requests != 2 || u.PromptTokens != 80 || u.CompletionTokens != 4 {
		t.Fatalf("usage %+v", u)
	}
}

func TestUsageFromJSONReply(t *testing.T) {
	r := newLiveRig(t)
	r.f.Add(ollamatest.Model{Name: "big:20b", Capabilities: chatCaps, LoadCtx: 32768})
	if rec := r.post(`{"model":"big:20b"}`); rec.Body.String() != r.reply {
		t.Fatalf("reply changed: %s", rec.Body.String())
	}
	if u, _ := r.st.UsageTotal(r.grant); u.Requests != 1 || u.PromptTokens != 11 || u.CompletionTokens != 3 {
		t.Fatalf("usage %+v", u)
	}
}

func TestBadBodies(t *testing.T) {
	r := newLiveRig(t)
	for body, want := range map[string]string{
		`not json`:            "invalid_json",
		`{}`:                  "missing_model",
		`{"model":""}`:        "missing_model",
		`{"model":7}`:         "missing_model",
		`{"model":"nope:1b"}`: "model_not_found",
	} {
		rec := r.post(body)
		if got := errCode(t, rec); got != want || rec.Code/100 != 4 {
			t.Errorf("%s: %d %s", body, rec.Code, got)
		}
	}
	if r.sent() != nil {
		t.Fatal("a bad request reached Ollama")
	}
}

func TestOllamaStates(t *testing.T) {
	r := newLiveRig(t)
	r.f.SetVersion("0.20.3")
	if rec := r.post(`{"model":"x"}`); rec.Code != 503 || errCode(t, rec) != "ollama_too_old" {
		t.Fatalf("old chat: %d %s", rec.Code, rec.Body.String())
	}
	if rec := r.get("/v1/models"); rec.Code != 503 || errCode(t, rec) != "ollama_too_old" {
		t.Fatalf("old models: %d %s", rec.Code, rec.Body.String())
	}

	r2 := newLiveRig(t)
	r2.f.Close()
	if rec := r2.post(`{"model":"x"}`); rec.Code != 503 || errCode(t, rec) != "ollama_not_running" {
		t.Fatalf("down chat: %d %s", rec.Code, rec.Body.String())
	}
	if rec := r2.get("/v1/models"); rec.Code != 503 || errCode(t, rec) != "ollama_not_running" {
		t.Fatalf("down models: %d %s", rec.Code, rec.Body.String())
	}
}

func TestStateHoldsNoContent(t *testing.T) {
	r := newLiveRig(t)
	r.f.Add(ollamatest.Model{Name: "big:20b", Capabilities: chatCaps, LoadCtx: 32768})
	r.reply = `{"choices":[{"message":{"content":"QUOKKA-REPLY-55"}}],"usage":{"prompt_tokens":5,"completion_tokens":1}}`
	r.post(`{"model":"big:20b","messages":[{"role":"user","content":"QUOKKA-PROMPT-55"}]}`)
	r.st.Close()
	files, _ := os.ReadDir(r.dir)
	for _, f := range files {
		b, _ := os.ReadFile(filepath.Join(r.dir, f.Name()))
		if bytes.Contains(b, []byte("QUOKKA")) {
			t.Fatalf("content found in %s", f.Name())
		}
	}
	if strings.Contains(r.log.String(), "QUOKKA") {
		t.Fatal("content found in the log")
	}
}

func TestAdminPullStreamsProgress(t *testing.T) {
	r := newLiveRig(t)
	u, _ := url.Parse(r.f.URL())
	m := models.New(ollama.New(u))
	m.Installed = func() bool { return true }
	h := server.New(server.Config{Port: port, Upstream: u, Store: r.st, Models: m, AdminSecret: "s",
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	req := httptest.NewRequest("POST", "/admin/models/pull", strings.NewReader(`{"model":"new:1b"}`))
	req.Host = "127.0.0.1:47631"
	req.Header.Set("X-Admin-Secret", "s")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	lines := strings.Split(strings.TrimSpace(rec.Body.String()), "\n")
	if !strings.Contains(lines[len(lines)-1], `"done":true`) || !strings.Contains(rec.Body.String(), `"percent":100`) {
		t.Fatalf("stream: %s", rec.Body.String())
	}
	list, _ := m.Models(context.Background())
	if len(list) != 1 || list[0].Name != "new:1b" {
		t.Fatalf("the new model is not listed: %+v", list)
	}

	req = httptest.NewRequest("POST", "/admin/models/pull", strings.NewReader(`{"model":"bad name; rm"}`))
	req.Host = "127.0.0.1:47631"
	req.Header.Set("X-Admin-Secret", "s")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 400 {
		t.Fatalf("bad name: %d", rec.Code)
	}

	req = httptest.NewRequest("GET", "/admin/system", nil)
	req.Host = "127.0.0.1:47631"
	req.Header.Set("X-Admin-Secret", "s")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if !strings.Contains(rec.Body.String(), `"memory_gb"`) || !strings.Contains(rec.Body.String(), `"choices"`) {
		t.Fatalf("system: %s", rec.Body.String())
	}
}

func TestDefaultModel(t *testing.T) {
	r := newLiveRig(t)
	r.f.Add(ollamatest.Model{Name: "a:1b", Capabilities: chatCaps, LoadCtx: 32768})
	r.f.Add(ollamatest.Model{Name: "b:2b", Capabilities: chatCaps, LoadCtx: 32768})
	u, _ := url.Parse(r.f.URL())
	m := models.New(ollama.New(u))
	m.Installed = func() bool { return true }
	h := server.New(server.Config{Port: port, Upstream: u, Store: r.st, Models: m, AdminSecret: "s",
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	do := func(method, path, body string, hdr map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Host = "127.0.0.1:47631"
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	admin := map[string]string{"X-Admin-Secret": "s"}
	app := map[string]string{"Authorization": "Bearer " + r.key}

	// With nothing chosen, "default" is the first installed model.
	do("POST", "/v1/chat/completions", `{"model":"default"}`, app)
	if !strings.Contains(string(r.sent()), `"model":"a:1b"`) {
		t.Fatalf("sent %s", r.sent())
	}
	if rec := do("POST", "/admin/default-model", `{"model":"b:2b"}`, admin); rec.Code != 200 {
		t.Fatalf("set: %d %s", rec.Code, rec.Body.String())
	}
	do("POST", "/v1/chat/completions", `{"model":"default"}`, app)
	if !strings.Contains(string(r.sent()), `"model":"b:2b"`) {
		t.Fatalf("sent %s", r.sent())
	}
	if b := do("GET", "/v1/models", "", app).Body.String(); strings.Index(b, "b:2b") > strings.Index(b, "a:1b") {
		t.Fatalf("default not first: %s", b)
	}
	if b := do("GET", "/admin/models", "", admin).Body.String(); !strings.Contains(b, `"default":true,"name":"b:2b"`) {
		t.Fatalf("admin models: %s", b)
	}
	if rec := do("POST", "/admin/default-model", `{"model":"missing:1b"}`, admin); rec.Code != 404 {
		t.Fatalf("missing: %d", rec.Code)
	}
}

func TestAdminImportAndDelete(t *testing.T) {
	r := newLiveRig(t)
	u, _ := url.Parse(r.f.URL())
	m := models.New(ollama.New(u))
	m.Installed = func() bool { return true }
	h := server.New(server.Config{Port: port, Upstream: u, Store: r.st, Models: m, AdminSecret: "s",
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	do := func(path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", path, strings.NewReader(body))
		req.Host = "127.0.0.1:47631"
		req.Header.Set("X-Admin-Secret", "s")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	file := filepath.Join(t.TempDir(), "Mine.gguf")
	os.WriteFile(file, []byte("weights"), 0o600)
	rec := do("/admin/models/import", `{"path":"`+filepath.ToSlash(file)+`","model":"mine:latest"}`)
	if !strings.Contains(rec.Body.String(), `"done":true`) {
		t.Fatalf("import: %s", rec.Body.String())
	}
	if list, _ := m.Models(context.Background()); len(list) != 1 || list[0].Name != "mine:latest" {
		t.Fatalf("list %+v", list)
	}
	for _, body := range []string{
		`{"path":"relative.gguf","model":"x:1"}`,
		`{"path":"` + filepath.ToSlash(filepath.Join(t.TempDir(), "missing.gguf")) + `","model":"x:1"}`,
		`{"path":"/etc/hosts","model":"x:1"}`,
	} {
		if rec := do("/admin/models/import", body); rec.Code != 400 {
			t.Errorf("%s: %d", body, rec.Code)
		}
	}
	r.st.SetSetting("default_model", "mine:latest")
	if rec := do("/admin/models/delete", `{"model":"mine:latest"}`); rec.Code != 200 {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body.String())
	}
	if v, _ := r.st.Setting("default_model"); v != "" {
		t.Fatalf("default kept after delete: %q", v)
	}
	if rec := do("/admin/models/delete", `{"model":"mine:latest"}`); rec.Code != 404 {
		t.Fatalf("delete twice: %d", rec.Code)
	}
}
