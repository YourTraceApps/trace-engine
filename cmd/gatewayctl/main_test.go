package main

import (
	"bytes"
	"regexp"
	"strings"
	"testing"
)

func TestKeyLifecycle(t *testing.T) {
	dir := t.TempDir()
	var out, errOut bytes.Buffer
	if code := run([]string{"key", "create", "--name", "spike", "--state-dir", dir}, &out, &errOut); code != 0 {
		t.Fatalf("create: exit %d %s", code, errOut.String())
	}
	key := regexp.MustCompile(`sk-local-[A-Za-z0-9_-]+`).FindString(out.String())
	id := regexp.MustCompile(`g_[0-9a-f]+`).FindString(out.String())
	if key == "" || id == "" {
		t.Fatalf("create output: %q", out.String())
	}

	out.Reset()
	run([]string{"key", "list", "--state-dir", dir}, &out, &errOut)
	if !strings.Contains(out.String(), "spike") || !strings.Contains(out.String(), id) || strings.Contains(out.String(), key) ||
		!strings.Contains(out.String(), "0 requests, 0 tokens in, 0 out") {
		t.Fatalf("list output: %q", out.String())
	}

	out.Reset()
	if code := run([]string{"key", "revoke", "--state-dir", dir, id}, &out, &errOut); code != 0 {
		t.Fatalf("revoke: exit %d %s", code, errOut.String())
	}
	out.Reset()
	run([]string{"key", "list", "--state-dir", dir}, &out, &errOut)
	if !strings.Contains(out.String(), "revoked") {
		t.Fatalf("list after revoke: %q", out.String())
	}

	errOut.Reset()
	if code := run([]string{"key", "revoke", "--state-dir", dir, "g_nope"}, &out, &errOut); code != 1 {
		t.Fatalf("revoking an unknown id should fail, got %d", code)
	}
	if code := run([]string{"bogus"}, &out, &errOut); code != 2 {
		t.Fatalf("unknown command should exit 2, got %d", code)
	}
}
