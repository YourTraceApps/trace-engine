package server_test

import (
	"context"
	"io"
	"log/slog"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aigate/internal/models"
	"aigate/internal/ollama"
	"aigate/internal/ollama/ollamatest"
	"aigate/internal/pool"
	"aigate/internal/server"
	"aigate/internal/store"
)

// In a pool the model in use is the pool's: choosing one writes the pool
// setting, and a newer value from another member is what "default" means.
func TestDefaultModelPoolWide(t *testing.T) {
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

	fp := strings.Repeat("ab", 32)
	if err := r.st.PutMember(store.Member{ID: fp[:16], Name: "Laptop", Fingerprint: fp, Addr: "10.0.0.2:47632", AddedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	before := time.Now().Add(-time.Second)
	if rec := do("POST", "/admin/default-model", `{"model":"b:2b"}`, admin); rec.Code != 200 {
		t.Fatalf("set: %d %s", rec.Code, rec.Body.String())
	}
	v, at, err := r.st.PoolSetting("model_in_use")
	if err != nil || v != "b:2b" || at.Before(before) {
		t.Fatalf("pool setting %q %v %v", v, at, err)
	}

	// Another member chose a:1b later; it reached this computer by merge.
	if err := r.st.SetPoolSetting("model_in_use", "a:1b", at.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	do("POST", "/v1/chat/completions", `{"model":"default"}`, app)
	if !strings.Contains(string(r.sent()), `"model":"a:1b"`) {
		t.Fatalf("sent %s", r.sent())
	}
	if b := do("GET", "/v1/models", "", app).Body.String(); strings.Index(b, "a:1b") > strings.Index(b, "b:2b") {
		t.Fatalf("pool model not first: %s", b)
	}

	// Deleting the model here does not clear the pool's choice: other
	// members may still have it.
	if rec := do("POST", "/admin/models/delete", `{"model":"a:1b"}`, admin); rec.Code != 200 {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body.String())
	}
	if v, _, _ := r.st.PoolSetting("model_in_use"); v != "a:1b" {
		t.Fatalf("pool choice cleared: %q", v)
	}
}

// A choice made with no pool is still the pool value, so an older pool value
// left from an earlier pool cannot take over once the computer pairs again.
func TestModelChoiceOutsidePoolIsPoolValue(t *testing.T) {
	r := newLiveRig(t)
	r.f.Add(ollamatest.Model{Name: "x:1b", Capabilities: chatCaps, LoadCtx: 32768})
	r.f.Add(ollamatest.Model{Name: "y:2b", Capabilities: chatCaps, LoadCtx: 32768})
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
	// Left over from an earlier pool.
	if err := r.st.SetPoolSetting("model_in_use", "x:1b", time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if rec := do("POST", "/admin/default-model", `{"model":"y:2b"}`, map[string]string{"X-Admin-Secret": "s"}); rec.Code != 200 {
		t.Fatalf("set: %d %s", rec.Code, rec.Body.String())
	}
	if v, _, _ := r.st.PoolSetting("model_in_use"); v != "y:2b" {
		t.Fatalf("pool value %q", v)
	}
	fp := strings.Repeat("cd", 32)
	if err := r.st.PutMember(store.Member{ID: fp[:16], Name: "Studio", Fingerprint: fp, Addr: "10.0.0.3:47632", AddedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	do("POST", "/v1/chat/completions", `{"model":"default"}`, map[string]string{"Authorization": "Bearer " + r.key})
	if !strings.Contains(string(r.sent()), `"model":"y:2b"`) {
		t.Fatalf("sent %s", r.sent())
	}
}

// resolveStub records the models Resolve is asked to load.
type resolveStub struct {
	stubModels
	loads chan string
}

func (s *resolveStub) Resolve(_ context.Context, m string) (string, error) {
	s.loads <- m
	return m, nil
}

// In a pool, choosing a model that fits no part of this computer's allowed
// memory does not load it here: it runs on several computers together or on
// another member. A model that fits is still loaded at once. With no pool,
// the chosen model is loaded whatever its size, as before.
func TestDefaultModelNotLoadedWhereItDoesNotFit(t *testing.T) {
	setup := func(t *testing.T, member bool) (*store.Store, *resolveStub, func(string)) {
		st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { st.Close() })
		id, err := pool.LoadOrCreateIdentity(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		if member {
			fp := strings.Repeat("ab", 32)
			if err := st.PutMember(store.Member{ID: fp[:16], Name: "Laptop", Fingerprint: fp, Addr: "10.0.0.2:47632", AddedAt: time.Now()}); err != nil {
				t.Fatal(err)
			}
		}
		m := &resolveStub{stubModels{list: []ollama.Model{{Name: "big:27b", Size: 17_700_000_000}, {Name: "small:1b", Size: 1_000_000_000}}},
			make(chan string, 4)}
		u, _ := url.Parse("http://127.0.0.1:1")
		h := server.New(server.Config{Port: port, Upstream: u, Store: st, Models: m, AdminSecret: "s",
			System: func() models.System { return models.System{MemoryGB: 16} },
			Pool:   pool.NewNode(id, st, pool.NewFakeDiscovery(), 47632), Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
		set := func(model string) {
			req := httptest.NewRequest("POST", "/admin/default-model", strings.NewReader(`{"model":"`+model+`"}`))
			req.Host = "127.0.0.1:47631"
			req.Header.Set("X-Admin-Secret", "s")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != 200 {
				t.Fatalf("set %s: %d %s", model, rec.Code, rec.Body.String())
			}
		}
		return st, m, set
	}
	loaded := func(t *testing.T, m *resolveStub, want string) {
		t.Helper()
		select {
		case got := <-m.loads:
			if got != want {
				t.Fatalf("loaded %s, want %s", got, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s was not loaded", want)
		}
	}

	t.Run("in a pool", func(t *testing.T) {
		st, m, set := setup(t, true)
		set("big:27b") // needs 22.2 GB; 16 GB at 75% allows 12
		if v, _, _ := st.PoolSetting("model_in_use"); v != "big:27b" {
			t.Fatalf("model in use %q", v)
		}
		set("small:1b")
		loaded(t, m, "small:1b") // and not big:27b before it
		select {
		case got := <-m.loads:
			t.Fatalf("also loaded %s", got)
		case <-time.After(200 * time.Millisecond):
		}
	})
	t.Run("no pool", func(t *testing.T) {
		_, m, set := setup(t, false)
		set("big:27b")
		loaded(t, m, "big:27b")
	})
}
