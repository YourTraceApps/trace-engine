package pool

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"aigate/internal/store"
)

// echoWorker stands in for the RPC worker: a loopback TCP echo server on
// port 0. It counts the connections it accepted.
type echoWorker struct {
	ln       net.Listener
	accepted atomic.Int32
	wg       sync.WaitGroup
	mu       sync.Mutex
	conns    []net.Conn
}

func newEchoWorker(t *testing.T) *echoWorker {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require(t, err == nil, err)
	e := &echoWorker{ln: ln}
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			e.accepted.Add(1)
			e.mu.Lock()
			e.conns = append(e.conns, c)
			e.mu.Unlock()
			e.wg.Add(1)
			go func() {
				defer e.wg.Done()
				_, _ = io.Copy(c, c)
				c.Close()
			}()
		}
	}()
	t.Cleanup(e.close)
	return e
}

func (e *echoWorker) port() int { return e.ln.Addr().(*net.TCPAddr).Port }

func (e *echoWorker) close() {
	e.ln.Close()
	e.mu.Lock()
	for _, c := range e.conns {
		c.Close()
	}
	e.mu.Unlock()
	e.wg.Wait()
}

// goroutineBaseline returns a check that waits up to 5 s for the number of
// goroutines to come back to what it is now.
func goroutineBaseline(t *testing.T) func() {
	t.Helper()
	base := runtime.NumGoroutine()
	return func() {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for {
			n := runtime.NumGoroutine()
			if n <= base {
				return
			}
			if time.Now().After(deadline) {
				buf := make([]byte, 1<<20)
				buf = buf[:runtime.Stack(buf, true)]
				t.Fatalf("goroutines: %d now, %d before\n%s", n, base, buf)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
}

func helpingOnly(id string) func(string) bool {
	return func(peer string) bool { return peer == id }
}

func TestTunnelCarriesBytes(t *testing.T) {
	host, worker := newTestNode(t, "Mac mini"), newTestNode(t, "MacBook Air")
	pair(t, host, worker)
	echo := newEchoWorker(t)
	worker.SetWorker(echo.port(), helpingOnly(host.id.ID))
	t.Cleanup(func() { worker.SetWorker(0, nil) })
	noLeak := goroutineBaseline(t)

	addr, stop, err := host.ServeTunnels(ctx, memberNamed(t, host, "MacBook Air"))
	require(t, err == nil, err)
	c, err := net.Dial("tcp", addr)
	require(t, err == nil, err)

	const size = 64 << 20
	data := make([]byte, size)
	_, _ = rand.Read(data)
	want := sha256.Sum256(data)

	werr := make(chan error, 1)
	go func() {
		_, err := c.Write(data)
		werr <- err
	}()
	h := sha256.New()
	_ = c.SetReadDeadline(time.Now().Add(60 * time.Second))
	got, err := io.CopyN(h, c, size)
	require(t, err == nil, err)
	require(t, got == size, got)
	require(t, <-werr == nil, "write")
	if !bytes.Equal(h.Sum(nil), want[:]) {
		t.Fatal("bytes came back changed")
	}
	require(t, echo.accepted.Load() == 1, echo.accepted.Load())

	c.Close()
	stop()
	stop() // twice is fine
	noLeak()
}

func TestTunnelRefusedFromStranger(t *testing.T) {
	a, worker, stranger := newTestNode(t, "Mac mini"), newTestNode(t, "MacBook Air"), newTestNode(t, "Stranger")
	pair(t, a, worker)
	echo := newEchoWorker(t)
	worker.SetWorker(echo.port(), func(string) bool { return true }) // helps anyone asking
	t.Cleanup(func() { worker.SetWorker(0, nil) })

	m := store.Member{ID: worker.id.ID, Name: "MacBook Air", Fingerprint: worker.id.Fingerprint, Addr: addrOf(worker)}
	conn, err := stranger.OpenTunnel(ctx, m)
	if conn != nil {
		conn.Close()
	}
	var te *TunnelError
	if !errors.As(err, &te) || te.Status != http.StatusForbidden || !errors.Is(err, ErrNotMember) {
		t.Fatalf("stranger tunnel: %v", err)
	}
	require(t, echo.accepted.Load() == 0, "the worker was reached")

	// The same without a certificate at all (as a phone would come).
	status := upgradeWithoutCert(t, addrOf(worker))
	require(t, status == http.StatusForbidden, status)
	require(t, echo.accepted.Load() == 0, "the worker was reached")
}

func TestTunnelRefusedWhenNotHelping(t *testing.T) {
	host, worker := newTestNode(t, "Mac mini"), newTestNode(t, "MacBook Air")
	pair(t, host, worker)
	echo := newEchoWorker(t)
	m := memberNamed(t, host, "MacBook Air")

	refused := func(why string) {
		t.Helper()
		before := echo.accepted.Load()
		conn, err := host.OpenTunnel(ctx, m)
		if conn != nil {
			conn.Close()
		}
		var te *TunnelError
		if !errors.As(err, &te) || te.Status != http.StatusForbidden || te.Code != "not_helping" || !errors.Is(err, ErrNotHelping) {
			t.Fatalf("%s: %v", why, err)
		}
		require(t, echo.accepted.Load() == before, why+": the worker was reached")
	}

	refused("no worker set")

	var helping atomic.Bool
	worker.SetWorker(echo.port(), func(peer string) bool { return helping.Load() && peer == host.id.ID })
	t.Cleanup(func() { worker.SetWorker(0, nil) })
	refused("helping false")

	helping.Store(true)
	var accept atomic.Bool
	worker.SetAccept(accept.Load)
	refused("accept false")

	// Both allow it now: the tunnel opens.
	accept.Store(true)
	conn, err := host.OpenTunnel(ctx, m)
	require(t, err == nil, err)
	conn.Close()
	// The worker counts the tunnel as it accepts it, which can come after
	// OpenTunnel returns: wait for it, so the last check counts from 1.
	deadline := time.Now().Add(5 * time.Second)
	for echo.accepted.Load() < 1 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	require(t, echo.accepted.Load() == 1, "the worker never took the tunnel")

	// Helping someone else is not helping this computer.
	worker.SetWorker(echo.port(), helpingOnly("0123456789abcdef"))
	refused("helping another computer")
}

func TestSetWorkerZeroClosesTunnels(t *testing.T) {
	host, worker := newTestNode(t, "Mac mini"), newTestNode(t, "MacBook Air")
	pair(t, host, worker)
	echo := newEchoWorker(t)
	worker.SetWorker(echo.port(), helpingOnly(host.id.ID))
	noLeak := goroutineBaseline(t)

	conn, err := host.OpenTunnel(ctx, memberNamed(t, host, "MacBook Air"))
	require(t, err == nil, err)
	defer conn.Close()
	_, err = conn.Write([]byte("ping"))
	require(t, err == nil, err)
	buf := make([]byte, 4)
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, err = io.ReadFull(conn, buf)
	require(t, err == nil && string(buf) == "ping", err)

	start := time.Now()
	worker.SetWorker(0, nil)
	_ = conn.SetReadDeadline(time.Now().Add(time.Second))
	_, err = conn.Read(buf)
	if err != io.EOF {
		t.Fatalf("read after SetWorker(0): %v, want EOF", err)
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("tunnel closed after %v", d)
	}
	conn.Close()
	noLeak()

	// Turned off, new tunnels are refused.
	_, err = host.OpenTunnel(ctx, memberNamed(t, host, "MacBook Air"))
	require(t, errors.Is(err, ErrNotHelping), err)
}

func TestServeTunnelsLoopbackOnly(t *testing.T) {
	host, worker := newTestNode(t, "Mac mini"), newTestNode(t, "MacBook Air")
	pair(t, host, worker)
	noLeak := goroutineBaseline(t)
	addr, stop, err := host.ServeTunnels(ctx, memberNamed(t, host, "MacBook Air"))
	require(t, err == nil, err)
	if !strings.HasPrefix(addr, "127.0.0.1:") {
		t.Fatalf("listening on %s", addr)
	}
	stop()
	_, err = net.DialTimeout("tcp", addr, time.Second)
	require(t, err != nil, "still listening after stop")
	noLeak()
}

// A tunnel ends when the worker side closes: the host's local connection
// reads EOF, and nothing is left running.
func TestTunnelEndsWhenWorkerCloses(t *testing.T) {
	host, worker := newTestNode(t, "Mac mini"), newTestNode(t, "MacBook Air")
	pair(t, host, worker)
	echo := newEchoWorker(t)
	worker.SetWorker(echo.port(), helpingOnly(host.id.ID))
	t.Cleanup(func() { worker.SetWorker(0, nil) })
	noLeak := goroutineBaseline(t)

	addr, stop, err := host.ServeTunnels(ctx, memberNamed(t, host, "MacBook Air"))
	require(t, err == nil, err)
	defer stop()
	c, err := net.Dial("tcp", addr)
	require(t, err == nil, err)
	defer c.Close()
	_, err = c.Write([]byte("x"))
	require(t, err == nil, err)
	buf := make([]byte, 1)
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, err = io.ReadFull(c, buf)
	require(t, err == nil, err)

	echo.close() // the RPC worker goes away
	_, err = c.Read(buf)
	require(t, err == io.EOF, err)
	c.Close()
	stop()
	noLeak()
}

// stop ends tunnels in progress, not just the listener.
func TestServeTunnelsStopClosesOpenTunnels(t *testing.T) {
	host, worker := newTestNode(t, "Mac mini"), newTestNode(t, "MacBook Air")
	pair(t, host, worker)
	echo := newEchoWorker(t)
	worker.SetWorker(echo.port(), helpingOnly(host.id.ID))
	t.Cleanup(func() { worker.SetWorker(0, nil) })
	noLeak := goroutineBaseline(t)

	addr, stop, err := host.ServeTunnels(ctx, memberNamed(t, host, "MacBook Air"))
	require(t, err == nil, err)
	c, err := net.Dial("tcp", addr)
	require(t, err == nil, err)
	defer c.Close()
	_, err = c.Write([]byte("x"))
	require(t, err == nil, err)
	buf := make([]byte, 1)
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, err = io.ReadFull(c, buf)
	require(t, err == nil, err)

	stop()
	_ = c.SetReadDeadline(time.Now().Add(time.Second))
	_, err = c.Read(buf)
	require(t, err == io.EOF, err)
	c.Close()
	noLeak()
}

// The pool listener's read and write timeouts must not cut an idle tunnel:
// a model can sit loaded between answers for longer than they last.
func TestTunnelOutlivesServerTimeouts(t *testing.T) {
	host, worker := newTestNode(t, "Mac mini"), newTestNode(t, "MacBook Air")
	pair(t, host, worker)
	echo := newEchoWorker(t)
	worker.SetWorker(echo.port(), helpingOnly(host.id.ID))
	t.Cleanup(func() { worker.SetWorker(0, nil) })

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require(t, err == nil, err)
	srv := &http.Server{
		Handler:           worker.Handler(),
		TLSConfig:         worker.TLSConfig(),
		ReadHeaderTimeout: 200 * time.Millisecond,
		ReadTimeout:       200 * time.Millisecond,
		WriteTimeout:      200 * time.Millisecond,
		IdleTimeout:       200 * time.Millisecond,
	}
	done := make(chan struct{})
	go func() { defer close(done); _ = srv.ServeTLS(ln, "", "") }()
	t.Cleanup(func() { srv.Close(); <-done })

	m := memberNamed(t, host, "MacBook Air")
	m.Addr = "127.0.0.1:" + strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
	conn, err := host.OpenTunnel(ctx, m)
	require(t, err == nil, err)
	defer conn.Close()
	time.Sleep(600 * time.Millisecond)
	_, err = conn.Write([]byte("late"))
	require(t, err == nil, err)
	buf := make([]byte, 4)
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, err = io.ReadFull(conn, buf)
	require(t, err == nil && string(buf) == "late", err)
}

// upgradeWithoutCert asks addr for a tunnel without presenting a
// certificate and returns the status.
func upgradeWithoutCert(t *testing.T, addr string) int {
	t.Helper()
	conn, err := tls.Dial("tcp", addr, &tls.Config{InsecureSkipVerify: true, NextProtos: []string{"http/1.1"}})
	require(t, err == nil, err)
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	req, _ := http.NewRequest(http.MethodGet, "https://"+addr+"/pool/v1/rpc", nil)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", TunnelProtocol)
	require(t, req.Write(conn) == nil, "write")
	resp, err := http.ReadResponse(bufio.NewReader(conn), req)
	require(t, err == nil, err)
	resp.Body.Close()
	return resp.StatusCode
}

// expectEOF reads from c and wants a clean end within limit.
func expectEOF(t *testing.T, c net.Conn, limit time.Duration, why string) {
	t.Helper()
	start := time.Now()
	_ = c.SetReadDeadline(time.Now().Add(limit))
	buf := make([]byte, 16)
	for {
		_, err := c.Read(buf)
		if err == nil {
			continue
		}
		if err != io.EOF {
			t.Fatalf("%s: read: %v, want EOF", why, err)
		}
		break
	}
	if d := time.Since(start); d > limit {
		t.Fatalf("%s: closed after %v", why, d)
	}
}

// echoOnce checks the tunnel carries a few bytes.
func echoOnce(t *testing.T, c net.Conn) {
	t.Helper()
	_, err := c.Write([]byte("ping"))
	require(t, err == nil, err)
	buf := make([]byte, 4)
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, err = io.ReadFull(c, buf)
	require(t, err == nil && string(buf) == "ping", err)
	_ = c.SetReadDeadline(time.Time{})
}

// Removing a member here ends its open tunnels on both sides of this
// computer: the ones it has to this worker, and this computer's
// ServeTunnels to it.
func TestRemovedMemberTunnelsClose(t *testing.T) {
	host, worker := newTestNode(t, "Mac mini"), newTestNode(t, "MacBook Air")
	pair(t, host, worker)
	echo := newEchoWorker(t)
	worker.SetWorker(echo.port(), helpingOnly(host.id.ID))
	t.Cleanup(func() { worker.SetWorker(0, nil) })
	// The worker also has a host side open to the other computer.
	host.SetWorker(echo.port(), helpingOnly(worker.id.ID))
	t.Cleanup(func() { host.SetWorker(0, nil) })

	conn, err := host.OpenTunnel(ctx, memberNamed(t, host, "MacBook Air"))
	require(t, err == nil, err)
	defer conn.Close()
	echoOnce(t, conn)

	addr, stop, err := worker.ServeTunnels(ctx, memberNamed(t, worker, "Mac mini"))
	require(t, err == nil, err)
	defer stop()
	local, err := net.Dial("tcp", addr)
	require(t, err == nil, err)
	defer local.Close()
	echoOnce(t, local)

	require(t, worker.Remove(host.id.ID) == nil, "remove")
	expectEOF(t, conn, time.Second, "worker side")
	expectEOF(t, local, time.Second, "host side")
}

// A removal taken in from another member's heartbeat ends the tunnels too.
func TestMergedRemovalClosesTunnels(t *testing.T) {
	host, worker, third := newTestNode(t, "Mac mini"), newTestNode(t, "MacBook Air"), newTestNode(t, "iMac")
	pair(t, host, worker)
	pair(t, worker, third) // third knows host from the welcome
	echo := newEchoWorker(t)
	worker.SetWorker(echo.port(), helpingOnly(host.id.ID))
	t.Cleanup(func() { worker.SetWorker(0, nil) })

	conn, err := host.OpenTunnel(ctx, memberNamed(t, host, "MacBook Air"))
	require(t, err == nil, err)
	defer conn.Close()
	echoOnce(t, conn)

	require(t, third.Remove(host.id.ID) == nil, "remove")
	third.sendStatus(ctx, memberNamed(t, third, "MacBook Air"), third.heartbeatBody(ctx))
	require(t, !worker.stillMember(host.id.Fingerprint), "the removal did not spread")
	expectEOF(t, conn, time.Second, "merged removal")
}

// Stopping the pool listener ends hijacked tunnels on both sides, and
// leaves the worker on, so tunnels open again once it serves.
func TestListenerStopClosesTunnels(t *testing.T) {
	host, worker := newTestNode(t, "Mac mini"), newTestNode(t, "MacBook Air")
	pair(t, host, worker)
	echo := newEchoWorker(t)
	worker.SetWorker(echo.port(), helpingOnly(host.id.ID))
	t.Cleanup(func() { worker.SetWorker(0, nil) })
	host.SetWorker(echo.port(), helpingOnly(worker.id.ID))
	t.Cleanup(func() { host.SetWorker(0, nil) })

	l := NewListener(worker, "127.0.0.1:0")
	require(t, l.Sync() == nil, "sync")
	require(t, l.Listening(), "not listening")
	m := memberNamed(t, host, "MacBook Air")
	viaListener := m
	viaListener.Addr = l.Addr()
	conn, err := host.OpenTunnel(ctx, viaListener)
	require(t, err == nil, err)
	defer conn.Close()
	echoOnce(t, conn)

	addr, stop, err := worker.ServeTunnels(ctx, memberNamed(t, worker, "Mac mini"))
	require(t, err == nil, err)
	defer stop()
	local, err := net.Dial("tcp", addr)
	require(t, err == nil, err)
	defer local.Close()
	echoOnce(t, local)

	require(t, l.Close() == nil, "close")
	expectEOF(t, conn, time.Second, "worker side")
	expectEOF(t, local, time.Second, "host side")

	// The worker setting stays: a tunnel opens again on the other server,
	// and the ServeTunnels still running carries a new connection.
	again, err := host.OpenTunnel(ctx, m)
	require(t, err == nil, err)
	defer again.Close()
	echoOnce(t, again)
	local2, err := net.Dial("tcp", addr)
	require(t, err == nil, err)
	defer local2.Close()
	echoOnce(t, local2)
}

// OpenTunnel reads at most tunnelReplyLimit before the 101.
func TestOpenTunnelCapsReply(t *testing.T) {
	host, worker := newTestNode(t, "Mac mini"), newTestNode(t, "MacBook Air")
	pair(t, host, worker)

	ln, err := tls.Listen("tcp", "127.0.0.1:0", worker.TLSConfig())
	require(t, err == nil, err)
	defer ln.Close()
	served := make(chan int64, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			served <- 0
			return
		}
		defer c.Close()
		_, _ = bufio.NewReader(c).ReadString('\n')
		var sent int64
		line := []byte("HTTP/1.1 101 Switching Protocols\r\nX-Pad: ")
		k, _ := c.Write(line)
		sent += int64(k)
		pad := bytes.Repeat([]byte("a"), 4096)
		_ = c.SetWriteDeadline(time.Now().Add(3 * time.Second))
		for sent < 8<<20 {
			k, err := c.Write(pad)
			sent += int64(k)
			if err != nil {
				break
			}
		}
		served <- sent
	}()
	m := memberNamed(t, host, "MacBook Air")
	m.Addr = ln.Addr().String()
	conn, err := host.OpenTunnel(ctx, m)
	if err == nil {
		conn.Close()
		t.Fatal("an endless reply opened a tunnel")
	}
	// Uncapped, the whole 8 MiB would be read before the reply failed.
	if sent := <-served; sent >= 8<<20 {
		t.Fatalf("the server got %d bytes through before the reply was refused", sent)
	}
}

// errListener fails its first Accept with a temporary error.
type errListener struct {
	net.Listener
	once sync.Once
}

type tempErr struct{}

func (tempErr) Error() string   { return "temporary" }
func (tempErr) Timeout() bool   { return true }
func (tempErr) Temporary() bool { return true }

func (e *errListener) Accept() (net.Conn, error) {
	var first bool
	e.once.Do(func() { first = true })
	if first {
		return nil, tempErr{}
	}
	return e.Listener.Accept()
}

func TestServeTunnelsSurvivesTemporaryAcceptError(t *testing.T) {
	host, worker := newTestNode(t, "Mac mini"), newTestNode(t, "MacBook Air")
	pair(t, host, worker)
	echo := newEchoWorker(t)
	worker.SetWorker(echo.port(), helpingOnly(host.id.ID))
	t.Cleanup(func() { worker.SetWorker(0, nil) })
	noLeak := goroutineBaseline(t)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require(t, err == nil, err)
	stop := host.serveTunnelsOn(ctx, &errListener{Listener: ln}, memberNamed(t, host, "MacBook Air"))
	c, err := net.Dial("tcp", ln.Addr().String())
	require(t, err == nil, err)
	echoOnce(t, c)
	c.Close()
	stop()
	noLeak()
}
