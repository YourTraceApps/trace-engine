package server_test

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"aigate/internal/llamacpp"
	"aigate/internal/server"
)

// script writes a stand-in program that records its arguments and the key
// it was given to dir/<name>.out, says something to its log, and waits.
func script(t *testing.T, dir, name string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	body := "#!/bin/sh\necho \"args=$*\" > \"$0.out\"\necho \"key=$LLAMA_API_KEY\" >> \"$0.out\"\necho started\nexec sleep 30\n"
	if err := os.WriteFile(p, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	return p
}

// The real runner gives the model server a fresh key in its environment,
// never on its command line or in its log, records the helpers it starts
// and forgets them when they stop.
func TestLlamaRunnerKeyAndHelpers(t *testing.T) {
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("no /bin/sh")
	}
	bin, state := t.TempDir(), t.TempDir()
	paths := llamacpp.Paths{Server: script(t, bin, "llama-server"), Worker: script(t, bin, "ggml-rpc-server")}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	run := server.NewLlamaRunner(ctx, paths, state)

	port, err := run.StartServer(llamacpp.ServerOpts{Model: "/m", RPC: []string{"127.0.0.1:5"}, Split: []float64{0.5, 0.5}})
	if err != nil || port == 0 {
		t.Fatal(port, err)
	}
	key := run.Key()
	if len(key) != 64 {
		t.Fatalf("key %q", key)
	}
	var out string
	waitFor(t, 5*time.Second, "the server starts", func() bool {
		b, _ := os.ReadFile(paths.Server + ".out")
		out = string(b)
		return strings.Contains(out, "key=")
	})
	if !strings.Contains(out, "key="+key) {
		t.Fatalf("key not in the environment: %q", out)
	}
	args := strings.SplitN(out, "\n", 2)[0]
	if strings.Contains(args, key) || !strings.Contains(args, "--port "+strconv.Itoa(port)) ||
		!strings.Contains(args, "--host 127.0.0.1") || !strings.Contains(args, "--cors-origins localhost") {
		t.Fatalf("args %q", args)
	}
	if run.Exited() || run.Healthy() {
		t.Fatal("exited, or healthy without answering")
	}
	if err := run.StartWorker(50999); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 5*time.Second, "the worker starts", func() bool {
		b, _ := os.ReadFile(paths.Worker + ".out")
		return strings.Contains(string(b), "args=-H 127.0.0.1 -p 50999 -c")
	})
	pids, _ := os.ReadFile(filepath.Join(state, "llamacpp", "helpers.pid"))
	if len(strings.Fields(string(pids))) != 2 {
		t.Fatalf("pids %q", pids)
	}
	logs, _ := os.ReadFile(filepath.Join(state, "llamacpp", "logs", "server.log"))
	if !strings.Contains(string(logs), "started") || strings.Contains(string(logs), key) {
		t.Fatalf("server log %q", logs)
	}

	run.StopServer()
	run.StopWorker()
	if !run.Exited() || run.Key() != "" {
		t.Fatal("server still there")
	}
	pids, _ = os.ReadFile(filepath.Join(state, "llamacpp", "helpers.pid"))
	if strings.TrimSpace(string(pids)) != "" {
		t.Fatalf("pids kept %q", pids)
	}
	// A new start gets a new key.
	if _, err := run.StartServer(llamacpp.ServerOpts{Model: "/m"}); err != nil {
		t.Fatal(err)
	}
	if run.Key() == key || run.Key() == "" {
		t.Fatal("key reused")
	}
	run.StopServer()
}
