package server_test

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"aigate/internal/models"
	"aigate/internal/ollama"
	"aigate/internal/pool"
	"aigate/internal/server"
	"aigate/internal/store"
	"aigate/internal/testupstream"
)

// --- Choosing a computer ---

func st(busy int, gpu bool, loaded []string, models ...string) pool.Status {
	s := pool.Status{Busy: busy, GPU: gpu, Loaded: loaded, Sharing: true}
	for _, m := range models {
		s.Models = append(s.Models, pool.ModelInfo{Name: m, SizeBytes: 1})
	}
	return s
}

func ms(name string, away bool, s pool.Status) pool.MemberStatus {
	return pool.MemberStatus{Member: store.Member{ID: name, Name: name}, Status: s, Away: away}
}

func TestPickPrefersIdleLoadedGPU(t *testing.T) {
	self := st(1, false, nil, "m:1b") // busy here: -10 + 1
	live := []pool.MemberStatus{
		ms("Idle", false, st(0, false, nil, "m:1b")),                      // 100
		ms("IdleGPU", false, st(0, true, nil, "m:1b")),                    // 120
		ms("IdleLoadedGPU", false, st(0, true, []string{"m:1b"}, "m:1b")), // 160
		ms("Busy2", false, st(2, true, []string{"m:1b"}, "m:1b")),         // -20 + 60
		ms("IdleLoaded", false, st(0, false, []string{"m:1b"}, "m:1b")),   // 140
	}
	got := server.PickCandidates("m:1b", self, live)
	want := []string{"IdleLoadedGPU:160", "IdleLoaded:140", "IdleGPU:120", "Idle:100", "Busy2:40", "local:-9"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v\nwant %v", got, want)
	}
}

func TestPickPrefersLocalOnTie(t *testing.T) {
	self := st(0, true, []string{"m:1b"}, "m:1b")
	live := []pool.MemberStatus{ms("Twin", false, st(0, true, []string{"m:1b"}, "m:1b"))}
	got := server.PickCandidates("m:1b", self, live)
	if want := []string{"local:161", "Twin:160"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
}

func TestPickSkipsAwayAndMissingModel(t *testing.T) {
	self := st(0, false, nil, "other:1b")
	notSharing := st(0, false, nil, "m:1b")
	notSharing.Sharing = false
	live := []pool.MemberStatus{
		ms("Away", true, st(0, true, nil, "m:1b")),
		ms("Missing", false, st(0, true, nil, "m:1b-extra", "M:1B", "")),
		ms("Hidden", false, notSharing),
		ms("Junk", false, pool.Status{Sharing: true, Busy: -5, Loaded: []string{""},
			Models: []pool.ModelInfo{{Name: ""}, {Name: strings.Repeat("m", 300)}}}),
		ms("Negative", false, st(-1000, false, nil, "m:1b")), // Busy clamped to 0
		ms("Huge", false, st(1<<62, false, nil, "m:1b")),     // never overflows
	}
	got := server.PickCandidates("m:1b", self, live)
	if len(got) != 2 || got[0] != "Negative:100" || !strings.HasPrefix(got[1], "Huge:-") {
		t.Fatalf("got %v", got)
	}
	if got := server.PickCandidates(strings.Repeat("m", 300), self, live); len(got) != 0 {
		t.Fatalf("oversized name matched: %v", got)
	}
	if got := server.PickCandidates("", self, live); len(got) != 0 {
		t.Fatalf("empty name matched: %v", got)
	}
}

// --- Real gateways in a pool ---

// fakePs answers Ollama's /api/ps with the models set as loaded.
type fakePs struct {
	srv   *httptest.Server
	mu    sync.Mutex
	names []string
	calls int
}

func newFakePs(t *testing.T) *fakePs {
	f := &fakePs{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.calls++
		var out struct {
			Models []map[string]string `json:"models"`
		}
		for _, n := range f.names {
			out.Models = append(out.Models, map[string]string{"name": n})
		}
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakePs) load(names ...string) { f.mu.Lock(); f.names = names; f.mu.Unlock() }
func (f *fakePs) count() int           { f.mu.Lock(); defer f.mu.Unlock(); return f.calls }

// installed is a Models whose Resolve, like the real one, refuses a model
// that is not installed (and, like Ollama, takes "x" for "x:latest").
type installed struct {
	mu   sync.Mutex
	list []ollama.Model
	asks int // Models calls
}

func (s *installed) Check(context.Context) error { return nil }
func (s *installed) Recheck()                    {}
func (s *installed) Models(context.Context) ([]ollama.Model, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.asks++
	return append([]ollama.Model(nil), s.list...), nil
}
func (s *installed) ResolveFor(ctx context.Context, m string, _ int) (string, error) {
	return s.Resolve(ctx, m)
}
func (s *installed) Resolve(_ context.Context, m string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, x := range s.list {
		if x.Name == m || x.Name == m+":latest" {
			return m, nil
		}
	}
	return "", &models.Problem{Status: 404, Type: "invalid_request_error", Code: "model_not_found",
		Message: "The model " + m + " is not installed."}
}

// rrig is one computer for routing tests: a real gateway served over HTTP
// for apps, a pool node over TLS, a fake model server for chat and a fake
// Ollama for /api/ps.
type rrig struct {
	*poolRig
	app   *httptest.Server
	ps    *fakePs
	mods  *installed
	key   string
	grant string
	psrv  *httptest.Server // the pool listener
}

func newRouterRig(t *testing.T, d *pool.FakeDiscovery, name string, have ...ollama.Model) *rrig {
	t.Helper()
	return newRouterRigWith(t, d, name, nil, have...)
}

// newRouterRigWith is newRouterRig with a chance to change the gateway's
// Config. Every rig is a 32 GB computer unless set.
func newRouterRigWith(t *testing.T, d *pool.FakeDiscovery, name string, with func(*server.Config), have ...ollama.Model) *rrig {
	t.Helper()
	up := testupstream.New(t)
	ps := newFakePs(t)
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
	psrv := &httptest.Server{Listener: l, Config: &http.Server{Handler: n.Handler()}, TLS: n.TLSConfig()}
	psrv.StartTLS()
	t.Cleanup(psrv.Close)
	t.Cleanup(n.CloseJoin)
	t.Cleanup(n.StopHeartbeats)
	t.Cleanup(n.Close) // the power hold and the invites' timer

	u, _ := url.Parse(up.URL())
	pu, _ := url.Parse(ps.srv.URL)
	mods := &installed{list: have}
	cfg := server.Config{Port: port, Upstream: u, Store: st, AdminSecret: secret, Pool: n,
		Ollama: ollama.New(pu), Models: mods,
		Log:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		System: func() models.System { return models.System{MemoryGB: 32} }}
	if with != nil {
		with(&cfg)
	}
	h := server.New(cfg)
	app := httptest.NewServer(h)
	t.Cleanup(app.Close)
	key, g, err := st.CreateGrant("Ledger")
	if err != nil {
		t.Fatal(err)
	}
	return &rrig{poolRig: &poolRig{crig: &crig{h: h, st: st}, node: n, up: up, pool: psrv.URL},
		app: app, ps: ps, mods: mods, key: key, grant: g.ID, psrv: psrv}
}

func model(name string, gb int64) ollama.Model { return ollama.Model{Name: name, Size: gb << 30} }

// ask sends an app's chat request to the gateway, with its key.
func (r *rrig) ask(t *testing.T, ctx context.Context, body string, hdr ...string) *http.Response {
	t.Helper()
	req, _ := http.NewRequestWithContext(ctx, "POST", r.app.URL+"/v1/chat/completions", strings.NewReader(body))
	req.Host = "127.0.0.1:47631"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+r.key)
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func readBody(t *testing.T, resp *http.Response) string {
	t.Helper()
	b, _ := io.ReadAll(resp.Body)
	return string(b)
}

// refresh makes r send a heartbeat now and waits until every member's
// status has come back since.
func refresh(t *testing.T, r *rrig) {
	t.Helper()
	start := time.Now().Add(-time.Millisecond)
	r.node.StopHeartbeats()
	r.node.StartHeartbeats(context.Background())
	deadline := time.Now().Add(5 * time.Second)
	for {
		ok := true
		live := r.node.Live()
		for _, m := range live {
			if m.Away || !m.Status.At.After(start) {
				ok = false
			}
		}
		if ok && len(live) > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("statuses never came back: %+v", live)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func usageOf(t *testing.T, r *rrig) store.Usage {
	t.Helper()
	u, err := r.st.UsageTotal(r.grant)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

const usageSSE = "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n" +
	"data: {\"choices\":[],\"usage\":{\"prompt_tokens\":9,\"completion_tokens\":4}}\n\ndata: [DONE]\n\n"

// A busy computer sends the next question to an idle member that has the
// model, and the answer comes back through it.
func TestRoutesToIdleMember(t *testing.T) {
	d := pool.NewFakeDiscovery()
	a := newRouterRig(t, d, "Mac mini", model("m:1b", 1))
	b := newRouterRig(t, d, "Office PC", model("m:1b", 1))
	pairVia(t, a.poolRig, b.poolRig)
	refresh(t, a)

	// The first question runs here (a tie goes to this computer) and stays
	// open, so this computer is busy.
	release := a.up.ReplySSE([]string{"data: {\"from\":\"a\"}\n\n", "data: [DONE]\n\n"})
	first := a.ask(t, context.Background(), `{"model":"m:1b","stream":true}`)
	br := bufio.NewReader(first.Body)
	if line, _ := br.ReadString('\n'); !strings.Contains(line, `"from":"a"`) {
		t.Fatalf("first answer %q", line)
	}

	b.up.ReplySSE([]string{"data: {\"from\":\"b\"}\n\ndata: [DONE]\n\n"})
	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	second := a.ask(t, sctx, `{"model":"m:1b","stream":true}`)
	if body := readBody(t, second); second.StatusCode != 200 || !strings.Contains(body, `"from":"b"`) {
		t.Fatalf("second answer %d %q", second.StatusCode, body)
	}
	if b.up.Calls() != 1 || a.up.Calls() != 1 {
		t.Fatalf("calls a=%d b=%d", a.up.Calls(), b.up.Calls())
	}
	release()
	readBody(t, first)

	v := a.do(t, "GET", "/admin/pool", "", 200)
	la, _ := v["last_answer"].(map[string]any)
	if la == nil || la["by"] == nil {
		t.Fatalf("last_answer %v", v["last_answer"])
	}
	// b's status shows on the Computers tab.
	m := v["members"].([]any)[0].(map[string]any)["status"].(map[string]any)
	if m["away"] != false || !reflect.DeepEqual(m["models"], []any{"m:1b"}) {
		t.Fatalf("member status %v", m)
	}
	if v["fallback"] != nil {
		t.Fatalf("fallback %v", v["fallback"])
	}
}

// The best member fails before its first byte, so the next one answers
// and the app sees no error.
func TestFailoverBeforeFirstByte(t *testing.T) {
	d := pool.NewFakeDiscovery()
	a := newRouterRig(t, d, "Mac mini")
	b := newRouterRig(t, d, "Office PC", model("m:1b", 1))
	c := newRouterRig(t, d, "Back room", model("m:1b", 1))
	b.ps.load("m:1b") // b is the better choice
	pairVia(t, a.poolRig, b.poolRig)
	pairVia(t, a.poolRig, c.poolRig)
	refresh(t, a)

	b.up.ReplyJSON(503, []byte(`{"error":{"code":"ollama_not_running"}}`))
	c.up.ReplyJSON(200, []byte(`{"from":"c"}`))
	resp := a.ask(t, context.Background(), `{"model":"m:1b"}`)
	if body := readBody(t, resp); resp.StatusCode != 200 || body != `{"from":"c"}` {
		t.Fatalf("%d %q", resp.StatusCode, body)
	}
	if b.up.Calls() != 1 || c.up.Calls() != 1 {
		t.Fatalf("calls b=%d c=%d", b.up.Calls(), c.up.Calls())
	}
	if la := a.do(t, "GET", "/admin/pool", "", 200)["last_answer"].(map[string]any); la["by"] != "Back room" {
		t.Fatalf("last answer %v", la)
	}

	// With every member failing and the model not here, the app gets
	// today's error.
	c.up.ReplyJSON(502, []byte(`{}`))
	resp = a.ask(t, context.Background(), `{"model":"m:1b"}`)
	if body := readBody(t, resp); resp.StatusCode != 404 || !strings.Contains(body, "model_not_found") {
		t.Fatalf("%d %q", resp.StatusCode, body)
	}
}

// The member drops after 2 chunks, so the app's stream ends with the error
// chunk naming it, then [DONE].
func TestMidStreamFailureEndsWithError(t *testing.T) {
	d := pool.NewFakeDiscovery()
	a := newRouterRig(t, d, "Mac mini")
	b := newRouterRig(t, d, "Office PC", model("m:1b", 1))
	pairVia(t, a.poolRig, b.poolRig)
	refresh(t, a)

	release := b.up.ReplySSE([]string{"data: {\"n\":1}\n\n", "data: {\"n\":2}\n\n", "data: {\"n\":3}\n\n"})
	b.up.DropMidStream(2)
	release()
	resp := a.ask(t, context.Background(), `{"model":"m:1b","stream":true}`)
	body := readBody(t, resp)
	want := "data: {\"n\":1}\n\ndata: {\"n\":2}\n\n" +
		"data: {\"error\":{\"message\":\"Office PC went to sleep. Ask again.\"}}\n\ndata: [DONE]\n\n"
	if resp.StatusCode != 200 || body != want {
		t.Fatalf("%d %q", resp.StatusCode, body)
	}
	if a.up.Calls() != 0 {
		t.Fatal("answered again locally after the member broke off")
	}
}

// A question another member forwarded here runs here, even when this
// computer would otherwise pass it on.
func TestForwardedRequestNeverForwardsAgain(t *testing.T) {
	d := pool.NewFakeDiscovery()
	a := newRouterRig(t, d, "Mac mini")
	b := newRouterRig(t, d, "Office PC", model("m:1b", 1))
	c := newRouterRig(t, d, "Back room", model("m:1b", 1))
	c.ps.load("m:1b") // b would rather send its own apps' questions to c
	pairVia(t, a.poolRig, b.poolRig)
	pairVia(t, b.poolRig, c.poolRig)
	refresh(t, b)

	// b's own app is sent to c...
	if resp := b.ask(t, context.Background(), `{"model":"m:1b"}`); resp.StatusCode != 200 || c.up.Calls() != 1 {
		t.Fatalf("b's own app: %d, c calls %d", resp.StatusCode, c.up.Calls())
	}
	// ...but a question a forwarded runs on b.
	var mb store.Member
	ms, _ := a.st.Members()
	for _, m := range ms {
		if m.Name == "Office PC" {
			mb = m
		}
	}
	rec := httptest.NewRecorder()
	wrote, err := a.node.Forward(context.Background(), mb, []byte(`{"model":"m:1b"}`), rec)
	if !wrote || err != nil || rec.Code != 200 {
		t.Fatalf("wrote=%v err=%v %d", wrote, err, rec.Code)
	}
	if b.up.Calls() != 1 || c.up.Calls() != 1 {
		t.Fatalf("calls b=%d c=%d", b.up.Calls(), c.up.Calls())
	}
}

// The pool's model in use is on no computer: the largest model here is
// used, else the largest on a member, and the Computers tab says so. An
// app that names a model gets that model or today's error.
func TestFallbackWhenModelInUseUnavailable(t *testing.T) {
	d := pool.NewFakeDiscovery()
	a := newRouterRig(t, d, "Mac mini", model("small:1b", 1), model("mid:4b", 3))
	b := newRouterRig(t, d, "Office PC", model("big:8b", 6))
	pairVia(t, a.poolRig, b.poolRig)
	if err := pool.SetModelInUse(a.st, "huge:70b", time.Now()); err != nil {
		t.Fatal(err)
	}
	refresh(t, a)

	resp := a.ask(t, context.Background(), `{"model":"default"}`)
	if resp.StatusCode != 200 || !strings.Contains(string(a.up.Last().Body), `"model":"mid:4b"`) {
		t.Fatalf("%d, sent %s", resp.StatusCode, a.up.Last().Body)
	}
	fb, _ := a.do(t, "GET", "/admin/pool", "", 200)["fallback"].(map[string]any)
	if fb["asked"] != "huge:70b" || fb["using"] != "mid:4b" {
		t.Fatalf("fallback %v", fb)
	}
	// Naming the model in use is the same as "default".
	a.ask(t, context.Background(), `{"model":"huge:70b"}`)
	if !strings.Contains(string(a.up.Last().Body), `"model":"mid:4b"`) {
		t.Fatalf("sent %s", a.up.Last().Body)
	}

	// An app that names another model gets it where it is...
	if resp := a.ask(t, context.Background(), `{"model":"big:8b"}`); resp.StatusCode != 200 || b.up.Calls() != 1 {
		t.Fatalf("named model: %d, b calls %d", resp.StatusCode, b.up.Calls())
	}
	// ...or today's error.
	resp = a.ask(t, context.Background(), `{"model":"nowhere:1b"}`)
	if body := readBody(t, resp); resp.StatusCode != 404 || !strings.Contains(body, "model_not_found") {
		t.Fatalf("missing model: %d %s", resp.StatusCode, body)
	}

	// With no model here, the largest on a member is used.
	a.mods.mu.Lock()
	a.mods.list = nil
	a.mods.mu.Unlock()
	resp = a.ask(t, context.Background(), `{"model":"default"}`)
	if resp.StatusCode != 200 || b.up.Calls() != 2 || !strings.Contains(string(b.up.Last().Body), `"model":"big:8b"`) {
		t.Fatalf("%d, b calls %d, sent %s", resp.StatusCode, b.up.Calls(), b.up.Last().Body)
	}

	// Once the model in use is back, the fallback is cleared.
	if err := pool.SetModelInUse(a.st, "big:8b", time.Now()); err != nil {
		t.Fatal(err)
	}
	a.ask(t, context.Background(), `{"model":"default"}`)
	if v := a.do(t, "GET", "/admin/pool", "", 200)["fallback"]; v != nil {
		t.Fatalf("fallback kept: %v", v)
	}
}

// The forwarded question carries no Authorization header and no app key.
func TestAppKeyNotForwarded(t *testing.T) {
	d := pool.NewFakeDiscovery()
	a := newRouterRig(t, d, "Mac mini")
	b := newRouterRig(t, d, "Office PC", model("m:1b", 1))
	pairVia(t, a.poolRig, b.poolRig)
	refresh(t, a)

	resp := a.ask(t, context.Background(), `{"model":"m:1b"}`, "X-Api-Key", a.key)
	if resp.StatusCode != 200 || b.up.Calls() != 1 {
		t.Fatalf("%d, b calls %d", resp.StatusCode, b.up.Calls())
	}
	last := b.up.Last()
	if strings.Contains(string(last.Body), a.key) {
		t.Fatal("app key in the forwarded body")
	}
	for k, vs := range last.Header {
		for _, v := range vs {
			if k == "Authorization" || strings.Contains(v, a.key) {
				t.Fatalf("header %s: %s reached the member's model server", k, v)
			}
		}
	}
}

// The computer the app asked counts the usage of an answer a member gave;
// the member counts nothing.
func TestForwardedAnswerCountsUsageLocally(t *testing.T) {
	d := pool.NewFakeDiscovery()
	a := newRouterRig(t, d, "Mac mini")
	b := newRouterRig(t, d, "Office PC", model("m:1b", 1))
	pairVia(t, a.poolRig, b.poolRig)
	refresh(t, a)

	b.up.ReplySSE([]string{usageSSE})
	resp := a.ask(t, context.Background(), `{"model":"m:1b","stream":true}`)
	if body := readBody(t, resp); body != usageSSE {
		t.Fatalf("answer %q", body)
	}
	b.up.ReplyJSON(200, []byte(`{"choices":[],"usage":{"prompt_tokens":5,"completion_tokens":1}}`))
	readBody(t, a.ask(t, context.Background(), `{"model":"m:1b"}`))

	// Usage is recorded as the handler ends, which may be just after the
	// app has read the whole answer.
	deadline := time.Now().Add(5 * time.Second)
	for u := usageOf(t, a); u.Requests != 2 || u.PromptTokens != 14 || u.CompletionTokens != 5; u = usageOf(t, a) {
		if time.Now().After(deadline) {
			t.Fatalf("usage here %+v", u)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if u := usageOf(t, b); u.Requests != 0 {
		t.Fatalf("usage on the member %+v", u)
	}
}

// When the app goes away while a member is failing, no other computer is
// asked.
func TestStopsWhenAppGoesAway(t *testing.T) {
	d := pool.NewFakeDiscovery()
	a := newRouterRig(t, d, "Mac mini", model("m:1b", 1))
	b := newRouterRig(t, d, "Office PC", model("m:1b", 1))
	c := newRouterRig(t, d, "Back room", model("m:1b", 1))
	b.ps.load("m:1b") // b first (160), then this computer (121, last resort), then c (120)
	pairVia(t, a.poolRig, b.poolRig)
	pairVia(t, a.poolRig, c.poolRig)
	refresh(t, a)
	// b answers slowly and then with a failure.
	b.up.ReplyAfter(2 * time.Second)
	b.up.ReplyJSON(503, []byte(`{}`))

	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(300*time.Millisecond, cancel)
	req, _ := http.NewRequestWithContext(ctx, "POST", a.app.URL+"/v1/chat/completions", strings.NewReader(`{"model":"m:1b"}`))
	req.Host = "127.0.0.1:47631"
	req.Header.Set("Authorization", "Bearer "+a.key)
	if resp, err := http.DefaultClient.Do(req); err == nil {
		resp.Body.Close()
		t.Fatalf("got an answer %d", resp.StatusCode)
	}
	time.Sleep(500 * time.Millisecond)
	if c.up.Calls() != 0 || a.up.Calls() != 0 {
		t.Fatalf("asked another computer after the app left: a=%d c=%d", a.up.Calls(), c.up.Calls())
	}
}

// X-Trace-Forwarded is for the router only: no model server ever sees it,
// and an app's own copy does not stop its question being passed on.
func TestOllamaNeverSeesForwardedHeader(t *testing.T) {
	d := pool.NewFakeDiscovery()
	a := newRouterRig(t, d, "Mac mini", model("here:1b", 1))
	b := newRouterRig(t, d, "Office PC", model("m:1b", 1))
	pairVia(t, a.poolRig, b.poolRig)
	refresh(t, a)

	resp := a.ask(t, context.Background(), `{"model":"m:1b"}`, pool.ForwardedHeader, "1")
	if resp.StatusCode != 200 || b.up.Calls() != 1 {
		t.Fatalf("an app's X-Trace-Forwarded kept its question here: %d, b calls %d", resp.StatusCode, b.up.Calls())
	}
	if v := b.up.Last().Header.Values(pool.ForwardedHeader); len(v) != 0 {
		t.Fatalf("member's model server saw %s: %v", pool.ForwardedHeader, v)
	}
	a.ask(t, context.Background(), `{"model":"here:1b"}`, pool.ForwardedHeader, "1")
	if v := a.up.Last().Header.Values(pool.ForwardedHeader); a.up.Calls() != 1 || len(v) != 0 {
		t.Fatalf("model server here saw %s: %v", pool.ForwardedHeader, v)
	}
}

// This computer's own status is asked of Ollama at most once a second,
// however often heartbeats and routing want it.
func TestOwnStatusCached(t *testing.T) {
	server.SetStatusCacheFor(time.Second)
	t.Cleanup(func() { server.SetStatusCacheFor(0) })
	d := pool.NewFakeDiscovery()
	a := newRouterRig(t, d, "Mac mini", model("m:1b", 1))
	for i := 0; i < 20; i++ {
		a.node.Status(context.Background())
	}
	if n := a.ps.count(); n != 1 {
		t.Fatalf("Ollama asked %d times", n)
	}
	time.Sleep(1100 * time.Millisecond)
	a.node.Status(context.Background())
	if n := a.ps.count(); n != 2 {
		t.Fatalf("Ollama asked %d times after the cache ran out", n)
	}
}

// Several questions at once, with two idle members and the model not here:
// the questions passed on count as busy straight away, so they do not all
// go to the same member while its last status still says idle.
func TestBurstSpreadsAcrossComputers(t *testing.T) {
	d := pool.NewFakeDiscovery()
	a := newRouterRig(t, d, "Mac mini")
	b := newRouterRig(t, d, "Office PC", model("m:1b", 1))
	c := newRouterRig(t, d, "Back room", model("m:1b", 1))
	pairVia(t, a.poolRig, b.poolRig)
	pairVia(t, a.poolRig, c.poolRig)
	refresh(t, a)
	for _, x := range []*rrig{b, c} {
		x.up.ReplyAfter(600 * time.Millisecond)
		x.up.ReplyJSON(200, []byte(`{}`))
	}

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp := a.ask(t, context.Background(), `{"model":"m:1b"}`)
			readBody(t, resp)
		}()
		time.Sleep(50 * time.Millisecond) // each starts while the others are still running
	}
	wg.Wait()
	if b.up.Calls() == 0 || c.up.Calls() == 0 || b.up.Calls()+c.up.Calls() != 4 {
		t.Fatalf("calls b=%d c=%d", b.up.Calls(), c.up.Calls())
	}
}

// A member whose last status listed the model answers that it no longer
// has it: the next computer is asked and the app sees no error.
func TestFailoverOnMemberModelNotFound(t *testing.T) {
	d := pool.NewFakeDiscovery()
	a := newRouterRig(t, d, "Mac mini")
	b := newRouterRig(t, d, "Office PC", model("m:1b", 1))
	c := newRouterRig(t, d, "Back room", model("m:1b", 1))
	b.ps.load("m:1b") // b is the better choice
	pairVia(t, a.poolRig, b.poolRig)
	pairVia(t, a.poolRig, c.poolRig)
	refresh(t, a)

	// b's model went away since its last status.
	b.mods.mu.Lock()
	b.mods.list = nil
	b.mods.mu.Unlock()
	c.up.ReplyJSON(200, []byte(`{"from":"c"}`))
	resp := a.ask(t, context.Background(), `{"model":"m:1b"}`)
	if body := readBody(t, resp); resp.StatusCode != 200 || body != `{"from":"c"}` {
		t.Fatalf("%d %q", resp.StatusCode, body)
	}
	if b.up.Calls() != 0 || c.up.Calls() != 1 {
		t.Fatalf("calls b=%d c=%d", b.up.Calls(), c.up.Calls())
	}
}

// A fallback note is about the model in use it was made for: once the
// model in use changes, or the pool goes away, it is not shown.
func TestFallbackRecordClearedWhenModelChanges(t *testing.T) {
	d := pool.NewFakeDiscovery()
	a := newRouterRig(t, d, "Mac mini", model("mid:4b", 3))
	b := newRouterRig(t, d, "Office PC", model("big:8b", 6))
	pairVia(t, a.poolRig, b.poolRig)
	if err := pool.SetModelInUse(a.st, "huge:70b", time.Now()); err != nil {
		t.Fatal(err)
	}
	refresh(t, a)
	readBody(t, a.ask(t, context.Background(), `{"model":"default"}`))
	if fb, _ := a.do(t, "GET", "/admin/pool", "", 200)["fallback"].(map[string]any); fb["asked"] != "huge:70b" {
		t.Fatalf("fallback %v", fb)
	}

	// The person picks another model; no question has been asked since.
	if err := pool.SetModelInUse(a.st, "other:12b", time.Now()); err != nil {
		t.Fatal(err)
	}
	if v := a.do(t, "GET", "/admin/pool", "", 200)["fallback"]; v != nil {
		t.Fatalf("stale fallback shown: %v", v)
	}

	// Made again, then the pool goes away: an app's question here (with
	// no members) clears it.
	if err := pool.SetModelInUse(a.st, "huge:70b", time.Now()); err != nil {
		t.Fatal(err)
	}
	readBody(t, a.ask(t, context.Background(), `{"model":"default"}`))
	if v := a.do(t, "GET", "/admin/pool", "", 200)["fallback"]; v == nil {
		t.Fatal("fallback not made again")
	}
	ms, _ := a.st.Members()
	if err := a.node.Remove(ms[0].ID); err != nil {
		t.Fatal(err)
	}
	readBody(t, a.ask(t, context.Background(), `{"model":"mid:4b"}`))
	if v := a.do(t, "GET", "/admin/pool", "", 200)["fallback"]; v != nil {
		t.Fatalf("fallback kept with no pool: %v", v)
	}
}

// The model in use is only on members, and every one of them fails before
// answering: this computer answers with its largest model instead of
// failing, and says so.
func TestFallbackAfterAllMembersFail(t *testing.T) {
	d := pool.NewFakeDiscovery()
	a := newRouterRig(t, d, "Mac mini", model("small:1b", 1), model("mid:4b", 3))
	b := newRouterRig(t, d, "Office PC", model("big:8b", 6))
	c := newRouterRig(t, d, "Back room", model("big:8b", 6))
	pairVia(t, a.poolRig, b.poolRig)
	pairVia(t, a.poolRig, c.poolRig)
	if err := pool.SetModelInUse(a.st, "big:8b", time.Now()); err != nil {
		t.Fatal(err)
	}
	refresh(t, a)
	b.up.ReplyJSON(503, []byte(`{}`))
	c.up.ReplyJSON(502, []byte(`{}`))

	resp := a.ask(t, context.Background(), `{"model":"default"}`)
	if body := readBody(t, resp); resp.StatusCode != 200 {
		t.Fatalf("%d %q", resp.StatusCode, body)
	}
	if b.up.Calls() != 1 || c.up.Calls() != 1 || a.up.Calls() != 1 ||
		!strings.Contains(string(a.up.Last().Body), `"model":"mid:4b"`) {
		t.Fatalf("calls a=%d b=%d c=%d, sent %s", a.up.Calls(), b.up.Calls(), c.up.Calls(), a.up.Last().Body)
	}
	fb, _ := a.do(t, "GET", "/admin/pool", "", 200)["fallback"].(map[string]any)
	if fb["asked"] != "big:8b" || fb["using"] != "mid:4b" {
		t.Fatalf("fallback %v", fb)
	}
}
