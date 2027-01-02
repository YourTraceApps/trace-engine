// Package ollamatest is a fake Ollama for tests: its version, models, loaded
// models and model creation are scripted, and anything else goes to an
// optional fallback handler (for example a fake /v1 server).
package ollamatest

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// Model is one installed model in the fake.
type Model struct {
	Name         string
	Capabilities []string
	TrainedCtx   int
	// LoadCtx is the context the model gets when loaded, unless it was
	// created with num_ctx.
	LoadCtx int
	// Size is the size on disk in bytes.
	Size int64
	// Layers is how many layers /api/show gives, 0 for none.
	Layers int
}

// Fake is a scriptable Ollama.
type Fake struct {
	srv *httptest.Server

	mu       sync.Mutex
	version  string
	models   map[string]*Model
	order    []string
	loaded   map[string]int
	blobs    map[string]bool
	creates  []string
	loads    []string
	fallback http.Handler
	noShow   int // how many more /api/show calls fail

	pulls     []string        // every /api/pull, by model name
	cancelled []string        // held pulls whose caller went away
	hold      chan struct{}   // non-nil: pulls wait until it closes
	missing   map[string]bool // pulls of these fail as not found
}

// New starts a fake reporting version 0.40.16 with no models.
func New(t *testing.T) *Fake {
	t.Helper()
	f := &Fake{version: "0.40.16", models: map[string]*Model{}, loaded: map[string]int{}, blobs: map[string]bool{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.handle))
	// Held pulls are let go first: Close waits for every request.
	t.Cleanup(func() { f.ReleasePulls(); f.srv.Close() })
	return f
}

// URL is the fake's base URL.
func (f *Fake) URL() string { return f.srv.URL }

// Close stops the fake, as if Ollama were quit.
func (f *Fake) Close() { f.srv.Close() }

// SetVersion changes the reported version.
func (f *Fake) SetVersion(v string) { f.mu.Lock(); f.version = v; f.mu.Unlock() }

// Fallback handles every path the fake does not script.
func (f *Fake) Fallback(h http.Handler) { f.mu.Lock(); f.fallback = h; f.mu.Unlock() }

// FailShow makes the next n /api/show calls fail.
func (f *Fake) FailShow(n int) { f.mu.Lock(); f.noShow = n; f.mu.Unlock() }

// Add installs a model.
func (f *Fake) Add(m Model) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.models[m.Name]; !ok {
		f.order = append(f.order, m.Name)
	}
	mm := m
	f.models[m.Name] = &mm
}

// Creates lists the models made through /api/create, as "name<-from:ctx".
func (f *Fake) Creates() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.creates...)
}

// Loads lists the models loaded through /api/generate.
func (f *Fake) Loads() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.loads...)
}

// Loaded lists the models in memory now.
func (f *Fake) Loaded() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, n := range f.order {
		if _, ok := f.loaded[n]; ok {
			out = append(out, n)
		}
	}
	return out
}

// Pulls lists the models asked for through /api/pull, in order.
func (f *Fake) Pulls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.pulls...)
}

// Cancelled lists the held pulls whose caller went away before
// ReleasePulls.
func (f *Fake) Cancelled() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.cancelled...)
}

// HoldPulls makes every pull from now on send its first progress and then
// wait, until its caller goes away or ReleasePulls is called.
func (f *Fake) HoldPulls() {
	f.mu.Lock()
	if f.hold == nil {
		f.hold = make(chan struct{})
	}
	f.mu.Unlock()
}

// ReleasePulls lets held pulls finish, and later ones run straight through.
func (f *Fake) ReleasePulls() {
	f.mu.Lock()
	if f.hold != nil {
		close(f.hold)
		f.hold = nil
	}
	f.mu.Unlock()
}

// Missing makes pulls of name fail as Ollama does for a model its library
// does not have.
func (f *Fake) Missing(name string) {
	f.mu.Lock()
	if f.missing == nil {
		f.missing = map[string]bool{}
	}
	f.missing[name] = true
	f.mu.Unlock()
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func (f *Fake) handle(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case r.URL.Path == "/api/version":
		writeJSON(w, map[string]string{"version": f.version})
	case r.URL.Path == "/api/tags":
		var list []map[string]any
		for _, n := range f.order {
			m := f.models[n]
			list = append(list, map[string]any{
				"name": m.Name, "model": m.Name, "capabilities": m.Capabilities, "size": m.Size,
				"details": map[string]any{"context_length": m.TrainedCtx},
			})
		}
		writeJSON(w, map[string]any{"models": list})
	case r.URL.Path == "/api/show" && f.noShow > 0:
		f.noShow--
		w.WriteHeader(http.StatusInternalServerError)
	case r.URL.Path == "/api/show":
		var in struct{ Model string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		m, ok := f.models[in.Model]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			writeJSON(w, map[string]string{"error": "model not found"})
			return
		}
		writeJSON(w, map[string]any{"model_info": map[string]any{"general.architecture": "fake",
			"fake.context_length": m.TrainedCtx, "fake.block_count": m.Layers}})
	case r.URL.Path == "/api/ps":
		var list []map[string]any
		for _, n := range f.order {
			if c, ok := f.loaded[n]; ok {
				list = append(list, map[string]any{"name": n, "model": n, "context_length": c})
			}
		}
		writeJSON(w, map[string]any{"models": list})
	case r.URL.Path == "/api/generate":
		var in struct {
			Model     string
			KeepAlive *int `json:"keep_alive"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		m, ok := f.models[in.Model]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			writeJSON(w, map[string]string{"error": "model '" + in.Model + "' not found"})
			return
		}
		if in.KeepAlive != nil && *in.KeepAlive == 0 {
			delete(f.loaded, in.Model)
			writeJSON(w, map[string]any{"model": in.Model, "done": true, "done_reason": "unload"})
			return
		}
		f.loads = append(f.loads, in.Model)
		f.loaded[in.Model] = m.LoadCtx
		writeJSON(w, map[string]any{"model": in.Model, "done": true})
	case strings.HasPrefix(r.URL.Path, "/api/blobs/"):
		d := strings.TrimPrefix(r.URL.Path, "/api/blobs/")
		if r.Method == http.MethodHead {
			if f.blobs[d] {
				w.WriteHeader(http.StatusOK)
			} else {
				w.WriteHeader(http.StatusNotFound)
			}
			return
		}
		Drain(r.Body)
		f.blobs[d] = true
		w.WriteHeader(http.StatusCreated)
	case r.URL.Path == "/api/delete":
		var in struct{ Model string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		if _, ok := f.models[in.Model]; !ok {
			w.WriteHeader(http.StatusNotFound)
			writeJSON(w, map[string]string{"error": "model not found"})
			return
		}
		delete(f.models, in.Model)
		for i, n := range f.order {
			if n == in.Model {
				f.order = append(f.order[:i], f.order[i+1:]...)
				break
			}
		}
		writeJSON(w, map[string]string{})
	case r.URL.Path == "/api/create":
		var in struct {
			Model, From string
			Files       map[string]string
			Parameters  struct {
				NumCtx int `json:"num_ctx"`
			}
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		if len(in.Files) > 0 {
			for _, d := range in.Files {
				if !f.blobs[d] {
					w.WriteHeader(http.StatusBadRequest)
					writeJSON(w, map[string]string{"error": "missing blob"})
					return
				}
			}
			f.creates = append(f.creates, in.Model+"<-file")
			f.order = append(f.order, in.Model)
			f.models[in.Model] = &Model{Name: in.Model, Capabilities: []string{"completion"}, LoadCtx: 32768}
			writeJSON(w, map[string]string{"status": "success"})
			return
		}
		src, ok := f.models[in.From]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			writeJSON(w, map[string]string{"error": "model not found"})
			return
		}
		f.creates = append(f.creates, in.Model+"<-"+in.From+":"+itoa(in.Parameters.NumCtx))
		f.order = append(f.order, in.Model)
		f.models[in.Model] = &Model{Name: in.Model, Capabilities: src.Capabilities,
			TrainedCtx: src.TrainedCtx, LoadCtx: in.Parameters.NumCtx, Size: src.Size, Layers: src.Layers}
		writeJSON(w, map[string]string{"status": "success"})
	case r.URL.Path == "/api/pull":
		var in struct{ Model string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		f.pulls = append(f.pulls, in.Model)
		if f.missing[in.Model] {
			w.WriteHeader(http.StatusInternalServerError)
			writeJSON(w, map[string]string{"error": "pull model manifest: file does not exist"})
			return
		}
		w.Header().Set("Content-Type", "application/x-ndjson")
		enc := json.NewEncoder(w)
		_ = enc.Encode(map[string]any{"status": "pulling manifest"})
		if hold := f.hold; hold != nil {
			_ = enc.Encode(map[string]any{"status": "pulling a", "digest": "sha256:a", "total": 100, "completed": 30})
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
			f.mu.Unlock()
			select {
			case <-hold:
				f.mu.Lock()
			case <-r.Context().Done():
				f.mu.Lock()
				f.cancelled = append(f.cancelled, in.Model)
				return // nothing registered, as with a real cut-off pull
			}
		}
		for _, done := range []int{0, 50, 100} {
			_ = enc.Encode(map[string]any{"status": "pulling a", "digest": "sha256:a", "total": 100, "completed": done})
		}
		_ = enc.Encode(map[string]any{"status": "pulling b", "digest": "sha256:b", "total": 100, "completed": 100})
		f.order = append(f.order, in.Model)
		f.models[in.Model] = &Model{Name: in.Model, Capabilities: []string{"completion"}, LoadCtx: 32768}
		_ = enc.Encode(map[string]any{"status": "success"})
	case strings.HasPrefix(r.URL.Path, "/api/") && r.URL.Path != "/api/chat": // chat goes to the fallback
		http.NotFound(w, r)
	default:
		fb := f.fallback
		if fb == nil {
			http.NotFound(w, r)
			return
		}
		f.mu.Unlock()
		defer f.mu.Lock()
		fb.ServeHTTP(w, r)
	}
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// Drain reads and discards a body; a helper for fallback handlers.
func Drain(r io.Reader) { _, _ = io.Copy(io.Discard, r) }
