package pool

import (
	"context"
	"net"
	"net/http"
	"sync"
	"time"
)

// Listener serves a node's pool handler over TLS on the network, but only
// while the node is findable (its app is open, visible.go), has a join or
// phone pairing window open, an extension keeps it open, or it has members
// or phones. With none of those it listens on loopback only.
type Listener struct {
	n    *Node
	addr string

	mu      sync.Mutex
	srv     *http.Server
	ln      net.Listener
	done    chan struct{}
	stopAdv func() // the member advert, while serving

	closed bool // Close is final: Sync does nothing afterwards
}

// NewListener makes a listener for n that binds addr when it has to serve.
func NewListener(n *Node, addr string) *Listener {
	return &Listener{n: n, addr: addr}
}

// Sync starts or stops serving to match the node: serve while the join or
// phone pairing window is open, an extension keeps it open, or there are members or
// phones. It is safe
// to call concurrently and repeatedly.
func (l *Listener) Sync() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return nil
	}

	want := l.n.JoinState().Open || l.n.Visible() || l.n.PhonePairingState().Open || l.n.ext.KeepOpen()
	if !want {
		ms, err := l.n.st.Members()
		if err != nil {
			return err
		}
		want = len(ms) > 0
	}
	if !want {
		ps, err := l.n.st.Phones()
		if err != nil {
			return err
		}
		want = len(ps) > 0
	}
	switch {
	case want && l.srv == nil:
		return l.startLocked()
	case !want && l.srv != nil:
		l.stopLocked()
	}
	return nil
}

func (l *Listener) startLocked() error {
	ln, err := net.Listen("tcp", l.addr)
	if err != nil {
		return err
	}
	srv := &http.Server{
		Handler:           l.n.Handler(),
		TLSConfig:         l.n.TLSConfig(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		// The certificate comes from TLSConfig.
		_ = srv.ServeTLS(ln, "", "")
	}()
	l.srv, l.ln, l.done = srv, ln, done
	// Members find this computer again by this advert if its address
	// changes. Failing to advertise does not stop the pool port serving.
	if tcp, ok := ln.Addr().(*net.TCPAddr); ok {
		if stop, err := l.n.AdvertiseMember(context.Background(), tcp.Port); err == nil {
			l.stopAdv = stop
		}
	}
	return nil
}

func (l *Listener) stopLocked() {
	if l.stopAdv != nil {
		l.stopAdv()
		l.stopAdv = nil
	}
	_ = l.srv.Close()
	<-l.done
	// Close does not touch hijacked connections: end the tunnels too.
	l.n.closeAllTunnels()
	l.srv, l.ln, l.done = nil, nil, nil
}

// Listening reports whether the pool port is being served.
func (l *Listener) Listening() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.srv != nil
}

// Addr is the address being served, or "" when not listening.
func (l *Listener) Addr() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.ln == nil {
		return ""
	}
	return l.ln.Addr().String()
}

// Close stops the node's heartbeats, then stops serving and waits for the
// serving goroutine to end.
func (l *Listener) Close() error {
	// Before taking the lock: a heartbeat in progress may call Sync.
	l.n.StopHeartbeats()
	l.mu.Lock()
	defer l.mu.Unlock()
	l.closed = true
	if l.srv != nil {
		l.stopLocked()
	}
	return nil
}
