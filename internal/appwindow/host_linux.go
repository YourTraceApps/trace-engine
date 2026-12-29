package appwindow

import (
	"net"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// Host runs apps for the person's other computers. Each app gets a screen
// of its own that nobody sees here, so this needs no monitor, shows nothing
// to whoever is at this computer, and can only ever send that app.
//
// An app stays open when the connection drops, as it would if the laptop
// lid closed: opening it again carries on where it was.
type Host struct {
	dir     string
	mu      sync.Mutex
	screens map[string]*screen
	closed  bool
	adding  sync.Mutex // one app is added at a time

	listing  sync.Mutex // what this computer's app store has
	listed   []StoreApp
	listedAt time.Time
}

func NewHost(dir string) *Host {
	os.RemoveAll(dir) // screens of a run that ended without tidying up
	return &Host{dir: dir, screens: map[string]*screen{}}
}

// Close ends every app.
func (h *Host) Close() {
	h.mu.Lock()
	h.closed = true
	all := h.screens
	h.screens = map[string]*screen{}
	h.mu.Unlock()
	for _, s := range all {
		s.stop()
	}
}

// missing names the programs this needs and doesn't find.
func missing() string {
	var need []string
	for bin, pkg := range map[string]string{"Xvfb": "xvfb", "ffmpeg": "ffmpeg"} {
		if _, err := exec.LookPath(bin); err != nil {
			need = append(need, pkg)
		}
	}
	return strings.Join(need, " and ")
}

// Serve is one computer using apps here, until it leaves.
func (h *Host) Serve(c net.Conn) {
	l := NewLink(c)
	defer l.Close()
	w, ht, scale := 1000.0, 700.0, 1.0
	var s *screen
	var anywhere bool // said before opening
	type press struct {
		s    *screen
		down bool
	}
	talks := make(chan press, 16) // in order, and never holding up the rest
	defer close(talks)
	go func() {
		for p := range talks {
			p.s.talk(p.down)
		}
	}()
	var b *bringing
	defer func() {
		b.drop()
		if s != nil {
			s.leave(l)
		}
	}()
	for {
		m, _, err := l.Receive()
		if err != nil {
			return
		}
		if m == nil {
			continue
		}
		a := m.Args()
		switch m.Name {
		case "listApps":
			apps := []App{}
			for _, x := range installedApps() {
				apps = append(apps, x.App)
			}
			_ = l.SendValue("apps", apps)
		case "screen":
			if a.Width >= 200 && a.Height >= 150 {
				w, ht = a.Width, a.Height
			}
			if a.Scale >= 1 && a.Scale <= 3 {
				scale = a.Scale
			}
		case "open":
			if s != nil {
				s.leave(l)
				s = nil
			}
			next, why := h.open(a.BundleID, w, ht, scale, anywhere)
			if why != "" {
				_ = l.SendValue("problem", why)
				continue
			}
			s = next
			s.join(l)
			if anywhere {
				s.useAnywhere()
			}
		case "anywhere":
			anywhere = true
		case "talk":
			var down bool
			if s != nil && m.Value(&down) {
				select {
				case talks <- press{s, down}:
				default: // it isn't answering
				}
			}
		case "bring": // the person's own logins, for a browser here
			var why string
			if b == nil {
				b, why = h.bring(a.BundleID)
			}
			if why == "" && b != nil {
				why = b.add(a.Name, a.Data)
			}
			if why != "" {
				_ = l.SendValue("problem", why)
				return
			}
			_ = l.Send("installing", nil)
		case "brought":
			if b == nil {
				continue
			}
			if why := b.finish(); why != "" {
				_ = l.SendValue("problem", why)
				return
			}
			b = nil
			_ = l.Send("installed", nil)
		case "install":
			var id string
			if m.Value(&id) {
				go h.install(l, id)
			}
		case "store":
			go h.store(l)
		case "ping":
			var t float64
			m.Value(&t)
			_ = l.SendValue("pong", t)
		case "close":
			if s == nil {
				_ = l.Send("closed", nil)
				continue
			}
			s.askToClose()
		default:
			if s != nil {
				s.input(m, a)
			}
		}
	}
}

func (h *Host) open(id string, w, ht, scale float64, anywhere bool) (*screen, string) {
	if imageLink(id) {
		id = imageID(id)
	}
	if need := missing(); need != "" {
		return nil, "The other computer needs " + need + " installed first."
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil, "Trace Engine is stopping on the other computer."
	}
	if s := h.screens[id]; s != nil {
		return s, ""
	}
	all := installedApps()
	if strings.HasPrefix(id, webPrefix) {
		a, why := webApp(id)
		if why != "" {
			return nil, why
		}
		all = []desktopApp{a}
	}
	for _, a := range all {
		if a.ID != id {
			continue
		}
		s, err := newScreen(h.dir, withProfile(a), w, ht, scale, anywhere)
		if err != nil {
			return nil, "The other computer couldn't open " + a.Name + ": " + err.Error()
		}
		h.screens[id] = s
		go func() {
			<-s.done
			h.mu.Lock()
			if h.screens[id] == s {
				delete(h.screens, id)
			}
			h.mu.Unlock()
		}()
		return s, ""
	}
	return nil, "That app isn't on the other computer."
}
