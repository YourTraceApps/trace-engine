package cloud

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"aigate/internal/cloak"
)

func TestSettingsSaveAndFileMode(t *testing.T) {
	s := New(t.TempDir())
	if s.Settings().Ready() {
		t.Fatal("ready with no file")
	}
	on, base, key := true, "https://api.example.com/v1/", "k-123"
	models := []string{"big-one, cloud/bigger", "big-one"}
	st, err := s.Save(Update{Enabled: &on, BaseURL: &base, APIKey: &key, Models: &models})
	if err != nil {
		t.Fatal(err)
	}
	if !st.Ready() || len(st.Accounts) != 1 || st.Accounts[0].BaseURL != "https://api.example.com/v1" ||
		strings.Join(st.Accounts[0].Models, ",") != "big-one,bigger" {
		t.Fatalf("got %+v", st)
	}
	fi, err := os.Stat(filepath.Join(s.dir, "cloud.json"))
	if err != nil || runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v err %v", fi.Mode(), err)
	}
	bad := "http://example.com/v1"
	if _, err := s.Save(Update{BaseURL: &bad}); err == nil {
		t.Fatal("accepted plain http to a remote host")
	}
}

func TestAskDecide(t *testing.T) {
	s := New(t.TempDir())
	done := make(chan error, 1)
	go func() { done <- s.Ask(context.Background(), &Send{App: "A", Model: "m"}) }()
	var id string
	for i := 0; i < 100 && id == ""; i++ {
		if p := s.Pending(); len(p) == 1 {
			id = p[0].ID
		}
		time.Sleep(5 * time.Millisecond)
	}
	if id == "" {
		t.Fatal("question never waited")
	}
	if err := s.Decide(id, true); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("send: %v", err)
	}
	if err := s.Decide(id, true); !errors.Is(err, ErrNoSuch) {
		t.Fatalf("second decide: %v", err)
	}

	go func() { done <- s.Ask(context.Background(), &Send{App: "A"}) }()
	for len(s.Pending()) == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	_ = s.Decide(s.Pending()[0].ID, false)
	if err := <-done; !errors.Is(err, ErrDenied) {
		t.Fatalf("deny: %v", err)
	}
}

func TestLogKeepsNewestFirst(t *testing.T) {
	s := New(t.TempDir())
	for i := 0; i < 3; i++ {
		_ = s.Log(LogEntry{App: string(rune('a' + i))})
	}
	r := s.Recent(2)
	if len(r) != 2 || r[0].App != "c" || r[1].App != "b" {
		t.Fatalf("got %+v", r)
	}
}

func TestPrepareScrubsAndFinishRestores(t *testing.T) {
	body := `{"model":"cloud/big","stream":true,"stream_options":{"include_usage":true},"temperature":0.2,
	"messages":[
	  {"role":"system","content":"Be brief."},
	  {"role":"user","content":[{"type":"text","text":"Email Margaret Holt at mh@holt.example about invoice 77"}]},
	  {"role":"assistant","content":null,"tool_calls":[{"id":"c1","type":"function","function":{"name":"lookup","arguments":"{\"who\":\"mh@holt.example\"}"}}]},
	  {"role":"tool","tool_call_id":"c1","content":"Phone +44 20 7946 0958"}
	]}`
	find := func(_ context.Context, text string) ([]cloak.Item, error) {
		if !strings.Contains(text, "Margaret Holt") {
			t.Errorf("finder did not see the text: %q", text)
		}
		return []cloak.Item{{Text: "Margaret Holt", Kind: "PERSON"}}, nil
	}
	p, err := Prepare(context.Background(), []byte(body), "big", find)
	if err != nil {
		t.Fatal(err)
	}
	out := string(p.Body)
	for _, gone := range []string{"Margaret", "mh@holt.example", "7946", "stream_options"} {
		if strings.Contains(out, gone) {
			t.Fatalf("body still has %q: %s", gone, out)
		}
	}
	for _, kept := range []string{`"model":"big"`, `"stream":false`, `"temperature":0.2`, `"name":"lookup"`, `"tool_call_id":"c1"`, "invoice 77"} {
		if !strings.Contains(out, kept) {
			t.Fatalf("body lost %q: %s", kept, out)
		}
	}
	if !p.Stream || !p.NamesChecked || len(p.Preview) != 4 {
		t.Fatalf("prepared: stream %v names %v preview %d", p.Stream, p.NamesChecked, len(p.Preview))
	}

	reply := `{"id":"r1","created":1,"model":"big","choices":[{"index":0,"finish_reason":"stop",
	  "message":{"role":"assistant","content":"Done. I wrote to [PERSON_1] at [EMAIL_1]."}}],
	  "usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`
	fin, err := p.Finish([]byte(reply))
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Model   string `json:"model"`
		Choices []struct {
			Message struct{ Content string } `json:"message"`
		} `json:"choices"`
	}
	_ = json.Unmarshal(fin, &got)
	if got.Model != "cloud/big" || got.Choices[0].Message.Content != "Done. I wrote to Margaret Holt at mh@holt.example." {
		t.Fatalf("finish: %s", fin)
	}

	sse := string(AsStream(fin))
	if !strings.Contains(sse, `"delta":{`) || !strings.Contains(sse, "Margaret Holt") ||
		!strings.Contains(sse, `"completion_tokens":5`) || !strings.HasSuffix(sse, "data: [DONE]\n\n") {
		t.Fatalf("stream: %s", sse)
	}
}

func TestPrepareRefusesImagesAndMarksNamesUnchecked(t *testing.T) {
	img := `{"messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:x"}}]}]}`
	if _, err := Prepare(context.Background(), []byte(img), "m", nil); !errors.Is(err, ErrNeedsText) {
		t.Fatalf("image: %v", err)
	}
	failing := func(context.Context, string) ([]cloak.Item, error) { return nil, errors.New("no model") }
	p, err := Prepare(context.Background(), []byte(`{"messages":[{"role":"user","content":"hi"}]}`), "m", failing)
	if err != nil || p.NamesChecked {
		t.Fatalf("p %+v err %v", p, err)
	}
}

func TestListModelsChecksKeyAndKeepsChatModels(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer good" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		io.WriteString(w, `{"data":[{"id":"zeta-chat"},{"id":"text-embedding-3"},{"id":"alpha-chat"},{"id":"tts-1"},{"id":"whisper-1"}]}`)
	}))
	defer srv.Close()
	s := New(t.TempDir())
	got, err := s.ListModels(context.Background(), srv.URL+"/v1/", " good ")
	if err != nil || strings.Join(got, ",") != "alpha-chat,zeta-chat" {
		t.Fatalf("got %v %v", got, err)
	}
	if _, err := s.ListModels(context.Background(), srv.URL+"/v1", "bad"); err == nil || !strings.Contains(err.Error(), "key didn't work") {
		t.Fatalf("bad key: %v", err)
	}
	if _, err := s.ListModels(context.Background(), "http://example.com/v1", "good"); err == nil {
		t.Fatal("accepted plain http to a remote host")
	}
}

func TestSeveralAccounts(t *testing.T) {
	s := New(t.TempDir())
	on, claude, codex, sonnet, def := true, ClaudeCode, Codex, []string{"sonnet"}, []string{"default"}
	s.Save(Update{Enabled: &on, Provider: &claude, Models: &sonnet})
	st, _ := s.Save(Update{Provider: &codex, Models: &def})
	if len(st.Accounts) != 2 || strings.Join(st.Names(), ",") != "claude-code/sonnet,codex/default" {
		t.Fatalf("accounts %+v names %v", st.Accounts, st.Names())
	}
	if a, m, ok := st.Find("codex/default"); !ok || a.Provider != Codex || m != "default" {
		t.Fatalf("find codex: %+v %q %v", a, m, ok)
	}
	if a, _, ok := st.Find("sonnet"); !ok || a.ID != ClaudeCode {
		t.Fatal("the older bare name no longer finds its account")
	}
	// Changing one account's model leaves the other alone.
	id, opus := ClaudeCode, []string{"opus"}
	st, _ = s.Save(Update{Account: &id, Models: &opus})
	if strings.Join(st.Names(), ",") != "claude-code/opus,codex/default" {
		t.Fatalf("names %v", st.Names())
	}
	rm := Codex
	st, _ = s.Save(Update{Remove: &rm})
	if strings.Join(st.Names(), ",") != "claude-code/opus" {
		t.Fatalf("after remove %v", st.Names())
	}
}

func TestOldSettingsFileCarriesOver(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "cloud.json"), []byte(`{"enabled":true,"provider":"claude-code","base_url":"","models":["sonnet"]}`), 0o600)
	st := New(dir).Settings()
	if !st.Ready() || strings.Join(st.Names(), ",") != "claude-code/sonnet" {
		t.Fatalf("migrated %+v", st)
	}
}
