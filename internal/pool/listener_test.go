package pool

import (
	"net"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"aigate/internal/store"
)

func TestListenerFollowsMembership(t *testing.T) {
	id, err := LoadOrCreateIdentity(t.TempDir())
	require(t, err == nil, err)
	id.Name = "Home"
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	require(t, err == nil, err)
	t.Cleanup(func() { st.Close() })
	n := NewNode(id, st, discoveryFor(t), 0)
	t.Cleanup(n.CloseJoin)

	l := NewListener(n, "127.0.0.1:0")
	t.Cleanup(func() { l.Close() })
	n.OnChange(func() { _ = l.Sync() })

	require(t, l.Sync() == nil, "sync")
	require(t, !l.Listening(), "a fresh node must not listen")

	require(t, n.OpenJoin() == nil, "open join")
	require(t, l.Listening(), "listening while the join window is open")
	_, portStr, _ := net.SplitHostPort(l.Addr())
	n.port, _ = strconv.Atoi(portStr) // so a welcome names the real port
	require(t, l.Sync() == nil && l.Listening(), "sync is idempotent")

	n.CloseJoin()
	require(t, !l.Listening(), "not listening once the window closes")

	other := newTestNode(t, "Office")
	pair(t, n, other)
	require(t, l.Listening(), "listening with a member")

	ms, err := st.Members()
	require(t, err == nil && len(ms) == 1, "one member")
	require(t, n.Remove(ms[0].ID) == nil, "remove")
	require(t, !l.Listening(), "not listening without members")

	require(t, l.Close() == nil, "close")
}

func TestListenerCloseIsFinal(t *testing.T) {
	id, err := LoadOrCreateIdentity(t.TempDir())
	require(t, err == nil, err)
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	require(t, err == nil, err)
	t.Cleanup(func() { st.Close() })
	n := NewNode(id, st, discoveryFor(t), 0)
	t.Cleanup(n.CloseJoin)

	l := NewListener(n, "127.0.0.1:0")
	require(t, l.Close() == nil, "close")
	require(t, n.OpenJoin() == nil, "open join")
	require(t, l.Sync() == nil, "sync after close must not error")
	require(t, !l.Listening(), "must not listen after Close")
}

func TestListenerCloseStopsHeartbeats(t *testing.T) {
	shortHeartbeats(t)
	a, b := newTestNode(t, "A"), newTestNode(t, "B")
	pair(t, a, b)
	l := NewListener(a, "127.0.0.1:0")
	a.OnChange(func() { _ = l.Sync() })
	a.StartHeartbeats(ctx)
	b.StartHeartbeats(ctx)
	eventually(t, 2*time.Second, func() bool { m, ok := liveOf(b, a); return ok && !m.Away }, "A never heard")
	require(t, l.Close() == nil, "close")
	a.hb.mu.Lock()
	running := a.hb.cancel != nil
	a.hb.mu.Unlock()
	require(t, !running, "heartbeats still running after Close")
}
