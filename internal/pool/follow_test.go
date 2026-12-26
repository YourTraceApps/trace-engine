package pool

import (
	"context"
	"net"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
)

// countingDiscovery counts member browses.
type countingDiscovery struct {
	Discovery
	browses atomic.Int32
}

func (c *countingDiscovery) BrowseMembers(ctx context.Context, wait time.Duration) ([]Waiting, error) {
	c.browses.Add(1)
	return c.Discovery.BrowseMembers(ctx, wait)
}

// B moves to a new port and advertises itself again; A, whose heartbeats to
// the old address fail, finds it there and heartbeats it.
func TestMemberFoundAtNewAddress(t *testing.T) {
	shortHeartbeats(t)
	// Short, so the one browse cannot be the only chance to find B. Set
	// before any heartbeat runs, so nothing reads it while it changes.
	every := followBrowseEvery
	followBrowseEvery = 100 * time.Millisecond
	t.Cleanup(func() { followBrowseEvery = every })
	a, b := newTestNode(t, "A"), newTestNode(t, "B")
	pair(t, a, b)
	a.StartHeartbeats(ctx) // only A: B's own heartbeats would update A's address
	eventually(t, 2*time.Second, func() bool { l, ok := liveOf(a, b); return ok && !l.Away }, "B never seen")
	old := memberNamed(t, a, "B").Addr

	stopNode(b)
	restartNode(t, b)
	need(t, addrOf(b) != old, "same port after restart")
	stop, err := discoveryFor(t).AdvertiseMember(ctx, Waiting{ID: b.id.ID, Addr: ":" + portOf(b)})
	need(t, err == nil, err)
	t.Cleanup(stop)

	eventually(t, 5*time.Second, func() bool { return memberNamed(t, a, "B").Addr == addrOf(b) },
		"A kept the old address", old)
	eventually(t, 3*time.Second, func() bool { l, ok := liveOf(a, b); return ok && !l.Away },
		"A never heard B at the new address")
}

// An advert whose certificate is not the member's is never stored, and an
// advert of an ID that is not a member changes nothing.
func TestMemberAdvertDoesNotMoveOthers(t *testing.T) {
	shortHeartbeats(t)
	a, b, c, s := newTestNode(t, "A"), newTestNode(t, "B"), newTestNode(t, "C"), newTestNode(t, "Stranger")
	pair(t, a, b)
	old := memberNamed(t, a, "B").Addr
	cd := &countingDiscovery{Discovery: discoveryFor(t)}
	a.d = cd
	stopNode(b)
	// The stranger answers under B's ID: the certificate does not match.
	stop, err := discoveryFor(t).AdvertiseMember(ctx, Waiting{ID: b.id.ID, Addr: ":" + portOf(s)})
	need(t, err == nil, err)
	t.Cleanup(stop)
	// An advert for a computer that is not a member.
	stop2, err := discoveryFor(t).AdvertiseMember(ctx, Waiting{ID: c.id.ID, Addr: ":" + portOf(c)})
	need(t, err == nil, err)
	t.Cleanup(stop2)
	a.StartHeartbeats(ctx)
	eventually(t, 3*time.Second, func() bool { return cd.browses.Load() >= 1 }, "never browsed")
	time.Sleep(400 * time.Millisecond) // let the look finish
	need(t, memberNamed(t, a, "B").Addr == old, "address replaced by an unverified one")
	need(t, !knows(a, c), "a non-member advert added a member")
	need(t, len(memberIDs(t, a.st)) == 1, memberIDs(t, a.st))
}

// Anyone can advertise B's ID. A bogus advert heard first must not hide B's
// real one.
func TestStrangerAdvertCannotShadowMember(t *testing.T) {
	shortHeartbeats(t)
	a, b, s := newTestNode(t, "A"), newTestNode(t, "B"), newTestNode(t, "Stranger")
	pair(t, a, b)
	a.StartHeartbeats(ctx)
	eventually(t, 2*time.Second, func() bool { l, ok := liveOf(a, b); return ok && !l.Away }, "B never seen")
	stopNode(b)
	restartNode(t, b)
	d := discoveryFor(t)
	stop, err := d.AdvertiseMember(ctx, Waiting{ID: b.id.ID, Addr: ":" + portOf(s)}) // first
	need(t, err == nil, err)
	t.Cleanup(stop)
	stop2, err := d.AdvertiseMember(ctx, Waiting{ID: b.id.ID, Addr: ":" + portOf(b)})
	need(t, err == nil, err)
	t.Cleanup(stop2)

	eventually(t, 5*time.Second, func() bool { return memberNamed(t, a, "B").Addr == addrOf(b) },
		"A never found B behind the bogus advert")
}

func TestBrowseNotMoreThanEvery30s(t *testing.T) {
	shortHeartbeats(t)
	a, b := newTestNode(t, "A"), newTestNode(t, "B")
	pair(t, a, b)
	cd := &countingDiscovery{Discovery: discoveryFor(t)}
	a.d = cd // before heartbeats start; the test owns a until then
	stopNode(b)
	a.StartHeartbeats(ctx)
	eventually(t, 3*time.Second, func() bool { return cd.browses.Load() >= 1 }, "never browsed")
	time.Sleep(15 * HeartbeatEvery) // many more failed rounds
	need(t, cd.browses.Load() == 1, "browsed again within 30s", cd.browses.Load())
}

func TestPickIPv4PrefersSharedSubnet(t *testing.T) {
	old := localNets
	t.Cleanup(func() { localNets = old })
	_, lan, _ := net.ParseCIDR("192.168.1.0/24")
	localNets = func() []*net.IPNet { return []*net.IPNet{lan} }
	vpn, home := net.ParseIP("100.64.0.9"), net.ParseIP("192.168.1.20")
	need(t, pickIPv4([]net.IP{vpn, home}).Equal(home), "should pick the shared subnet")
	other := net.ParseIP("10.0.0.5")
	need(t, pickIPv4([]net.IP{vpn, other}).Equal(vpn), "falls back to the first")
}

func TestListenerAdvertisesMemberWhileRunning(t *testing.T) {
	a, b := newTestNode(t, "A"), newTestNode(t, "B")
	pair(t, a, b)
	l := NewListener(a, "127.0.0.1:0")
	t.Cleanup(func() { l.Close() })
	need(t, l.Sync() == nil && l.Listening(), "listening")
	hasAdvert := func() bool {
		ws, _ := discoveryFor(t).BrowseMembers(ctx, 0)
		for _, w := range ws {
			if w.ID == a.id.ID {
				return true
			}
		}
		return false
	}
	need(t, hasAdvert(), "no member advert while listening")
	need(t, l.Close() == nil, "close")
	need(t, !hasAdvert(), "member advert left after Close")
}

func portOf(n *Node) string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return strconv.Itoa(n.port)
}

// Many adverts for one ID cost a bounded number of attempts.
func TestRefindBoundedWithManyFakeAdverts(t *testing.T) {
	a, b := newTestNode(t, "A"), newTestNode(t, "B")
	pair(t, a, b)
	m := memberNamed(t, a, "B")
	stopNode(b)
	restartNode(t, b)
	d := discoveryFor(t)
	for i := 1; i <= 50; i++ { // bogus: nothing listens on these ports
		stop, err := d.AdvertiseMember(ctx, Waiting{ID: b.id.ID, Addr: ":" + strconv.Itoa(i)})
		need(t, err == nil, err)
		t.Cleanup(stop)
	}
	stop, err := d.AdvertiseMember(ctx, Waiting{ID: b.id.ID, Addr: ":" + portOf(b)})
	need(t, err == nil, err)
	t.Cleanup(stop)

	var attempts atomic.Int32
	onRefindAttempt = func(string) { attempts.Add(1) }
	t.Cleanup(func() { onRefindAttempt = nil })
	a.refind(ctx, m)
	need(t, attempts.Load() <= maxPerID, "too many attempts", attempts.Load())
	need(t, memberNamed(t, a, "B").Addr == m.Addr, "found B past the cap?")
}
