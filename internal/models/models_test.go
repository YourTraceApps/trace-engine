package models_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"aigate/internal/models"
	"aigate/internal/ollama"
	"aigate/internal/ollama/ollamatest"
)

func manager(t *testing.T, f *ollamatest.Fake) *models.Manager {
	u, _ := url.Parse(f.URL())
	m := models.New(ollama.New(u))
	m.Installed = func() bool { return true }
	return m
}

func code(err error) string {
	var p *models.Problem
	if errors.As(err, &p) {
		return p.Code
	}
	if err == nil {
		return ""
	}
	return "not a problem: " + err.Error()
}

var chat = []string{"completion", "tools"}

func TestCheckStates(t *testing.T) {
	ctx := context.Background()

	f := ollamatest.New(t)
	if err := manager(t, f).Check(ctx); err != nil {
		t.Fatalf("running: %v", err)
	}

	old := ollamatest.New(t)
	old.SetVersion("0.20.3")
	if c := code(manager(t, old).Check(ctx)); c != "ollama_too_old" {
		t.Fatalf("old: %s", c)
	}

	down := ollamatest.New(t)
	m := manager(t, down)
	down.Close()
	if c := code(m.Check(ctx)); c != "ollama_not_running" {
		t.Fatalf("down: %s", c)
	}
	m.Recheck()
	m.Installed = func() bool { return false }
	if c := code(m.Check(ctx)); c != "ollama_not_installed" {
		t.Fatalf("missing: %s", c)
	}
}

// A request that goes away while it asks must not leave "not running" behind
// for the apps that ask next.
func TestCancelledCheckIsNotKept(t *testing.T) {
	m := manager(t, ollamatest.New(t))
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	_ = m.Check(gone)
	if err := m.Check(context.Background()); err != nil {
		t.Fatalf("after a cancelled check: %v", err)
	}
}

// A caller with little time is let go on time by an Ollama that is stuck, and
// its giving up is not kept as "not running" either.
func TestShortCheckIsLetGoAndNotKept(t *testing.T) {
	var stuck atomic.Bool
	stuck.Store(true)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if stuck.Load() {
			<-r.Context().Done()
			return
		}
		_, _ = w.Write([]byte(`{"version":"0.40.16"}`))
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	m := models.New(ollama.New(u))
	m.Installed = func() bool { return true }

	short, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	if c := code(m.Check(short)); c != "ollama_not_running" {
		t.Fatalf("stuck: %q", c)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("held for %v", d)
	}
	stuck.Store(false)
	if err := m.Check(context.Background()); err != nil {
		t.Fatalf("after a check that ran out of time: %v", err)
	}
}

func TestModelsListsChatModelsOnly(t *testing.T) {
	f := ollamatest.New(t)
	f.Add(ollamatest.Model{Name: "a:1b", Capabilities: chat})
	f.Add(ollamatest.Model{Name: "embed:1b", Capabilities: []string{"embedding"}})
	f.Add(ollamatest.Model{Name: "a:1b-te-ctx16384", Capabilities: chat})
	got, err := manager(t, f).Models(context.Background())
	if err != nil || len(got) != 1 || got[0].Name != "a:1b" {
		t.Fatalf("got %+v %v", got, err)
	}
}

func TestResolveLargeEnoughKeepsName(t *testing.T) {
	f := ollamatest.New(t)
	f.Add(ollamatest.Model{Name: "big:20b", Capabilities: chat, TrainedCtx: 131072, LoadCtx: 32768})
	m := manager(t, f)
	for i := 0; i < 2; i++ {
		name, err := m.Resolve(context.Background(), "big:20b")
		if err != nil || name != "big:20b" {
			t.Fatalf("got %q %v", name, err)
		}
	}
	if len(f.Loads()) != 1 || len(f.Creates()) != 0 {
		t.Fatalf("loads %v creates %v; want one load, no create", f.Loads(), f.Creates())
	}
}

func TestResolveSmallContextMakesDerived(t *testing.T) {
	f := ollamatest.New(t)
	f.Add(ollamatest.Model{Name: "small:3b", Capabilities: chat, TrainedCtx: 131072, LoadCtx: 4096})
	m := manager(t, f)
	name, err := m.Resolve(context.Background(), "small:3b")
	if err != nil || name != "small:3b-te-ctx16384" {
		t.Fatalf("got %q %v", name, err)
	}
	if c := f.Creates(); len(c) != 1 || c[0] != "small:3b-te-ctx16384<-small:3b:16384" {
		t.Fatalf("creates %v", c)
	}
	list, _ := m.Models(context.Background())
	for _, x := range list {
		if models.IsDerived(x.Name) {
			t.Fatalf("derived model listed: %v", list)
		}
	}
}

func TestResolveReusesExistingDerived(t *testing.T) {
	f := ollamatest.New(t)
	f.Add(ollamatest.Model{Name: "small:3b", Capabilities: chat, LoadCtx: 4096})
	f.Add(ollamatest.Model{Name: "small:3b-te-ctx16384", Capabilities: chat, LoadCtx: 16384})
	name, err := manager(t, f).Resolve(context.Background(), "small:3b")
	if err != nil || name != "small:3b-te-ctx16384" || len(f.Creates()) != 0 {
		t.Fatalf("got %q %v creates %v", name, err, f.Creates())
	}
}

func TestResolveCapsAtTrainedContext(t *testing.T) {
	f := ollamatest.New(t)
	f.Add(ollamatest.Model{Name: "tiny:1b", Capabilities: chat, TrainedCtx: 8192, LoadCtx: 4096})
	name, err := manager(t, f).Resolve(context.Background(), "tiny:1b")
	if err != nil || name != "tiny:1b-te-ctx8192" {
		t.Fatalf("got %q %v", name, err)
	}
}

func TestResolveUnknownModel(t *testing.T) {
	f := ollamatest.New(t)
	_, err := manager(t, f).Resolve(context.Background(), "nope:1b")
	if c := code(err); c != "model_not_found" {
		t.Fatalf("got %s", c)
	}
}

func TestResolveMatchesLatest(t *testing.T) {
	f := ollamatest.New(t)
	f.Add(ollamatest.Model{Name: "plain:latest", Capabilities: chat, LoadCtx: 32768})
	name, err := manager(t, f).Resolve(context.Background(), "plain")
	if err != nil || name != "plain:latest" {
		t.Fatalf("got %q %v", name, err)
	}
}

func TestResolveConcurrentCreatesOnce(t *testing.T) {
	f := ollamatest.New(t)
	f.Add(ollamatest.Model{Name: "small:3b", Capabilities: chat, LoadCtx: 4096})
	m := manager(t, f)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if name, err := m.Resolve(context.Background(), "small:3b"); err != nil || name != "small:3b-te-ctx16384" {
				t.Errorf("got %q %v", name, err)
			}
		}()
	}
	wg.Wait()
	if len(f.Creates()) != 1 || len(f.Loads()) != 1 {
		t.Fatalf("creates %v loads %v", f.Creates(), f.Loads())
	}
}

func TestDerivedName(t *testing.T) {
	for in, want := range map[string]string{
		"gpt-oss:20b":       "gpt-oss:20b-te-ctx16384",
		"plain":             "plain:latest-te-ctx16384",
		"ns/model:4b":       "ns/model:4b-te-ctx16384",
		"host:5000/ns/m":    "host:5000/ns/m:latest-te-ctx16384",
		"host:5000/ns/m:1b": "host:5000/ns/m:1b-te-ctx16384",
	} {
		if got := models.DerivedName(in, 16384); got != want {
			t.Errorf("%s: got %s", in, got)
		}
		if !models.IsDerived(models.DerivedName(in, 16384)) || models.IsDerived(in) {
			t.Errorf("IsDerived wrong for %s", in)
		}
	}
}
