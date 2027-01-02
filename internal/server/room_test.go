package server_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"aigate/internal/models"
	"aigate/internal/ollama"
	"aigate/internal/ollama/ollamatest"
	"aigate/internal/pool"
	"aigate/internal/server"
)

func TestLongQuestionGoesWhereThereIsRoom(t *testing.T) {
	with := func(room int) pool.Status {
		s := st(0, false, nil, "m:1b")
		s.Models[0].Context = room
		return s
	}
	self := with(16384)
	live := []pool.MemberStatus{ms("Old", false, with(0)), ms("Mid", false, with(32768)), ms("Big", false, with(65536))}
	for _, c := range []struct {
		need int
		want []string
	}{
		{2000, []string{"local", "Old", "Mid", "Big"}},
		{16384, []string{"local", "Old", "Mid", "Big"}},
		{20500, []string{"Mid", "Big", "local", "Old"}},
		{40000, []string{"Big", "local", "Old", "Mid"}},
		{90000, []string{"local", "Old", "Mid", "Big"}}, // none has room: as before
	} {
		if got := server.PickWithRoom("m:1b", c.need, self, live); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%d tokens: %v, want %v", c.need, got, c.want)
		}
	}
}

func TestTokensNeeded(t *testing.T) {
	text := strings.Repeat("word ", 16000) // 80,000 bytes
	long := server.TokensNeeded([]byte(`{"messages":[{"role":"user","content":"` + text + `"}]}`))
	if long < 20000 || long > 25000 {
		t.Fatalf("long text: %d", long)
	}
	picture := server.TokensNeeded([]byte(`{"messages":[{"role":"user","content":[{"type":"text","text":"What is this?"},
		{"type":"image_url","image_url":{"url":"data:image/png;base64,` + strings.Repeat("A", 400000) + `"}}]}]}`))
	if picture > 1000 {
		t.Fatalf("a picture counted as text: %d", picture)
	}
	if n := server.TokensNeeded([]byte(`{"messages":[],"max_tokens":1000000}`)); n > 5000 {
		t.Fatalf("a huge answer limit: %d", n)
	}
}

func TestRoomSetting(t *testing.T) {
	r := newLiveRig(t)
	r.f.Add(ollamatest.Model{Name: "a:1b", Capabilities: chatCaps, LoadCtx: 4096, Size: 2e9, Layers: 28, TrainedCtx: 131072})
	u, _ := url.Parse(r.f.URL())
	m := models.New(ollama.New(u))
	m.Installed = func() bool { return true }
	m.Memory = func() models.Memory { return models.Memory{GB: 16} }
	h := server.New(server.Config{Port: port, Upstream: u, Store: r.st, Models: m, AdminSecret: "s",
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	do := func(method, path, body, name, value string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Host = "127.0.0.1:47631"
		req.Header.Set(name, value)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	app := func(key string) int {
		var v struct {
			Data []struct {
				ID            string `json:"id"`
				ContextLength int    `json:"context_length"`
			} `json:"data"`
		}
		_ = json.Unmarshal(do("GET", "/v1/models", "", "Authorization", "Bearer "+key).Body.Bytes(), &v)
		if len(v.Data) != 1 || v.Data[0].ID != "a:1b" {
			t.Fatalf("list: %+v", v)
		}
		return v.Data[0].ContextLength
	}
	sent := func(want string) {
		t.Helper()
		do("POST", "/v1/chat/completions", `{"model":"a:1b","messages":[]}`, "Authorization", "Bearer "+r.key)
		if !strings.Contains(string(r.sent()), `"model":"`+want+`"`) {
			t.Fatalf("sent %s, want %s", r.sent(), want)
		}
	}
	coder, _, _ := r.st.CreateGrant("opencode")
	if a, c := app(r.key), app(coder); a != 32768 || c != 65536 {
		t.Fatalf("automatic: app %d, coding tool %d", a, c)
	}
	sent("a:1b-te-ctx32768")

	set := func(body string) int { return do("POST", "/admin/models/room", body, "X-Admin-Secret", "s").Code }
	for body, code := range map[string]int{
		`{"model":"a:1b","tokens":5}`: 400, `{"model":"a:1b","tokens":-1}`: 400, `{"model":"no:1b","tokens":16384}`: 404, `{`: 400,
	} {
		if got := set(body); got != code {
			t.Errorf("%s: %d, want %d", body, got, code)
		}
	}
	if code := do("POST", "/admin/models/room", `{"model":"a:1b","tokens":16384}`, "Authorization", "Bearer "+r.key).Code; code == 200 {
		t.Fatal("an app changed the setting")
	}
	if set(`{"model":"a:1b","tokens":16384}`) != 200 || app(r.key) != 16384 || app(coder) != 16384 {
		t.Fatal("the choice didn't hold for every app")
	}
	sent("a:1b-te-ctx16384")
	if b := do("GET", "/admin/models", "", "X-Admin-Secret", "s").Body.String(); !strings.Contains(b, `"chosen":16384`) || !strings.Contains(b, `{"tokens":131072,"fits":false}`) {
		t.Fatalf("admin list: %s", b)
	}
	if set(`{"model":"a:1b","tokens":0}`) != 200 || app(r.key) != 32768 {
		t.Fatal("back to Automatic")
	}

	// Deleting the model takes its choice and its copies with it.
	set(`{"model":"a:1b","tokens":65536}`)
	if code := do("POST", "/admin/models/delete", `{"model":"a:1b"}`, "X-Admin-Secret", "s").Code; code != 200 {
		t.Fatal(code)
	}
	if left, _ := ollama.New(u).Tags(t.Context()); len(left) != 0 {
		t.Fatalf("copies left: %v", left)
	}
	if v, _ := r.st.Setting("model_room:a:1b"); v != "" {
		t.Fatalf("choice left: %q", v)
	}
}

// A coding tool has more room here than this computer's status says, so its
// long question stays.
func TestCodingToolStaysWhereItHasRoom(t *testing.T) {
	f := ollamatest.New(t)
	f.Add(ollamatest.Model{Name: "m:1b", Capabilities: chatCaps, LoadCtx: 4096, Layers: 28, TrainedCtx: 131072})
	u, _ := url.Parse(f.URL())
	m := models.New(ollama.New(u))
	self := st(0, false, nil, "m:1b")
	self.Models[0].Context = 16384
	far := st(0, false, nil, "m:1b")
	far.Models[0].Context = 32768
	live := []pool.MemberStatus{ms("Mid", false, far)}
	for path, want := range map[string]string{"/v1/messages": "local", "/v1/chat/completions": "Mid"} {
		here := server.CodingRoom(m, httptest.NewRequest("POST", path, nil), self, "m:1b")
		if got := server.PickWithRoom("m:1b", 30000, here, live); got[0] != want {
			t.Errorf("%s went to %v, want %s", path, got, want)
		}
	}
	if self.Models[0].Context != 16384 {
		t.Fatal("changed the status it was given")
	}
}

type source = server.Models

// roomy is installed models with room tokens each.
type roomy struct {
	source
	room int
}

func (r roomy) Room(context.Context, string, bool) int { return r.room }
func (r roomy) RoomInfo(context.Context, string) (models.RoomInfo, bool) {
	return models.RoomInfo{Tokens: r.room}, true
}

func withRoomOf(n int) func(*server.Config) {
	return func(cfg *server.Config) { cfg.Models = roomy{cfg.Models, n} }
}

// The one computer with room for a long question fails before answering: the
// model in use answers here, not another one.
func TestLongQuestionStaysWithItsModel(t *testing.T) {
	d := pool.NewFakeDiscovery()
	a := newRouterRigWith(t, d, "Mac mini", withRoomOf(16384), model("mid:4b", 3), model("big:8b", 6))
	b := newRouterRigWith(t, d, "Office PC", withRoomOf(65536), model("mid:4b", 3))
	pairVia(t, a.poolRig, b.poolRig)
	if err := pool.SetModelInUse(a.st, "mid:4b", time.Now()); err != nil {
		t.Fatal(err)
	}
	refresh(t, a)
	b.up.ReplyJSON(503, []byte(`{}`))
	long := `{"model":"default","messages":[{"role":"user","content":"` + strings.Repeat("word ", 16000) + `"}]}`
	if resp := a.ask(t, context.Background(), long); resp.StatusCode != 200 {
		t.Fatal(resp.StatusCode)
	}
	if b.up.Calls() != 1 || a.up.Calls() != 1 || !strings.Contains(string(a.up.Last().Body), `"model":"mid:4b"`) {
		t.Fatalf("calls a=%d b=%d, sent %.60s", a.up.Calls(), b.up.Calls(), a.up.Last().Body)
	}
}

// A coding tool's own routes are answered here, so it is told the room here.
func TestCodingToolIsToldTheRoomHere(t *testing.T) {
	d := pool.NewFakeDiscovery()
	a := newRouterRigWith(t, d, "Mac mini", withRoomOf(16384), model("mid:4b", 3))
	b := newRouterRigWith(t, d, "Office PC", withRoomOf(65536), model("mid:4b", 3))
	pairVia(t, a.poolRig, b.poolRig)
	refresh(t, a)
	coder, _, _ := a.st.CreateGrant("Codex")
	for key, want := range map[string]string{a.key: `"context_length":65536`, coder: `"context_length":16384`} {
		req := httptest.NewRequest("GET", "/v1/models", nil)
		req.Host = "127.0.0.1:47631"
		req.Header.Set("Authorization", "Bearer "+key)
		rec := httptest.NewRecorder()
		a.h.ServeHTTP(rec, req)
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("want %s in %s", want, rec.Body)
		}
	}
}
