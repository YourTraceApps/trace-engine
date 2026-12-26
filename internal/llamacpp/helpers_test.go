package llamacpp

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// A computer with no graphics card of its own lends its share through a
// worker of its own: then the split has one entry per --rpc address, in
// --rpc order, and there is no own device at the end.
func TestServerArgsNoLocalDevice(t *testing.T) {
	got, err := ServerArgs(ServerOpts{Model: "/m", Port: 1, RPC: []string{"127.0.0.1:9", "127.0.0.1:2"},
		Split: []float64{0.6, 0.4}, Ctx: 4096, NoLocalDevice: true})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"--host", "127.0.0.1", "--port", "1", "-m", "/m", "--rpc", "127.0.0.1:9,127.0.0.1:2",
		"--tensor-split", "0.6,0.4", "-ngl", "999", "--ctx-size", "4096", "--jinja",
		"--cors-origins", "localhost", "--no-webui"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ServerArgs =\n%q\nwant\n%q", got, want)
	}
}

// Web pages in the person's browser cannot use the model server: only
// same-origin requests, and no built-in chat page.
func TestServerArgsClosedToBrowsers(t *testing.T) {
	args, _ := ServerArgs(ServerOpts{Model: "/m", Port: 1})
	got := strings.Join(args, " ")
	if !strings.Contains(got, "--cors-origins localhost") || !strings.Contains(got, "--no-webui") {
		t.Fatalf("args %s", got)
	}
	if strings.Contains(got, "api-key") {
		t.Fatal("the key must not be on the command line, where other users can read it")
	}
}

func sleeper(t *testing.T, ctx context.Context) (pid int, exited <-chan struct{}) {
	t.Helper()
	if _, err := os.Stat("/bin/sleep"); err != nil {
		t.Skip("no /bin/sleep")
	}
	cmd, err := Start(ctx, "/bin/sleep", []string{"30"}, filepath.Join(t.TempDir(), "s.log"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); <-Exited(cmd) })
	return cmd.Process.Pid, Exited(cmd)
}

// Ending the context Start was given stops the program.
func TestStartStopsWithContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	_, exited := sleeper(t, ctx)
	cancel()
	select {
	case <-exited:
	case <-time.After(5 * time.Second):
		t.Fatal("still running after its context ended")
	}
}

// Helpers left running by a gateway that crashed are stopped at the next
// start; a process with the same number that is not a helper is left alone.
func TestKillStaleHelpers(t *testing.T) {
	state := t.TempDir()
	pid, exited := sleeper(t, context.Background())
	other, otherExited := sleeper(t, context.Background())
	if err := RecordPID(state, pid); err != nil {
		t.Fatal(err)
	}
	RecordPID(state, other)
	RecordPID(state, 999999) // long gone
	killStale(state, func(p int) bool { return p == pid })
	select {
	case <-exited:
	case <-time.After(5 * time.Second):
		t.Fatal("stale helper still running")
	}
	select {
	case <-otherExited:
		t.Fatal("a process that is not a helper was stopped")
	case <-time.After(100 * time.Millisecond):
	}
	if b, _ := os.ReadFile(pidFile(state)); len(strings.TrimSpace(string(b))) != 0 {
		t.Fatalf("pid file kept: %q", b)
	}
}

// The real check: "sleep" is not one of the helpers.
func TestIsHelperNotSleep(t *testing.T) {
	pid, _ := sleeper(t, context.Background())
	if isHelper(pid, helperPaths("/bin", t.TempDir(), goos)) {
		t.Fatal("sleep taken for a helper")
	}
}

func TestForgetPID(t *testing.T) {
	state := t.TempDir()
	RecordPID(state, 10)
	RecordPID(state, 11)
	ForgetPID(state, 10)
	b, _ := os.ReadFile(pidFile(state))
	if strings.TrimSpace(string(b)) != "11" {
		t.Fatalf("pids %q", b)
	}
}

// A helper's log over the cap is emptied, at start and when checked.
func TestCapLog(t *testing.T) {
	p := filepath.Join(t.TempDir(), "w.log")
	os.WriteFile(p, make([]byte, 2048), 0o600)
	CapLog(p, 4096)
	if st, _ := os.Stat(p); st.Size() != 2048 {
		t.Fatal("log under the cap was changed")
	}
	CapLog(p, 1024)
	if st, _ := os.Stat(p); st.Size() != 0 {
		t.Fatalf("log over the cap kept %d bytes", st.Size())
	}
}

// The worker's cache of model parts is kept under its cap by deleting the
// oldest files first.
func TestTrimCache(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cache")
	rpc := filepath.Join(dir, "rpc")
	os.MkdirAll(rpc, 0o700)
	now := time.Now()
	for i, name := range []string{"old", "mid", "new"} {
		p := filepath.Join(rpc, name)
		os.WriteFile(p, make([]byte, 100), 0o600)
		at := now.Add(time.Duration(i-3) * time.Hour)
		os.Chtimes(p, at, at)
	}
	TrimCache(dir, 250)
	for name, want := range map[string]bool{"old": false, "mid": true, "new": true} {
		if _, err := os.Stat(filepath.Join(rpc, name)); (err == nil) != want {
			t.Fatalf("%s kept = %v, want %v", name, err == nil, want)
		}
	}
	TrimCache(dir, 1000) // under the cap: nothing goes
	if _, err := os.Stat(filepath.Join(rpc, "mid")); err != nil {
		t.Fatal("trimmed under the cap")
	}
}

func TestCacheCap(t *testing.T) {
	if got := CacheCap(10e9); got != 20e9 {
		t.Fatalf("2x a 10 GB model = %d", got)
	}
	if got := CacheCap(80e9); got != MaxCacheBytes {
		t.Fatalf("2x an 80 GB model = %d, want the fixed cap", got)
	}
}
