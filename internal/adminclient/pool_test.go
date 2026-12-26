package adminclient_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"aigate/internal/adminclient"
	"aigate/internal/runfile"
)

// poolGateway stands in for a gateway's pool routes: it records each request
// and answers with canned JSON.
func poolGateway(t *testing.T, h http.HandlerFunc) *adminclient.Client {
	t.Helper()
	dir := t.TempDir()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	secret, _ := runfile.WriteSecret(dir)
	raw, _ := json.Marshal(map[string]any{"port": port, "pid": os.Getpid(), "version": "test"})
	os.WriteFile(filepath.Join(dir, runfile.FileName), raw, 0o600)
	_ = secret
	return adminclient.New(dir)
}

func TestPoolCalls(t *testing.T) {
	var got []string
	var confirmBody map[string]string
	c := poolGateway(t, func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Method+" "+r.URL.Path)
		if r.Header.Get("X-Admin-Secret") == "" {
			t.Error("no admin secret")
		}
		switch r.URL.Path {
		case "/admin/pool":
			w.Write([]byte(`{"self":{"id":"s1","name":"Desk"},"members":[{"id":"m1","name":"Laptop","addr":"10.0.0.2:1","added_at":"2026-12-03T10:00:00Z"}],"join":{"open":true,"code":"AB-12","from_name":"Laptop","joined":false,"confirmed":false,"until":null}}`))
		case "/admin/pool/nearby":
			w.Write([]byte(`[{"id":"n1","name":"Studio"}]`))
		case "/admin/pool/hello/n1":
			w.Write([]byte(`{"code":"CD-34"}`))
		case "/admin/pool/join/confirm":
			json.NewDecoder(r.Body).Decode(&confirmBody)
			w.Write([]byte(`{}`))
		default:
			w.Write([]byte(`{}`))
		}
	})
	ctx := context.Background()
	p, err := c.Pool(ctx)
	if err != nil || p.Self.Name != "Desk" || len(p.Members) != 1 || p.Members[0].Name != "Laptop" ||
		!p.Join.Open || p.Join.Code != "AB-12" || p.Join.FromName != "Laptop" || p.Join.Until != nil {
		t.Fatalf("pool %+v %v", p, err)
	}
	if n, err := c.Nearby(ctx); err != nil || len(n) != 1 || n[0].ID != "n1" || n[0].Name != "Studio" {
		t.Fatalf("nearby %+v %v", n, err)
	}
	if code, err := c.Hello(ctx, "n1"); err != nil || code != "CD-34" {
		t.Fatalf("hello %q %v", code, err)
	}
	for _, err := range []error{c.OpenJoin(ctx), c.CloseJoin(ctx), c.ConfirmJoin(ctx, "AB-12"), c.RejectJoin(ctx),
		c.ApprovePool(ctx, "n1"), c.RemoveComputer(ctx, "m1")} {
		if err != nil {
			t.Fatal(err)
		}
	}
	if confirmBody["code"] != "AB-12" {
		t.Fatalf("confirm body %v", confirmBody)
	}
	want := []string{"GET /admin/pool", "GET /admin/pool/nearby", "POST /admin/pool/hello/n1",
		"POST /admin/pool/join", "DELETE /admin/pool/join", "POST /admin/pool/join/confirm", "POST /admin/pool/join/reject",
		"POST /admin/pool/approve/n1", "DELETE /admin/pool/members/m1"}
	if len(got) != len(want) {
		t.Fatalf("calls %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("call %d: %q, want %q", i, got[i], want[i])
		}
	}
}

func TestPoolErrorsKeepTheGatewaysWords(t *testing.T) {
	c := poolGateway(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
		w.Write([]byte(`{"code":"code_mismatch","message":"That isn't the code on your other computer. Check it and try again."}`))
	})
	err := c.ConfirmJoin(context.Background(), "X")
	if err == nil || err.Error() != "That isn't the code on your other computer. Check it and try again." {
		t.Fatalf("got %v", err)
	}
	if err := c.ApprovePool(context.Background(), "x"); err == nil || err.Error() == "" {
		t.Fatalf("approve: %v", err)
	}
}

func TestHelloTimeoutIsUnreachable(t *testing.T) {
	old := adminclient.HelloTimeout
	adminclient.HelloTimeout = 100 * time.Millisecond
	t.Cleanup(func() { adminclient.HelloTimeout = old })
	release := make(chan struct{})
	c := poolGateway(t, func(w http.ResponseWriter, r *http.Request) {
		<-release // longer than HelloTimeout
	})
	defer close(release) // before the server's cleanup closes it
	_, err := c.Hello(context.Background(), "n1")
	if !errors.Is(err, adminclient.ErrUnreachable) || err.Error() != "Couldn't reach that computer. Try again." {
		t.Fatalf("slow hello: %v", err)
	}
}

func TestHelloNoGatewayIsNotRunning(t *testing.T) {
	dir := t.TempDir()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close() // nothing listens there now
	runfile.WriteSecret(dir)
	raw, _ := json.Marshal(map[string]any{"port": port, "pid": os.Getpid(), "version": "test"})
	os.WriteFile(filepath.Join(dir, runfile.FileName), raw, 0o600)
	if _, err := adminclient.New(dir).Hello(context.Background(), "n1"); !errors.Is(err, adminclient.ErrNotRunning) {
		t.Fatalf("no gateway: %v", err)
	}
}

func TestRulesCalls(t *testing.T) {
	var got []string
	var body string
	c := poolGateway(t, func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Method+" "+r.URL.Path)
		if r.Method == http.MethodPut {
			b, _ := io.ReadAll(r.Body)
			body = string(b)
		}
		if r.URL.Path == "/admin/pool" {
			w.Write([]byte(`{"self":{"id":"s","name":"D"},"members":[],"join":{},"rules":{"share":true,"only_idle":false,"not_on_battery":true,"max_memory_pct":50,"paused_until":"2026-12-05T10:00:00Z"},"sharing_now":{"ok":false,"why":"paused"},"laptop":true,"idle_known":true}`))
			return
		}
		w.Write([]byte(`{"ok":true}`))
	})
	ctx := context.Background()
	off := false
	pct := 90
	for _, err := range []error{c.SetRules(ctx, adminclient.RulesChange{Share: &off, MaxMemoryPct: &pct}), c.PauseSharing(ctx), c.ResumeSharing(ctx)} {
		if err != nil {
			t.Fatal(err)
		}
	}
	want := []string{"PUT /admin/pool/rules", "POST /admin/pool/pause", "DELETE /admin/pool/pause"}
	if len(got) != 3 || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Fatalf("calls %v", got)
	}
	if body != `{"share":false,"max_memory_pct":90}` {
		t.Fatalf("body %s", body)
	}
	p, err := c.Pool(ctx)
	if err != nil || !p.Paused() || p.Rules.MaxMemoryPct != 50 || p.Rules.PausedUntil == nil || !p.Laptop || !p.IdleKnown {
		t.Fatalf("%+v %v", p, err)
	}
}
