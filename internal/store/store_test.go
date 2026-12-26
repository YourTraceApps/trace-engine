package store_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"aigate/internal/store"
)

func open(t *testing.T) (*store.Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "state.db")
	s, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, path
}

func TestCreateAndLookup(t *testing.T) {
	s, _ := open(t)
	key, g, err := s.CreateGrant("Ledger")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(key, "sk-local-") || len(key) < 50 {
		t.Fatalf("key %q", key)
	}
	got, err := s.Lookup(key)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != g.ID || got.AppName != "Ledger" || got.Revoked || got.ID == "" {
		t.Fatalf("%+v", got)
	}
	key2, g2, _ := s.CreateGrant("Ledger")
	if key2 == key || g2.ID == g.ID {
		t.Fatal("keys and IDs must be unique")
	}
}

func TestKeyNotStoredInClear(t *testing.T) {
	s, path := open(t)
	key, _, _ := s.CreateGrant("Ledger")
	s.Close()
	secret := strings.TrimPrefix(key, "sk-local-")
	for _, f := range []string{path, path + "-wal", path + "-shm"} {
		raw, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		if bytes.Contains(raw, []byte(secret)) {
			t.Fatalf("the key is stored in clear in %s", filepath.Base(f))
		}
	}
}

func TestRevokeTakesEffect(t *testing.T) {
	s, _ := open(t)
	key, g, _ := s.CreateGrant("Ledger")
	if err := s.Revoke(g.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Lookup(key); !errors.Is(err, store.ErrRevoked) {
		t.Fatalf("want ErrRevoked, got %v", err)
	}
	list, _ := s.List()
	if len(list) != 1 || !list[0].Revoked {
		t.Fatalf("%+v", list)
	}
	if err := s.Revoke("no-such-id"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("revoking an unknown id: %v", err)
	}
}

func TestUnknownKey(t *testing.T) {
	s, _ := open(t)
	for _, k := range []string{"sk-local-nope", ""} {
		if _, err := s.Lookup(k); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("%q: want ErrNotFound, got %v", k, err)
		}
	}
}

func TestFileMode(t *testing.T) {
	_, path := open(t)
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode().Perm())
	}
}

func TestSurvivesReopen(t *testing.T) {
	s, path := open(t)
	key, g, _ := s.CreateGrant("Ledger")
	s.Close()
	s2, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	got, err := s2.Lookup(key)
	if err != nil || got.ID != g.ID {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestTwoHandles(t *testing.T) {
	s, path := open(t)
	other, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	key, _, err := other.CreateGrant("made-by-cli")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Lookup(key); err != nil {
		t.Fatalf("first handle cannot see the other's grant: %v", err)
	}
}

func TestTouchRecordsLastUsed(t *testing.T) {
	s, _ := open(t)
	_, g, _ := s.CreateGrant("Ledger")
	if g.LastUsedAt != nil {
		t.Fatal("new grant should have no last-used time")
	}
	if err := s.Touch(g.ID); err != nil {
		t.Fatal(err)
	}
	list, _ := s.List()
	if list[0].LastUsedAt == nil {
		t.Fatal("Touch did not record a time")
	}
}

func TestUsageAccumulates(t *testing.T) {
	st, _ := open(t)
	_, g, _ := st.CreateGrant("Ledger")
	_, other, _ := st.CreateGrant("Other")
	if err := st.AddUsage(g.ID, 100, 10); err != nil {
		t.Fatal(err)
	}
	if err := st.AddUsage(g.ID, 50, 5); err != nil {
		t.Fatal(err)
	}
	u, err := st.UsageTotal(g.ID)
	if err != nil || u != (store.Usage{Requests: 2, PromptTokens: 150, CompletionTokens: 15}) {
		t.Fatalf("got %+v %v", u, err)
	}
	if u, _ := st.UsageTotal(other.ID); u != (store.Usage{}) {
		t.Fatalf("other grant: %+v", u)
	}
}

func TestRevokeOthers(t *testing.T) {
	st, _ := open(t)
	_, a, _ := st.CreateGrant("Ledger")
	_, b, _ := st.CreateGrant("Ledger")
	_, other, _ := st.CreateGrant("Other")
	if n, _ := st.CountLive("Ledger"); n != 2 {
		t.Fatalf("live %d", n)
	}
	if n, err := st.RevokeOthers("Ledger", b.ID); err != nil || n != 1 {
		t.Fatalf("revoked %d %v", n, err)
	}
	gs, _ := st.List()
	state := map[string]bool{}
	for _, g := range gs {
		state[g.ID] = g.Revoked
	}
	if !state[a.ID] || state[b.ID] || state[other.ID] {
		t.Fatalf("%v", state)
	}
}

func TestSettings(t *testing.T) {
	st, _ := open(t)
	if v, err := st.Setting("default_model"); err != nil || v != "" {
		t.Fatalf("unset: %q %v", v, err)
	}
	st.SetSetting("default_model", "a:1b")
	st.SetSetting("default_model", "b:2b")
	if v, _ := st.Setting("default_model"); v != "b:2b" {
		t.Fatalf("got %q", v)
	}
}

func TestSettingsMany(t *testing.T) {
	st, _ := open(t)
	st.SetSetting("a", "1")
	st.SetSetting("b", "2")
	m, err := st.Settings("a", "b", "missing")
	if err != nil || len(m) != 2 || m["a"] != "1" || m["b"] != "2" {
		t.Fatalf("got %v %v", m, err)
	}
}
