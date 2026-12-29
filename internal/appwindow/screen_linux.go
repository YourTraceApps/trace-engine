package appwindow

import (
	"bufio"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"math"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/randr"
	"github.com/jezek/xgb/xproto"
	"github.com/jezek/xgb/xtest"
)

// The largest a window can be, in pixels.
const maxW, maxH = 3840, 2400

// windowWait is how long an app has to show a window.
const windowWait = 40 * time.Second

// screen is one app on a screen of its own. It is also that screen's window
// manager: the app's main window fills the screen, which is the size of the
// window the person sees, and its dialogs sit over the middle.
type screen struct {
	app     desktopApp
	dir     string
	display string
	socket  string // the display's own
	cookie  string // its secret
	env     []string
	xvfb    *exec.Cmd
	cmd     *exec.Cmd
	pulse   *exec.Cmd
	sound   string // where its sound output is, or ""
	x       *xgb.Conn
	root    xproto.Window
	atoms   map[string]xproto.Atom
	scale   float64
	done    chan struct{}
	once    sync.Once

	mu     sync.Mutex
	l      *Link // who is looking, or nil
	halt   func()
	hush   func()
	w, h   int // pixels
	sized  bool
	wins   []*win // in the order shown, the last in front
	title  string
	kb     *keyboard
	clip   *clipboard
	sx, sy float64 // scrolling not yet given to the app

	mic     *speaker // where the person's microphone is heard
	records bool     // an app is recording it

	// The person uses the app from any other on their computer: what it
	// pastes into the window in front belongs there.
	anywhere bool
	copied   string // what the app copied last, and when
	copiedAt time.Time
	pastedAt time.Time

	talking sync.Mutex // the shortcut, one press at a time
	began   bool       // this press began a recording, and when
	beganAt time.Time
}

type win struct {
	id    xproto.Window
	main  bool
	w, h  int
	title string
}

func newScreen(base string, a desktopApp, w, h, scale float64, anywhere bool) (_ *screen, err error) {
	if err := os.MkdirAll(base, 0o700); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(base, "s")
	if err != nil {
		return nil, err
	}
	scale = math.Round(scale)
	s := &screen{app: a, dir: dir, scale: scale, done: make(chan struct{}), atoms: map[string]xproto.Atom{}, title: a.Name}
	s.w, s.h = pixels(w, scale, maxW), pixels(h, scale, maxH)
	defer func() {
		if err != nil {
			s.stop()
		}
	}()
	if err = s.startX(); err != nil {
		return nil, err
	}
	if err = s.manage(); err != nil {
		return nil, err
	}
	go s.events()
	s.startSound()
	if anywhere { // the first words count, and usually come two seconds late
		s.env = append(s.env, "PULSE_LATENCY_MSEC=40")
	}
	if err = s.startApp(); err != nil {
		return nil, err
	}
	time.AfterFunc(windowWait, func() {
		s.mu.Lock()
		none := !s.sized
		s.mu.Unlock()
		if none {
			s.end(a.Name + " opened on the other computer, but has no window to show.")
		}
	})
	return s, nil
}

func pixels(points, scale float64, most int) int {
	return max(120, min(most, int(points*scale+0.5))) &^ 1
}

// startX starts the hidden screen. Only programs with the secret written to
// its folder, which only this user can read, can see or use it.
func (s *screen) startX() error {
	cookie := make([]byte, 16)
	_, _ = rand.Read(cookie)
	auth := filepath.Join(s.dir, "auth")
	entry := func(b []byte) []byte { return append(binary.BigEndian.AppendUint16(nil, uint16(len(b))), b...) }
	file := []byte{0xff, 0xff} // any address, any display
	for _, f := range [][]byte{nil, nil, []byte("MIT-MAGIC-COOKIE-1"), cookie} {
		file = append(file, entry(f)...)
	}
	if err := os.WriteFile(auth, file, 0o600); err != nil {
		return err
	}
	r, w, err := os.Pipe()
	if err != nil {
		return err
	}
	defer r.Close()
	s.xvfb = exec.Command("Xvfb", "-displayfd", "3", "-screen", "0", strconv.Itoa(maxW)+"x"+strconv.Itoa(maxH)+"x24", "-nolisten", "tcp", "-noreset", "-auth", auth)
	s.xvfb.ExtraFiles = []*os.File{w}
	s.xvfb.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: 0}
	err = s.xvfb.Start()
	w.Close()
	if err != nil {
		return err
	}
	go func() { _ = s.xvfb.Wait(); s.end("The app's screen stopped on the other computer.") }()
	_ = r.SetReadDeadline(time.Now().Add(15 * time.Second))
	line, err := bufio.NewReader(r).ReadString('\n')
	if err != nil {
		return errors.New("its hidden screen didn't start")
	}
	n := strings.TrimSpace(line)
	s.display = ":" + n
	s.socket, s.cookie = "/tmp/.X11-unix/X"+n, hex.EncodeToString(cookie)
	c, err := net.Dial("unix", s.socket)
	if err != nil {
		return err
	}
	xgb.Logger.SetOutput(nowhere{})
	if s.x, err = xgb.NewConnNetWithCookieHex(c, s.cookie); err != nil {
		return err
	}
	for _, e := range os.Environ() {
		switch k, _, _ := strings.Cut(e, "="); k {
		case "DISPLAY", "XAUTHORITY", "WAYLAND_DISPLAY", "DBUS_SESSION_BUS_ADDRESS", "XDG_SESSION_TYPE", "GDK_BACKEND", "QT_QPA_PLATFORM", "GDK_SCALE", "QT_SCALE_FACTOR":
		default:
			s.env = append(s.env, e)
		}
	}
	size := strconv.Itoa(int(s.scale))
	s.env = append(s.env, "DISPLAY="+s.display, "XAUTHORITY="+auth, "XDG_SESSION_TYPE=x11", "GDK_BACKEND=x11", "QT_QPA_PLATFORM=xcb",
		"GDK_SCALE="+size, "QT_SCALE_FACTOR="+size, "NO_AT_BRIDGE=1", "MOZ_ENABLE_WAYLAND=0")
	return nil
}

type nowhere struct{}

func (nowhere) Write(b []byte) (int, error) { return len(b), nil }

func (s *screen) atom(name string) xproto.Atom {
	if a, ok := s.atoms[name]; ok {
		return a
	}
	if r, err := xproto.InternAtom(s.x, false, uint16(len(name)), name).Reply(); err == nil {
		s.atoms[name] = r.Atom
	}
	return s.atoms[name]
}

func (s *screen) manage() error {
	info := xproto.Setup(s.x).DefaultScreen(s.x)
	s.root = info.Root
	if err := xtest.Init(s.x); err != nil {
		return err
	}
	if err := xproto.ChangeWindowAttributesChecked(s.x, s.root, xproto.CwEventMask,
		[]uint32{xproto.EventMaskSubstructureRedirect | xproto.EventMaskSubstructureNotify}).Check(); err != nil {
		return err
	}
	for _, n := range []string{"UTF8_STRING", "WM_PROTOCOLS", "WM_DELETE_WINDOW", "_NET_WM_NAME", "_NET_WM_WINDOW_TYPE", "_NET_WM_WINDOW_TYPE_NORMAL", "_NET_WM_STATE", "_NET_ACTIVE_WINDOW", "_NET_SUPPORTED", "_NET_SUPPORTING_WM_CHECK"} {
		s.atom(n) // all now: the map is only read from here on
	}
	var err error
	if s.clip, err = newClipboard(s.x, func(t string) {
		if s.anywhere {
			s.keep(t)
		} else if s.l != nil {
			go s.l.SendValue("copied", t)
		}
	}); err != nil {
		return err
	}
	id := binary.LittleEndian.AppendUint32(nil, uint32(s.clip.win))
	for _, w := range []xproto.Window{s.root, s.clip.win} {
		xproto.ChangeProperty(s.x, xproto.PropModeReplace, w, s.atom("_NET_SUPPORTING_WM_CHECK"), xproto.AtomWindow, 32, 1, id)
	}
	name := []byte("Trace Engine")
	xproto.ChangeProperty(s.x, xproto.PropModeReplace, s.clip.win, s.atom("_NET_WM_NAME"), s.atom("UTF8_STRING"), 8, uint32(len(name)), name)
	if s.kb, err = newKeyboard(s); err != nil {
		return err
	}
	_ = randr.Init(s.x)
	s.resizeX()
	return nil
}

// resizeX makes the hidden screen the size of the window, so an app keeps
// its menus where they can be seen. Where that can't be done the screen
// stays larger and only the window's part of it is sent.
func (s *screen) resizeX() {
	r, err := randr.GetScreenResources(s.x, s.root).Reply()
	if err != nil || len(r.Crtcs) == 0 || len(r.Outputs) == 0 {
		return
	}
	name := strconv.Itoa(s.w) + "x" + strconv.Itoa(s.h)
	mode := randr.Mode(0)
	names := r.Names
	for _, m := range r.Modes {
		n := string(names[:m.NameLen])
		names = names[m.NameLen:]
		if n == name {
			mode = randr.Mode(m.Id)
		}
	}
	if mode == 0 {
		info := randr.ModeInfo{Width: uint16(s.w), Height: uint16(s.h), DotClock: uint32(s.w * s.h * 60), HsyncStart: uint16(s.w), HsyncEnd: uint16(s.w), Htotal: uint16(s.w),
			VsyncStart: uint16(s.h), VsyncEnd: uint16(s.h), Vtotal: uint16(s.h), NameLen: uint16(len(name))}
		c, err := randr.CreateMode(s.x, s.root, info, name).Reply()
		if err != nil {
			return
		}
		mode = c.Mode
		if randr.AddOutputModeChecked(s.x, r.Outputs[0], mode).Check() != nil {
			return
		}
	}
	set := func(m randr.Mode, outs []randr.Output) {
		_, _ = randr.SetCrtcConfig(s.x, r.Crtcs[0], 0, 0, 0, 0, m, randr.RotationRotate0, outs).Reply()
	}
	// The screen may not be smaller than what is shown on it: off, sized, on.
	set(0, nil)
	_ = randr.SetScreenSizeChecked(s.x, s.root, uint16(s.w), uint16(s.h), uint32(max(1, s.w/4)), uint32(max(1, s.h/4))).Check()
	set(mode, r.Outputs[:1])
}

func (s *screen) startApp() error {
	args := s.app.args
	if s.app.terminal {
		for _, t := range []string{"x-terminal-emulator", "xterm"} {
			if _, err := exec.LookPath(t); err == nil {
				args = append([]string{t, "-e"}, args...)
				break
			}
		}
	}
	// A session of its own, so an app already open on this computer's own
	// screen doesn't open its new window there.
	if p, err := exec.LookPath("dbus-run-session"); err == nil {
		// The session's address is kept, for visit.
		args = append([]string{p, "--", "sh", "-c", `echo "$DBUS_SESSION_BUS_ADDRESS" >"$0"; exec "$@"`, filepath.Join(s.dir, "bus")}, args...)
	}
	s.cmd = exec.Command(args[0], args[1:]...)
	s.cmd.Env = s.env
	s.cmd.Dir, _ = os.UserHomeDir()
	s.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := s.cmd.Start(); err != nil {
		return err
	}
	go func() { _ = s.cmd.Wait(); s.end("") }()
	return nil
}

// visit opens a web page in the app: a browser started again with a page
// hands it to the one already open, and ends.
func (s *screen) visit(page string) {
	u, err := url.Parse(page)
	if err != nil || !s.app.Web || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return
	}
	cmd := exec.Command(s.app.args[0], append(s.app.args[1:len(s.app.args):len(s.app.args)], u.String())...)
	cmd.Env = s.env
	if bus, err := os.ReadFile(filepath.Join(s.dir, "bus")); err == nil {
		cmd.Env = append(s.env[:len(s.env):len(s.env)], "DBUS_SESSION_BUS_ADDRESS="+strings.TrimSpace(string(bus)))
	}
	cmd.Dir, _ = os.UserHomeDir()
	if cmd.Start() == nil {
		go func() { _ = cmd.Wait() }()
	}
}

// end finishes the app, telling whoever is looking.
func (s *screen) end(why string) {
	s.mu.Lock()
	l := s.l
	s.l = nil
	s.mu.Unlock()
	if l != nil {
		if why != "" {
			_ = l.SendValue("problem", why)
		}
		_ = l.Send("closed", nil)
	}
	s.stop()
}

func (s *screen) stop() {
	s.once.Do(func() {
		close(s.done)
		s.mu.Lock()
		if s.halt != nil {
			s.halt()
		}
		if s.hush != nil {
			s.hush()
		}
		s.mu.Unlock()
		for _, c := range []*exec.Cmd{s.cmd, s.xvfb, s.pulse} {
			if c != nil && c.Process != nil {
				_ = syscall.Kill(-c.Process.Pid, syscall.SIGTERM)
			}
		}
		if s.x != nil {
			s.x.Close()
		}
		time.AfterFunc(5*time.Second, func() {
			for _, c := range []*exec.Cmd{s.cmd, s.xvfb, s.pulse} {
				if c != nil && c.Process != nil && c.ProcessState == nil {
					_ = syscall.Kill(-c.Process.Pid, syscall.SIGKILL)
				}
			}
			os.RemoveAll(s.dir)
		})
	})
}

// join starts showing the app to l, instead of to anyone it was shown to.
func (s *screen) join(l *Link) {
	s.mu.Lock()
	old := s.l
	s.l = l
	if s.hush != nil {
		s.hush()
	}
	s.hush = s.listen(l.SendSound)
	l.Sound = nil
	if m := s.mic; m != nil {
		l.Sound = m.play
		if s.records {
			go l.SendValue("microphone", true)
		}
	}
	if s.sized {
		s.showLocked()
	}
	s.mu.Unlock()
	if old != nil && old != l {
		_ = old.SendValue("problem", "It's now open on another of your computers.")
		_ = old.Send("closed", nil)
	}
}

// leave stops showing it. The app stays open.
func (s *screen) leave(l *Link) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.l != l {
		return
	}
	s.l = nil
	if s.halt != nil {
		s.halt()
		s.halt = nil
	}
	if s.hush != nil {
		s.hush()
		s.hush = nil
	}
	s.kb.free()
}

// showLocked says what the window is and sends pictures of it from now on.
func (s *screen) showLocked() {
	if s.halt != nil {
		s.halt()
		s.halt = nil
	}
	if s.l == nil {
		return
	}
	s.sayWindow()
	if halt, err := s.record(s.w, s.h, s.l.SendPicture); err == nil {
		s.halt = halt
	}
}

func (s *screen) sayWindow() {
	if s.l != nil {
		go s.l.Send("window", map[string]any{"title": s.title, "width": float64(s.w) / s.scale, "height": float64(s.h) / s.scale})
	}
}

// askToClose closes the front window as its close button would, so an app
// with unsaved work can say so.
func (s *screen) askToClose() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.wins) == 0 {
		go s.end("")
		return
	}
	s.closeWin(s.wins[len(s.wins)-1].id)
}

func (s *screen) closeWin(w xproto.Window) {
	del := s.atom("WM_DELETE_WINDOW")
	if r, err := xproto.GetProperty(s.x, false, w, s.atom("WM_PROTOCOLS"), xproto.AtomAtom, 0, 32).Reply(); err == nil {
		for i := 0; i+4 <= len(r.Value); i += 4 {
			if xproto.Atom(binary.LittleEndian.Uint32(r.Value[i:])) == del {
				e := xproto.ClientMessageEvent{Format: 32, Window: w, Type: s.atom("WM_PROTOCOLS"),
					Data: xproto.ClientMessageDataUnionData32New([]uint32{uint32(del), 0, 0, 0, 0})}
				xproto.SendEvent(s.x, false, w, 0, string(e.Bytes()))
				return
			}
		}
	}
	xproto.KillClient(s.x, uint32(w))
}

// input is the pointer, keys, size and clipboard from the person.
func (s *screen) input(m *Message, a Args) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch m.Name {
	case "visit":
		var u string
		if m.Value(&u) {
			s.visit(u)
		}
	case "pointer":
		var p Pointer
		if !m.Value(&p) || !finite(p.X, p.Y) {
			return
		}
		s.move(p.X, p.Y)
		button := byte(1)
		if p.Button == 1 {
			button = 3
		}
		switch p.Kind {
		case "down":
			s.kb.hold(p.Flags&flagShift != 0, p.Flags&(flagCtrl|flagCmd) != 0, false)
			xtest.FakeInput(s.x, xproto.ButtonPress, button, 0, s.root, 0, 0, 0)
		case "up":
			xtest.FakeInput(s.x, xproto.ButtonRelease, button, 0, s.root, 0, 0, 0)
		}
	case "scroll":
		if !finite(a.X, a.Y, a.DX, a.DY) || math.Abs(a.DX) > 1e4 || math.Abs(a.DY) > 1e4 {
			return
		}
		s.move(a.X, a.Y)
		s.sx, s.sy = s.sx+a.DX, s.sy+a.DY
		const step = 24 // points for each click of a wheel
		for ; math.Abs(s.sy) >= step; s.sy -= math.Copysign(step, s.sy) {
			s.wheel(s.sy > 0, 4, 5)
		}
		for ; math.Abs(s.sx) >= step; s.sx -= math.Copysign(step, s.sx) {
			s.wheel(s.sx > 0, 6, 7)
		}
	case "key":
		s.kb.press(a.Code, a.Down, a.Flags, a.Text)
	case "resize":
		w, h := pixels(a.Width, s.scale, maxW), pixels(a.Height, s.scale, maxH)
		if finite(a.Width, a.Height) && (w != s.w || h != s.h) && s.sized {
			s.size(w, h)
		}
	case "needPicture":
		s.showLocked()
	case "copied":
		var t string
		if m.Value(&t) && len(t) < 1<<20 {
			s.clip.offer(t)
		}
	}
	// Sent to the screen at once, and not held until something needs an answer.
	s.x.Sync()
}

func finite(v ...float64) bool {
	for _, x := range v {
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return false
		}
	}
	return true
}

func (s *screen) move(x, y float64) {
	px, py := min(1, max(0, x))*float64(s.w-1), min(1, max(0, y))*float64(s.h-1)
	xtest.FakeInput(s.x, xproto.MotionNotify, 0, 0, s.root, int16(px), int16(py), 0)
}

func (s *screen) wheel(first bool, a, b byte) {
	if !first {
		a = b
	}
	xtest.FakeInput(s.x, xproto.ButtonPress, a, 0, s.root, 0, 0, 0)
	xtest.FakeInput(s.x, xproto.ButtonRelease, a, 0, s.root, 0, 0, 0)
}

// size changes the window, and the screen with it.
func (s *screen) size(w, h int) {
	s.w, s.h = w, h
	s.resizeX()
	for _, x := range s.wins {
		s.place(x)
	}
	s.showLocked()
}

// place puts a window where it goes: a main one over the whole screen, a
// dialog in the middle.
func (s *screen) place(x *win) {
	px, py := 0, 0
	if x.main {
		x.w, x.h = s.w, s.h
	} else {
		x.w, x.h = min(x.w, s.w), min(x.h, s.h)
		px, py = (s.w-x.w)/2, (s.h-x.h)/2
	}
	xproto.ConfigureWindow(s.x, x.id, xproto.ConfigWindowX|xproto.ConfigWindowY|xproto.ConfigWindowWidth|xproto.ConfigWindowHeight|xproto.ConfigWindowBorderWidth,
		[]uint32{uint32(px), uint32(py), uint32(x.w), uint32(x.h), 0})
}

func (s *screen) focus() {
	if len(s.wins) == 0 {
		return
	}
	x := s.wins[len(s.wins)-1]
	xproto.ConfigureWindow(s.x, x.id, xproto.ConfigWindowStackMode, []uint32{xproto.StackModeAbove})
	xproto.SetInputFocus(s.x, xproto.InputFocusPointerRoot, x.id, xproto.TimeCurrentTime)
	xproto.ChangeProperty(s.x, xproto.PropModeReplace, s.root, s.atom("_NET_ACTIVE_WINDOW"), xproto.AtomWindow, 32, 1, binary.LittleEndian.AppendUint32(nil, uint32(x.id)))
}

func (s *screen) isMain(w xproto.Window) bool {
	if r, err := xproto.GetProperty(s.x, false, w, xproto.AtomWmTransientFor, xproto.AtomWindow, 0, 1).Reply(); err == nil && len(r.Value) == 4 && binary.LittleEndian.Uint32(r.Value) != 0 {
		return false
	}
	r, err := xproto.GetProperty(s.x, false, w, s.atom("_NET_WM_WINDOW_TYPE"), xproto.AtomAtom, 0, 8).Reply()
	return err != nil || len(r.Value) < 4 || xproto.Atom(binary.LittleEndian.Uint32(r.Value)) == s.atom("_NET_WM_WINDOW_TYPE_NORMAL")
}

func (s *screen) readTitle(w xproto.Window) string {
	for _, p := range []xproto.Atom{s.atom("_NET_WM_NAME"), xproto.AtomWmName} {
		if r, err := xproto.GetProperty(s.x, false, w, p, xproto.GetPropertyTypeAny, 0, 256).Reply(); err == nil && len(r.Value) > 0 {
			return strings.ToValidUTF8(string(r.Value), "")
		}
	}
	return ""
}

// events is what the app does with its windows and the clipboard.
func (s *screen) events() {
	for {
		e, xerr := s.x.WaitForEvent()
		if e == nil && xerr == nil {
			return
		}
		if e == nil {
			continue // a window that went away meanwhile
		}
		s.mu.Lock()
		s.event(e)
		s.mu.Unlock()
	}
}

func (s *screen) event(e xgb.Event) {
	switch e := e.(type) {
	case xproto.MapRequestEvent:
		s.shown(e.Window)
	case xproto.ConfigureRequestEvent:
		s.asked(e)
	case xproto.UnmapNotifyEvent:
		s.gone(e.Window)
	case xproto.DestroyNotifyEvent:
		s.gone(e.Window)
	case xproto.KeyPressEvent: // only the grabbed key comes here
		s.pasted()
	case xproto.PropertyNotifyEvent:
		if e.Atom == s.atom("_NET_WM_NAME") || e.Atom == xproto.AtomWmName {
			for _, x := range s.wins {
				if x.id == e.Window {
					x.title = s.readTitle(x.id)
				}
			}
			s.retitle()
		}
	default:
		s.clip.event(e)
	}
}

func (s *screen) shown(id xproto.Window) {
	for _, x := range s.wins {
		if x.id == id {
			xproto.MapWindow(s.x, id)
			return
		}
	}
	x := &win{id: id, main: s.isMain(id), title: s.readTitle(id), w: 400, h: 300}
	if g, err := xproto.GetGeometry(s.x, xproto.Drawable(id)).Reply(); err == nil {
		x.w, x.h = int(g.Width), int(g.Height)
	}
	xproto.ChangeWindowAttributes(s.x, id, xproto.CwEventMask, []uint32{xproto.EventMaskPropertyChange})
	first := !s.sized
	s.wins = append(s.wins, x)
	if first {
		// The app chooses its first size, as it would on a desktop.
		s.sized = true
		w, h := pixels(float64(x.w), 1, s.w), pixels(float64(x.h), 1, s.h)
		s.w, s.h = w, h
		s.resizeX()
	}
	s.place(x)
	xproto.MapWindow(s.x, id)
	s.focus()
	if first {
		s.showLocked()
	}
	s.retitle()
}

func (s *screen) asked(e xproto.ConfigureRequestEvent) {
	for _, x := range s.wins {
		if x.id != e.Window {
			continue
		}
		if !x.main {
			if e.ValueMask&xproto.ConfigWindowWidth != 0 {
				x.w = int(e.Width)
			}
			if e.ValueMask&xproto.ConfigWindowHeight != 0 {
				x.h = int(e.Height)
			}
		}
		s.place(x)
		// An app told nothing changed still waits to hear it.
		px, py := (s.w-x.w)/2, (s.h-x.h)/2
		n := xproto.ConfigureNotifyEvent{Event: x.id, Window: x.id, X: int16(px), Y: int16(py), Width: uint16(x.w), Height: uint16(x.h)}
		xproto.SendEvent(s.x, false, x.id, xproto.EventMaskStructureNotify, string(n.Bytes()))
		return
	}
	// Not shown yet: as it asks.
	var v []uint32
	for _, f := range []struct {
		bit uint16
		v   uint32
	}{{xproto.ConfigWindowX, uint32(int32(e.X))}, {xproto.ConfigWindowY, uint32(int32(e.Y))}, {xproto.ConfigWindowWidth, uint32(e.Width)},
		{xproto.ConfigWindowHeight, uint32(e.Height)}, {xproto.ConfigWindowBorderWidth, uint32(e.BorderWidth)}, {xproto.ConfigWindowSibling, uint32(e.Sibling)}, {xproto.ConfigWindowStackMode, uint32(e.StackMode)}} {
		if e.ValueMask&f.bit != 0 {
			v = append(v, f.v)
		}
	}
	xproto.ConfigureWindow(s.x, e.Window, e.ValueMask, v)
}

func (s *screen) gone(id xproto.Window) {
	for i, x := range s.wins {
		if x.id != id {
			continue
		}
		s.wins = append(s.wins[:i], s.wins[i+1:]...)
		s.focus()
		s.retitle()
		if len(s.wins) == 0 {
			// Some apps close one window just before they show the next.
			time.AfterFunc(1500*time.Millisecond, func() {
				s.mu.Lock()
				none := len(s.wins) == 0
				s.mu.Unlock()
				if none {
					s.end("")
				}
			})
		}
		return
	}
}

func (s *screen) retitle() {
	t := s.app.Name
	for _, x := range s.wins {
		if x.main && x.title != "" {
			t = x.title
		}
	}
	if t != s.title {
		s.title = t
		s.sayWindow()
	}
}
