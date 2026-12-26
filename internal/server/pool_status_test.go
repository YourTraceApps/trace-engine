package server_test

import (
	"context"
	"io"
	"log/slog"
	"net/url"
	"path/filepath"
	"testing"

	"aigate/internal/models"
	"aigate/internal/ollama"
	"aigate/internal/ollama/ollamatest"
	"aigate/internal/pool"
	"aigate/internal/server"
	"aigate/internal/store"
)

// The status a computer sends its pool comes from the server's view: the
// models Ollama has in memory and installed, and this computer's memory.
func TestPoolStatusFromServer(t *testing.T) {
	ctx := context.Background()
	fake := ollamatest.New(t)
	fake.Add(ollamatest.Model{Name: "gemma4:12b", Size: 8 << 30, LoadCtx: 4096})
	fake.Add(ollamatest.Model{Name: "qwen3.5:4b", Size: 3 << 30})
	u, _ := url.Parse(fake.URL())
	oc := ollama.New(u)
	if err := oc.Load(ctx, "gemma4:12b"); err != nil {
		t.Fatal(err)
	}

	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	id, err := pool.LoadOrCreateIdentity(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id.Name = "Office Mac"
	n := pool.NewNode(id, st, pool.NewFakeDiscovery(), 47632)
	server.New(server.Config{Port: port, Upstream: u, Store: st, Pool: n, Ollama: oc,
		Log:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Models: &stubModels{list: []ollama.Model{{Name: "gemma4:12b", Size: 8 << 30}, {Name: "qwen3.5:4b", Size: 3 << 30}}}})

	s := n.Status(ctx)
	if s.Name != "Office Mac" || s.ID != id.ID || s.Port != 47632 || !s.Sharing || s.Busy != 0 {
		t.Fatalf("status %+v", s)
	}
	if len(s.Loaded) != 1 || s.Loaded[0] != "gemma4:12b" {
		t.Fatalf("loaded %v", s.Loaded)
	}
	if len(s.Models) != 2 || s.Models[0] != (pool.ModelInfo{Name: "gemma4:12b", SizeBytes: 8 << 30}) {
		t.Fatalf("models %v", s.Models)
	}
	if s.MemoryGB <= 0 {
		t.Fatalf("memory %v", s.MemoryGB)
	}

	// With Ollama gone the status still comes, just without models.
	fake.Close()
	s = n.Status(ctx)
	if s.Name != "Office Mac" || len(s.Loaded) != 0 {
		t.Fatalf("status without Ollama %+v", s)
	}
}

// Config.MemoryGB (gatewayd --memory-gb, for tests) can only lower the
// memory the status reports, and the memory cap is worked out from it.
func TestPoolStatusMemoryOverride(t *testing.T) {
	ctx := context.Background()
	fake := ollamatest.New(t)
	u, _ := url.Parse(fake.URL())
	status := func(realGB int, override float64) pool.Status {
		st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { st.Close() })
		id, err := pool.LoadOrCreateIdentity(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		n := pool.NewNode(id, st, pool.NewFakeDiscovery(), 47632)
		server.New(server.Config{Port: port, Upstream: u, Store: st, Pool: n, Ollama: ollama.New(u), MemoryGB: override,
			System: func() models.System { return models.System{MemoryGB: realGB} },
			Log:    slog.New(slog.NewTextHandler(io.Discard, nil)), Models: &stubModels{}})
		return n.Status(ctx)
	}
	near := func(a, b float64) bool { return a-b < 1e-9 && b-a < 1e-9 }
	for _, c := range []struct {
		real          int
		override      float64
		memory, allow float64
	}{
		{8, 1.2, 1.2, 0.9}, // lowered; the default 75% cap applies to it
		{8, 64, 8, 6},      // never raised above what the computer has
		{8, 0, 8, 6},       // not set
		{0, 1.2, 0, 0},     // memory unknown stays unknown
	} {
		s := status(c.real, c.override)
		if !near(s.MemoryGB, c.memory) || !near(s.AllowedGB, c.allow) {
			t.Errorf("real %d GB, --memory-gb %v: memory %v allowed %v, want %v and %v",
				c.real, c.override, s.MemoryGB, s.AllowedGB, c.memory, c.allow)
		}
	}
}
