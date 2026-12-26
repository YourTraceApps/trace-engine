package server_test

import (
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"testing"

	"aigate/internal/ollama"
	"aigate/internal/pool"
	"aigate/internal/server"
	"aigate/internal/store"
	"aigate/internal/testupstream"
)

// poolRig is one computer: a gateway handler with a pool node whose pool
// side is served over TLS on a loopback port.
type poolRig struct {
	*crig
	node *pool.Node
	up   *testupstream.Upstream
	pool string // the pool listener's https URL
}

func newPoolRig(t *testing.T, d *pool.FakeDiscovery, name string, opts ...func(*server.Config)) *poolRig {
	t.Helper()
	up := testupstream.New(t)
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	id, err := pool.LoadOrCreateIdentity(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id.Name = name
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	n := pool.NewNode(id, st, d, l.Addr().(*net.TCPAddr).Port)
	ps := &httptest.Server{Listener: l, Config: &http.Server{Handler: n.Handler()}, TLS: n.TLSConfig()}
	ps.StartTLS()
	t.Cleanup(ps.Close)
	t.Cleanup(n.CloseJoin)
	t.Cleanup(n.Close) // the power hold and the invites' timer

	u, _ := url.Parse(up.URL())
	cfg := server.Config{Port: port, Upstream: u, Store: st, AdminSecret: secret, Pool: n,
		Log:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Models: &stubModels{list: []ollama.Model{{Name: "m:1b"}}}}
	for _, o := range opts {
		o(&cfg)
	}
	h := server.New(cfg)
	return &poolRig{crig: &crig{h: h, st: st}, node: n, up: up, pool: ps.URL}
}

func (p *poolRig) do(t *testing.T, method, path, body string, want int) map[string]any {
	t.Helper()
	rec, v := p.req(method, path, "application/json", body, admin)
	if rec.Code != want {
		t.Fatalf("%s %s: %d, want %d: %s", method, path, rec.Code, want, rec.Body.String())
	}
	return v
}

func (p *poolRig) members(t *testing.T) []any {
	t.Helper()
	m, _ := p.do(t, "GET", "/admin/pool", "", 200)["members"].([]any)
	return m
}

func memberNames(ms []any) []string {
	var out []string
	for _, m := range ms {
		out = append(out, m.(map[string]any)["name"].(string))
	}
	return out
}

// pairVia runs join -> nearby -> hello -> confirm -> approve through the
// admin routes, as the Settings windows would.
func pairVia(t *testing.T, a, b *poolRig) {
	t.Helper()
	b.do(t, "POST", "/admin/pool/join", "", 200)
	_, bName := b.node.Self()
	bID, _ := b.node.Self()

	near, _ := a.req("GET", "/admin/pool/nearby", "", "", admin)
	var list []map[string]string
	if err := json.Unmarshal(near.Body.Bytes(), &list); err != nil {
		t.Fatal(err, near.Body.String())
	}
	found := false
	for _, x := range list {
		if x["id"] == bID && x["name"] == bName {
			found = true
		}
		if _, leaked := x["addr"]; leaked {
			t.Fatal("nearby leaks addr")
		}
	}
	if !found {
		t.Fatalf("joiner not nearby: %v", list)
	}
	code, _ := a.do(t, "POST", "/admin/pool/hello/"+bID, "", 200)["code"].(string)
	if code == "" {
		t.Fatal("no code")
	}
	bj := b.do(t, "GET", "/admin/pool", "", 200)["join"].(map[string]any)
	if bj["code"] != code || bj["from_name"] == "" || bj["confirmed"] != false {
		t.Fatalf("joiner join state: %v", bj)
	}
	b.do(t, "POST", "/admin/pool/join/confirm", `{"code":"`+code+`"}`, 200)
	a.do(t, "POST", "/admin/pool/approve/"+bID, "", 200)
}

func TestPoolRoutesNeedSecret(t *testing.T) {
	p := newPoolRig(t, pool.NewFakeDiscovery(), "A")
	for _, r := range [][2]string{
		{"GET", "/admin/pool"}, {"POST", "/admin/pool/join"}, {"DELETE", "/admin/pool/join"},
		{"GET", "/admin/pool/nearby"}, {"POST", "/admin/pool/hello/x"}, {"POST", "/admin/pool/approve/x"},
		{"POST", "/admin/pool/join/confirm"}, {"POST", "/admin/pool/join/reject"}, {"DELETE", "/admin/pool/members/x"},
	} {
		rec, _ := p.req(r[0], r[1], "application/json", "", nil)
		if rec.Code != 401 {
			t.Fatalf("%s %s without secret: %d", r[0], r[1], rec.Code)
		}
	}
}

func TestPoolRoutesOffWithoutNode(t *testing.T) {
	c := newConnectRig(t)
	rec, _ := c.req("GET", "/admin/pool", "", "", admin)
	if rec.Code != 404 {
		t.Fatalf("got %d", rec.Code)
	}
}

func TestPoolRoutesPairEndToEnd(t *testing.T) {
	d := pool.NewFakeDiscovery()
	a := newPoolRig(t, d, "Front desk Mac")
	b := newPoolRig(t, d, "Back office PC")

	got := a.do(t, "GET", "/admin/pool", "", 200)
	self := got["self"].(map[string]any)
	if self["name"] != "Front desk Mac" || self["id"] == "" || len(a.members(t)) != 0 {
		t.Fatalf("fresh pool: %v", got)
	}
	if got["join"].(map[string]any)["open"] != false {
		t.Fatalf("join open on a fresh node: %v", got["join"])
	}

	pairVia(t, a, b)

	if names := memberNames(a.members(t)); len(names) != 1 || names[0] != "Back office PC" {
		t.Fatalf("a members: %v", names)
	}
	if names := memberNames(b.members(t)); len(names) != 1 || names[0] != "Front desk Mac" {
		t.Fatalf("b members: %v", names)
	}
	if j := b.do(t, "GET", "/admin/pool", "", 200)["join"].(map[string]any); j["joined"] != true || j["open"] != false {
		t.Fatalf("joiner state after pairing: %v", j)
	}

	// Remove it again.
	id := a.members(t)[0].(map[string]any)["id"].(string)
	a.do(t, "DELETE", "/admin/pool/members/"+id, "", 200)
	if len(a.members(t)) != 0 {
		t.Fatal("member not removed")
	}
	a.do(t, "DELETE", "/admin/pool/members/"+id, "", 404)
}

func TestApproveAfterJoinClosed(t *testing.T) {
	d := pool.NewFakeDiscovery()
	a := newPoolRig(t, d, "A")
	b := newPoolRig(t, d, "B")
	b.do(t, "POST", "/admin/pool/join", "", 200)
	bID, _ := b.node.Self()
	a.do(t, "POST", "/admin/pool/hello/"+bID, "", 200)
	b.do(t, "DELETE", "/admin/pool/join", "", 200)
	v := a.do(t, "POST", "/admin/pool/approve/"+bID, "", 409)
	if v["code"] != "join_closed" || v["message"] != "That computer stopped waiting. Ask it to join again." {
		t.Fatalf("got %v", v)
	}
	a.do(t, "POST", "/admin/pool/approve/never-said-hello", "", 404)
}

func TestApproveKeepsSameName(t *testing.T) {
	d := pool.NewFakeDiscovery()
	a := newPoolRig(t, d, "Front desk Mac")
	b1 := newPoolRig(t, d, "Back office PC")
	pairVia(t, a, b1)
	b2 := newPoolRig(t, d, "Back office PC") // a fresh identity, same name
	pairVia(t, a, b2)
	names := memberNames(a.members(t))
	if len(names) != 2 || names[0] != "Back office PC" || names[1] != "Back office PC" {
		t.Fatalf("members: %v", names)
	}
	b1ID, _ := b1.node.Self()
	b2ID, _ := b2.node.Self()
	ids := map[any]bool{}
	for _, m := range a.members(t) {
		ids[m.(map[string]any)["id"]] = true
	}
	if !ids[b1ID] || !ids[b2ID] {
		t.Fatalf("members %v, want both %s and %s", ids, b1ID, b2ID)
	}
}

func TestApproveRejected(t *testing.T) {
	d := pool.NewFakeDiscovery()
	a := newPoolRig(t, d, "A")
	b := newPoolRig(t, d, "B")
	b.do(t, "POST", "/admin/pool/join", "", 200)
	bID, _ := b.node.Self()
	a.do(t, "POST", "/admin/pool/hello/"+bID, "", 200)
	b.do(t, "POST", "/admin/pool/join/reject", "", 200)
	v := a.do(t, "POST", "/admin/pool/approve/"+bID, "", 409)
	if v["code"] != "rejected" || v["message"] != "The other computer said the codes don't match." {
		t.Fatalf("got %v", v)
	}
	v = a.do(t, "POST", "/admin/pool/approve/never-said-hello", "", 404)
	if v["message"] != "Choose that computer again." {
		t.Fatalf("got %v", v)
	}
}

func TestJoinConfirmWrongCode(t *testing.T) {
	d := pool.NewFakeDiscovery()
	a := newPoolRig(t, d, "A")
	b := newPoolRig(t, d, "B")
	b.do(t, "POST", "/admin/pool/join/confirm", `{"code":"ABCD-EFGH"}`, 404) // no hello yet
	b.do(t, "POST", "/admin/pool/join", "", 200)
	bID, _ := b.node.Self()
	a.do(t, "POST", "/admin/pool/hello/"+bID, "", 200)
	v := b.do(t, "POST", "/admin/pool/join/confirm", `{"code":"WRONG-CODE"}`, 409)
	if v["code"] != "code_mismatch" || v["message"] != "That isn't the code on your other computer. Check it and try again." {
		t.Fatalf("got %v", v)
	}
	// Reject drops the hello; the window stays open.
	b.do(t, "POST", "/admin/pool/join/reject", "", 200)
	j := b.do(t, "GET", "/admin/pool", "", 200)["join"].(map[string]any)
	if j["open"] != true || j["code"] != "" {
		t.Fatalf("after reject: %v", j)
	}
}

func TestHelloUnknownID(t *testing.T) {
	d := pool.NewFakeDiscovery()
	a := newPoolRig(t, d, "A")
	a.do(t, "POST", "/admin/pool/hello/0123456789abcdef", "", 404)
}

func TestHelloBusy(t *testing.T) {
	d := pool.NewFakeDiscovery()
	a := newPoolRig(t, d, "A")
	c := newPoolRig(t, d, "C")
	b := newPoolRig(t, d, "B")
	b.do(t, "POST", "/admin/pool/join", "", 200)
	bID, _ := b.node.Self()
	a.do(t, "POST", "/admin/pool/hello/"+bID, "", 200)
	v := c.do(t, "POST", "/admin/pool/hello/"+bID, "", 409)
	if v["code"] != "busy" || v["message"] != "That computer is already pairing with another computer. Try again in a moment." {
		t.Fatalf("got %v", v)
	}
}
