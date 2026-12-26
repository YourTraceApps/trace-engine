package store_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aigate/internal/store"
)

func phone(name string) (store.Phone, string) {
	key, hash := store.NewPhoneKey()
	now := time.Now().UTC().Truncate(time.Millisecond)
	return store.Phone{ID: store.NewPhoneID(), Name: name, KeyHash: hash, AddedBy: "Front desk", AddedAt: now, ChangedAt: now}, key
}

func TestPutPhoneAndLookupByKey(t *testing.T) {
	s, path := open(t)
	p, key := phone("Sam's phone")
	if !strings.HasPrefix(key, store.PhoneKeyPrefix) || len(p.ID) != 16 {
		t.Fatalf("key %q id %q", key, p.ID)
	}
	if err := s.PutPhone(p); err != nil {
		t.Fatal(err)
	}
	got, ok, err := s.PhoneByKey(key)
	if err != nil || !ok || got != p {
		t.Fatalf("by key: %+v %v %v (want %+v)", got, ok, err, p)
	}
	_, other := phone("x")
	if _, ok, _ := s.PhoneByKey(other); ok {
		t.Fatal("found by a different key")
	}
	s.Close()
	secret := strings.TrimPrefix(key, store.PhoneKeyPrefix)
	for _, f := range []string{path, path + "-wal", path + "-shm"} {
		raw, err := os.ReadFile(f)
		if err == nil && bytes.Contains(raw, []byte(secret)) {
			t.Fatalf("the key is stored in clear in %s", filepath.Base(f))
		}
	}
}

func TestPutPhoneRemovalDeletes(t *testing.T) {
	s, _ := open(t)
	p, key := phone("Sam's phone")
	if err := s.PutPhone(p); err != nil {
		t.Fatal(err)
	}
	if gone, _ := s.PhoneRemovedByKey(key); gone {
		t.Fatal("removed before removal")
	}
	r := store.Removal{ID: p.ID, Fingerprint: p.KeyHash, RemovedAt: time.Now().UTC().Truncate(time.Millisecond)}
	if err := s.PutPhoneRemoval(r); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.PhoneByKey(key); ok {
		t.Fatal("phone still found")
	}
	if ps, _ := s.Phones(); len(ps) != 0 {
		t.Fatalf("phones: %v", ps)
	}
	if gone, err := s.PhoneRemovedByKey(key); err != nil || !gone {
		t.Fatalf("removed by key: %v %v", gone, err)
	}
	if rs, err := s.PhoneRemovals(); err != nil || len(rs) != 1 || rs[0] != r {
		t.Fatalf("removals: %v %v", rs, err)
	}
}

func TestForgetPoolClearsPhones(t *testing.T) {
	s, _ := open(t)
	p, _ := phone("Sam's phone")
	q, _ := phone("Kim's phone")
	if err := s.PutPhone(p); err != nil {
		t.Fatal(err)
	}
	if err := s.PutPhone(q); err != nil {
		t.Fatal(err)
	}
	if err := s.PutPhoneRemoval(store.Removal{ID: q.ID, Fingerprint: q.KeyHash, RemovedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := s.Update(func(tx *store.Tx) error { return tx.ForgetPool() }); err != nil {
		t.Fatal(err)
	}
	ps, _ := s.Phones()
	rs, _ := s.PhoneRemovals()
	if len(ps) != 0 || len(rs) != 0 {
		t.Fatalf("phones %v removals %v", ps, rs)
	}
}

func TestPutPhoneRemovalDeletesSameKeyUnderOtherID(t *testing.T) {
	s, _ := open(t)
	p, key := phone("Sam's phone")
	if err := s.PutPhone(p); err != nil {
		t.Fatal(err)
	}
	r := store.Removal{ID: store.NewPhoneID(), Fingerprint: p.KeyHash, RemovedAt: time.Now()}
	if err := s.PutPhoneRemoval(r); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.PhoneByKey(key); ok {
		t.Fatal("key still works")
	}
}
