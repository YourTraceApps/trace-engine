package pool

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"aigate/internal/store"
)

// fakeFP is a well-formed fingerprint made from a seed.
func fakeFP(seed string) string {
	sum := sha256.Sum256([]byte(seed))
	return hex.EncodeToString(sum[:])
}

func sharedMember(seed, name string, changed time.Time) store.Member {
	fp := fakeFP(seed)
	return store.Member{ID: fp[:16], Name: name, Fingerprint: fp, Addr: "127.0.0.1:9", ChangedAt: changed} // nothing listens: a removal's call fails at once
}

func removalOf(m store.Member, at time.Time) store.Removal {
	return store.Removal{ID: m.ID, Fingerprint: m.Fingerprint, RemovedAt: at}
}

func openStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	need(t, err == nil, err)
	t.Cleanup(func() { st.Close() })
	return st
}

func memberIDs(t *testing.T, st *store.Store) map[string]store.Member {
	t.Helper()
	ms, err := st.Members()
	need(t, err == nil, err)
	out := map[string]store.Member{}
	for _, m := range ms {
		out[m.ID] = m
	}
	return out
}

var (
	selfID = fakeFP("self")[:16]
	t0     = time.Now().UTC().Add(-time.Hour).Truncate(time.Millisecond)
)

func TestMergeAddsNewerMember(t *testing.T) {
	st := openStore(t)
	b := sharedMember("b", "Laptop", t0)
	need(t, st.PutMember(b) == nil, "put")

	newer := sharedMember("b", "Laptop (renamed)", t0.Add(time.Minute))
	c := sharedMember("c", "Studio", t0)
	changed, removedSelf, err := Merge(st, selfID, Shared{Members: []store.Member{newer, c}}, time.Now())
	need(t, err == nil, err)
	need(t, changed && !removedSelf, changed, removedSelf)
	got := memberIDs(t, st)
	need(t, len(got) == 2, got)
	need(t, got[b.ID].Name == "Laptop (renamed)" && got[b.ID].ChangedAt.Equal(newer.ChangedAt), got[b.ID])
	need(t, got[c.ID].Name == "Studio", got[c.ID])

	// The same state again changes nothing.
	changed, _, err = Merge(st, selfID, Shared{Members: []store.Member{newer, c}}, time.Now())
	need(t, err == nil && !changed, changed, err)
}

func TestMergeIgnoresOlderMember(t *testing.T) {
	st := openStore(t)
	b := sharedMember("b", "Laptop", t0.Add(time.Minute))
	need(t, st.PutMember(b) == nil, "put")

	for _, old := range []store.Member{
		sharedMember("b", "Old name", t0),
		sharedMember("b", "Same time", t0.Add(time.Minute)),
	} {
		changed, _, err := Merge(st, selfID, Shared{Members: []store.Member{old}}, time.Now())
		need(t, err == nil && !changed, changed, err)
	}
	need(t, memberIDs(t, st)[b.ID].Name == "Laptop", memberIDs(t, st))
}

func TestRemovalBeatsOlderMember(t *testing.T) {
	st := openStore(t)
	b := sharedMember("b", "Laptop", t0)
	need(t, st.PutMember(b) == nil, "put")

	// Equal time: the removal wins.
	changed, _, err := Merge(st, selfID, Shared{Removals: []store.Removal{removalOf(b, t0)}}, time.Now())
	need(t, err == nil && changed, changed, err)
	need(t, len(memberIDs(t, st)) == 0, memberIDs(t, st))

	// A member newer than a removal is not removed by it.
	c := sharedMember("c", "Studio", t0.Add(time.Minute))
	need(t, st.PutMember(c) == nil, "put")
	changed, _, err = Merge(st, selfID, Shared{Removals: []store.Removal{removalOf(c, t0)}}, time.Now())
	need(t, err == nil && !changed, changed, err)
	need(t, len(memberIDs(t, st)) == 1, memberIDs(t, st))

	// A member and an older-or-equal removal arriving together: removal wins.
	d := sharedMember("d", "Mini", t0)
	changed, _, err = Merge(st, selfID, Shared{Members: []store.Member{d}, Removals: []store.Removal{removalOf(d, t0)}}, time.Now())
	need(t, err == nil, err)
	_, present := memberIDs(t, st)[d.ID]
	need(t, !present, "d came back")
	_ = changed
}

func TestReaddAfterRemovalNeedsNewerChange(t *testing.T) {
	st := openStore(t)
	b := sharedMember("b", "Laptop", t0)
	need(t, st.PutMember(b) == nil, "put")
	_, _, err := Merge(st, selfID, Shared{Removals: []store.Removal{removalOf(b, t0.Add(time.Minute))}}, time.Now())
	need(t, err == nil, err)

	// An entry from before the removal stays out.
	changed, _, err := Merge(st, selfID, Shared{Members: []store.Member{sharedMember("b", "Laptop", t0.Add(30*time.Second))}}, time.Now())
	need(t, err == nil && !changed, changed, err)
	need(t, len(memberIDs(t, st)) == 0, memberIDs(t, st))

	// Re-added after the removal: it comes back.
	again := sharedMember("b", "Laptop", t0.Add(2*time.Minute))
	changed, _, err = Merge(st, selfID, Shared{Members: []store.Member{again}}, time.Now())
	need(t, err == nil && changed, changed, err)
	need(t, memberIDs(t, st)[b.ID].ChangedAt.Equal(again.ChangedAt), memberIDs(t, st))
}

func TestRemovalSpreadsAndSticks(t *testing.T) {
	a, b := openStore(t), openStore(t)
	aID, bID := fakeFP("a")[:16], fakeFP("b")[:16]
	ma, mb := sharedMember("a", "A", t0), sharedMember("b", "B", t0)
	mc := sharedMember("c", "C", t0)
	need(t, a.PutMember(mb) == nil && a.PutMember(mc) == nil, "put a")
	need(t, b.PutMember(ma) == nil && b.PutMember(mc) == nil, "put b")
	cStale := Shared{Members: []store.Member{ma, mb}} // what C still says

	// A removes C.
	need(t, a.PutRemoval(removalOf(mc, t0.Add(time.Minute))) == nil, "remove")
	sa, err := LoadShared(a)
	need(t, err == nil, err)

	// The removal survives a JSON round trip (heartbeats carry it).
	raw, err := json.Marshal(sa)
	need(t, err == nil, err)
	var wire Shared
	need(t, json.Unmarshal(raw, &wire) == nil, "unmarshal")

	changed, removedSelf, err := Merge(b, bID, wire, time.Now())
	need(t, err == nil && changed && !removedSelf, changed, removedSelf, err)
	_, hasC := memberIDs(t, b)[mc.ID]
	need(t, !hasC, "B still has C")

	// C's stale list, with C itself listed at an old time, does not bring it back.
	cStale.Members = append(cStale.Members, mc)
	for _, st := range []struct {
		s  *store.Store
		id string
	}{{a, aID}, {b, bID}} {
		_, _, err := Merge(st.s, st.id, cStale, time.Now())
		need(t, err == nil, err)
		_, hasC := memberIDs(t, st.s)[mc.ID]
		need(t, !hasC, "C came back")
	}
	rs, err := b.Removals()
	need(t, err == nil && len(rs) == 1 && rs[0].ID == mc.ID, rs, err)
}

func TestRemovalOfSelfReported(t *testing.T) {
	st := openStore(t)
	self := sharedMember("self", "Me", t0)
	changed, removedSelf, err := Merge(st, selfID, Shared{Removals: []store.Removal{removalOf(self, t0.Add(time.Minute))}}, time.Now())
	need(t, err == nil && removedSelf, removedSelf, err)
	_ = changed
	rs, _ := st.Removals()
	need(t, len(rs) == 0, "removal of self stored", rs)

	// Re-added after that removal (a newer entry for this computer): not removed.
	_, removedSelf, err = Merge(st, selfID, Shared{
		Members:  []store.Member{sharedMember("self", "Me", t0.Add(2*time.Minute))},
		Removals: []store.Removal{removalOf(self, t0.Add(time.Minute))},
	}, time.Now())
	need(t, err == nil && !removedSelf, removedSelf, err)
	// This computer is never added as its own member.
	_, present := memberIDs(t, st)[selfID]
	need(t, !present, "self added as a member")
}

func TestModelInUseLastChangeWins(t *testing.T) {
	st := openStore(t)
	need(t, st.SetPoolSetting(ModelInUseKey, "a:1b", t0.Add(time.Minute)) == nil, "set")

	changed, _, err := Merge(st, selfID, Shared{ModelInUse: "old:1b", ModelChangedAt: t0}, time.Now())
	need(t, err == nil && !changed, changed, err)
	v, _, _ := st.PoolSetting(ModelInUseKey)
	need(t, v == "a:1b", v)

	changed, _, err = Merge(st, selfID, Shared{ModelInUse: "new:2b", ModelChangedAt: t0.Add(2 * time.Minute)}, time.Now())
	need(t, err == nil && changed, changed, err)
	v, at, _ := st.PoolSetting(ModelInUseKey)
	need(t, v == "new:2b" && at.Equal(t0.Add(2*time.Minute)), v, at)

	// With no pool value yet, the first Merge copies the local choice in.
	st2 := openStore(t)
	need(t, st2.SetSetting(LocalModelKey, "mine:4b") == nil, "local")
	_, _, err = Merge(st2, selfID, Shared{}, time.Now())
	need(t, err == nil, err)
	v, at, _ = st2.PoolSetting(ModelInUseKey)
	need(t, v == "mine:4b" && !at.IsZero(), v, at)
	sh, err := LoadShared(st2)
	need(t, err == nil && sh.ModelInUse == "mine:4b" && sh.ModelChangedAt.Equal(at), sh, err)
}

func TestMergeDropsMismatchedID(t *testing.T) {
	st := openStore(t)
	good := sharedMember("b", "Laptop", t0)
	badID := sharedMember("c", "Studio", t0)
	badID.ID = fakeFP("other")[:16]
	badFP := sharedMember("d", "Mini", t0)
	badFP.Fingerprint = "not-a-fingerprint"
	victim := sharedMember("e", "Victim", t0)
	need(t, st.PutMember(victim) == nil, "put")
	badRemoval := store.Removal{ID: victim.ID, Fingerprint: fakeFP("x"), RemovedAt: t0.Add(time.Minute)}

	_, _, err := Merge(st, selfID, Shared{Members: []store.Member{good, badID, badFP}, Removals: []store.Removal{badRemoval}}, time.Now())
	need(t, err == nil, err)
	got := memberIDs(t, st)
	need(t, len(got) == 2, got)
	_, hasGood := got[good.ID]
	_, hasVictim := got[victim.ID]
	need(t, hasGood && hasVictim, got)
	rs, _ := st.Removals()
	need(t, len(rs) == 0, rs)
}

func TestLoadSharedPrunesOldRemovals(t *testing.T) {
	st := openStore(t)
	old := sharedMember("b", "B", t0)
	recent := sharedMember("c", "C", t0)
	need(t, st.PutRemoval(removalOf(old, time.Now().Add(-RemovalKeep-time.Hour))) == nil, "old")
	need(t, st.PutRemoval(removalOf(recent, time.Now().Add(-time.Hour))) == nil, "recent")
	sh, err := LoadShared(st)
	need(t, err == nil, err)
	need(t, len(sh.Removals) == 1 && sh.Removals[0].ID == recent.ID, sh.Removals)
	rs, _ := st.Removals()
	need(t, len(rs) == 1, rs)

	// An expired removal coming back from another computer is not stored.
	_, _, err = Merge(st, selfID, Shared{Removals: []store.Removal{removalOf(old, time.Now().Add(-RemovalKeep-time.Hour))}}, time.Now())
	need(t, err == nil, err)
	rs, _ = st.Removals()
	need(t, len(rs) == 1, rs)
}

func TestSharedJSONRoundTripKeepsTimes(t *testing.T) {
	at := time.Now().UTC().Truncate(time.Millisecond)
	in := Shared{
		Members:        []store.Member{sharedMember("b", "B", at)},
		Removals:       []store.Removal{removalOf(sharedMember("c", "C", at), at)},
		ModelInUse:     "m:1b",
		ModelChangedAt: at,
	}
	raw, err := json.Marshal(in)
	need(t, err == nil, err)
	var out Shared
	need(t, json.Unmarshal(raw, &out) == nil, "unmarshal")
	need(t, out.Members[0].ChangedAt.Equal(at) && out.Removals[0].RemovedAt.Equal(at) && out.ModelChangedAt.Equal(at), out)
	need(t, out.Members[0].ID == in.Members[0].ID && out.Members[0].Fingerprint == in.Members[0].Fingerprint, out)
}

// need fails the test with every value given when ok is false.
func need(t *testing.T, ok bool, vs ...any) {
	t.Helper()
	if !ok {
		t.Fatal(vs...)
	}
}

func TestWelcomeCarriesSharedState(t *testing.T) {
	a, b, c := newTestNode(t, "Mac mini"), newTestNode(t, "Laptop"), newTestNode(t, "Studio")
	gone := sharedMember("gone", "Old PC", t0)
	need(t, a.st.PutMember(gone) == nil, "put")
	need(t, a.Remove(gone.ID) == nil, "remove")
	rs, _ := a.st.Removals()
	need(t, len(rs) == 1 && rs[0].ID == gone.ID && rs[0].Fingerprint == gone.Fingerprint && !rs[0].RemovedAt.IsZero(), rs)
	need(t, a.Remove(gone.ID) == store.ErrNoMember, "second remove")

	// A removal of the computer joining now is not passed to it.
	need(t, a.st.PutRemoval(store.Removal{ID: c.id.ID, Fingerprint: c.id.Fingerprint, RemovedAt: t0}) == nil, "old removal")
	need(t, a.st.SetSetting(LocalModelKey, "gemma3:4b") == nil, "model")

	pair(t, a, b)
	am := memberIDs(t, a.st)
	need(t, !am[b.id.ID].ChangedAt.IsZero(), am)
	need(t, len(memberIDs(t, b.st)) == 1 && !memberIDs(t, b.st)[a.id.ID].ChangedAt.IsZero(), memberIDs(t, b.st))
	brs, _ := b.st.Removals()
	need(t, len(brs) == 2, brs) // gone, and the old removal of C (C is not joining yet)
	v, at, _ := b.st.PoolSetting(ModelInUseKey)
	av, aat, _ := a.st.PoolSetting(ModelInUseKey)
	need(t, v == "gemma3:4b" && av == v && at.Equal(aat), v, at, av, aat)

	pair(t, a, c)
	cm := memberIDs(t, c.st)
	need(t, len(cm) == 2 && cm[b.id.ID].ChangedAt.Equal(am[b.id.ID].ChangedAt), cm)
	crs, _ := c.st.Removals()
	need(t, len(crs) == 1 && crs[0].ID == gone.ID, crs)
	need(t, !memberIDs(t, a.st)[c.id.ID].ChangedAt.Before(t0.Add(time.Hour)), "re-added C is newer than its removal")
}

// A+B in a pool using X; A removes B, so A is alone; A chooses Y; A then
// approves C. Y must stay A's model and reach C.
func TestModelChoiceSurvivesPoolEmptying(t *testing.T) {
	a, b, c := newTestNode(t, "Mac mini"), newTestNode(t, "Laptop"), newTestNode(t, "Studio")
	pair(t, a, b)
	need(t, SetModelInUse(a.st, "x:1b", t0) == nil, "choose X")
	need(t, a.Remove(b.id.ID) == nil, "remove B")
	need(t, len(memberIDs(t, a.st)) == 0, "A not alone")

	need(t, SetModelInUse(a.st, "y:2b", time.Now()) == nil, "choose Y")
	pair(t, a, c)
	av, aat, _ := a.st.PoolSetting(ModelInUseKey)
	cv, cat, _ := c.st.PoolSetting(ModelInUseKey)
	need(t, av == "y:2b" && cv == "y:2b" && aat.Equal(cat), av, aat, cv, cat)
	local, _ := c.st.Setting(LocalModelKey)
	need(t, local == "y:2b", local)
}

// Run Remove and a Merge carrying an older entry for the same member side
// by side; the removed member must never come back.
func TestConcurrentRemoveAndMergeKeepsRemoval(t *testing.T) {
	id, err := LoadOrCreateIdentity(t.TempDir())
	need(t, err == nil, err)
	x := sharedMember("x", "X", t0)
	newer := sharedMember("x", "X renamed", t0.Add(time.Second)) // newer than the local copy, older than the removal
	for i := 0; i < 200; i++ {
		st := openStore(t)
		need(t, st.PutMember(x) == nil, "put")
		n := NewNode(id, st, NewFakeDiscovery(), 0)
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); need(t, n.Remove(x.ID) == nil, "remove") }()
		go func() {
			defer wg.Done()
			_, _, err := Merge(st, id.ID, Shared{Members: []store.Member{newer}}, time.Now())
			need(t, err == nil, err)
		}()
		wg.Wait()
		_, back := memberIDs(t, st)[x.ID]
		need(t, !back, "removed member came back on run", i)
		rs, _ := st.Removals()
		need(t, len(rs) == 1, rs)
	}
}

func TestMergeClampsFutureTimes(t *testing.T) {
	st := openStore(t)
	now := time.Now().UTC().Truncate(time.Millisecond)
	far := now.Add(24 * time.Hour)
	soon := now.Add(4 * time.Minute)
	b := sharedMember("b", "B", far)
	c := sharedMember("c", "C", soon)
	d := sharedMember("d", "D", t0)
	need(t, st.PutMember(d) == nil, "put")
	_, _, err := Merge(st, selfID, Shared{
		Members:        []store.Member{b, c},
		Removals:       []store.Removal{removalOf(d, far)},
		ModelInUse:     "m:1b",
		ModelChangedAt: far,
	}, now)
	need(t, err == nil, err)
	got := memberIDs(t, st)
	need(t, got[b.ID].ChangedAt.Equal(now), "far member not clamped", got[b.ID].ChangedAt)
	need(t, got[c.ID].ChangedAt.Equal(soon), "near-future member clamped", got[c.ID].ChangedAt)
	rs, _ := st.Removals()
	need(t, len(rs) == 1 && rs[0].RemovedAt.Equal(now), rs)
	_, at, _ := st.PoolSetting(ModelInUseKey)
	need(t, at.Equal(now), at)

	// A real change made a minute later still wins over the clamped one.
	_, _, err = Merge(st, selfID, Shared{ModelInUse: "n:2b", ModelChangedAt: now.Add(time.Minute)}, now.Add(time.Minute))
	need(t, err == nil, err)
	v, _, _ := st.PoolSetting(ModelInUseKey)
	need(t, v == "n:2b", v)
}

// A model in use from another computer that is not a valid model name is
// dropped and the current one kept.
func TestBadModelInUseRejected(t *testing.T) {
	st := openStore(t)
	need(t, st.SetPoolSetting(ModelInUseKey, "good:4b", t0) == nil, "set")
	need(t, st.SetSetting(LocalModelKey, "good:4b") == nil, "local")
	for i, bad := range []string{"", strings.Repeat("m", MaxModelName+1), "bad\nname", "bad\x00", "\xff\xfe"} {
		changed, _, err := Merge(st, selfID, Shared{ModelInUse: bad, ModelChangedAt: t0.Add(time.Duration(i+1) * time.Minute)}, time.Now())
		need(t, err == nil && !changed, i, changed, err)
		v, at, _ := st.PoolSetting(ModelInUseKey)
		need(t, v == "good:4b" && at.Equal(t0), i, v, at)
		local, _ := st.Setting(LocalModelKey)
		need(t, local == "good:4b", i, local)
	}
	long := strings.Repeat("m", MaxModelName)
	changed, _, err := Merge(st, selfID, Shared{ModelInUse: long, ModelChangedAt: t0.Add(time.Hour)}, time.Now())
	need(t, err == nil && changed, changed, err)
	v, _, _ := st.PoolSetting(ModelInUseKey)
	need(t, v == long, v)
}

func testPhone(seed, name string, changed time.Time) store.Phone {
	return store.Phone{ID: fakeFP(seed + "id")[:16], Name: name, KeyHash: fakeFP(seed + "key"),
		AddedBy: "A", AddedAt: changed, ChangedAt: changed}
}

func phoneIDs(t *testing.T, st *store.Store) map[string]store.Phone {
	t.Helper()
	ps, err := st.Phones()
	need(t, err == nil, err)
	out := map[string]store.Phone{}
	for _, p := range ps {
		out[p.ID] = p
	}
	return out
}

func TestMergeAddsPhone(t *testing.T) {
	st := openStore(t)
	p := testPhone("p", "Sam", t0)
	changed, _, err := Merge(st, selfID, Shared{Phones: []store.Phone{p}}, time.Now())
	need(t, err == nil && changed, changed, err)
	got := phoneIDs(t, st)[p.ID]
	need(t, got.Name == "Sam" && got.KeyHash == p.KeyHash && got.AddedBy == "A", got)

	// Older or equal changes lose, a newer one wins.
	older := p
	older.Name, older.ChangedAt = "Old", t0.Add(-time.Minute)
	equal := p
	equal.Name = "Equal"
	changed, _, err = Merge(st, selfID, Shared{Phones: []store.Phone{older, equal}}, time.Now())
	need(t, err == nil && !changed && phoneIDs(t, st)[p.ID].Name == "Sam", changed, err)
	newer := p
	newer.Name, newer.ChangedAt = "New", t0.Add(time.Minute)
	changed, _, err = Merge(st, selfID, Shared{Phones: []store.Phone{newer}}, time.Now())
	need(t, err == nil && changed && phoneIDs(t, st)[p.ID].Name == "New", changed, err)

	// A bad key hash is dropped.
	bad := testPhone("q", "Bad", t0)
	bad.KeyHash = "nothex"
	changed, _, err = Merge(st, selfID, Shared{Phones: []store.Phone{bad}}, time.Now())
	need(t, err == nil && !changed && len(phoneIDs(t, st)) == 1, changed, err)
}

func TestPhoneRemovalSpreadsAndSticks(t *testing.T) {
	a, b := openStore(t), openStore(t)
	bID := fakeFP("b")[:16]
	p := testPhone("p", "Sam", t0)
	need(t, a.PutPhone(p) == nil && b.PutPhone(p) == nil, "put")
	cStale := Shared{Phones: []store.Phone{p}} // what C still says, P at its old time

	need(t, a.PutPhoneRemoval(store.Removal{ID: p.ID, Fingerprint: p.KeyHash, RemovedAt: t0.Add(time.Minute)}) == nil, "remove")
	sa, err := LoadShared(a)
	need(t, err == nil && len(sa.PhoneRemovals) == 1 && len(sa.Phones) == 0, sa, err)
	raw, err := json.Marshal(sa)
	need(t, err == nil, err)
	var wire Shared
	need(t, json.Unmarshal(raw, &wire) == nil, "unmarshal")

	changed, _, err := Merge(b, bID, wire, time.Now())
	need(t, err == nil && changed, changed, err)
	need(t, len(phoneIDs(t, b)) == 0, "B still has P")

	for _, older := range []time.Time{t0, t0.Add(time.Minute)} {
		stale := p
		stale.ChangedAt = older
		changed, _, err = Merge(b, bID, Shared{Phones: []store.Phone{stale}}, time.Now())
		need(t, err == nil && !changed && len(phoneIDs(t, b)) == 0, "P came back", older)
	}
	_, _, err = Merge(b, bID, cStale, time.Now())
	need(t, err == nil && len(phoneIDs(t, b)) == 0, "P came back from stale state", err)
	// The same key under a new ID does not bring it back either.
	again := p
	again.ID = fakeFP("other")[:16]
	_, _, err = Merge(b, bID, Shared{Phones: []store.Phone{again}}, time.Now())
	need(t, err == nil && len(phoneIDs(t, b)) == 0, "removed key came back under a new ID", err)
	rs, err := b.PhoneRemovals()
	need(t, err == nil && len(rs) == 1 && rs[0].ID == p.ID, rs, err)

	// A strictly newer change undoes the removal.
	newer := p
	newer.ChangedAt = t0.Add(2 * time.Minute)
	_, _, err = Merge(b, bID, Shared{Phones: []store.Phone{newer}}, time.Now())
	need(t, err == nil && len(phoneIDs(t, b)) == 1, "newer change refused", err)
}

func TestPhoneRemovalPrunesAfterKeep(t *testing.T) {
	st := openStore(t)
	need(t, st.PutPhoneRemoval(store.Removal{ID: "old", Fingerprint: fakeFP("o"),
		RemovedAt: time.Now().Add(-RemovalKeep - time.Hour)}) == nil, "put")
	need(t, st.PutPhoneRemoval(store.Removal{ID: "new", Fingerprint: fakeFP("n"), RemovedAt: time.Now()}) == nil, "put")
	sh, err := LoadShared(st)
	need(t, err == nil && len(sh.PhoneRemovals) == 1 && sh.PhoneRemovals[0].ID == "new", sh, err)
	// An incoming removal older than RemovalKeep is dropped.
	_, _, err = Merge(st, selfID, Shared{PhoneRemovals: []store.Removal{{ID: "x", Fingerprint: fakeFP("x"),
		RemovedAt: time.Now().Add(-RemovalKeep - time.Hour)}}}, time.Now())
	rs, _ := st.PhoneRemovals()
	need(t, err == nil && len(rs) == 1 && rs[0].ID == "new", rs, err)
}

func TestOlderSameKeyPhoneDoesNotEvict(t *testing.T) {
	st := openStore(t)
	x := testPhone("x", "X", t0.Add(time.Minute))
	need(t, st.PutPhone(x) == nil, "put")
	y := x
	y.ID, y.Name, y.ChangedAt = fakeFP("yid")[:16], "Y", t0
	for _, at := range []time.Time{t0, x.ChangedAt} { // older, then equal
		y.ChangedAt = at
		changed, _, err := Merge(st, selfID, Shared{Phones: []store.Phone{y}}, time.Now())
		need(t, err == nil && !changed, changed, err)
		got := phoneIDs(t, st)
		need(t, len(got) == 1 && got[x.ID].Name == "X", got)
	}
	y.ChangedAt = t0.Add(2 * time.Minute) // strictly newer replaces, explicitly
	changed, _, err := Merge(st, selfID, Shared{Phones: []store.Phone{y}}, time.Now())
	got := phoneIDs(t, st)
	need(t, err == nil && changed && len(got) == 1 && got[y.ID].Name == "Y", changed, err, got)
}

func TestLateRemovalUnderOtherIDRevokesKey(t *testing.T) {
	st := openStore(t)
	y := testPhone("y", "Y", t0)
	need(t, st.PutPhone(y) == nil, "put")
	other := fakeFP("xid")[:16] // the removal names a different ID, same key
	changed, _, err := Merge(st, selfID, Shared{PhoneRemovals: []store.Removal{
		{ID: other, Fingerprint: y.KeyHash, RemovedAt: t0.Add(time.Minute)}}}, time.Now())
	need(t, err == nil && changed && len(phoneIDs(t, st)) == 0, "key still works", changed, err)

	// A newer same-key row survives an older removal under another ID.
	z := testPhone("z", "Z", t0.Add(time.Hour))
	need(t, st.PutPhone(z) == nil, "put")
	_, _, err = Merge(st, selfID, Shared{PhoneRemovals: []store.Removal{
		{ID: other, Fingerprint: z.KeyHash, RemovedAt: t0.Add(time.Minute)}}}, time.Now())
	need(t, err == nil && len(phoneIDs(t, st)) == 1, "newer phone removed by older removal", err)
}

func TestRemovePhoneWithFutureChangeStaysRemoved(t *testing.T) {
	st := openStore(t)
	n := &Node{st: st, ext: noExtension{}}
	p := testPhone("p", "Sam", time.Now().UTC().Add(3*time.Minute).Truncate(time.Millisecond)) // fast clock
	need(t, st.PutPhone(p) == nil, "put")
	need(t, n.RemovePhone(p.ID) == nil, "remove")
	rs, err := st.PhoneRemovals()
	need(t, err == nil && len(rs) == 1 && rs[0].RemovedAt.After(p.ChangedAt), rs, err)
	changed, _, err := Merge(st, selfID, Shared{Phones: []store.Phone{p}}, time.Now())
	need(t, err == nil && !changed && len(phoneIDs(t, st)) == 0, "phone came back", changed, err)
}

func TestMergeClampsFuturePhoneTimes(t *testing.T) {
	st := openStore(t)
	now := time.Now()
	p := testPhone("p", "Sam", now.Add(time.Hour))
	_, _, err := Merge(st, selfID, Shared{Phones: []store.Phone{p}}, now)
	got := phoneIDs(t, st)[p.ID]
	need(t, err == nil && !got.ChangedAt.After(now.Add(time.Second)) && !got.AddedAt.After(now.Add(time.Second)), got, err)
}

func TestMergePhoneNameAndIDChecks(t *testing.T) {
	st := openStore(t)
	ctl := testPhone("a", "Sa\x01m\x7f", t0)
	onlyCtl := testPhone("b", "\x01\x02", t0)
	badID := testPhone("c", "Bad", t0)
	badID.ID = "ABCDEF0123456789" // upper case
	short := testPhone("d", "Short", t0)
	short.ID = "abc"
	_, _, err := Merge(st, selfID, Shared{Phones: []store.Phone{ctl, onlyCtl, badID, short},
		PhoneRemovals: []store.Removal{{ID: "nothex-nothex-no", Fingerprint: fakeFP("r"), RemovedAt: t0}}}, time.Now())
	got := phoneIDs(t, st)
	need(t, err == nil && len(got) == 1 && got[ctl.ID].Name == "Sam", got, err)
	rs, _ := st.PhoneRemovals()
	need(t, len(rs) == 0, rs)
}

func TestMergeCapsPhones(t *testing.T) {
	st := openStore(t)
	var in Shared
	for i := 0; i < MaxPhonesPerMerge+5; i++ {
		in.Phones = append(in.Phones, testPhone("cap"+strconv.Itoa(i), "P", t0))
		in.PhoneRemovals = append(in.PhoneRemovals, store.Removal{ID: fakeFP("rid" + strconv.Itoa(i))[:16],
			Fingerprint: fakeFP("rk" + strconv.Itoa(i)), RemovedAt: t0})
	}
	_, _, err := Merge(st, selfID, in, time.Now())
	rs, _ := st.PhoneRemovals()
	need(t, err == nil && len(phoneIDs(t, st)) == MaxPhonesPerMerge && len(rs) == MaxPhonesPerMerge, len(phoneIDs(t, st)), len(rs), err)
}

// A status with the most phones and removals a merge keeps, a long phone
// name each, and a realistic member list still fits the heartbeat cap.
func TestStatusWithMaxPhonesFitsBodyCap(t *testing.T) {
	var sh Shared
	long := strings.Repeat("n", 64)
	for i := 0; i < MaxPhonesPerMerge; i++ {
		ph := testPhone("fit"+strconv.Itoa(i), long, t0)
		ph.AddedBy = long
		sh.Phones = append(sh.Phones, ph)
		sh.PhoneRemovals = append(sh.PhoneRemovals, store.Removal{ID: fakeFP("rid" + strconv.Itoa(i))[:16],
			Fingerprint: fakeFP("rk" + strconv.Itoa(i)), RemovedAt: t0})
	}
	var models []ModelInfo
	for i := 0; i < 50; i++ {
		models = append(models, ModelInfo{Name: "some-model-name-" + strconv.Itoa(i) + ":70b-instruct-q4_K_M", SizeBytes: 40 << 30})
	}
	for i := 0; i < 30; i++ {
		m := sharedMember("m"+strconv.Itoa(i), long, t0)
		m.Addr = "192.168.100.200:47852"
		sh.Members = append(sh.Members, m)
		sh.Removals = append(sh.Removals, removalOf(m, t0))
	}
	b, err := json.Marshal(StatusBody{Status: Status{Name: long, Models: models, Loaded: []string{long}}, Shared: sh})
	need(t, err == nil, err)
	need(t, len(b) < maxStatusBytes, len(b), maxStatusBytes)
}
