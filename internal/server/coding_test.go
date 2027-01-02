package server_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"aigate/internal/ollama/ollamatest"
)

// codingRig is a liveRig with one small-context model and a fallback that
// also records the headers Ollama received.
type codingRig struct {
	*liveRig
	mu     sync.Mutex
	header http.Header
	path   string
}

func newCodingRig(t *testing.T) *codingRig {
	c := &codingRig{liveRig: newLiveRig(t)}
	c.f.Add(ollamatest.Model{Name: "coder:7b", Capabilities: chatCaps, TrainedCtx: 131072, LoadCtx: 4096})
	c.f.Fallback(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		b, _ := io.ReadAll(req.Body)
		c.mu.Lock()
		c.header, c.path = req.Header.Clone(), req.URL.Path
		c.mu.Unlock()
		c.liveRig.mu.Lock()
		c.lastBody = b
		reply, sse := c.reply, c.sse
		c.liveRig.mu.Unlock()
		if sse {
			w.Header().Set("Content-Type", "text/event-stream")
		} else {
			w.Header().Set("Content-Type", "application/json")
		}
		io.WriteString(w, reply)
	}))
	return c
}

func (c *codingRig) call(path, body string, hdr map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", path, strings.NewReader(body))
	req.Host = "127.0.0.1:47631"
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	c.h.ServeHTTP(rec, req)
	return rec
}

func TestClaudeCodeMessages(t *testing.T) {
	c := newCodingRig(t)
	c.sse = true
	c.reply = "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":120,\"output_tokens\":1}}}\n\n" +
		"event: message_delta\ndata: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":42}}\n\n"
	// Claude Code sends its key as x-api-key (or a bearer token), asks for
	// Claude model names, and adds ?beta=true.
	rec := c.call("/v1/messages?beta=true", `{"model":"claude-haiku-4-5","stream":true,"max_tokens":10,"messages":[{"role":"user","content":"hi"}]}`,
		map[string]string{"X-Api-Key": c.key, "Anthropic-Version": "2023-06-01"})
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	c.mu.Lock()
	path, hdr := c.path, c.header
	c.mu.Unlock()
	if path != "/v1/messages" {
		t.Fatalf("upstream path %q", path)
	}
	if hdr.Get("X-Api-Key") != "" || hdr.Get("Authorization") != "" {
		t.Fatal("the app's key reached Ollama")
	}
	if got := string(c.sent()); !strings.Contains(got, `"model":"coder:7b-te-ctx65536"`) {
		t.Fatalf("not mapped to the default model with coding context: %s", got)
	}
	if u, _ := c.st.UsageTotal(c.grant); u.PromptTokens != 120 || u.CompletionTokens != 42 {
		t.Fatalf("usage %+v", u)
	}
}

func TestCodexResponses(t *testing.T) {
	c := newCodingRig(t)
	c.reply = `{"object":"response","usage":{"input_tokens":30,"output_tokens":5}}`
	rec := c.call("/v1/responses", `{"model":"coder:7b","input":"hi"}`, map[string]string{"Authorization": "Bearer " + c.key})
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	if got := string(c.sent()); got != `{"model":"coder:7b-te-ctx65536","input":"hi"}` {
		t.Fatalf("upstream got %s", got)
	}
	if u, _ := c.st.UsageTotal(c.grant); u.PromptTokens != 30 || u.CompletionTokens != 5 {
		t.Fatalf("usage %+v", u)
	}
}

func TestAgentRoutesNeedAKey(t *testing.T) {
	c := newCodingRig(t)
	for _, p := range []string{"/v1/messages", "/v1/responses", "/v1/messages/count_tokens"} {
		if rec := c.call(p, `{"model":"coder:7b"}`, map[string]string{"X-Api-Key": "sk-local-wrong"}); rec.Code != 401 {
			t.Fatalf("%s: %d", p, rec.Code)
		}
	}
	if c.sent() != nil {
		t.Fatal("a request without a valid key reached Ollama")
	}
}

func TestCountTokensEstimates(t *testing.T) {
	c := newCodingRig(t)
	body := `{"model":"claude-x","system":"` + strings.Repeat("a", 400) + `","messages":[{"role":"user","content":"hi"}]}`
	rec := c.call("/v1/messages/count_tokens", body, map[string]string{"X-Api-Key": c.key})
	var out struct {
		InputTokens int `json:"input_tokens"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if rec.Code != 200 || out.InputTokens < 100 || out.InputTokens > 130 {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
}

func TestCodingToolGetsCodingContextOnChat(t *testing.T) {
	c := newCodingRig(t)
	for _, name := range []string{"opencode", "OpenCode", "claude code"} {
		key, _, _ := c.st.CreateGrant(name)
		c.call("/v1/chat/completions", `{"model":"coder:7b","messages":[]}`, map[string]string{"Authorization": "Bearer " + key})
		if got := string(c.sent()); !strings.Contains(got, "te-ctx65536") {
			t.Fatalf("%s: %s", name, got)
		}
	}
	c.call("/v1/chat/completions", `{"model":"coder:7b","messages":[]}`, map[string]string{"Authorization": "Bearer " + c.key})
	if got := string(c.sent()); !strings.Contains(got, "te-ctx16384") {
		t.Fatalf("Ledger: %s", got)
	}
}
