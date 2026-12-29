package pool

import (
	"context"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"aigate/internal/store"
)

// WindowProtocol is the Upgrade token of the route one computer uses to show
// an app that runs on another (internal/appwindow says what goes over it).
const WindowProtocol = "trace-window/1"

// WindowPath is that route.
const WindowPath = "/pool/v1/window"

// FilesProtocol and FilesPath are the same for the files one computer keeps
// for another (internal/files).
const (
	FilesProtocol = "trace-files/1"
	FilesPath     = "/pool/v1/files"
)

// windowSide is what this computer does with members that want to use its
// apps, or its storage, and every such connection open, in either direction.
type windowSide struct {
	mu    sync.Mutex
	serve func(m store.Member, c net.Conn)
	allow func() bool
	open  connGroup
}

// SetWindows sets what serves a member using an app on this computer, and
// whether its owner allows that now. serve returns when it is over.
func (n *Node) SetWindows(allow func() bool, serve func(m store.Member, c net.Conn)) {
	n.windows.set(allow, serve)
}

// SetFiles is SetWindows for the files kept here for other computers.
func (n *Node) SetFiles(allow func() bool, serve func(m store.Member, c net.Conn)) {
	n.files.set(allow, serve)
}

func (s *windowSide) set(allow func() bool, serve func(m store.Member, c net.Conn)) {
	s.mu.Lock()
	s.allow, s.serve = allow, serve
	s.mu.Unlock()
}

// CloseWindows ends every app being shown to or from another computer. The
// owner turning the switch off calls it.
func (n *Node) CloseWindows() { n.windows.open.cutAll() }

// CloseFiles ends every connection to files, here or on another computer.
func (n *Node) CloseFiles() { n.files.open.cutAll() }

// serveSide answers GET /pool/v1/window and /pool/v1/files. The caller must be a member no
// extension refuses, and the owner must have allowed it: it is off until they do, whatever else is shared.
func (n *Node) serveSide(w http.ResponseWriter, r *http.Request, peer []byte, side *windowSide, protocol, off string) {
	m, ok, err := n.st.MemberByFingerprint(Fingerprint(peer))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "store"})
		return
	}
	if !ok {
		writeError(w, "not_a_member")
		return
	}
	if n.refuseMember(w, m.ID, true) {
		return
	}
	side.mu.Lock()
	allow, serve := side.allow, side.serve
	side.mu.Unlock()
	if n.ext.Paused() || serve == nil || allow == nil || !allow() {
		writeError(w, off)
		return
	}
	group := &side.open
	epoch := group.epoch()
	conn, err := Upgrade(w, r, protocol)
	if err != nil {
		return
	}
	if !group.hold(m.Fingerprint, conn) {
		return
	}
	defer group.release(conn)
	defer conn.Close()
	// A removal, or the switch going off, between the checks and the hold.
	if group.epoch() != epoch || !n.stillMember(m.Fingerprint) || !allow() {
		return
	}
	serve(m, conn)
}

// OpenWindow connects to member m to use an app there. The connection is
// closed when m stops being a member or the pool listener stops; done must
// be called when the caller has finished with it.
func (n *Node) OpenWindow(ctx context.Context, m store.Member) (c net.Conn, done func(), err error) {
	return n.openSide(ctx, m, &n.windows, WindowPath, WindowProtocol)
}

// OpenFiles is OpenWindow for the files m keeps.
func (n *Node) OpenFiles(ctx context.Context, m store.Member) (c net.Conn, done func(), err error) {
	return n.openSide(ctx, m, &n.files, FilesPath, FilesProtocol)
}

func (n *Node) openSide(ctx context.Context, m store.Member, side *windowSide, path, protocol string) (c net.Conn, done func(), err error) {
	group := &side.open
	epoch := group.epoch()
	c, err = n.openUpgrade(ctx, m, path, protocol)
	if err != nil {
		return nil, nil, err
	}
	if !group.hold(m.Fingerprint, c) {
		return nil, nil, net.ErrClosed
	}
	if group.epoch() != epoch || !n.stillMember(m.Fingerprint) {
		c.Close()
	}
	return c, func() { c.Close(); group.release(c) }, nil
}

// Upgrade answers an Upgrade request for protocol and hands over the
// connection. On an error the reply has been written.
func Upgrade(w http.ResponseWriter, r *http.Request, protocol string) (net.Conn, error) {
	if !headerHasToken(r.Header, "Connection", "upgrade") || !strings.EqualFold(strings.TrimSpace(r.Header.Get("Upgrade")), protocol) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_upgrade"})
		return nil, http.ErrNotSupported
	}
	conn, brw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "hijack"})
		return nil, err
	}
	_ = conn.SetDeadline(time.Time{})
	setNoDelay(conn)
	_, _ = brw.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: " + protocol + "\r\n\r\n")
	if err := brw.Flush(); err != nil {
		conn.Close()
		return nil, err
	}
	return withBuffered(conn, brw.Reader), nil
}

// Join copies both ways between a and b until either ends, then closes both.
func Join(a, b net.Conn) { pipe(a, b) }
