package store_test

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"aigate/internal/store"
)

func member(id, name, fp string) store.Member {
	return store.Member{ID: id, Name: name, Fingerprint: fp, Addr: "10.0.0.1:8080", AddedAt: time.Now().Truncate(time.Second)}
}

func TestPutMemberAndList(t *testing.T) {
	s, _ := open(t)
	b := member("m2", "Zed", "fp2")
	a := member("m1", "Alpha", "fp1")
	for _, m := range []store.Member{b, a} {
		if err := s.PutMember(m); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.Members()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Name != "Alpha" || got[1].Name != "Zed" {
		t.Fatalf("%+v", got)
	}
	if got[0].ID != "m1" || got[0].Fingerprint != "fp1" || got[0].Addr != "10.0.0.1:8080" || !got[0].AddedAt.Equal(a.AddedAt) {
		t.Fatalf("%+v", got[0])
	}
}

func TestPutMemberKeepsSameNameDifferentID(t *testing.T) {
	s, _ := open(t)
	if err := s.PutMember(member("m1", "Studio", "fp1")); err != nil {
		t.Fatal(err)
	}
	if err := s.PutMember(member("m2", "Studio", "fp2")); err != nil {
		t.Fatal(err)
	}
	got, err := s.Members()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != "m1" || got[1].ID != "m2" || got[0].Fingerprint != "fp1" || got[1].Fingerprint != "fp2" {
		t.Fatalf("%+v", got)
	}
}

func TestRemoveMember(t *testing.T) {
	s, _ := open(t)
	if err := s.PutMember(member("m1", "Studio", "fp1")); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveMember("m1"); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Members()
	if len(got) != 0 {
		t.Fatalf("%+v", got)
	}
	if err := s.RemoveMember("m1"); !errors.Is(err, store.ErrNoMember) {
		t.Fatalf("got %v", err)
	}
}

func TestMemberByFingerprint(t *testing.T) {
	s, _ := open(t)
	if err := s.PutMember(member("m1", "Studio", "fp1")); err != nil {
		t.Fatal(err)
	}
	m, ok, err := s.MemberByFingerprint("fp1")
	if err != nil || !ok || m.ID != "m1" {
		t.Fatalf("%+v %v %v", m, ok, err)
	}
	_, ok, err = s.MemberByFingerprint("nope")
	if err != nil || ok {
		t.Fatalf("%v %v", ok, err)
	}
}

func TestPutMemberStoresChangedAt(t *testing.T) {
	s, _ := open(t)
	m := member("m1", "Studio", "fp1")
	m.ChangedAt = time.UnixMilli(1764950400123).UTC()
	if err := s.PutMember(m); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Members()
	if len(got) != 1 || !got[0].ChangedAt.Equal(m.ChangedAt) {
		t.Fatalf("%+v", got)
	}
}

func TestPutRemovalDeletesMember(t *testing.T) {
	s, _ := open(t)
	if err := s.PutMember(member("m1", "Studio", "fp1")); err != nil {
		t.Fatal(err)
	}
	if err := s.PutMember(member("m2", "Laptop", "fp2")); err != nil {
		t.Fatal(err)
	}
	at := time.UnixMilli(1764950400123).UTC()
	if err := s.PutRemoval(store.Removal{ID: "m1", Fingerprint: "fp1", RemovedAt: at}); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Members()
	if len(got) != 1 || got[0].ID != "m2" {
		t.Fatalf("members %+v", got)
	}
	rs, err := s.Removals()
	if err != nil {
		t.Fatal(err)
	}
	if len(rs) != 1 || rs[0].ID != "m1" || rs[0].Fingerprint != "fp1" || !rs[0].RemovedAt.Equal(at) {
		t.Fatalf("removals %+v", rs)
	}
	// A second removal of the same ID replaces the first.
	later := at.Add(time.Hour)
	if err := s.PutRemoval(store.Removal{ID: "m1", Fingerprint: "fp1", RemovedAt: later}); err != nil {
		t.Fatal(err)
	}
	rs, _ = s.Removals()
	if len(rs) != 1 || !rs[0].RemovedAt.Equal(later) {
		t.Fatalf("removals %+v", rs)
	}
	if err := s.PruneRemovals(later.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if rs, _ = s.Removals(); len(rs) != 0 {
		t.Fatalf("pruned %+v", rs)
	}
}

func TestPoolSettingRoundTrip(t *testing.T) {
	s, _ := open(t)
	v, at, err := s.PoolSetting("model_in_use")
	if err != nil || v != "" || !at.IsZero() {
		t.Fatalf("unset: %q %v %v", v, at, err)
	}
	when := time.UnixMilli(1764950400123).UTC()
	if err := s.SetPoolSetting("model_in_use", "gemma3:4b", when); err != nil {
		t.Fatal(err)
	}
	v, at, err = s.PoolSetting("model_in_use")
	if err != nil || v != "gemma3:4b" || !at.Equal(when) {
		t.Fatalf("got %q %v %v", v, at, err)
	}
	// Kept apart from the local settings table.
	if local, _ := s.Setting("model_in_use"); local != "" {
		t.Fatalf("leaked into settings: %q", local)
	}
	if err := s.SetPoolSetting("model_in_use", "", when.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	v, at, _ = s.PoolSetting("model_in_use")
	if v != "" || !at.Equal(when.Add(time.Minute)) {
		t.Fatalf("cleared: %q %v", v, at)
	}
}

func TestOpenAddsChangedAtToOldMembersTable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE members (id TEXT PRIMARY KEY, name TEXT NOT NULL,
		fingerprint TEXT NOT NULL UNIQUE, addr TEXT NOT NULL DEFAULT '', added_at INTEGER NOT NULL);
		INSERT INTO members VALUES ('m1', 'Studio', 'fp1', '10.0.0.1:8080', 1764950400)`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	s, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	got, err := s.Members()
	if err != nil || len(got) != 1 || !got[0].ChangedAt.IsZero() {
		t.Fatalf("%+v %v", got, err)
	}
}

// A callback that panics must not leave its transaction open on a pooled
// connection: the next Update has to work straight away.
func TestUpdateRecoversFromPanic(t *testing.T) {
	s, _ := open(t)
	at := time.Now()
	func() {
		defer func() {
			if recover() == nil {
				t.Error("the panic did not reach the caller")
			}
		}()
		_ = s.Update(func(tx *store.Tx) error {
			if err := tx.SetPoolSetting("k", "half", at); err != nil {
				return err
			}
			panic("boom")
		})
	}()
	done := make(chan error, 1)
	go func() {
		done <- s.Update(func(tx *store.Tx) error { return tx.SetPoolSetting("k", "whole", at) })
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("Update still waiting a second after a panic")
	}
	if v, _, _ := s.PoolSetting("k"); v != "whole" {
		t.Fatalf("setting %q", v)
	}
}

func TestForgetPool(t *testing.T) {
	s, _ := open(t)
	at := time.Now()
	if err := s.PutMember(member("aaaa", "A", "fa")); err != nil {
		t.Fatal(err)
	}
	if err := s.PutRemoval(store.Removal{ID: "bbbb", Fingerprint: "fb", RemovedAt: at}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetPoolSetting("model_in_use", "m:1b", at); err != nil {
		t.Fatal(err)
	}
	if err := s.Update(func(tx *store.Tx) error { return tx.ForgetPool() }); err != nil {
		t.Fatal(err)
	}
	ms, _ := s.Members()
	rs, _ := s.Removals()
	v, _, _ := s.PoolSetting("model_in_use")
	if len(ms) != 0 || len(rs) != 0 || v != "m:1b" {
		t.Fatalf("members %v removals %v model %q", ms, rs, v)
	}
}
