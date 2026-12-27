package pool

import (
	"context"
	"errors"
	"net"
	"strconv"
	"time"
)

// A computer whose Trace Engine window can ask a person something is
// findable: it announces its name on the local network, and another computer
// may ask to connect without anyone opening a join window first. The person
// here is then shown who is asking and the code, and nothing is shared until
// they confirm it. A computer with no app open is not findable, since nobody
// would see the question.

const (
	// FindableKey is the owner's switch in the store; on unless "false".
	FindableKey = "pool_findable"
	// screenFor is how long one sign of the app counts.
	screenFor = 30 * time.Second
	// askAgainAfter is how long a computer that was told No is not heard.
	askAgainAfter = 30 * time.Second
	// unrevealedFor is how long a computer that asked may take to finish
	// asking before another may take its place.
	unrevealedFor = 10 * time.Second
	foundFor      = 15 * time.Second
)

type visibility struct {
	until      time.Time // the app was seen, plus screenFor
	starting   bool
	stop       func() // ends the announcement; nil when not findable
	timer      *time.Timer
	asked      bool // the join window was opened by another computer asking
	rejectedAt time.Time

	found   map[string]Waiting // the last look around, for Find
	foundAt time.Time
}

// Findable is the owner's switch.
func (n *Node) Findable() bool {
	v, err := n.st.Setting(FindableKey)
	return err == nil && v != "false"
}

// SetFindable turns the switch.
func (n *Node) SetFindable(on bool) error {
	if err := n.st.SetSetting(FindableKey, strconv.FormatBool(on)); err != nil {
		return err
	}
	if !on {
		n.hide(true)
		return nil
	}
	n.ScreenHere()
	return nil
}

// ScreenHere says the app is open here, able to show a computer's request.
// It is called about every second while it is.
func (n *Node) ScreenHere() {
	if !n.Findable() || n.ext.Refuses(ChangeOpenJoin, "") != nil {
		n.hide(true)
		return
	}
	n.mu.Lock()
	n.vis.until = time.Now().Add(screenFor)
	if n.vis.stop != nil || n.vis.starting || n.stopAdv != nil {
		n.mu.Unlock()
		return
	}
	n.vis.starting = true
	n.mu.Unlock()

	stop, err := n.d.Advertise(context.Background(), Waiting{ID: n.id.ID, Name: n.id.Name,
		Addr: net.JoinHostPort("", strconv.Itoa(n.port))})

	n.mu.Lock()
	n.vis.starting = false
	if err != nil {
		n.mu.Unlock()
		return // no network yet; the next call tries again
	}
	n.vis.stop = stop
	if n.vis.timer != nil {
		n.vis.timer.Stop()
	}
	n.vis.timer = time.AfterFunc(screenFor, func() { n.hide(false) })
	n.mu.Unlock()
	n.changed()
}

// hide ends the announcement: now, or once the app has not been seen and
// nobody is being asked.
func (n *Node) hide(now bool) {
	n.mu.Lock()
	if n.vis.stop == nil {
		n.vis.until = time.Time{}
		n.mu.Unlock()
		return
	}
	t := time.Now()
	if !now && (t.Before(n.vis.until) || n.windowOpenLocked(t)) {
		n.vis.timer = time.AfterFunc(max(time.Until(n.vis.until), time.Second), func() { n.hide(false) })
		n.mu.Unlock()
		return
	}
	stop := n.vis.stop
	n.vis.stop, n.vis.until = nil, time.Time{}
	if n.vis.timer != nil {
		n.vis.timer.Stop()
	}
	if n.vis.asked && n.joinOpen {
		n.closeJoinLocked()
		n.pending = nil
	}
	n.mu.Unlock()
	stop()
	n.changed()
}

// Visible reports whether other computers can find this one now.
func (n *Node) Visible() bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.vis.stop != nil
}

// openAskedLocked opens the join window for a computer that is asking.
func (n *Node) openAskedLocked(now time.Time) {
	n.closeJoinLocked()
	n.joinGen++
	gen := n.joinGen
	n.joinOpen, n.joinUntil = true, now.Add(JoinWindow)
	n.pending, n.joined = nil, false
	n.vis.asked = true
	n.ext.JoinOpenedLocked()
	n.timer = time.AfterFunc(JoinWindow, func() {
		n.mu.Lock()
		expired := n.joinGen == gen
		if expired {
			n.closeJoinLocked()
			n.pending = nil
		}
		n.mu.Unlock()
		if expired {
			n.changed()
		}
	})
}

// Other is a computer on the network that isn't running Trace Engine, or
// isn't findable.
type Other struct{ Name, Host string }

// lookout is a Discovery that can also list other computers.
type lookout interface {
	Others(ctx context.Context, wait time.Duration) []Other
}

// Around lists the computers here that can be connected, and the others
// seen on the network. Neither includes this one or its members.
func (n *Node) Around(ctx context.Context) ([]Waiting, []Other, error) {
	seen := make(chan []Other, 1)
	if l, ok := n.d.(lookout); ok {
		go func() { seen <- l.Others(ctx, nearbyWait) }()
	} else {
		seen <- nil
	}
	near, err := n.Nearby(ctx)
	others := <-seen
	if err != nil {
		return nil, nil, err
	}
	members, err := n.st.Members()
	if err != nil {
		return nil, nil, err
	}
	known := map[string]bool{}
	for _, net := range localNets() {
		known[net.IP.String()] = true
	}
	host := func(addr string) {
		if h, _, err := net.SplitHostPort(addr); err == nil {
			known[h] = true
		}
	}
	for _, w := range near {
		host(w.Addr)
	}
	for _, m := range members {
		host(m.Addr)
	}
	out := []Other{}
	for _, o := range others {
		if !known[o.Host] {
			out = append(out, o)
		}
	}
	return near, out, nil
}

// ErrNotNearby means no computer with that ID can be connected now.
var ErrNotNearby = errors.New("pool: that computer is not nearby")

// Find is the nearby computer with id, from the last look around if that
// was moments ago.
func (n *Node) Find(ctx context.Context, id string) (Waiting, error) {
	n.mu.Lock()
	w, ok := n.vis.found[id]
	fresh := time.Since(n.vis.foundAt) < foundFor
	n.mu.Unlock()
	if ok && fresh {
		return w, nil
	}
	near, err := n.Nearby(ctx)
	if err != nil {
		return Waiting{}, err
	}
	for _, w := range near {
		if w.ID == id {
			return w, nil
		}
	}
	return Waiting{}, ErrNotNearby
}
