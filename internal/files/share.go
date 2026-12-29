package files

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/webdav"
)

// PrefixHeader is the path the asking computer knows the folder by. The
// addresses in every reply have to start with it.
const PrefixHeader = "X-Trace-Prefix"

// Share is the folder being shared.
type Share struct {
	f     *folder
	locks webdav.LockSystem
	stop  chan struct{}
	once  sync.Once
}

// Open shares dir.
func Open(dir string) (*Share, error) {
	f, err := openFolder(dir)
	if err != nil {
		return nil, err
	}
	s := &Share{f: f, locks: webdav.NewMemLS(), stop: make(chan struct{})}
	go func() {
		for {
			f.clear(time.Now())
			select {
			case <-s.stop:
				return
			case <-time.After(6 * time.Hour):
			}
		}
	}()
	return s, nil
}

func (s *Share) Close() {
	s.once.Do(func() { close(s.stop); s.f.root.Close() })
}

func (s *Share) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	prefix, err := url.PathUnescape(r.Header.Get(PrefixHeader))
	if err != nil {
		http.Error(w, "bad prefix", http.StatusBadRequest)
		return
	}
	if r.Method == http.MethodPut {
		b := &body{ReadCloser: r.Body}
		r = r.WithContext(context.WithValue(r.Context(), bodyKey{}, b))
		r.Body = b
	}
	if r.Method == "MOVE" || r.Method == "COPY" {
		if from, err := local(strings.TrimPrefix(r.URL.Path, prefix)); err == nil {
			r = r.WithContext(context.WithValue(r.Context(), moveKey{}, &move{from: from, copy: r.Method == "COPY"}))
			// Changing only the capitals finds the file itself in its way.
			if u, err := url.Parse(r.Header.Get("Destination")); err == nil && r.Method == "MOVE" {
				if to, err := local(strings.TrimPrefix(u.Path, prefix)); err == nil && to != from && s.f.same(from, to) {
					r.Header.Set("Overwrite", "T")
				}
			}
		}
	}
	(&webdav.Handler{Prefix: prefix, FileSystem: s.f, LockSystem: s.locks}).ServeHTTP(w, r)
}

// Serve answers one computer on c until it ends.
func (s *Share) Serve(c net.Conn) {
	l := &one{c: c, done: make(chan struct{})}
	srv := &http.Server{Handler: s, ReadHeaderTimeout: 30 * time.Second, IdleTimeout: 5 * time.Minute,
		ConnState: func(_ net.Conn, st http.ConnState) {
			if st == http.StateClosed || st == http.StateHijacked {
				l.Close()
			}
		}}
	_ = srv.Serve(l)
}

// one is a listener with a single connection to give.
type one struct {
	c    net.Conn
	mu   sync.Mutex
	gone bool
	done chan struct{}
	once sync.Once
}

func (l *one) Accept() (net.Conn, error) {
	l.mu.Lock()
	first := !l.gone
	l.gone = true
	l.mu.Unlock()
	if first {
		return l.c, nil
	}
	<-l.done
	return nil, errors.New("files: closed")
}
func (l *one) Close() error   { l.once.Do(func() { close(l.done) }); return nil }
func (l *one) Addr() net.Addr { return l.c.LocalAddr() }
