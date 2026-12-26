package server_test

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aigate/internal/engine"
	"aigate/internal/models"
	"aigate/internal/ollama"
	"aigate/internal/ollama/ollamatest"
	"aigate/internal/pool"
	"aigate/internal/server"
	"aigate/internal/store"
)

func desktopRig(t *testing.T) (http.Handler, *liveRig) {
	h, r := desktopRigWith(t, nil)
	return h, r.liveRig
}

// desktopNodeRig is a desktop rig with its pool node, if with set one.
type desktopNodeRig struct {
	*liveRig
	node *pool.Node
}

// desktopRigWith is desktopRig with a chance to change the Config (given
// the rig's store) before the gateway is made.
func desktopRigWith(t *testing.T, with func(*server.Config, *store.Store)) (http.Handler, *desktopNodeRig) {
	r := newLiveRig(t)
	u, _ := url.Parse(r.f.URL())
	m := models.New(ollama.New(u))
	m.Installed = func() bool { return true }
	cfg := server.Config{Port: port, Upstream: u, Store: r.st, Models: m, AdminSecret: "s",
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if with != nil {
		with(&cfg, r.st)
	}
	return server.New(cfg), &desktopNodeRig{liveRig: r, node: cfg.Pool}
}

func adminDo(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host = "127.0.0.1:47631"
	req.Header.Set("X-Admin-Secret", "s")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestBackgroundDownload(t *testing.T) {
	h, r := desktopRig(t)
	if rec := adminDo(h, "POST", "/admin/downloads", `{"model":"new:1b","make_default":true}`); rec.Code != 200 {
		t.Fatalf("start: %d %s", rec.Code, rec.Body.String())
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		b := adminDo(h, "GET", "/admin/downloads", "").Body.String()
		if strings.Contains(b, `"finished":"new:1b"`) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("never finished: %s", b)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if v, _ := r.st.Setting("default_model"); v != "new:1b" {
		t.Fatalf("default %q", v)
	}
	if rec := adminDo(h, "POST", "/admin/downloads", `{"model":"bad name"}`); rec.Code != 400 {
		t.Fatalf("bad name: %d", rec.Code)
	}
}

func TestTryIt(t *testing.T) {
	h, r := desktopRig(t)
	// Try It uses the smallest model, not the default, so it answers quickly.
	r.f.Add(ollamatest.Model{Name: "big:27b", Capabilities: chatCaps, LoadCtx: 32768, Size: 17_000_000_000})
	r.f.Add(ollamatest.Model{Name: "a:1b", Capabilities: chatCaps, LoadCtx: 32768, Size: 800_000_000})
	r.f.Add(ollamatest.Model{Name: "mid:8b", Capabilities: chatCaps, LoadCtx: 32768, Size: 5_000_000_000})
	if err := r.st.SetSetting("default_model", "big:27b"); err != nil {
		t.Fatal(err)
	}
	r.reply = `{"choices":[{"message":{"content":"Lisbon."}}]}`
	rec := adminDo(h, "POST", "/admin/try", `{"prompt":"Capital of Portugal?"}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"reply":"Lisbon."`) || !strings.Contains(rec.Body.String(), `"model":"a:1b"`) {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(string(r.sent()), "Capital of Portugal?") {
		t.Fatal("question not sent to the model")
	}
	if strings.Contains(r.log.String(), "Portugal") {
		t.Fatal("question logged")
	}
	if rec := adminDo(h, "POST", "/admin/try", `{"prompt":""}`); rec.Code != 400 {
		t.Fatalf("empty: %d", rec.Code)
	}
}

func TestDownloadQueuesWhileEngineSetsUp(t *testing.T) {
	r := newLiveRig(t)
	u, _ := url.Parse(r.f.URL())
	r.f.Close() // Ollama not answering yet
	state := t.TempDir()
	// A managed engine that is installed but not yet answering.
	dir := engine.Dir(state)
	os.MkdirAll(dir, 0o700)
	os.WriteFile(filepath.Join(dir, "ollama"), []byte("x"), 0o755)
	os.WriteFile(filepath.Join(dir, "ollama.exe"), []byte("x"), 0o755)
	os.WriteFile(filepath.Join(dir, ".complete"), []byte("x"), 0o600)
	h := server.New(server.Config{Port: port, Upstream: u, Store: r.st, AdminSecret: "s",
		Engine: &engine.Supervisor{StateDir: state}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	rec := adminDo(h, "POST", "/admin/downloads", `{"model":"big:27b","make_default":true}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"queued":"big:27b"`) {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	adminDo(h, "POST", "/admin/downloads/cancel", "")
	if b := adminDo(h, "GET", "/admin/downloads", "").Body.String(); strings.Contains(b, "queued") {
		t.Fatalf("cancel kept the queue: %s", b)
	}
}
