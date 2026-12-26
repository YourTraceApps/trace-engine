package server_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"aigate/internal/bigger"
	"aigate/internal/ollama/ollamatest"
	"aigate/internal/pool"
	"aigate/internal/server"
)

const nano = "bigger/mistral-5-nano-95b"
const nanoFile = "hf:someone/NemoChonk-Nano-GGUF/IQ2.gguf"

// fakeBigger answers as the real program does, from an httptest server.
type fakeBigger struct {
	srv *httptest.Server

	mu       sync.Mutex
	models   []bigger.Model
	calls    []string
	body     []byte
	status   int
	reply    string
	sse      bool
	hold     chan struct{}
	left     chan struct{}
	onOpen   func()
	stopped  bool // the next Open's address answers nothing
	inMemory bool
}

func newFakeBigger(t *testing.T) *fakeBigger {
	f := &fakeBigger{status: 200, left: make(chan struct{}, 8),
		models: []bigger.Model{
			{Name: nano, Title: "Mistral 5 Nano 95B", ID: nanoFile, Installed: true, SizeBytes: 33e9, WordsPerSecond: 5, LicenseURL: "https://example.com/l"},
			{Name: "bigger/other", Title: "Other", ID: "hf:o", SizeBytes: 40e9, WordsPerSecond: 9, LicenseURL: "https://example.com/o"}},
		reply: `{"id":"1","model":"` + nanoFile + `","choices":[{"message":{"content":"Hi"}}],"usage":{"prompt_tokens":21,"completion_tokens":9}}`}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.body = b
		status, reply, sse, hold := f.status, f.reply, f.sse, f.hold
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if sse {
			w.Header().Set("Content-Type", "text/event-stream")
		}
		w.WriteHeader(status)
		io.WriteString(w, reply)
		w.(http.Flusher).Flush()
		if hold != nil {
			select {
			case <-hold:
			case <-r.Context().Done():
				f.left <- struct{}{}
			}
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeBigger) note(s string) { f.mu.Lock(); f.calls = append(f.calls, s); f.mu.Unlock() }
func (f *fakeBigger) log() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.calls, ",")
}
func (f *fakeBigger) set(do func()) { f.mu.Lock(); do(); f.mu.Unlock() }
func (f *fakeBigger) State() bigger.State {
	f.mu.Lock()
	defer f.mu.Unlock()
	return bigger.State{Supported: true, Ready: true, SetupMB: 270, Models: append([]bigger.Model{}, f.models...)}
}
func (f *fakeBigger) Installed() []bigger.Model {
	var out []bigger.Model
	for _, m := range f.State().Models {
		if m.Installed {
			out = append(out, m)
		}
	}
	return out
}
func (f *fakeBigger) Has(n string) bool {
	for _, m := range f.Installed() {
		if m.Name == n {
			return true
		}
	}
	return false
}
func (f *fakeBigger) Check() bool { f.note("check"); return true }
func (f *fakeBigger) Cancel()     { f.note("cancel") }
func (f *fakeBigger) Download(n string, _ func()) error {
	f.note("download " + n)
	for _, m := range f.State().Models {
		if m.Name == n {
			return nil
		}
	}
	return bigger.ErrNoModel
}
func (f *fakeBigger) Delete(_ context.Context, n string) error {
	f.note("delete " + n)
	f.set(func() { f.models[0].Installed = false })
	return nil
}
func (f *fakeBigger) Open(_ context.Context, n string) (bigger.Endpoint, error) {
	f.note("open")
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.onOpen != nil {
		f.onOpen()
	}
	f.inMemory = true
	if f.stopped {
		f.stopped = false
		return bigger.Endpoint{URL: "http://127.0.0.1:1/x", ID: nanoFile}, nil
	}
	return bigger.Endpoint{URL: f.srv.URL + "/inference/v1/chat/completions", ID: nanoFile}, nil
}
func (f *fakeBigger) Unload(context.Context) error {
	f.note("unload")
	f.set(func() { f.inMemory = false })
	return nil
}

type bigRig struct {
	*liveRig
	b *fakeBigger
}

func newBigRig(t *testing.T) *bigRig {
	r := &bigRig{liveRig: newLiveRig(t), b: newFakeBigger(t)}
	r.f.Add(ollamatest.Model{Name: "a:1b", Capabilities: chatCaps, LoadCtx: 32768, Size: 800_000_000})
	u, _ := url.Parse(r.f.URL())
	r.h = server.New(server.Config{Port: port, Upstream: u, Store: r.st, Models: newManager(u), AdminSecret: "s",
		Bigger: r.b, Log: slog.New(slog.NewTextHandler(r.log, nil))})
	return r
}

func (r *bigRig) ask(ctx context.Context, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", path, strings.NewReader(body)).WithContext(ctx)
	req.Host = "127.0.0.1:47631"
	req.Header.Set("Authorization", "Bearer "+r.key)
	if strings.HasPrefix(path, "/admin/") {
		req.Header.Set("X-Admin-Secret", "s")
	}
	rec := httptest.NewRecorder()
	r.h.ServeHTTP(rec, req)
	return rec
}

func (r *bigRig) get(path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("GET", path, nil)
	req.Host = "127.0.0.1:47631"
	req.Header.Set("Authorization", "Bearer "+r.key)
	if strings.HasPrefix(path, "/admin/") {
		req.Header.Set("X-Admin-Secret", "s")
	}
	rec := httptest.NewRecorder()
	r.h.ServeHTTP(rec, req)
	return rec
}

const hi = `"messages":[{"role":"user","content":"hi"}]}`

func TestBiggerAnswersUnderItsOwnNameAndIsCounted(t *testing.T) {
	r := newBigRig(t)
	rec := r.ask(context.Background(), "/v1/chat/completions", `{"model":"`+nano+`",`+hi)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"model":"`+nano+`"`) || strings.Contains(rec.Body.String(), "gguf") {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if !strings.Contains(string(r.b.body), `"model":"`+nanoFile+`"`) {
		t.Errorf("asked %s", r.b.body)
	}
	if u, _ := r.st.UsageTotal(r.grant); u.PromptTokens != 21 || u.CompletionTokens != 9 {
		t.Errorf("usage %+v", u)
	}
	// Again: it is in memory, so it is not opened twice.
	r.ask(context.Background(), "/v1/chat/completions", `{"model":"`+nano+`",`+hi)
	if r.b.log() != "open" {
		t.Errorf("calls %s", r.b.log())
	}
}

func TestBiggerStreams(t *testing.T) {
	r := newBigRig(t)
	r.b.sse = true
	r.b.reply = "data: {\"model\":\"" + nanoFile + "\",\"choices\":[{\"delta\":{\"content\":\"Hi\"}}]}\n\n" +
		"data: {\"model\":\"" + nanoFile + "\",\"choices\":[],\"usage\":{\"prompt_tokens\":4,\"completion_tokens\":2}}\n\ndata: [DONE]\n\n"
	rec := r.ask(context.Background(), "/v1/chat/completions", `{"model":"`+nano+`","stream":true,`+hi)
	if rec.Code != 200 || strings.Count(rec.Body.String(), nano) != 2 || !strings.HasSuffix(rec.Body.String(), "data: [DONE]\n\n") {
		t.Fatalf("%d %q", rec.Code, rec.Body)
	}
	if !strings.Contains(string(r.b.body), `"include_usage":true`) {
		t.Errorf("asked %s", r.b.body)
	}
	if u, _ := r.st.UsageTotal(r.grant); u.CompletionTokens != 2 {
		t.Errorf("usage %+v", u)
	}
	// One that breaks off, and one that reports an error, say so in our words.
	for _, reply := range []string{"data: {\"choices\":[]}\n\n", "data: {\"error\":{\"message\":\"Magnitude ran out\"}}\n\n"} {
		r.b.set(func() { r.b.reply = reply })
		got := r.ask(context.Background(), "/v1/chat/completions", `{"model":"`+nano+`","stream":true,`+hi).Body.String()
		if !strings.Contains(got, `"error"`) || strings.Contains(got, "Magnitude") || !strings.HasSuffix(got, "data: [DONE]\n\n") {
			t.Errorf("got %q", got)
		}
	}
}

func TestBiggerErrorsAreInOurWords(t *testing.T) {
	r := newBigRig(t)
	r.b.status, r.b.reply = 500, `{"error":{"message":"Magnitude could not read x.gguf"}}`
	rec := r.ask(context.Background(), "/v1/chat/completions", `{"model":"`+nano+`",`+hi)
	if rec.Code != 500 || strings.Contains(rec.Body.String(), "Magnitude") || strings.Contains(rec.Body.String(), "gguf") {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
	if rec := r.ask(context.Background(), "/v1/chat/completions", `{"model":"bigger/other",`+hi); rec.Code != 404 {
		t.Errorf("not downloaded: %d %s", rec.Code, rec.Body)
	}
	for _, p := range []string{"/v1/messages", "/v1/responses"} {
		if rec := r.ask(context.Background(), p, `{"model":"`+nano+`",`+hi); rec.Code != 400 || !strings.Contains(rec.Body.String(), "chat_only") {
			t.Errorf("%s: %d %s", p, rec.Code, rec.Body)
		}
	}
}

func TestBiggerStoppedBetweenQuestionsIsOpenedAgain(t *testing.T) {
	r := newBigRig(t)
	r.b.stopped = true
	if rec := r.ask(context.Background(), "/v1/chat/completions", `{"model":"`+nano+`",`+hi); rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if r.b.log() != "open,open" {
		t.Errorf("calls %s", r.b.log())
	}
}

func TestBiggerStopsWhenTheAppLeaves(t *testing.T) {
	r := newBigRig(t)
	r.b.sse, r.b.reply, r.b.hold = true, "data: {\"choices\":[]}\n\n", make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	over := make(chan struct{})
	go func() {
		r.ask(ctx, "/v1/chat/completions", `{"model":"`+nano+`","stream":true,`+hi)
		close(over)
	}()
	for r.b.log() == "" {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(30 * time.Millisecond)
	cancel()
	<-over
	select {
	case <-r.b.left:
	case <-time.After(10 * time.Second):
		t.Fatal("the answer went on after the app left")
	}
}

func TestOneBigModelInMemoryAtATime(t *testing.T) {
	r := newBigRig(t)
	local := `{"model":"a:1b",` + hi
	if rec := r.ask(context.Background(), "/v1/chat/completions", local); rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if len(r.f.Loaded()) != 1 {
		t.Fatalf("loaded %v", r.f.Loaded())
	}
	r.b.onOpen = func() {
		if l := r.f.Loaded(); len(l) != 0 {
			t.Errorf("opened beside %v", l)
		}
	}
	r.ask(context.Background(), "/v1/chat/completions", `{"model":"`+nano+`",`+hi)
	if rec := r.ask(context.Background(), "/v1/chat/completions", local); rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if r.b.log() != "open,unload" || r.b.inMemory {
		t.Errorf("calls %s", r.b.log())
	}
}

func TestBiggerAsTheModelInUse(t *testing.T) {
	r := newBigRig(t)
	if rec := r.ask(context.Background(), "/admin/default-model", `{"model":"bigger/other"}`); rec.Code != 404 {
		t.Errorf("not downloaded: %d", rec.Code)
	}
	if rec := r.ask(context.Background(), "/admin/default-model", `{"model":"`+nano+`"}`); rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if rec := r.ask(context.Background(), "/v1/chat/completions", `{"model":"default",`+hi); !strings.Contains(rec.Body.String(), nano) {
		t.Errorf("default: %d %s", rec.Code, rec.Body)
	}
	if v, _, _ := r.st.PoolSetting(pool.ModelInUseKey); v != "" {
		t.Errorf("spread to the pool: %q", v)
	}
	var st struct {
		Chosen string `json:"chosen_model"`
	}
	_ = json.Unmarshal(r.get("/admin/status").Body.Bytes(), &st)
	if st.Chosen != nano {
		t.Errorf("status says %q", st.Chosen)
	}
	if b := r.get("/v1/models").Body.String(); !strings.Contains(b, nano) || strings.Contains(b, "bigger/other") {
		t.Errorf("models %s", b)
	}
	// Back to one in memory.
	if rec := r.ask(context.Background(), "/admin/default-model", `{"model":"a:1b"}`); rec.Code != 200 {
		t.Fatal(rec.Body)
	}
	if rec := r.ask(context.Background(), "/v1/chat/completions", `{"model":"default",`+hi); strings.Contains(rec.Body.String(), nano) {
		t.Errorf("still in use: %s", rec.Body)
	}
}

func TestBiggerAdmin(t *testing.T) {
	r := newBigRig(t)
	b := r.get("/admin/bigger")
	if b.Code != 200 || strings.Contains(b.Body.String(), "gguf") || !strings.Contains(b.Body.String(), `"words_per_second":5`) {
		t.Errorf("%d %s", b.Code, b.Body)
	}
	if rec := r.ask(context.Background(), "/admin/bigger/download", `{"model":"bigger/other"}`); rec.Code != 409 || !strings.Contains(rec.Body.String(), "licence") {
		t.Errorf("licence: %d %s", rec.Code, rec.Body)
	}
	if rec := r.ask(context.Background(), "/admin/bigger/download", `{"model":"bigger/other","license_read":true}`); rec.Code != 200 {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
	if rec := r.ask(context.Background(), "/admin/bigger/download", `{"model":"bigger/none"}`); rec.Code != 404 {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
	r.ask(context.Background(), "/admin/default-model", `{"model":"`+nano+`"}`)
	if rec := r.ask(context.Background(), "/admin/bigger/delete", `{"model":"`+nano+`"}`); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"in_use":""`) {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
	r.ask(context.Background(), "/admin/bigger/check", "")
	r.ask(context.Background(), "/admin/bigger/cancel", "")
	if want := "download bigger/other,download bigger/none,delete " + nano + ",check,cancel"; r.b.log() != want {
		t.Errorf("calls %s", r.b.log())
	}
	// Without the feature the page still loads.
	plain := newLiveRig(t)
	plain.h = server.New(server.Config{Port: port, Upstream: mustURL(plain.f.URL()), Store: plain.st, AdminSecret: "s", Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	off := &bigRig{liveRig: plain}
	if rec := off.get("/admin/bigger"); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"supported":false`) {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
	if rec := off.ask(context.Background(), "/v1/chat/completions", `{"model":"`+nano+`",`+hi); rec.Code != 404 {
		t.Errorf("%d", rec.Code)
	}
}

func mustURL(s string) *url.URL { u, _ := url.Parse(s); return u }

func TestBiggerStaysOnItsComputer(t *testing.T) {
	d := pool.NewFakeDiscovery()
	fb := newFakeBigger(t)
	r := newPoolRig(t, d, "Office Mac", func(c *server.Config) { c.Bigger = fb })
	key, _, _ := r.st.CreateGrant("JoeBro")
	self := func() pool.Status { return r.node.Status(context.Background()) }
	for _, m := range self().Models {
		if strings.HasPrefix(m.Name, bigger.Prefix) {
			t.Error("offered to the other computers")
		}
	}
	if !self().Sharing {
		t.Fatal("not sharing before")
	}
	rec, _ := r.req("POST", "/v1/chat/completions", "application/json", `{"model":"`+nano+`",`+hi, map[string]string{"Authorization": "Bearer " + key})
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if s := self(); s.Sharing || s.Why != "in_use" {
		t.Errorf("takes the others' work beside a bigger model: %+v", s)
	}
}

// A phone sees the bigger models of the computer it is paired with, and one
// picked there answers it.
func TestBiggerForPhones(t *testing.T) {
	d := pool.NewFakeDiscovery()
	fb := newFakeBigger(t)
	a := newRouterRigWith(t, d, "Mac mini", func(c *server.Config) { c.Bigger = fb }, model("m:1b", 1))
	if rec, _ := a.req("POST", "/admin/default-model", "application/json", `{"model":"`+nano+`"}`, admin); rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	_, key := phoneOn(t, a.poolRig, "Phone")
	list := readBody(t, phoneDo(t, context.Background(), a.poolRig, "GET", "/phone/v1/models", "", "Authorization", "Bearer "+key))
	if !strings.Contains(list, `"id":"`+nano+`","object":"model","owned_by":"local","name":"Mistral 5 Nano 95B"`) || strings.Contains(list, "gguf") {
		t.Errorf("phone list %s", list)
	}
	got := readBody(t, phoneDo(t, context.Background(), a.poolRig, "POST", "/phone/v1/chat/completions", `{"model":"default",`+hi, "Authorization", "Bearer "+key))
	if !strings.Contains(got, nano) {
		t.Errorf("phone answer %s", got)
	}
}

// It is refused while several computers run a model together here, and
// never answers what another computer passed on.
func TestBiggerBesideCombining(t *testing.T) {
	combineTiming(t)
	d := pool.NewFakeDiscovery()
	hb, wb := newFakeBigger(t), newFakeBigger(t)
	host := newComb(t, d, "Mac Studio", 40, true, func(c *server.Config) { c.Bigger = hb }, model("big:30b", 30), model("small:1b", 1))
	worker := newComb(t, d, "Office PC", 32, true, func(c *server.Config) { c.Bigger = wb }, model("small:1b", 1))
	mesh(t, host, worker)
	pool.SetModelInUse(host.st, "big:30b", time.Now())
	hostReady(t, host, "big:30b", worker)
	for _, r := range []*comb{host, worker} {
		if got := readBody(t, r.ask(t, context.Background(), `{"model":"`+nano+`"}`)); !strings.Contains(got, "not_ready") {
			t.Errorf("answered beside a combined model: %s", got)
		}
	}
	if hb.log()+wb.log() != "" {
		t.Errorf("opened: %s %s", hb.log(), wb.log())
	}
	w := httptest.NewRecorder()
	m := host.node.Live()[0].Member
	if wrote, _ := host.node.Forward(context.Background(), m, []byte(`{"model":"`+nano+`"}`), w); wrote && w.Code == 200 {
		t.Errorf("answered another computer: %d %s", w.Code, w.Body)
	}
	if wb.log() != "" {
		t.Errorf("opened for another computer: %s", wb.log())
	}
}
