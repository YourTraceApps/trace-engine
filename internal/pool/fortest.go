package pool

import (
	"context"
	"time"

	"aigate/internal/store"
)

// For the tests of an extension, which live outside this package and set
// nodes up the way this package's own tests do. Nothing else calls these.

// SetPortForTest sets the port the node believes its pool listener is on.
func (n *Node) SetPortForTest(port int) {
	n.mu.Lock()
	n.port = port
	n.mu.Unlock()
}

// SessionForTest is the session this node's hello to computer id started.
func (n *Node) SessionForTest(id string) string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.seen[id].session
}

// SetPhoneSyncWaitForTest sets PhoneSyncWait and returns the old value.
func SetPhoneSyncWaitForTest(d time.Duration) time.Duration {
	return time.Duration(phoneSyncWait.Swap(int64(d)))
}

// SetApproveWaitForTest sets how often and how long Approve asks an
// unconfirmed joiner again, and returns the old values.
func SetApproveWaitForTest(every, limit time.Duration) (time.Duration, time.Duration) {
	oldEvery, oldLimit := approveRetryEvery, approveWaitLimit
	approveRetryEvery, approveWaitLimit = every, limit
	return oldEvery, oldLimit
}

// PhoneFailLimit is how many failed phone pairing tries start a block.
const PhoneFailLimit = phoneFailLimit

// LimitKey is what the per-address pairing limit counts against.
func LimitKey(host string) string { return limitKey(host) }

// BeatForTest runs one heartbeat round now.
func (n *Node) BeatForTest(ctx context.Context) { n.beat(ctx) }

// NoteExchangeForTest notes a status exchanged with a member at now.
func (n *Node) NoteExchangeForTest(now time.Time) { n.noteExchange(now) }

// TakeInForTest takes in a heartbeat body as if member fp had sent it.
func (n *Node) TakeInForTest(fp string, in StatusBody, addr string, now time.Time) error {
	return n.takeIn(fp, in, addr, now)
}

// TellRemovedForTest tells member m it was removed, as Remove does.
func (n *Node) TellRemovedForTest(m store.Member) { n.tellRemoved(m) }

// ForgetHeardForTest drops what was heard from member id, as if it had
// never answered.
func (n *Node) ForgetHeardForTest(id string) {
	n.hb.mu.Lock()
	delete(n.hb.live, id)
	n.hb.mu.Unlock()
}

// NonceLen is the size of each side's random contribution to a code.
const NonceLen = nonceLen

// IsSessionID reports whether s looks like a pairing session.
func IsSessionID(s string) bool { return isSessionID(s) }
