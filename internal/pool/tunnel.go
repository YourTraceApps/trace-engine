package pool

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/textproto"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"aigate/internal/store"
)

// The combining tunnel. The RPC worker that lends this computer's memory to
// another one's model listens on 127.0.0.1 only and has no authentication or
// encryption of its own. The computer running the model (the host) reaches
// it only through here: a GET /pool/v1/rpc upgraded to TunnelProtocol over
// the pool's mutual TLS, with each side's certificate checked as on every
// other pool route, then raw bytes both ways.

// TunnelProtocol is the Upgrade token of the tunnel route.
const TunnelProtocol = "trace-rpc/1"

const (
	// tunnelWorkerDial bounds the worker side's dial to its loopback RPC port.
	tunnelWorkerDial = 5 * time.Second
	// tunnelReplyLimit caps what OpenTunnel reads before the 101 is parsed.
	tunnelReplyLimit = 64 << 10
	// tunnelAcceptBackoffMax caps the wait after a temporary accept error.
	tunnelAcceptBackoffMax = time.Second
)

// ErrNotHelping means the other computer is not combining with this one now:
// it runs no worker, its rules do not let it take work, or it is helping
// another computer.
var ErrNotHelping = errors.New("pool: that computer is not helping this one now")

// TunnelError is why OpenTunnel could not open a tunnel to a member. Status
// is the member's HTTP status, 0 if none arrived; Code is the "error" of its
// reply. Err is ErrNotMember or ErrNotHelping for those refusals.
type TunnelError struct {
	Member string
	Status int
	Code   string
	Msg    string
	Err    error
}

func (e *TunnelError) Error() string {
	if e.Status != 0 {
		return fmt.Sprintf("pool: tunnel to %s: status %d: %s", e.Member, e.Status, e.Msg)
	}
	return fmt.Sprintf("pool: tunnel to %s: %s", e.Member, e.Msg)
}

func (e *TunnelError) Unwrap() error { return e.Err }

// workerTunnels is the worker side: the loopback port of this computer's
// RPC worker, whom it is helping, and the tunnels open to it.
type workerTunnels struct {
	mu      sync.Mutex
	port    int
	helping func(peerID string) bool
	open    *connGroup // nil while port is 0
}

// hostTunnels is the host side: the groups of every ServeTunnels running,
// with the fingerprint of the member each one reaches.
type hostTunnels struct {
	mu     sync.Mutex
	groups map[*connGroup]string
}

// closeTunnelsOfFormerMembers closes every tunnel, on either side, whose
// other end is no longer a member (or one an extension no longer allows). It runs after each change to the shared
// state (changed), so a removal, whether made here, taken in by a merge or
// learned as this computer's own removal, ends the removed computer's
// tunnels at once instead of when they next open.
func (n *Node) closeTunnelsOfFormerMembers() {
	ms, err := n.st.Members()
	if err != nil {
		return
	}
	listed := n.ext.Listed()
	member := make(map[string]bool, len(ms))
	for _, m := range ms {
		if listed != nil && !listed(m.ID) {
			continue // dropped from the roster: its tunnels end too
		}
		member[m.Fingerprint] = true
	}
	n.worker.mu.Lock()
	wg := n.worker.open
	n.worker.mu.Unlock()
	if wg != nil {
		wg.cutPeers(func(fp string) bool { return !member[fp] })
	}
	n.windows.open.cutPeers(func(fp string) bool { return !member[fp] })
	n.files.open.cutPeers(func(fp string) bool { return !member[fp] })
	n.host.mu.Lock()
	var gone []*connGroup
	for g, fp := range n.host.groups {
		if !member[fp] {
			gone = append(gone, g)
		}
	}
	n.host.mu.Unlock()
	for _, g := range gone {
		g.cutAll()
	}
}

// closeAllTunnels closes every open tunnel, worker and host side, without
// turning anything off: the worker port stays set and running ServeTunnels
// keep listening, so tunnels open again once the pool listener is back.
// The listener calls it when it stops, since http.Server.Close does not
// close hijacked connections.
func (n *Node) closeAllTunnels() {
	n.worker.mu.Lock()
	wg := n.worker.open
	n.worker.mu.Unlock()
	if wg != nil {
		wg.cutAll()
	}
	n.windows.open.cutAll()
	n.files.open.cutAll()
	n.host.mu.Lock()
	gs := make([]*connGroup, 0, len(n.host.groups))
	for g := range n.host.groups {
		gs = append(gs, g)
	}
	n.host.mu.Unlock()
	for _, g := range gs {
		g.cutAll()
	}
}

// stillMember reports whether fp is a member now, and one the extension
// lets be asked for work.
func (n *Node) stillMember(fp string) bool {
	m, ok, err := n.st.MemberByFingerprint(fp)
	return err == nil && ok && n.ext.MemberAllowed(m.ID, true)
}

// SetWorker sets the loopback port of this computer's RPC worker and which
// members it is helping now; GET /pool/v1/rpc is accepted only from a member
// for which helping returns true (and while SetAccept allows work). Port 0
// turns the route off and closes every open tunnel before returning. A new
// port also closes the tunnels to the old one. Changing only helping leaves
// open tunnels as they are.
func (n *Node) SetWorker(port int, helping func(peerID string) bool) {
	if port < 0 || port > 65535 {
		port = 0
	}
	w := &n.worker
	w.mu.Lock()
	var old *connGroup
	if port != w.port {
		old, w.open = w.open, nil
	}
	w.port, w.helping = port, helping
	if port != 0 && w.open == nil {
		w.open = &connGroup{}
	}
	w.mu.Unlock()
	if old != nil {
		old.shut()
	}
}

// serveTunnel answers GET /pool/v1/rpc. In order: the caller must be a
// member an extension does not refuse, no extension may have paused, and
// this computer's rules must allow
// work (SetAccept), and the worker
// must be on and helping that member; otherwise 403. Only then is the
// worker dialled on loopback, the connection answered 101 and hijacked, and
// bytes copied both ways until either side closes or SetWorker ends it.
func (n *Node) serveTunnel(w http.ResponseWriter, r *http.Request, peer []byte) {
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
	n.mu.Lock()
	accept := n.accept
	n.mu.Unlock()
	n.worker.mu.Lock()
	port, helping, group := n.worker.port, n.worker.helping, n.worker.open
	n.worker.mu.Unlock()
	fp := m.Fingerprint
	if n.ext.Paused() || (accept != nil && !accept()) || port == 0 || helping == nil || !helping(m.ID) {
		writeError(w, "not_helping")
		return
	}
	if !headerHasToken(r.Header, "Connection", "upgrade") ||
		!strings.EqualFold(strings.TrimSpace(r.Header.Get("Upgrade")), TunnelProtocol) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_upgrade"})
		return
	}

	back, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), tunnelWorkerDial)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "worker_unavailable"})
		return
	}
	setNoDelay(back)
	epoch := group.epoch()
	conn, brw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		back.Close()
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "hijack"})
		return
	}
	// The server's read and write timeouts were set on the connection for
	// the request; a tunnel can sit idle far longer between answers.
	_ = conn.SetDeadline(time.Time{})
	setNoDelay(conn)
	_, _ = brw.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: " + TunnelProtocol + "\r\n\r\n")
	if err := brw.Flush(); err != nil {
		conn.Close()
		back.Close()
		return
	}
	front := withBuffered(conn, brw.Reader)
	if !group.hold(fp, front, back) {
		return // SetWorker turned the worker off or moved it meanwhile
	}
	defer group.release(front, back)
	// Held now, so a later removal or listener stop closes it. One that
	// landed between the checks above and the hold is caught here.
	if group.epoch() != epoch || !n.stillMember(fp) {
		front.Close()
		back.Close()
		return
	}
	pipe(front, back)
}

// OpenTunnel opens a tunnel to member m's RPC worker: a TLS connection
// presenting this computer's certificate and accepting only m's, speaking
// HTTP/1.1 (the upgrade cannot ride HTTP/2), upgraded on /pool/v1/rpc. The
// returned connection carries raw bytes to the worker; closing it ends the
// tunnel. ctx bounds only the opening, together with a connect timeout.
func (n *Node) OpenTunnel(ctx context.Context, m store.Member) (net.Conn, error) {
	return n.openUpgrade(ctx, m, "/pool/v1/rpc", TunnelProtocol)
}

// openUpgrade opens path on member m, upgraded to protocol, as OpenTunnel
// describes.
func (n *Node) openUpgrade(ctx context.Context, m store.Member, path, protocol string) (net.Conn, error) {
	fail := func(status int, code, msg string, err error) (net.Conn, error) {
		return nil, &TunnelError{Member: m.Name, Status: status, Code: code, Msg: msg, Err: err}
	}
	octx, cancel := context.WithTimeout(ctx, forwardConnectTimeout)
	defer cancel()
	cfg := n.clientTLS(pinMember(m.Fingerprint))
	cfg.NextProtos = []string{"http/1.1"}
	d := tls.Dialer{NetDialer: &net.Dialer{}, Config: cfg}
	c, err := d.DialContext(octx, "tcp", m.Addr)
	if err != nil {
		return fail(0, "", err.Error(), err)
	}
	conn := c.(*tls.Conn)
	setNoDelay(conn)

	// Until the upgrade is through, ctx ending breaks off the exchange.
	stopWatch := context.AfterFunc(octx, func() { _ = conn.SetDeadline(time.Unix(1, 0)) })
	req, err := http.NewRequest(http.MethodGet, (&url.URL{Scheme: "https", Host: m.Addr, Path: path}).String(), nil)
	if err != nil {
		stopWatch()
		conn.Close()
		return fail(0, "", err.Error(), err)
	}
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", protocol)
	// Only so much is read before the 101 is parsed; after it, reads go
	// straight to conn (withBuffered drains br first).
	br := bufio.NewReader(io.LimitReader(conn, tunnelReplyLimit))
	var resp *http.Response
	if err = req.Write(conn); err == nil {
		resp, err = http.ReadResponse(br, req)
	}
	if !stopWatch() {
		if err == nil {
			resp.Body.Close()
		}
		conn.Close()
		return fail(0, "", octx.Err().Error(), octx.Err())
	}
	if err != nil {
		conn.Close()
		return fail(0, "", err.Error(), err)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		var e struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, maxBodyBytes)).Decode(&e)
		resp.Body.Close()
		conn.Close()
		var sentinel error
		switch e.Error {
		case "not_a_member":
			sentinel = ErrNotMember
		case "not_helping":
			sentinel = ErrNotHelping
		}
		msg := e.Error
		if msg == "" {
			msg = http.StatusText(resp.StatusCode)
		}
		return fail(resp.StatusCode, e.Error, msg, sentinel)
	}
	if !strings.EqualFold(resp.Header.Get("Upgrade"), protocol) {
		conn.Close()
		return fail(resp.StatusCode, "", "wrong upgrade", nil)
	}
	_ = conn.SetDeadline(time.Time{})
	return withBuffered(conn, br), nil
}

// ServeTunnels listens on 127.0.0.1:0 for the local model server and
// carries each connection accepted there through its own OpenTunnel to
// member m. A connection whose tunnel cannot be opened is closed. stop (or
// ctx ending) closes the listener and every tunnel, and returns once all of
// them have ended; calling it again does nothing. Its tunnels also close
// when m stops being a member or the pool listener stops.
func (n *Node) ServeTunnels(ctx context.Context, m store.Member) (localAddr string, stop func(), err error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", nil, err
	}
	return ln.Addr().String(), n.serveTunnelsOn(ctx, ln, m), nil
}

// serveTunnelsOn is ServeTunnels on a listener already made.
func (n *Node) serveTunnelsOn(ctx context.Context, ln net.Listener, m store.Member) (stop func()) {
	sctx, cancel := context.WithCancel(ctx)
	group := &connGroup{}
	n.host.mu.Lock()
	if n.host.groups == nil {
		n.host.groups = map[*connGroup]string{}
	}
	n.host.groups[group] = m.Fingerprint
	n.host.mu.Unlock()

	accepted := make(chan struct{})
	go func() {
		defer close(accepted)
		var backoff time.Duration
		for {
			local, err := ln.Accept()
			if err != nil {
				if sctx.Err() != nil || !temporary(err) {
					return
				}
				// As net/http does: wait a little longer each time.
				if backoff == 0 {
					backoff = 5 * time.Millisecond
				} else {
					backoff = min(2*backoff, tunnelAcceptBackoffMax)
				}
				t := time.NewTimer(backoff)
				select {
				case <-sctx.Done():
					t.Stop()
					return
				case <-t.C:
				}
				continue
			}
			backoff = 0
			setNoDelay(local)
			if !group.hold(m.Fingerprint, local) {
				return
			}
			go func() {
				defer group.release(local)
				epoch := group.epoch()
				remote, err := n.OpenTunnel(sctx, m)
				if err != nil {
					local.Close()
					return
				}
				if !group.add(m.Fingerprint, remote) {
					local.Close()
					return
				}
				defer group.drop(remote)
				// A removal or listener stop while the tunnel was opening.
				if group.epoch() != epoch || !n.stillMember(m.Fingerprint) {
					local.Close()
					remote.Close()
					return
				}
				pipe(local, remote)
			}()
		}
	}()
	var once sync.Once
	stop = func() {
		once.Do(func() {
			cancel()
			ln.Close()
			<-accepted
			n.host.mu.Lock()
			delete(n.host.groups, group)
			n.host.mu.Unlock()
			group.shut()
		})
	}
	context.AfterFunc(sctx, stop) // ctx ending stops too
	return stop
}

// temporary reports whether an Accept error is worth retrying.
func temporary(err error) bool {
	if errors.Is(err, net.ErrClosed) {
		return false
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return true
	}
	var te interface{ Temporary() bool }
	return errors.As(err, &te) && te.Temporary()
}

// pipe copies both ways between a and b until either side ends, then
// closes both (a TLS side sends its close alert when no write is in
// flight) and returns once both copies have stopped.
func pipe(a, b net.Conn) {
	var once sync.Once
	end := func() {
		once.Do(func() {
			a.Close()
			b.Close()
		})
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = io.Copy(a, b)
		end()
	}()
	_, _ = io.Copy(b, a)
	end()
	<-done
}

// connGroup tracks open tunnels so they can be closed together or by peer.
// Each tunnel is one goroutine that calls hold before it starts and release
// when it ends; shut closes every connection held, refuses new ones and
// waits for those goroutines. Each connection is tagged with the
// fingerprint of the member at the other end.
type connGroup struct {
	mu     sync.Mutex
	conns  map[net.Conn]string
	closed bool
	cuts   int // how many times cutAll ran
	wg     sync.WaitGroup
}

// hold registers one tunnel goroutine and its connections. Once the group
// is shut it closes cs instead and reports false; the caller must not call
// release then.
func (g *connGroup) hold(peer string, cs ...net.Conn) bool {
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		for _, c := range cs {
			c.Close()
		}
		return false
	}
	g.addLocked(peer, cs)
	g.wg.Add(1)
	g.mu.Unlock()
	return true
}

// release ends a tunnel goroutine begun with hold.
func (g *connGroup) release(cs ...net.Conn) {
	g.drop(cs...)
	g.wg.Done()
}

// add registers more connections for a goroutine already held. Once the
// group is shut it closes cs instead and reports false.
func (g *connGroup) add(peer string, cs ...net.Conn) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		for _, c := range cs {
			c.Close()
		}
		return false
	}
	g.addLocked(peer, cs)
	return true
}

func (g *connGroup) addLocked(peer string, cs []net.Conn) {
	if g.conns == nil {
		g.conns = map[net.Conn]string{}
	}
	for _, c := range cs {
		g.conns[c] = peer
	}
}

func (g *connGroup) drop(cs ...net.Conn) {
	g.mu.Lock()
	for _, c := range cs {
		delete(g.conns, c)
	}
	g.mu.Unlock()
}

// epoch changes each time cutAll runs, so a tunnel held after one began
// can tell it missed the cut.
func (g *connGroup) epoch() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.cuts
}

// cutAll closes every connection held now; the group stays open for new
// tunnels.
func (g *connGroup) cutAll() {
	g.mu.Lock()
	g.cuts++
	g.mu.Unlock()
	g.cutPeers(func(string) bool { return true })
}

// cutPeers closes the connections held now whose peer gone reports true.
func (g *connGroup) cutPeers(gone func(peer string) bool) {
	g.mu.Lock()
	var cs []net.Conn
	for c, peer := range g.conns {
		if gone(peer) {
			cs = append(cs, c)
			delete(g.conns, c)
		}
	}
	g.mu.Unlock()
	for _, c := range cs {
		c.Close()
	}
}

// shut closes every connection and waits for every tunnel goroutine.
func (g *connGroup) shut() {
	g.mu.Lock()
	g.closed = true
	cs := g.conns
	g.conns = nil
	g.mu.Unlock()
	for c := range cs {
		c.Close()
	}
	g.wg.Wait()
}

// setNoDelay turns on TCP_NODELAY: RPC messages are small and each waits on
// the last.
func setNoDelay(c net.Conn) {
	switch t := c.(type) {
	case *net.TCPConn:
		_ = t.SetNoDelay(true)
	case *tls.Conn:
		setNoDelay(t.NetConn())
	}
}

// bufferedConn is a connection whose first bytes were already read into r.
// Reads take those first, then go to the connection itself.
type bufferedConn struct {
	net.Conn
	mu sync.Mutex
	r  *bufio.Reader // nil once drained
}

func (b *bufferedConn) Read(p []byte) (int, error) {
	b.mu.Lock()
	if b.r != nil {
		if b.r.Buffered() > 0 {
			n, err := b.r.Read(p)
			b.mu.Unlock()
			return n, err
		}
		b.r = nil
	}
	b.mu.Unlock()
	return b.Conn.Read(p)
}

// withBuffered keeps any bytes r read past the upgrade.
func withBuffered(c net.Conn, r *bufio.Reader) net.Conn {
	if r == nil || r.Buffered() == 0 {
		return c
	}
	return &bufferedConn{Conn: c, r: r}
}

// headerHasToken reports whether the comma-separated header name lists token
// (case-insensitive).
func headerHasToken(h http.Header, name, token string) bool {
	for _, v := range h[textproto.CanonicalMIMEHeaderKey(name)] {
		for _, t := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(t), token) {
				return true
			}
		}
	}
	return false
}
