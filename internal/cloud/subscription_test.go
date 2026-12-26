package cloud

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// fakeTool puts an executable named name in a new folder searched instead
// of the real PATH.
func fakeTool(t *testing.T, name, script string) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in tool is a shell script")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	old := searchPath
	searchPath = func() string { return dir + ":/usr/bin:/bin" }
	t.Cleanup(func() { searchPath = old })
}

func TestClaudeCodeAnswersLikeAModel(t *testing.T) {
	out := filepath.Join(t.TempDir(), "seen")
	// Records its arguments, stdin and environment, then answers in Claude
	// Code's JSON shape.
	fakeTool(t, "claude", `{ printf 'ARGS:%s\n' "$*"; printf 'KEY:%s\n' "$ANTHROPIC_API_KEY"; printf 'URL:%s\n' "$ANTHROPIC_BASE_URL"; printf 'DIR:%s\n' "$(pwd)"; printf 'STDIN:'; cat; } > `+out+`
printf '{"type":"result","is_error":false,"result":"Hello [PERSON_1].","usage":{"input_tokens":3,"cache_read_input_tokens":10,"output_tokens":7}}'
`)
	t.Setenv("ANTHROPIC_API_KEY", "someone-elses-key")
	t.Setenv("ANTHROPIC_BASE_URL", "http://127.0.0.1:47631")
	s := New(t.TempDir())
	p, err := Prepare(context.Background(), []byte(`{"model":"cloud/sonnet","messages":[
		{"role":"system","content":"Be brief."},
		{"role":"user","content":"Write to Margaret at m@x.co"},
		{"role":"assistant","content":"Sure, what about?"},
		{"role":"user","content":"Her invoice"}]}`), "sonnet", nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := s.Forward(context.Background(), Account{ID: ClaudeCode, Provider: ClaudeCode}, p.Body)
	if err != nil {
		t.Fatal(err)
	}
	seen, _ := os.ReadFile(out)
	got := string(seen)
	for _, want := range []string{"--tools  --strict-mcp-config", "--setting-sources project", "--no-session-persistence",
		"--model sonnet", "Be brief.", "KEY:\n", "URL:\n", "User: Write to Margaret at [EMAIL_1]", "Assistant: Sure", "User: Her invoice"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in what the tool saw:\n%s", want, got)
		}
	}
	if strings.Contains(got, "m@x.co") {
		t.Fatal("the email reached the tool")
	}
	if !strings.Contains(got, "DIR:"+os.TempDir()) && !strings.Contains(got, "trace-engine-ask-") {
		t.Fatalf("not run in an empty folder: %s", got)
	}
	fin, _ := p.Finish(raw)
	var r struct {
		Choices []struct{ Message struct{ Content string } }
		Usage   struct{ PromptTokens, CompletionTokens int64 } `json:"usage"`
	}
	_ = json.Unmarshal(fin, &r)
	if len(r.Choices) != 1 || r.Choices[0].Message.Content != "Hello [PERSON_1]." {
		t.Fatalf("reply: %s", fin)
	}
	if !strings.Contains(string(raw), `"prompt_tokens":13`) || !strings.Contains(string(raw), `"completion_tokens":7`) {
		t.Fatalf("usage: %s", raw)
	}
}

func TestCodexAnswersLikeAModel(t *testing.T) {
	fakeTool(t, "codex", `cat > /dev/null
echo '{"type":"thread.started"}'
echo '{"type":"item.completed","item":{"type":"agent_message","text":"Done."}}'
echo '{"type":"turn.completed","usage":{"input_tokens":20,"output_tokens":2}}'
`)
	s := New(t.TempDir())
	raw, err := s.Forward(context.Background(), Account{ID: Codex, Provider: Codex},
		[]byte(`{"model":"default","messages":[{"role":"user","content":"hi"}]}`))
	if err != nil || !strings.Contains(string(raw), `"content":"Done."`) {
		t.Fatalf("%s %v", raw, err)
	}
}

func TestSubscriptionErrorsInPlainWords(t *testing.T) {
	fakeTool(t, "claude", `echo '{"loggedIn": false}'`)
	s := New(t.TempDir())
	if err := s.CheckSubscription(context.Background(), ClaudeCode); err == nil || !strings.Contains(err.Error(), "isn't signed in") {
		t.Fatalf("got %v", err)
	}
	if err := s.CheckSubscription(context.Background(), Codex); err == nil || !strings.Contains(err.Error(), "isn't installed") {
		t.Fatalf("got %v", err)
	}
	fakeTool(t, "claude", `echo '{"loggedIn": true}'`)
	if err := s.CheckSubscription(context.Background(), ClaudeCode); err != nil {
		t.Fatal(err)
	}
	if !(Settings{Enabled: true, Accounts: []Account{{ID: ClaudeCode, Provider: ClaudeCode, Models: []string{"sonnet"}}}}).Ready() {
		t.Fatal("a subscription needs no address or key")
	}
}
