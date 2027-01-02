package server_test

import (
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

	"aigate/internal/cloud"
	"aigate/internal/models"
	"aigate/internal/ollama"
	"aigate/internal/ollama/ollamatest"
	"aigate/internal/server"
)

// cloudRig is a liveRig whose local model lists names, plus a fake online
// service that records what it was sent.
type cloudRig struct {
	*liveRig
	h  http.Handler
	cs *cloud.Service

	mu       sync.Mutex
	got      []byte
	gotAuth  string
	svcReply string
}

func newCloudRig(t *testing.T) *cloudRig {
	r := &cloudRig{liveRig: newLiveRig(t)}
	r.f.Add(ollamatest.Model{Name: "a:1b", Capabilities: chatCaps, LoadCtx: 32768, Size: 800_000_000})
	// Ollama's own chat shape; the list comes in a code fence, as some models write it.
	r.reply = `{"message":{"role":"assistant","content":"` + "```json\\n" + `{\"items\":[{\"text\":\"Margaret Holt\",\"kind\":\"PERSON\"}]}\n` + "```" + `"}}`

	svc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		b, _ := io.ReadAll(req.Body)
		r.mu.Lock()
		r.got, r.gotAuth = b, req.Header.Get("Authorization")
		reply := r.svcReply
		r.mu.Unlock()
		if req.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, req)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, reply)
	}))
	t.Cleanup(svc.Close)
	r.svcReply = `{"id":"x","model":"big","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"Hello [PERSON_1], I wrote to [EMAIL_1]."}}],"usage":{"prompt_tokens":20,"completion_tokens":7}}`

	r.cs = cloud.New(r.dir)
	on, base, key, models := true, svc.URL+"/v1", "user-key", []string{"big"}
	// The fake service is plain http on loopback, which Save allows.
	if _, err := r.cs.Save(cloud.Update{Enabled: &on, BaseURL: &base, APIKey: &key, Models: &models}); err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(r.f.URL())
	m := newManager(u)
	r.h = server.New(server.Config{Port: port, Upstream: u, Store: r.st, Models: m, AdminSecret: "s", Cloud: r.cs,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	return r
}

func newManager(u *url.URL) *models.Manager {
	m := models.New(ollama.New(u))
	m.Installed = func() bool { return true }
	return m
}

func (r *cloudRig) ask(body string) chan *httptest.ResponseRecorder {
	out := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(body))
		req.Host = "127.0.0.1:47631"
		req.Header.Set("Authorization", "Bearer "+r.key)
		rec := httptest.NewRecorder()
		r.h.ServeHTTP(rec, req)
		out <- rec
	}()
	return out
}

func (r *cloudRig) waiting(t *testing.T) []cloud.Send {
	t.Helper()
	for i := 0; i < 400; i++ {
		rec := adminDo(r.h, "GET", "/admin/cloud/pending", "")
		var p []cloud.Send
		_ = json.Unmarshal(rec.Body.Bytes(), &p)
		if len(p) > 0 {
			return p
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("nothing waited for approval")
	return nil
}

const cloudQ = `{"model":"cloud/big","messages":[{"role":"user","content":"Tell Margaret Holt (mh@holt.example) the case is closed."}]}`

func TestCloudSendsScrubbedAndRestores(t *testing.T) {
	r := newCloudRig(t)
	done := r.ask(cloudQ)
	p := r.waiting(t)
	if p[0].App != "Ledger" || p[0].Model != "other/big" || !p[0].NamesChecked {
		t.Fatalf("pending: %+v", p[0])
	}
	if txt := p[0].Messages[0].Text; strings.Contains(txt, "Margaret") || strings.Contains(txt, "mh@") {
		t.Fatalf("preview not scrubbed: %q", txt)
	}
	if rec := adminDo(r.h, "POST", "/admin/cloud/pending/"+p[0].ID+"/send", ""); rec.Code != 204 {
		t.Fatalf("send: %d %s", rec.Code, rec.Body.String())
	}
	rec := <-done
	if rec.Code != 200 {
		t.Fatalf("reply: %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "Hello Margaret Holt, I wrote to mh@holt.example.") ||
		!strings.Contains(rec.Body.String(), `"model":"cloud/big"`) {
		t.Fatalf("not restored: %s", rec.Body.String())
	}
	r.mu.Lock()
	sent, auth := string(r.got), r.gotAuth
	r.mu.Unlock()
	if strings.Contains(sent, "Margaret") || strings.Contains(sent, "holt.example") || !strings.Contains(sent, `"model":"big"`) {
		t.Fatalf("service saw: %s", sent)
	}
	if auth != "Bearer user-key" {
		t.Fatalf("auth to service: %q", auth)
	}
	if strings.Contains(sent, r.key) {
		t.Fatal("app key leaked to the service")
	}

	logRec := adminDo(r.h, "GET", "/admin/cloud/log", "")
	if strings.Contains(logRec.Body.String(), "Margaret") || !strings.Contains(logRec.Body.String(), "[PERSON_1]") {
		t.Fatalf("log: %s", logRec.Body.String())
	}
	if u, _ := r.st.UsageTotal(r.grant); u.CompletionTokens != 7 {
		t.Fatalf("usage: %+v", u)
	}
}

func TestCloudDeniedNeverSent(t *testing.T) {
	r := newCloudRig(t)
	done := r.ask(cloudQ)
	p := r.waiting(t)
	adminDo(r.h, "POST", "/admin/cloud/pending/"+p[0].ID+"/deny", "")
	rec := <-done
	if rec.Code != 403 || errCode(t, rec) != "cloud_denied" {
		t.Fatalf("got %d %s", rec.Code, rec.Body.String())
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.got != nil {
		t.Fatal("the service was called")
	}
}

func TestCloudStreamsWhenAsked(t *testing.T) {
	r := newCloudRig(t)
	done := r.ask(strings.Replace(cloudQ, `"messages"`, `"stream":true,"messages"`, 1))
	p := r.waiting(t)
	adminDo(r.h, "POST", "/admin/cloud/pending/"+p[0].ID+"/send", "")
	rec := <-done
	if ct := rec.Header().Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content type %q", ct)
	}
	if b := rec.Body.String(); !strings.Contains(b, "Margaret Holt") || !strings.HasSuffix(b, "data: [DONE]\n\n") {
		t.Fatalf("stream: %s", b)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !strings.Contains(string(r.got), `"stream":false`) {
		t.Fatalf("upstream asked to stream: %s", r.got)
	}
}

func TestCloudRefusals(t *testing.T) {
	r := newCloudRig(t)
	if rec := <-r.ask(`{"model":"cloud/other","messages":[{"role":"user","content":"hi"}]}`); rec.Code != 404 {
		t.Fatalf("unlisted model: %d", rec.Code)
	}
	img := `{"model":"cloud/big","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:,"}}]}]}`
	if rec := <-r.ask(img); rec.Code != 400 || errCode(t, rec) != "cloud_needs_text" {
		t.Fatalf("image: %d %s", rec.Code, rec.Body.String())
	}
	off := false
	r.cs.Save(cloud.Update{Enabled: &off})
	if rec := <-r.ask(cloudQ); rec.Code != 403 || errCode(t, rec) != "cloud_off" {
		t.Fatalf("off: %d %s", rec.Code, rec.Body.String())
	}
}

func TestCloudModelsListedAndKeyHidden(t *testing.T) {
	r := newCloudRig(t)
	req := httptest.NewRequest("GET", "/v1/models", nil)
	req.Host = "127.0.0.1:47631"
	req.Header.Set("Authorization", "Bearer "+r.key)
	rec := httptest.NewRecorder()
	r.h.ServeHTTP(rec, req)
	if b := rec.Body.String(); !strings.Contains(b, `"id":"cloud/other/big"`) || !strings.Contains(b, `"owned_by":"cloud"`) {
		t.Fatalf("models: %s", b)
	}
	if strings.Index(rec.Body.String(), "a:1b") > strings.Index(rec.Body.String(), "cloud/other/big") {
		t.Fatal("cloud model listed before local ones")
	}
	s := adminDo(r.h, "GET", "/admin/cloud", "").Body.String()
	if strings.Contains(s, "user-key") || !strings.Contains(s, `"has_key":true`) {
		t.Fatalf("settings view: %s", s)
	}
}

func TestOnlineModelInUse(t *testing.T) {
	r := newCloudRig(t)
	if rec := adminDo(r.h, "POST", "/admin/default-model", `{"model":"cloud/nope"}`); rec.Code != 404 {
		t.Fatalf("unlisted online model accepted: %d", rec.Code)
	}
	if rec := adminDo(r.h, "POST", "/admin/default-model", `{"model":"cloud/big"}`); rec.Code != 200 {
		t.Fatalf("choose: %d %s", rec.Code, rec.Body.String())
	}
	// An app asking for the usual model now gets the online one, asked first.
	q := `{"model":"default","messages":[{"role":"user","content":"Hi from mh@holt.example"}]}`
	done := r.ask(q)
	p := r.waiting(t)
	adminDo(r.h, "POST", "/admin/cloud/pending/"+p[0].ID+"/send", "")
	if rec := <-done; rec.Code != 200 || !strings.Contains(rec.Body.String(), "mh@holt.example") {
		t.Fatalf("reply: %d %s", rec.Code, rec.Body.String())
	}

	// Picking a model on this Mac again clears the online choice, and back.
	if rec := adminDo(r.h, "POST", "/admin/default-model", `{"model":"a:1b"}`); rec.Code != 200 ||
		!strings.Contains(adminDo(r.h, "GET", "/admin/status", "").Body.String(), `"chosen_model":"a:1b"`) {
		t.Fatalf("local pick: %d", rec.Code)
	}
	adminDo(r.h, "POST", "/admin/default-model", `{"model":"cloud/big"}`)
	if !strings.Contains(adminDo(r.h, "GET", "/admin/status", "").Body.String(), `"chosen_model":"cloud/other/big"`) {
		t.Fatal("online pick not reported")
	}

	// Without asking: straight through, still scrubbed and logged.
	yes := true
	r.cs.Save(cloud.Update{SendWithoutAsking: &yes})
	rec := <-r.ask(q)
	if rec.Code != 200 {
		t.Fatalf("no-ask reply: %d %s", rec.Code, rec.Body.String())
	}
	r.mu.Lock()
	sent := string(r.got)
	r.mu.Unlock()
	if strings.Contains(sent, "holt.example") {
		t.Fatalf("not scrubbed without asking: %s", sent)
	}
	if n := len(r.cs.Recent(10)); n != 2 {
		t.Fatalf("log has %d sends", n)
	}

	// Online off: the usual model is this Mac's again.
	off := false
	r.cs.Save(cloud.Update{Enabled: &off})
	r.mu.Lock()
	r.got = nil
	r.mu.Unlock()
	if rec := <-r.ask(q); rec.Code != 200 {
		t.Fatalf("local fallback: %d %s", rec.Code, rec.Body.String())
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.got != nil {
		t.Fatal("went online while Online is off")
	}
}

func TestPerAppOnlineSetting(t *testing.T) {
	r := newCloudRig(t)
	set := func(p string) {
		if rec := adminDo(r.h, "POST", "/admin/apps/"+r.grant+"/online", `{"policy":"`+p+`"}`); rec.Code != 200 {
			t.Fatalf("set %s: %d", p, rec.Code)
		}
	}
	// Allowed without asking: answered straight away, still scrubbed.
	set("allow")
	if rec := <-r.ask(cloudQ); rec.Code != 200 || !strings.Contains(rec.Body.String(), "Margaret Holt") {
		t.Fatalf("allow: %d %s", rec.Code, rec.Body.String())
	}
	r.mu.Lock()
	sent := string(r.got)
	r.mu.Unlock()
	if strings.Contains(sent, "holt.example") {
		t.Fatal("not scrubbed for an allowed app")
	}
	// Not allowed: refused before anything is prepared.
	set("block")
	if rec := <-r.ask(cloudQ); rec.Code != 403 || errCode(t, rec) != "cloud_not_allowed" {
		t.Fatalf("block: %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(adminDo(r.h, "GET", "/admin/apps/"+r.grant+"/online", "").Body.String(), `"policy":"block"`) {
		t.Fatal("policy not read back")
	}
	// Daily use: 14 days, today counted.
	var days []struct {
		Day      string `json:"day"`
		Requests int    `json:"requests"`
	}
	_ = json.Unmarshal(adminDo(r.h, "GET", "/admin/apps/"+r.grant+"/usage", "").Body.Bytes(), &days)
	if len(days) != 14 || days[13].Requests < 1 {
		t.Fatalf("usage %+v", days)
	}
}

// The list marks the model "default" gives, an online one too, so an app can
// tell when "default" would go online.
func TestListMarksTheOnlineModelInUse(t *testing.T) {
	r := newCloudRig(t)
	marked := func() []string {
		req := httptest.NewRequest("GET", "/v1/models", nil)
		req.Host = "127.0.0.1:47631"
		req.Header.Set("Authorization", "Bearer "+r.key)
		rec := httptest.NewRecorder()
		r.h.ServeHTTP(rec, req)
		var list struct {
			Data []struct {
				ID      string `json:"id"`
				Default bool   `json:"default"`
			} `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, m := range list.Data {
			if m.Default {
				out = append(out, m.ID)
			}
		}
		return out
	}
	adminDo(r.h, "POST", "/admin/default-model", `{"model":"a:1b"}`)
	if got := marked(); len(got) != 1 || got[0] != "a:1b" {
		t.Fatalf("local choice: %v", got)
	}
	adminDo(r.h, "POST", "/admin/default-model", `{"model":"cloud/big"}`)
	if got := marked(); len(got) != 1 || got[0] != "cloud/other/big" {
		t.Fatalf("online choice: %v", got)
	}
	// Online off: "default" is this computer's own model again.
	off := false
	r.cs.Save(cloud.Update{Enabled: &off})
	if got := marked(); len(got) != 1 || got[0] != "a:1b" {
		t.Fatalf("online off: %v", got)
	}
}
