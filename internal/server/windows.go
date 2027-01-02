package server

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"aigate/internal/appwindow"
	"aigate/internal/pool"
	"aigate/internal/store"
)

// Using an app that runs on another computer. On Linux the gateway runs the
// app itself, on a screen of its own. On a Mac only an app can see and press
// windows, so the Trace Engine app leaves a connection waiting here and the
// gateway hands it the next computer that asks.

const windowsKey = "windows_on"

// windowHostWait is how long a computer waits for the app to be ready.
const windowHostWait = 3 * time.Second

type windowHost struct {
	cfg     Config
	own     *appwindow.Host // nil where the app does it
	mu      sync.Mutex
	waiting chan *parked
}

// parked is a connection the app left waiting. gone closes when it ends.
type parked struct {
	c    net.Conn
	gone chan struct{}
	mu   sync.Mutex
	used bool
}

// watch notices the app going away while it waits: it sends nothing until
// it is given a computer, so any read that ends means it left.
func (p *parked) watch() {
	var b [1]byte
	_, _ = p.c.Read(b[:])
	p.mu.Lock()
	if !p.used {
		p.c.Close()
	}
	p.mu.Unlock()
	close(p.gone)
}

// take claims the connection, or reports that the app has gone.
func (p *parked) take() bool {
	p.mu.Lock()
	select {
	case <-p.gone:
		p.mu.Unlock()
		return false
	default:
	}
	p.used = true
	p.mu.Unlock()
	_ = p.c.SetReadDeadline(time.Unix(1, 0)) // ends watch's read
	<-p.gone
	_ = p.c.SetReadDeadline(time.Time{})
	return true
}

func newWindowHost(cfg Config) *windowHost {
	h := &windowHost{cfg: cfg, waiting: make(chan *parked, 8)}
	if cfg.StateDir != "" {
		h.own = appwindow.NewHost(filepath.Join(cfg.StateDir, "windows"))
	}
	if h.own != nil && cfg.Background != nil {
		context.AfterFunc(cfg.Background, h.own.Close)
	}
	cfg.Pool.SetWindows(h.on, h.serve)
	return h
}

func (h *windowHost) on() bool {
	v, err := h.cfg.Store.Setting(windowsKey)
	return err == nil && v == "true"
}

func (h *windowHost) serve(m store.Member, c net.Conn) {
	if h.own != nil {
		h.own.Serve(c)
		return
	}
	limit := time.After(windowHostWait)
	for {
		select {
		case p := <-h.waiting:
			if p.take() {
				pool.Join(p.c, c)
				return
			}
		case <-limit:
			_ = appwindow.NewLink(c).SendValue("problem", "Open Trace Engine on "+h.name()+" and try again.")
			return
		}
	}
}

func (h *windowHost) name() string {
	if _, name := h.cfg.Pool.Self(); name != "" {
		return name
	}
	return "the other computer"
}

func (h *windowHost) routes(mux *http.ServeMux) {
	n := h.cfg.Pool
	mux.HandleFunc("GET /admin/pool/windows", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]bool{"on": h.on()})
	})
	mux.HandleFunc("PUT /admin/pool/windows", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			On *bool `json:"on"`
		}
		if json.NewDecoder(r.Body).Decode(&in) != nil || in.On == nil {
			poolError(w, http.StatusBadRequest, "bad_request", "Say whether your other computers can use this one's apps.")
			return
		}
		if *in.On && runtime.GOOS == "windows" {
			poolError(w, http.StatusBadRequest, "not_here", "Apps can run on your Macs and Linux computers. This PC can open them from there.")
			return
		}
		if extension.RefuseRules != nil && extension.RefuseRules(n, w) {
			return
		}
		if h.cfg.Store.SetSetting(windowsKey, strconv.FormatBool(*in.On)) != nil {
			poolError(w, http.StatusInternalServerError, "server_error", "Trace Engine couldn't finish that. Try again.")
			return
		}
		if !*in.On {
			n.CloseWindows()
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	})
	// The app on this Mac, ready to run an app for another computer.
	mux.HandleFunc("GET /admin/pool/windows/host", func(w http.ResponseWriter, r *http.Request) {
		c, err := pool.Upgrade(w, r, pool.WindowProtocol)
		if err != nil {
			return
		}
		p := &parked{c: c, gone: make(chan struct{})}
		go p.watch()
		select {
		case h.waiting <- p:
		default:
			c.Close()
		}
	})
	// The app on this computer, using an app on another.
	mux.HandleFunc("GET /admin/pool/members/{id}/window", func(w http.ResponseWriter, r *http.Request) {
		ms, err := h.cfg.Store.Members()
		if err != nil {
			poolError(w, http.StatusInternalServerError, "server_error", "Trace Engine couldn't finish that. Try again.")
			return
		}
		for _, m := range ms {
			if m.ID != r.PathValue("id") {
				continue
			}
			// A Windows computer opens the others' apps and has no way yet to
			// run its own for them.
			for _, ms := range n.Live() {
				if ms.Member.ID == m.ID && strings.HasPrefix(ms.Status.System, "windows/") {
					poolError(w, http.StatusNotImplemented, "windows_apps", "Apps can run on your Macs and Linux computers. "+m.Name+" can open them from there.")
					return
				}
			}
			n.WakeWait(r.Context(), m, wakeWait)
			there, done, err := n.OpenWindow(r.Context(), m)
			if err != nil {
				var te *pool.TunnelError
				if errors.As(err, &te) && te.Code == "apps_off" {
					poolError(w, http.StatusForbidden, "apps_off", "On "+m.Name+", allow your other computers to use its apps.")
					return
				}
				poolError(w, http.StatusBadGateway, "away", m.Name+" isn't answering, or needs a newer Trace Engine.")
				return
			}
			defer done()
			here, err := pool.Upgrade(w, r, pool.WindowProtocol)
			if err != nil {
				return
			}
			pool.Join(here, there)
			return
		}
		poolError(w, http.StatusNotFound, "not_a_member", "That computer isn't one of yours.")
	})
}
