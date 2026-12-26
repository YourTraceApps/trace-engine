package pool

import (
	"context"
	"strconv"
	"time"

	"aigate/internal/store"
)

const (
	// followAfter is how many heartbeats to a member must fail in a row
	// before this computer looks for it on the network.
	followAfter = 2
	// followBrowseWait is how long one such look listens.
	followBrowseWait = 2 * time.Second
)

const (
	// followDeadline bounds one whole look for a moved member, however many
	// addresses are heard.
	followDeadline = 10 * time.Second
	// maxPerID and maxAdverts cap what a look keeps: anyone on the network
	// can advertise any ID at any number of addresses.
	maxPerID   = 8
	maxAdverts = 64
)

// onRefindAttempt, if set (tests), is called before each address is tried.
var onRefindAttempt func(addr string)

// followBrowseEvery is the least time between looks for the same member.
// A variable so tests can shorten it.
var followBrowseEvery = 30 * time.Second

// following is what the node remembers about members it cannot reach.
type following struct {
	fails      map[string]int       // consecutive failed heartbeats, by member ID
	lastBrowse map[string]time.Time // when a look for the member last started
	looking    map[string]bool      // a look for the member is running
}

// AdvertiseMember announces this computer as a member on the network at its
// pool port (see Discovery.AdvertiseMember), so members that lose track of
// its address can find it. port is the port being served.
func (n *Node) AdvertiseMember(ctx context.Context, port int) (stop func(), err error) {
	return n.d.AdvertiseMember(ctx, Waiting{ID: n.id.ID, Addr: ":" + strconv.Itoa(port)})
}

// noteBeat records how a heartbeat to m went. After followAfter failures in
// a row it starts, in the background, a look for m's new address, at most
// once per followBrowseEvery per member. Heartbeats to other members go on
// meanwhile.
func (n *Node) noteBeat(ctx context.Context, m store.Member, reached bool) {
	n.hb.mu.Lock()
	f := &n.hb.follow
	if reached {
		delete(f.fails, m.ID)
		n.hb.mu.Unlock()
		return
	}
	if f.fails == nil {
		f.fails, f.lastBrowse, f.looking = map[string]int{}, map[string]time.Time{}, map[string]bool{}
	}
	f.fails[m.ID]++
	now := time.Now()
	last, looked := f.lastBrowse[m.ID]
	start := f.fails[m.ID] >= followAfter && !f.looking[m.ID] &&
		(!looked || now.Sub(last) >= followBrowseEvery) && ctx.Err() == nil
	if start {
		f.looking[m.ID] = true
		f.lastBrowse[m.ID] = now
		n.hb.bg.Add(1)
	}
	n.hb.mu.Unlock()
	if !start {
		return
	}
	go func() {
		defer n.hb.bg.Done()
		defer func() {
			n.hb.mu.Lock()
			delete(n.hb.follow.looking, m.ID)
			n.hb.mu.Unlock()
		}()
		n.refind(ctx, m)
	}()
}

// refind browses for member adverts and, if m's ID is heard at an address
// other than the one stored, heartbeats m there. The address is kept only if
// that call succeeds, and the call pins m's certificate: an advert is a hint
// about where to call, never proof of who answers.
func (n *Node) refind(ctx context.Context, m store.Member) {
	ctx, stop := context.WithTimeout(ctx, followDeadline)
	defer stop()
	ws, err := n.d.BrowseMembers(ctx, followBrowseWait)
	if err != nil || ctx.Err() != nil {
		return
	}
	tried := 0
	for _, w := range ws {
		if w.ID != m.ID || w.Addr == "" {
			continue
		}
		if tried++; tried > maxPerID || ctx.Err() != nil {
			return
		}
		cur, ok := n.memberByID(m.ID)
		if !ok || cur.Fingerprint != m.Fingerprint {
			return
		}
		if cur.Addr == w.Addr {
			continue // a heartbeat from m already moved it here
		}
		if onRefindAttempt != nil {
			onRefindAttempt(w.Addr)
		}
		try := cur
		try.Addr = w.Addr
		cctx, cancel := context.WithTimeout(ctx, statusTimeout)
		reached := n.sendStatus(cctx, try, n.heartbeatBody(cctx))
		cancel()
		if !reached {
			continue
		}
		n.setMemberAddr(m.ID, m.Fingerprint, w.Addr)
		n.hb.mu.Lock()
		delete(n.hb.follow.fails, m.ID)
		n.hb.mu.Unlock()
		return
	}
}

func (n *Node) memberByID(id string) (store.Member, bool) {
	ms, err := n.st.Members()
	if err != nil {
		return store.Member{}, false
	}
	for _, m := range ms {
		if m.ID == id {
			return m, true
		}
	}
	return store.Member{}, false
}

// setMemberAddr sets this computer's view of where a member is. Like the
// address learned from a heartbeat it is not a pool change: ChangedAt stays.
func (n *Node) setMemberAddr(id, fp, addr string) {
	_ = n.st.Update(func(tx *store.Tx) error {
		ms, err := tx.Members()
		if err != nil {
			return err
		}
		for _, m := range ms {
			if m.ID == id && m.Fingerprint == fp {
				m.Addr = addr
				return tx.PutMember(m)
			}
		}
		return nil
	})
}
