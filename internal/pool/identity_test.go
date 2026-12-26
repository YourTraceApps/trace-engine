package pool

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func require(t *testing.T, ok bool, v any) {
	t.Helper()
	if !ok {
		t.Fatalf("%v", v)
	}
}

func TestIdentityPersists(t *testing.T) {
	dir := t.TempDir()
	a, err := LoadOrCreateIdentity(dir)
	require(t, err == nil, err)
	b, err := LoadOrCreateIdentity(dir)
	require(t, err == nil, err)
	if a.Fingerprint != b.Fingerprint {
		t.Fatal("identity changed between loads")
	}
	if len(a.ID) != 16 {
		t.Fatalf("ID %q", a.ID)
	}
	if a.Fingerprint != Fingerprint(a.DER) || a.ID != a.Fingerprint[:16] {
		t.Fatal("fingerprint/ID not derived from DER")
	}
	fi, err := os.Stat(filepath.Join(dir, "pool-key.pem"))
	require(t, err == nil, err)
	if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Fatalf("key mode %v", fi.Mode().Perm())
	}
}

func TestComputerNameNotEmpty(t *testing.T) {
	if n := ComputerName(); n == "" || len(n) > 64 {
		t.Fatalf("name %q", n)
	}
}
