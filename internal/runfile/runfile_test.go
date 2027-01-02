package runfile_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"aigate/internal/runfile"
)

func TestWriteAndRemove(t *testing.T) {
	dir := t.TempDir()
	if err := runfile.Write(dir, 47631, "0.1.0"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "gateway.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Port    int    `json:"port"`
		PID     int    `json:"pid"`
		Version string `json:"version"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	if v.Port != 47631 || v.PID != os.Getpid() || v.Version != "0.1.0" {
		t.Fatalf("%+v", v)
	}
	if st, _ := os.Stat(path); runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode().Perm())
	}
	if err := runfile.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("gateway.json was not removed")
	}
	if err := runfile.Remove(dir); err != nil {
		t.Fatalf("removing twice should be harmless: %v", err)
	}
}

func TestOverwritesStaleFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "gateway.json")
	os.WriteFile(path, []byte(`{"port":1,"pid":999999,"version":"old"}`), 0o644)
	if err := runfile.Write(dir, 47631, "0.1.0"); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	var v struct{ Port, PID int }
	json.Unmarshal(raw, &v)
	if v.Port != 47631 || v.PID != os.Getpid() {
		t.Fatalf("stale file kept: %s", raw)
	}
	if st, _ := os.Stat(path); runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode().Perm())
	}
}

func TestRefusesFileOfLiveProcess(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "gateway.json")
	other := os.Getppid() // the test runner's parent: alive, and not us
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	os.WriteFile(path, []byte(fmt.Sprintf(`{"port":%d,"pid":%d,"version":"0.1.0"}`, ln.Addr().(*net.TCPAddr).Port, other)), 0o600)
	err = runfile.Write(dir, 47631, "0.1.0")
	var inUse *runfile.InUseError
	if !errors.As(err, &inUse) || inUse.PID != other {
		t.Fatalf("got %v", err)
	}
	if raw, _ := os.ReadFile(path); !strings.Contains(string(raw), fmt.Sprint(other)) {
		t.Fatal("the other gateway's file was replaced")
	}
}

func TestSecret(t *testing.T) {
	dir := t.TempDir()
	a, err := runfile.WriteSecret(dir)
	if err != nil || len(a) < 40 {
		t.Fatalf("%q %v", a, err)
	}
	if st, _ := os.Stat(filepath.Join(dir, runfile.SecretFile)); runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode().Perm())
	}
	if got, _ := runfile.ReadSecret(dir); got != a {
		t.Fatal("read back differs")
	}
	if b, _ := runfile.WriteSecret(dir); b == a {
		t.Fatal("a new run must get a new secret")
	}
	runfile.RemoveSecret(dir)
	if _, err := runfile.ReadSecret(dir); err == nil {
		t.Fatal("secret not removed")
	}
}

// A gateway that was ended can't clear its own file.
func TestRemoveStopped(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	ended := cmd.Process.Pid
	for _, c := range []struct {
		name     string
		file     int
		stopped  int
		left, ok bool
	}{
		{"its own file", ended, ended, false, true},
		{"a newer gateway's file", os.Getpid(), ended, true, true},
		{"still running", os.Getpid(), os.Getpid(), true, false},
	} {
		dir := t.TempDir()
		path := filepath.Join(dir, "gateway.json")
		if err := os.WriteFile(path, []byte(fmt.Sprintf(`{"port":47631,"pid":%d}`, c.file)), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := runfile.RemoveStopped(dir, c.stopped); (err == nil) != c.ok {
			t.Fatalf("%s: %v", c.name, err)
		}
		if _, err := os.Stat(path); (err == nil) != c.left {
			t.Fatalf("%s: file left: %v", c.name, err == nil)
		}
	}
	if err := runfile.RemoveStopped(t.TempDir(), ended); err != nil {
		t.Fatalf("no file: %v", err)
	}
}
