package cloud

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

// Subscriptions: answering through the Claude Code or Codex on this
// computer, signed in to the person's own Claude or ChatGPT plan, for people
// who have a plan but no API key. Each question runs the tool once, with no
// tools of its own, none of the person's plugins, hooks or settings, in an
// empty folder, and nothing saved to its history. It goes online like any
// other service, so Cloak scrubs it and the person approves it first.
//
// A personal plan is for its owner: these must never answer for other
// people's computers (pooling) or be shared beyond this computer.
const (
	ClaudeCode = "claude-code"
	Codex      = "codex"
)

// IsSubscription reports whether provider answers through a signed-in tool.
func IsSubscription(provider string) bool { return provider == ClaudeCode || provider == Codex }

// SubscriptionModels are the models a subscription offers, best default first.
func SubscriptionModels(provider string) []string {
	if provider == ClaudeCode {
		return []string{"sonnet", "opus", "fable"} // Claude Code's aliases for the latest of each
	}
	return []string{"default"} // whatever the person's Codex uses
}

// subTimeout bounds one answer.
const subTimeout = 5 * time.Minute

const instructions = "You are a helpful assistant answering through Trace Engine. Answer the user directly. " +
	"Text like [PERSON_1] or [EMAIL_2] stands in for private details: keep it exactly as written."

var commandOf = map[string]string{ClaudeCode: "claude", Codex: "codex"}

var (
	pathMu    sync.Mutex
	loginPath string
	// searchPath is where the tools are looked for; tests replace it.
	searchPath = userPath
)

// userPath is the PATH a Terminal window would have, plus the usual install
// folders: apps opened from the Dock get a short PATH, without ~/.local/bin,
// Homebrew or nvm. A failed read is tried again next time.
func userPath() string {
	pathMu.Lock()
	defer pathMu.Unlock()
	if loginPath == "" && runtime.GOOS == "windows" {
		loginPath = os.Getenv("PATH")
	}
	if loginPath == "" {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		shell := os.Getenv("SHELL")
		if shell == "" {
			shell = "/bin/zsh"
		}
		if out, err := exec.CommandContext(ctx, shell, "-lic", `printf '\n__TE__%s__TE__\n' "$PATH"`).Output(); err == nil {
			if _, rest, ok := strings.Cut(string(out), "__TE__"); ok {
				loginPath, _, _ = strings.Cut(rest, "__TE__")
			}
		}
	}
	home, _ := os.UserHomeDir()
	extra := []string{filepath.Join(home, ".local", "bin"), filepath.Join(home, ".claude", "local"),
		filepath.Join(home, ".bun", "bin"), filepath.Join(home, ".volta", "bin"), filepath.Join(home, ".npm-global", "bin")}
	nvm, _ := filepath.Glob(filepath.Join(home, ".nvm", "versions", "node", "*", "bin"))
	sort.Sort(sort.Reverse(sort.StringSlice(nvm)))
	extra = append(append(extra, nvm...), "/opt/homebrew/bin", "/usr/local/bin", "/usr/bin", "/bin")
	sep := string(os.PathListSeparator)
	return strings.Trim(loginPath+sep+strings.Join(extra, sep), sep)
}

// findTool returns where provider's tool is installed, or "".
func findTool(provider string) string {
	name := commandOf[provider]
	if name == "" {
		return ""
	}
	// On Windows a program is known by its ending, not by a permission.
	windows := runtime.GOOS == "windows"
	if windows {
		name += ".exe"
	}
	for _, dir := range filepath.SplitList(searchPath()) {
		p := filepath.Join(dir, name)
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() && (windows || fi.Mode()&0o111 != 0) {
			return p
		}
	}
	return ""
}

// toolEnv is this process's environment without anything that would send
// the tool to another account or service, with the person's PATH.
func toolEnv(bin string) []string {
	drop := map[string]bool{"PATH": true, "CLAUDECODE": true, "CLAUDE_CODE_ENTRYPOINT": true, "CLAUDE_CONFIG_DIR": true,
		"ANTHROPIC_API_KEY": true, "ANTHROPIC_AUTH_TOKEN": true, "ANTHROPIC_BASE_URL": true, "ANTHROPIC_MODEL": true,
		"OPENAI_API_KEY": true, "OPENAI_BASE_URL": true, "CODEX_HOME": true}
	var out []string
	for _, kv := range os.Environ() {
		if k, _, _ := strings.Cut(kv, "="); !drop[strings.ToUpper(k)] {
			out = append(out, kv)
		}
	}
	return append(out, "PATH="+filepath.Dir(bin)+string(os.PathListSeparator)+searchPath())
}

// CheckSubscription says whether the tool is installed and signed in, in
// words to show if not.
func (s *Service) CheckSubscription(ctx context.Context, provider string) error {
	bin := findTool(provider)
	name := map[string]string{ClaudeCode: "Claude Code", Codex: "Codex"}[provider]
	if bin == "" {
		return &UpstreamError{Message: name + " isn't installed on this computer. Install it, sign in, then try again."}
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var cmd *exec.Cmd
	if provider == ClaudeCode {
		cmd = exec.CommandContext(ctx, bin, "auth", "status", "--json")
	} else {
		cmd = exec.CommandContext(ctx, bin, "login", "status")
	}
	cmd.Env = toolEnv(bin)
	out, err := cmd.CombinedOutput()
	signedIn := false
	if provider == ClaudeCode {
		var st struct {
			LoggedIn bool `json:"loggedIn"`
		}
		signedIn = json.Unmarshal(out, &st) == nil && st.LoggedIn
	} else {
		signedIn = err == nil && strings.Contains(string(out), "Logged in")
	}
	if !signedIn {
		return &UpstreamError{Message: name + " isn't signed in. Open Terminal, run " + commandOf[provider] + " and sign in, then try again."}
	}
	return nil
}

// askSubscription answers a prepared chat request (already scrubbed)
// through the tool, and returns a chat completion like an online service's.
func (s *Service) askSubscription(ctx context.Context, provider string, body []byte) ([]byte, error) {
	bin := findTool(provider)
	if bin == "" {
		return nil, &UpstreamError{Message: "The tool for this subscription isn't installed any more."}
	}
	var req struct {
		Model    string `json:"model"`
		Messages []struct {
			Role    string `json:"role"`
			Content any    `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return nil, err
	}
	var system []string
	var turns []string
	last := ""
	for _, m := range req.Messages {
		text := contentText(m.Content)
		switch m.Role {
		case "system", "developer":
			system = append(system, text)
		case "assistant":
			turns = append(turns, "Assistant: "+text)
		default:
			turns = append(turns, "User: "+text)
			last = text
		}
	}
	prompt := last
	if len(turns) > 1 {
		prompt = "The conversation so far:\n\n" + strings.Join(turns, "\n\n") + "\n\nReply to the last user message."
	}
	sys := strings.TrimSpace(instructions + "\n\n" + strings.Join(system, "\n\n"))

	dir, err := os.MkdirTemp("", "trace-engine-ask-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithTimeout(ctx, subTimeout)
	defer cancel()

	var cmd *exec.Cmd
	if provider == ClaudeCode {
		args := []string{"-p", "--output-format", "json", "--tools", "", "--strict-mcp-config",
			"--setting-sources", "project", "--no-session-persistence", "--system-prompt", sys}
		if req.Model != "" && req.Model != "default" {
			args = append(args, "--model", req.Model)
		}
		cmd = exec.CommandContext(ctx, bin, args...)
	} else {
		args := []string{"exec", "--json", "--skip-git-repo-check", "--ephemeral", "--ignore-user-config", "--ignore-rules",
			"--sandbox", "read-only", "-c", "developer_instructions=" + tomlString(sys+" Do not run commands.")}
		if req.Model != "" && req.Model != "default" {
			args = append(args, "--model", req.Model)
		}
		cmd = exec.CommandContext(ctx, bin, append(args, "-")...)
	}
	cmd.Dir = dir
	cmd.Env = toolEnv(bin)
	cmd.Stdin = strings.NewReader(prompt) // stdin, so long documents fit
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	runErr := cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		return nil, &UpstreamError{Message: "No answer within 5 minutes."}
	}
	var answer string
	var in, out int64
	if provider == ClaudeCode {
		var r struct {
			Result  string `json:"result"`
			IsError bool   `json:"is_error"`
			Usage   struct {
				InputTokens  int64 `json:"input_tokens"`
				CacheRead    int64 `json:"cache_read_input_tokens"`
				CacheCreate  int64 `json:"cache_creation_input_tokens"`
				OutputTokens int64 `json:"output_tokens"`
			} `json:"usage"`
		}
		if json.Unmarshal(stdout.Bytes(), &r) != nil {
			return nil, &UpstreamError{Message: "Claude Code didn't answer: " + firstLine(stderr.String(), runErr)}
		}
		if r.IsError {
			return nil, &UpstreamError{Message: "Claude Code said: " + r.Result}
		}
		answer, in, out = r.Result, r.Usage.InputTokens+r.Usage.CacheRead+r.Usage.CacheCreate, r.Usage.OutputTokens
	} else {
		for _, line := range bytes.Split(stdout.Bytes(), []byte("\n")) {
			var e struct {
				Type    string `json:"type"`
				Message string `json:"message"`
				Item    struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"item"`
				Usage struct {
					InputTokens  int64 `json:"input_tokens"`
					OutputTokens int64 `json:"output_tokens"`
				} `json:"usage"`
				Error struct {
					Message string `json:"message"`
				} `json:"error"`
			}
			if json.Unmarshal(line, &e) != nil {
				continue
			}
			switch {
			case e.Type == "item.completed" && e.Item.Type == "agent_message":
				answer = e.Item.Text
			case e.Type == "turn.completed":
				in, out = e.Usage.InputTokens, e.Usage.OutputTokens
			case e.Type == "turn.failed":
				return nil, &UpstreamError{Message: "Codex said: " + e.Error.Message}
			}
		}
		if answer == "" {
			return nil, &UpstreamError{Message: "Codex didn't answer: " + firstLine(stderr.String(), runErr)}
		}
	}
	return json.Marshal(map[string]any{
		"id": fmt.Sprintf("sub-%d", time.Now().UnixNano()), "object": "chat.completion", "created": time.Now().Unix(), "model": req.Model,
		"choices": []any{map[string]any{"index": 0, "finish_reason": "stop",
			"message": map[string]any{"role": "assistant", "content": answer}}},
		"usage": map[string]int64{"prompt_tokens": in, "completion_tokens": out, "total_tokens": in + out},
	})
}

// contentText is a message's text, from a string or a list of text parts.
func contentText(c any) string {
	switch v := c.(type) {
	case string:
		return v
	case []any:
		var parts []string
		for _, p := range v {
			if m, ok := p.(map[string]any); ok {
				if t, ok := m["text"].(string); ok {
					parts = append(parts, t)
				}
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

func tomlString(s string) string {
	b, _ := json.Marshal(s) // a JSON string is a valid TOML basic string
	return string(b)
}

func firstLine(s string, err error) string {
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "Reading additional input") {
			return l
		}
	}
	if err != nil {
		return err.Error()
	}
	return "no reply"
}
