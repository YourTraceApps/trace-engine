package pool

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"aigate/internal/store"
)

// testServers holds the httptest server serving each test node's pool side.
var testServers sync.Map // *Node -> *httptest.Server

func currentServer(n *Node) *httptest.Server {
	s, _ := testServers.Load(n)
	return s.(*httptest.Server)
}

// shortHeartbeats makes heartbeats and the away limit fast for one test.
// Call it before making nodes, so its cleanup runs after theirs.
func shortHeartbeats(t *testing.T) {
	t.Helper()
	every, away := HeartbeatEvery, AwayAfter
	HeartbeatEvery, AwayAfter = 40*time.Millisecond, 400*time.Millisecond
	t.Cleanup(func() { HeartbeatEvery, AwayAfter = every, away })
}

// stopNode stops a node's heartbeats and its pool server, as if the
// computer were asleep.
func stopNode(n *Node) {
	n.StopHeartbeats()
	currentServer(n).Close()
}

// restartNode serves a stopped node again, on a new port.
func restartNode(t *testing.T, n *Node) {
	t.Helper()
	srv := httptest.NewUnstartedServer(n.Handler())
	srv.TLS = n.TLSConfig()
	srv.StartTLS()
	testServers.Store(n, srv)
	u, err := url.Parse(srv.URL)
	require(t, err == nil, err)
	port, err := strconv.Atoi(u.Port())
	require(t, err == nil, err)
	n.mu.Lock()
	n.port = port
	n.mu.Unlock()
}

func eventually(t *testing.T, within time.Duration, cond func() bool, msg ...any) {
	t.Helper()
	deadline := time.Now().Add(within)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal(msg...)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func knows(n, other *Node) bool {
	ms, err := n.st.Members()
	if err != nil {
		return false
	}
	for _, m := range ms {
		if m.ID == other.id.ID {
			return true
		}
	}
	return false
}

func liveOf(n, other *Node) (MemberStatus, bool) {
	for _, l := range n.Live() {
		if l.Member.ID == other.id.ID {
			return l, true
		}
	}
	return MemberStatus{}, false
}

func startAll(nodes ...*Node) {
	for _, n := range nodes {
		n.StartHeartbeats(ctx)
	}
}

func TestHeartbeatSpreadsNewMember(t *testing.T) {
	a, b, c := newTestNode(t, "A"), newTestNode(t, "B"), newTestNode(t, "C")
	pair(t, a, b)
	pair(t, a, c)
	need(t, !knows(b, c), "B knows C before any heartbeat")

	a.beat(ctx) // A tells B about C
	b.beat(ctx) // B talks to A and to C
	need(t, knows(b, c) && knows(c, b), "B and C do not know each other")
	l, ok := liveOf(c, b)
	need(t, ok && !l.Away && l.Status.Name == "B", l)
}

func TestFourComputersAllKnowEachOther(t *testing.T) {
	shortHeartbeats(t)
	a, b, c, d := newTestNode(t, "A"), newTestNode(t, "B"), newTestNode(t, "C"), newTestNode(t, "D")
	pair(t, a, b)
	pair(t, b, c)
	pair(t, a, d)
	nodes := []*Node{a, b, c, d}
	startAll(nodes...)
	eventually(t, 5*time.Second, func() bool {
		for _, x := range nodes {
			for _, y := range nodes {
				if x != y && !knows(x, y) {
					return false
				}
			}
		}
		return true
	}, "not every pair knows each other")
	for _, x := range nodes {
		need(t, len(memberIDs(t, x.st)) == 3, x.id.Name, memberIDs(t, x.st))
	}
}

func TestRemovedMemberWakesAndForgets(t *testing.T) {
	shortHeartbeats(t)
	a, b, c := newTestNode(t, "A"), newTestNode(t, "B"), newTestNode(t, "C")
	pair(t, a, b)
	pair(t, a, c)
	startAll(a, b, c)
	eventually(t, 5*time.Second, func() bool { return knows(b, c) && knows(c, b) }, "B and C never met")

	stopNode(c)
	need(t, a.Remove(c.id.ID) == nil, "remove C")
	eventually(t, 5*time.Second, func() bool { return !knows(b, c) }, "B never learned C was removed")

	restartNode(t, c)
	c.StartHeartbeats(ctx)
	eventually(t, 5*time.Second, func() bool { return len(memberIDs(t, c.st)) == 0 }, "C still lists members")
	rs, err := c.st.Removals()
	need(t, err == nil && len(rs) == 0, rs, err)
	need(t, len(c.Live()) == 0, c.Live())
}

func TestAwayAfterSilence(t *testing.T) {
	shortHeartbeats(t)
	a, b := newTestNode(t, "A"), newTestNode(t, "B")
	pair(t, a, b)
	l, ok := liveOf(a, b)
	need(t, ok && l.Away, "a member never heard from should be away", l)

	startAll(a, b)
	eventually(t, 2*time.Second, func() bool { l, ok := liveOf(a, b); return ok && !l.Away }, "B never seen")
	stopNode(b)
	stopped := time.Now()
	l, _ = liveOf(a, b)
	need(t, !l.Away, "away straight after stopping")
	eventually(t, 3*time.Second, func() bool { l, _ := liveOf(a, b); return l.Away }, "B never shown away")
	need(t, time.Since(stopped) >= AwayAfter-2*HeartbeatEvery, "away too soon", time.Since(stopped))
}

func TestStatusUpdatesAddress(t *testing.T) {
	shortHeartbeats(t)
	a, b := newTestNode(t, "A"), newTestNode(t, "B")
	pair(t, a, b)
	startAll(a, b)
	eventually(t, 2*time.Second, func() bool { l, ok := liveOf(a, b); return ok && !l.Away }, "B never seen")
	old := memberNamed(t, a, "B").Addr
	oldChanged := memberNamed(t, a, "B").ChangedAt

	stopNode(b)
	restartNode(t, b)
	need(t, addrOf(b) != old, "same port after restart")
	b.StartHeartbeats(ctx)
	eventually(t, 3*time.Second, func() bool { return memberNamed(t, a, "B").Addr == addrOf(b) },
		"A kept the old address", old)
	l, _ := liveOf(a, b)
	need(t, l.Status.Port == b.port, l)
	// The address is this computer's view, not a pool change.
	need(t, memberNamed(t, a, "B").ChangedAt.Equal(oldChanged), "changed")
}

func TestStrangerStatusRefused(t *testing.T) {
	a, b, s := newTestNode(t, "A"), newTestNode(t, "B"), newTestNode(t, "Stranger")
	pair(t, a, b)
	status, code := rawCode(t, s, http.MethodPost, addrOf(a), "/pool/v1/status", StatusBody{Status: Status{Name: "x"}})
	need(t, status == http.StatusForbidden && code == "not_a_member", status, code)

	// A removed member is refused too, and only told of its own removal.
	need(t, a.Remove(b.id.ID) == nil, "remove")
	status, code = rawCode(t, b, http.MethodPost, addrOf(a), "/pool/v1/status", StatusBody{})
	need(t, status == http.StatusForbidden && code == "removed", status, code)
}

func TestStatusBodyCapped(t *testing.T) {
	a, b := newTestNode(t, "A"), newTestNode(t, "B")
	pair(t, a, b)
	big := StatusBody{Status: Status{Name: strings.Repeat("x", maxStatusBytes)}}
	status := raw(t, b, http.MethodPost, addrOf(a), "/pool/v1/status", big)
	need(t, status == http.StatusBadRequest, status)
	// A stranger is refused before its body is read.
	s := newTestNode(t, "Stranger")
	// Cut off while still sending (no status at all) is the same refusal.
	res, err := s.call(ctx, http.MethodPost, addrOf(a), "/pool/v1/status", big, nil, func([]byte) error { return nil })
	need(t, err != nil || res.status == http.StatusForbidden, res.status, err)
}

// G5: a heartbeat carries status and shared pool state only, never app
// approvals or keys.
func TestHeartbeatCarriesNoGrants(t *testing.T) {
	a, b := newTestNode(t, "A"), newTestNode(t, "B")
	key, _, err := a.st.CreateGrant("Ledger")
	need(t, err == nil, err)
	pair(t, a, b)
	body, err := json.Marshal(a.heartbeatBody(ctx))
	need(t, err == nil, err)
	need(t, !strings.Contains(string(body), key) && !strings.Contains(string(body), "Ledger"), string(body))
	var top map[string]json.RawMessage
	need(t, json.Unmarshal(body, &top) == nil, "decode")
	need(t, len(top) == 2 && top["status"] != nil && top["shared"] != nil, string(body))
}

// A computer that joins takes the pool's model, even if it chose its own
// more recently: a new laptop must not change the office's model.
func TestJoinerAdoptsPoolModel(t *testing.T) {
	a, b := newTestNode(t, "A"), newTestNode(t, "B")
	need(t, SetModelInUse(a.st, "office:12b", t0) == nil, "A's model")
	need(t, SetModelInUse(b.st, "laptop:4b", time.Now()) == nil, "B's model")
	pair(t, a, b)
	bv, bat, _ := b.st.PoolSetting(ModelInUseKey)
	need(t, bv == "office:12b" && bat.Equal(t0), bv, bat)
	local, _ := b.st.Setting(LocalModelKey)
	need(t, local == "office:12b", local)

	a.beat(ctx)
	b.beat(ctx)
	av, _, _ := a.st.PoolSetting(ModelInUseKey)
	need(t, av == "office:12b", av)
}

// A member still holding a removal of this computer from before it was
// re-added must not make it forget the pool.
func TestStaleRemovalOfSelfIgnored(t *testing.T) {
	a, b, c := newTestNode(t, "A"), newTestNode(t, "B"), newTestNode(t, "C")
	pair(t, a, b)
	pair(t, a, c)
	_, joinedAt, err := c.st.PoolSetting(JoinedAtKey)
	need(t, err == nil && !joinedAt.IsZero(), joinedAt, err)

	old := store.Removal{ID: c.id.ID, Fingerprint: c.id.Fingerprint, RemovedAt: joinedAt.Add(-time.Minute)}
	need(t, b.st.PutRemoval(old) == nil, "old removal on B")
	c.beat(ctx) // B answers "removed", dated before C joined
	need(t, len(memberIDs(t, c.st)) == 2, memberIDs(t, c.st))

	_, removedSelf, err := Merge(c.st, c.id.ID, Shared{Removals: []store.Removal{old}}, time.Now())
	need(t, err == nil && !removedSelf, "stale removal reported", err)
	fresh := old
	fresh.RemovedAt = joinedAt.Add(time.Second)
	_, removedSelf, err = Merge(c.st, c.id.ID, Shared{Removals: []store.Removal{fresh}}, time.Now())
	need(t, err == nil && removedSelf, "fresh removal not reported", err)
}

// In a pool of two, the removed computer is told at once and forgets the
// pool: no members, no pool port, nobody shown as away (§6.6, G7).
func TestTwoComputerRemovalReachesRemoved(t *testing.T) {
	shortHeartbeats(t)
	a, b := newTestNode(t, "A"), newTestNode(t, "B")
	lb := NewListener(b, "127.0.0.1:0")
	t.Cleanup(func() { lb.Close() })
	b.OnChange(func() { _ = lb.Sync() })
	pair(t, a, b)
	need(t, lb.Listening(), "B listens once paired")
	startAll(a, b)
	eventually(t, 2*time.Second, func() bool { l, ok := liveOf(b, a); return ok && !l.Away }, "A never heard")

	// With no members left A stops serving its pool side (its listener
	// follows the members), so B's heartbeats can no longer reach it.
	currentServer(a).Close()
	need(t, a.Remove(b.id.ID) == nil, "remove B")
	eventually(t, 2*time.Second, func() bool { return len(memberIDs(t, b.st)) == 0 }, "B still lists A")
	need(t, !lb.Listening(), "B's listener still open")
	need(t, len(b.Live()) == 0, b.Live())
	rs, err := b.st.Removals()
	need(t, err == nil && len(rs) == 0, rs, err)
}

// A computer's own entry in its heartbeat is ignored, so it cannot undo its
// removal on a member that has not heard of the removal yet.
func TestComputerCannotVouchForItself(t *testing.T) {
	a, b, c := newTestNode(t, "A"), newTestNode(t, "B"), newTestNode(t, "C")
	pair(t, a, b)
	pair(t, a, c)
	a.beat(ctx)
	need(t, knows(b, c), "B never learned of C")

	stopNode(c) // so A cannot tell C directly; C still holds its keys
	need(t, a.Remove(c.id.ID) == nil, "remove C")

	// C, before B has heard, vouches for itself dated as late as it can.
	self := store.Member{ID: c.id.ID, Name: "C", Fingerprint: c.id.Fingerprint, Addr: "127.0.0.1:1",
		ChangedAt: time.Now().Add(FutureSlack - time.Second)}
	status, _ := rawCode(t, c, http.MethodPost, addrOf(b), "/pool/v1/status",
		StatusBody{Status: Status{Name: "C"}, Shared: Shared{Members: []store.Member{self}}})
	need(t, status == http.StatusOK, status)
	need(t, memberNamed(t, b, "C").ChangedAt.Before(time.Now()), "B took C's own entry")

	a.beat(ctx) // the removal reaches B
	b.beat(ctx) // and B passes on what it has
	need(t, !knows(b, c), "C undid its removal on B")
	need(t, !knows(a, c), "C came back on A")
}

func TestHeartbeatSpreadsPhone(t *testing.T) {
	shortHeartbeats(t)
	a, b := newTestNode(t, "A"), newTestNode(t, "B")
	pair(t, a, b)
	key, hash := store.NewPhoneKey()
	now := time.Now().UTC().Truncate(time.Millisecond)
	p := store.Phone{ID: store.NewPhoneID(), Name: "Sam", KeyHash: hash, AddedBy: "A", AddedAt: now, ChangedAt: now}
	need(t, a.st.PutPhone(p) == nil, "put")
	startAll(a, b)
	eventually(t, 2*time.Second, func() bool {
		_, ok, _ := b.st.PhoneByKey(key)
		return ok
	}, "B never learned the phone")

	// Removing it on B reaches A.
	need(t, b.RemovePhone(p.ID) == nil, "remove")
	need(t, errors.Is(b.RemovePhone(p.ID), store.ErrNoPhone), "second remove")
	eventually(t, 2*time.Second, func() bool {
		_, ok, _ := a.st.PhoneByKey(key)
		gone, _ := a.st.PhoneRemovedByKey(key)
		return !ok && gone
	}, "A never learned the removal")
}
