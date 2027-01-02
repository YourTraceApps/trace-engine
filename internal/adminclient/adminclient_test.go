package adminclient_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"aigate/internal/adminclient"
	"aigate/internal/connect"
	"aigate/internal/models"
	"aigate/internal/ollama"
	"aigate/internal/ollama/ollamatest"
	"aigate/internal/runfile"
	"aigate/internal/server"
	"aigate/internal/store"
)

// startGateway runs a real gateway handler on a loopback port, with its
// gateway.json and admin secret in dir, in front of a fake Ollama.
func startGateway(t *testing.T) (*adminclient.Client, *ollamatest.Fake, *connect.Flows) {
	t.Helper()
	dir := t.TempDir()
	f := ollamatest.New(t)
	st, err := store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	u, _ := url.Parse(f.URL())
	m := models.New(ollama.New(u))
	m.Installed = func() bool { return true }
	flows := connect.New(st)
	secret, _ := runfile.WriteSecret(dir)
	raw, _ := json.Marshal(map[string]any{"port": port, "pid": os.Getpid(), "version": "test"})
	os.WriteFile(filepath.Join(dir, runfile.FileName), raw, 0o600)
	h := server.New(server.Config{Port: port, Upstream: u, Store: st, Models: m, Flows: flows, AdminSecret: secret,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	srv := &http.Server{Handler: h}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return adminclient.New(dir), f, flows
}

func TestClientEndToEnd(t *testing.T) {
	c, f, flows := startGateway(t)
	ctx := context.Background()
	f.Add(ollamatest.Model{Name: "a:1b", Capabilities: []string{"completion"}, LoadCtx: 32768})
	f.Add(ollamatest.Model{Name: "b:2b", Capabilities: []string{"completion"}, LoadCtx: 32768})

	if !c.Running() {
		t.Fatal("not running")
	}
	st, err := c.Status(ctx)
	if err != nil || !st.Ollama.OK || len(st.Models) != 2 {
		t.Fatalf("status %+v %v", st, err)
	}
	if err := c.SetDefault(ctx, "b:2b"); err != nil {
		t.Fatal(err)
	}
	ms, _ := c.Models(ctx)
	if len(ms) != 2 || ms[0].Name != "b:2b" || !ms[0].Default {
		t.Fatalf("models %+v", ms)
	}

	device, code, _ := flows.Start("Ledger")
	p, _ := c.Pending(ctx)
	if len(p) != 1 || p[0].AppName != "Ledger" {
		t.Fatalf("pending %+v", p)
	}
	if err := c.Approve(ctx, code); err != nil {
		t.Fatal(err)
	}
	// It is connected once it has collected its key.
	if apps, _ := c.Apps(ctx); len(apps) != 0 {
		t.Fatalf("listed before it has a key: %+v", apps)
	}
	if _, _, err := flows.Poll(ctx, device, 0); err != nil {
		t.Fatal(err)
	}
	apps, _ := c.Apps(ctx)
	if len(apps) != 1 || apps[0].AppName != "Ledger" {
		t.Fatalf("apps %+v", apps)
	}
	if err := c.Revoke(ctx, apps[0].ID); err != nil {
		t.Fatal(err)
	}

	var last adminclient.Progress
	if err := c.Pull(ctx, "new:1b", func(p adminclient.Progress) { last = p }); err != nil || !last.Done {
		t.Fatalf("pull %+v %v", last, err)
	}
	sys, err := c.System(ctx)
	if err != nil || len(sys.Choices) == 0 {
		t.Fatalf("system %+v %v", sys, err)
	}
	if err := c.Approve(ctx, "NOPE-10"); err == nil {
		t.Fatal("approving an unknown code should fail")
	}
}

func TestNotRunning(t *testing.T) {
	c := adminclient.New(t.TempDir())
	if c.Running() {
		t.Fatal("running")
	}
	if _, err := c.Status(context.Background()); err != adminclient.ErrNotRunning {
		t.Fatalf("got %v", err)
	}
}
