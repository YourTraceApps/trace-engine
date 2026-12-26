package gatewaycmd

import (
	"bytes"
	"strings"
	"testing"
)

// --memory-gb is a testing flag: refused unless TRACE_TEST_FLAGS=1, before
// anything is opened or written.
func TestMemoryFlagNeedsTestEnv(t *testing.T) {
	t.Setenv(testFlagsEnv, "")
	var out bytes.Buffer
	if code := Run([]string{"--memory-gb", "1.2", "--state-dir", t.TempDir()}, &out); code == 0 {
		t.Fatal("ran with --memory-gb and no " + testFlagsEnv)
	}
	if !strings.Contains(out.String(), "--memory-gb is for tests only; set TRACE_TEST_FLAGS=1") {
		t.Fatalf("message: %q", out.String())
	}

	// With the variable set, the value is still checked.
	t.Setenv(testFlagsEnv, "1")
	out.Reset()
	if code := Run([]string{"--memory-gb", "-1", "--state-dir", t.TempDir()}, &out); code == 0 ||
		!strings.Contains(out.String(), "not a usable size") {
		t.Fatalf("negative memory: code %d, %q", code, out.String())
	}
}
