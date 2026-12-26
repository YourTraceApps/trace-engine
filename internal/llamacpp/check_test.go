package llamacpp

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// standIn writes a shell script named like the programs that runs body.
func standIn(t *testing.T, body string) Paths {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell stand-ins")
	}
	dir := t.TempDir()
	p := Paths{Worker: filepath.Join(dir, workerName), Server: filepath.Join(dir, serverName)}
	for _, f := range []string{p.Worker, p.Server} {
		if err := os.WriteFile(f, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return p
}

// Programs that are there but do not run here (a missing library, say)
// are not used.
func TestCheckRefusesProgramThatFails(t *testing.T) {
	if err := check(standIn(t, "exit 1"), goarch); err == nil {
		t.Fatal("a program that exits 1 passed")
	}
	if err := check(standIn(t, "exit 0"), goarch); err != nil {
		t.Fatalf("a program that runs: %v", err)
	}
}

func TestCheckTimesOut(t *testing.T) {
	old := checkTimeout
	checkTimeout = 200 * time.Millisecond
	t.Cleanup(func() { checkTimeout = old })
	start := time.Now()
	if err := check(standIn(t, "exec sleep 30"), goarch); err == nil {
		t.Fatal("a program that never ends passed")
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("waited %v", d)
	}
}

// A program built for another chip is not used, even where it would run
// through translation.
func TestCheckRefusesOtherChip(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := archOK(exe, runtime.GOARCH); err != nil {
		t.Fatalf("this program: %v", err)
	}
	other := "s390x"
	if err := archOK(exe, other); err == nil || !strings.Contains(err.Error(), other) {
		t.Fatalf("another chip: %v", err)
	}
}

// The check runs once per set of programs.
func TestUsableChecksOnce(t *testing.T) {
	count := filepath.Join(t.TempDir(), "count")
	p := standIn(t, "echo x >> '"+count+"'; exit 0")
	for i := 0; i < 3; i++ {
		if err := Usable(p); err != nil {
			t.Fatal(err)
		}
	}
	b, _ := os.ReadFile(count)
	if n := strings.Count(string(b), "x"); n != 1 {
		t.Fatalf("ran %d times", n)
	}
}

// Only the programs at the expected places count as helpers: one with the
// same name elsewhere is left alone.
func TestIsHelperByFullPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	here, elsewhere := t.TempDir(), t.TempDir()
	bin := filepath.Join(here, serverName)
	if err := os.WriteFile(bin, src, 0o755); err != nil {
		t.Fatal(err)
	}
	// This test program, under the helper's name, waiting (TestHelperWaits).
	cmd, err := Start(t.Context(), bin, []string{"-test.run=^TestHelperWaits$"}, filepath.Join(t.TempDir(), "s.log"), "LLAMACPP_TEST_WAIT=1")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); <-Exited(cmd) })
	time.Sleep(100 * time.Millisecond)
	pid := cmd.Process.Pid
	if isHelper(pid, []string{filepath.Join(elsewhere, serverName)}) {
		t.Fatal("a program of the same name elsewhere taken for a helper")
	}
	if !isHelper(pid, []string{bin}) {
		t.Fatal("the helper itself not found")
	}
}

// The places KillStale accepts: the shipped copy and the Windows CUDA copy.
func TestHelperPaths(t *testing.T) {
	got := helperPaths("/app/bin", "/state", "linux")
	want := []string{"/app/bin/llama/" + workerName, "/app/bin/llama/" + serverName}
	if filepath.ToSlash(strings.Join(got, ",")) != strings.Join(want, ",") {
		t.Fatalf("linux %v", got)
	}
	got = helperPaths("/A/Contents/MacOS", "/state", "darwin")
	if filepath.ToSlash(got[0]) != "/A/Contents/Helpers/llama/"+workerName {
		t.Fatalf("darwin %v", got)
	}
	got = helperPaths(`/app`, "/state", "windows")
	if len(got) != 4 || !strings.HasSuffix(got[2], workerName+".exe") || !strings.Contains(got[2], "cuda") {
		t.Fatalf("windows %v", got)
	}
}

// TestHelperWaits is the stand-in helper TestIsHelperByFullPath runs.
func TestHelperWaits(t *testing.T) {
	if os.Getenv("LLAMACPP_TEST_WAIT") != "1" {
		return
	}
	time.Sleep(30 * time.Second)
}
