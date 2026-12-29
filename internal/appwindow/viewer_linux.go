package appwindow

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/shm"
	"github.com/jezek/xgb/xproto"
	"golang.org/x/sys/unix"
)

// View shows an app that runs on another computer in a window here, until
// either closes.
func View(ctx context.Context, l *Link, s Shown) error {
	app, name, from := s.App, s.Name, s.From
	if os.Getenv("DISPLAY") == "" {
		return errors.New("This computer has no screen to show an app on. Run this on the one you're sitting at.")
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		return errors.New("Showing an app here needs ffmpeg. Install it and try again.")
	}
	xgb.Logger.SetOutput(nowhere{})
	x, err := xgb.NewConn()
	if err != nil {
		return err
	}
	defer x.Close()
	v := &viewer{l: l, x: x, name: name, from: from, shown: s, up: make(chan struct{})}
	defer func() { v.dec.stop() }()
	var sp speaker
	l.Sound = sp.play
	info := xproto.Setup(x).DefaultScreen(x)
	v.depth = info.RootDepth
	if v.win, err = xproto.NewWindowId(x); err != nil {
		return err
	}
	v.w, v.h = 640, 480
	xproto.CreateWindow(x, 0, v.win, info.Root, 0, 0, uint16(v.w), uint16(v.h), 0, xproto.WindowClassInputOutput, info.RootVisual, xproto.CwEventMask,
		[]uint32{xproto.EventMaskKeyPress | xproto.EventMaskKeyRelease | xproto.EventMaskButtonPress | xproto.EventMaskButtonRelease | xproto.EventMaskPointerMotion |
			xproto.EventMaskStructureNotify | xproto.EventMaskExposure | xproto.EventMaskFocusChange})
	if v.gc, err = xproto.NewGcontextId(x); err != nil {
		return err
	}
	xproto.CreateGC(x, v.gc, xproto.Drawable(v.win), xproto.GcGraphicsExposures, []uint32{0})
	v.useShm = shm.Init(x) == nil
	atom := func(n string) xproto.Atom {
		r, err := xproto.InternAtom(x, false, uint16(len(n)), n).Reply()
		if err != nil {
			return 0
		}
		return r.Atom
	}
	v.protocols, v.del, v.utf8, v.netName = atom("WM_PROTOCOLS"), atom("WM_DELETE_WINDOW"), atom("UTF8_STRING"), atom("_NET_WM_NAME")
	xproto.ChangeProperty(x, xproto.PropModeReplace, v.win, v.protocols, xproto.AtomAtom, 32, 1, binary.LittleEndian.AppendUint32(nil, uint32(v.del)))
	if v.clip, err = newClipboard(x, func(t string) {
		if len(t) < 1<<20 && t != v.sent {
			v.sent = t
			_ = l.SendValue("copied", t)
		}
	}); err != nil {
		return err
	}
	v.clip.onAsk = true
	if v.keys, err = xproto.GetKeyboardMapping(x, xproto.Setup(x).MinKeycode, byte(xproto.Setup(x).MaxKeycode-xproto.Setup(x).MinKeycode+1)).Reply(); err != nil {
		return err
	}
	v.min = xproto.Setup(x).MinKeycode

	over := make(chan error, 3)
	done := make(chan struct{})
	defer close(done)
	go v.pages(done)
	defer context.AfterFunc(ctx, func() { over <- nil })()
	go func() { over <- v.receive() }()
	go func() { over <- v.events() }()
	_ = l.Send("screen", map[string]any{"width": min(1100, float64(info.WidthInPixels)), "height": min(720, float64(info.HeightInPixels)), "scale": 1, "h264": true})
	_ = l.Send("open", map[string]any{"bundleID": app})
	err = <-over
	l.Close()
	return err
}

type viewer struct {
	shown      Shown
	up         chan struct{} // closed once its window is there
	l          *Link
	x          *xgb.Conn
	win        xproto.Window
	gc         xproto.Gcontext
	depth      byte
	name, from string
	useShm     bool
	clip       *clipboard
	sent       string // last copied text to or from the other computer
	keys       *xproto.GetKeyboardMappingReply
	min        xproto.Keycode

	protocols, del, utf8, netName xproto.Atom

	mu     sync.Mutex
	w, h   int
	told   [2]int // the size last heard from, or sent to, the other computer
	mapped bool
	dec    *decoder
	asked  time.Time
	resize *time.Timer
}

func (v *viewer) receive() error {
	why := errors.New("The connection to " + v.from + " ended. The app is still open there.")
	for {
		m, p, err := v.l.Receive()
		if err != nil {
			return why
		}
		if p != nil {
			v.picture(p)
			continue
		}
		switch m.Name {
		case "window":
			a := m.Args()
			v.window(a, m)
		case "problem":
			var t string
			m.Value(&t)
			why = errors.New(t)
			if !v.mapped {
				return why
			}
		case "copied":
			var t string
			if m.Value(&t) {
				v.sent = t
				v.clip.offer(t)
				v.x.Sync()
			}
		case "closed":
			return nil
		}
	}
}

func (v *viewer) window(a Args, m *Message) {
	var t struct{ Title string }
	_ = json.Unmarshal(m.Body, &t)
	if t.Title == "" {
		t.Title = v.name
	}
	title := []byte(t.Title + " (on " + v.from + ")")
	xproto.ChangeProperty(v.x, xproto.PropModeReplace, v.win, v.netName, v.utf8, 8, uint32(len(title)), title)
	xproto.ChangeProperty(v.x, xproto.PropModeReplace, v.win, xproto.AtomWmName, xproto.AtomString, 8, uint32(len(title)), title)
	w, h := int(a.Width), int(a.Height)
	v.mu.Lock()
	if w > 0 && h > 0 && w < 1<<14 && h < 1<<14 && v.told != [2]int{w, h} {
		v.told = [2]int{w, h}
		xproto.ConfigureWindow(v.x, v.win, xproto.ConfigWindowWidth|xproto.ConfigWindowHeight, []uint32{uint32(w), uint32(h)})
	}
	if !v.mapped {
		v.mapped = true
		xproto.MapWindow(v.x, v.win)
		close(v.up)
		if v.shown.Opened != nil {
			v.shown.Opened()
		}
	}
	v.mu.Unlock()
	v.x.Sync()
}

// pages opens each web page the person sends the app, and brings the window
// forward.
func (v *viewer) pages(done <-chan struct{}) {
	select {
	case <-v.up:
	case <-done:
		return
	}
	for {
		select {
		case p, ok := <-v.shown.Pages:
			if !ok {
				return
			}
			if p != "" {
				_ = v.l.SendValue("visit", p)
			}
			v.front()
		case <-done:
			return
		}
	}
}

func (v *viewer) front() {
	r, err := xproto.InternAtom(v.x, false, 18, "_NET_ACTIVE_WINDOW").Reply()
	if err != nil {
		return
	}
	e := xproto.ClientMessageEvent{Format: 32, Window: v.win, Type: r.Atom, Data: xproto.ClientMessageDataUnionData32New([]uint32{2, 0, 0, 0, 0})}
	xproto.SendEvent(v.x, false, xproto.Setup(v.x).DefaultScreen(v.x).Root, xproto.EventMaskSubstructureNotify|xproto.EventMaskSubstructureRedirect, string(e.Bytes()))
	xproto.ConfigureWindow(v.x, v.win, xproto.ConfigWindowStackMode, []uint32{xproto.StackModeAbove})
	v.x.Sync()
}

func (v *viewer) picture(p *Picture) {
	if p.Codec != H264 {
		return
	}
	if d := v.dec; p.Setup != nil && p.Width%2 == 0 && p.Height%2 == 0 && (d == nil || d.w != p.Width || d.h != p.Height) {
		d.stop()
		var err error
		if v.dec, err = newDecoder(p.Width, p.Height, v.newCanvas(p.Width, p.Height)); err != nil {
			v.dec = nil
		}
	}
	if v.dec != nil {
		v.dec.feed(p)
	}
}

// newCanvas returns where decoded pictures w by h go: memory shared with
// the display when it is on this computer, else sent to it.
func (v *viewer) newCanvas(w, h int) canvas {
	size := w * h * 4
	if v.useShm {
		if m, err := newSharedMem(v.x, size); err == nil {
			return canvas{m.mem, func() {
				shm.PutImage(v.x, xproto.Drawable(v.win), v.gc, uint16(w), uint16(h), 0, 0, uint16(w), uint16(h), 0, 0, v.depth, xproto.ImageFormatZPixmap, 0, m.seg, 0)
				v.x.Sync() // the next picture must not go over this one
			}, m.free}
		}
	}
	mem := make([]byte, size)
	rows := max(1, 200<<10/(w*4))
	return canvas{mem, func() {
		for y := 0; y < h; y += rows {
			n := min(rows, h-y)
			xproto.PutImage(v.x, xproto.ImageFormatZPixmap, xproto.Drawable(v.win), v.gc, uint16(w), uint16(n), 0, int16(y), 0, v.depth, mem[y*w*4:(y+n)*w*4])
		}
	}, func() {}}
}

type canvas struct {
	mem  []byte
	show func()
	free func()
}

// decoder turns pictures into pixels with ffmpeg.
type decoder struct {
	began time.Time
	w, h  int
	cmd   *exec.Cmd
	in    io.WriteCloser
	mu    sync.Mutex
	drawn bool
	to    canvas
}

func newDecoder(w, h int, to canvas) (*decoder, error) {
	d := &decoder{w: w, h: h, to: to}
	d.cmd = exec.Command("ffmpeg", "-hide_banner", "-loglevel", "quiet", "-probesize", "32", "-analyzeduration", "0", "-flags", "low_delay",
		"-threads", "1", "-f", "flv", "-i", "pipe:0", "-fps_mode", "passthrough", "-threads", "1", "-f", "rawvideo", "-pix_fmt", "yuv420p", "-flush_packets", "1", "pipe:1")
	// One thread on both sides: with more, ffmpeg keeps a picture back.
	var err error
	if d.in, err = d.cmd.StdinPipe(); err != nil {
		return nil, err
	}
	out, err := d.cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := d.cmd.Start(); err != nil {
		return nil, err
	}
	if o, ok := out.(*os.File); ok {
		_, _ = unix.FcntlInt(o.Fd(), unix.F_SETPIPE_SZ, 1<<20)
	}
	go func() {
		yuv := make([]byte, w*h*3/2)
		for {
			if _, err := io.ReadFull(out, yuv); err != nil {
				break
			}
			d.mu.Lock()
			fromYUV(yuv, to.mem, w, h)
			d.drawn = true
			to.show()
			d.mu.Unlock()
		}
		_ = d.cmd.Wait()
		d.mu.Lock()
		d.drawn = false
		to.free()
		d.mu.Unlock()
	}()
	return d, nil
}

// feed gives it a picture, in FLV: that says how long each one is, so none
// is kept until the next arrives.
func (d *decoder) feed(p *Picture) {
	var b []byte
	if d.began.IsZero() {
		d.began = time.Now()
		b = append(b, 'F', 'L', 'V', 1, 1, 0, 0, 0, 9, 0, 0, 0, 0)
	}
	if len(p.Setup) >= 2 && len(p.Setup[0]) > 3 {
		sps, pps := p.Setup[0], p.Setup[1]
		c := append([]byte{1, sps[1], sps[2], sps[3], 0xff, 0xe1}, byte(len(sps)>>8), byte(len(sps)))
		c = append(append(c, sps...), 1, byte(len(pps)>>8), byte(len(pps)))
		b = d.tag(b, 0x17, 0, append(c, pps...))
	}
	kind := byte(0x27)
	if p.Setup != nil {
		kind = 0x17
	}
	_, _ = d.in.Write(d.tag(b, kind, 1, p.Data))
}

func (d *decoder) tag(b []byte, kind, what byte, data []byte) []byte {
	n, t := len(data)+5, uint32(time.Since(d.began).Milliseconds())
	b = append(b, 9, byte(n>>16), byte(n>>8), byte(n), byte(t>>16), byte(t>>8), byte(t), byte(t>>24), 0, 0, 0, kind, what, 0, 0, 0)
	return binary.BigEndian.AppendUint32(append(b, data...), uint32(n+11))
}

// redraw shows the last picture again, after something covered the window.
func (d *decoder) redraw() {
	if d == nil {
		return
	}
	d.mu.Lock()
	if d.drawn {
		d.to.show()
	}
	d.mu.Unlock()
}

func (d *decoder) stop() {
	if d != nil {
		d.in.Close()
		_ = d.cmd.Process.Kill()
	}
}

func (v *viewer) events() error {
	var clicks int
	var lastClick time.Time
	var lastAt [2]int16
	for {
		e, xerr := v.x.WaitForEvent()
		if e == nil && xerr == nil {
			return nil
		}
		switch e := e.(type) {
		case xproto.ExposeEvent:
			if e.Count == 0 {
				v.dec.redraw()
			}
		case xproto.ConfigureNotifyEvent:
			v.sized(int(e.Width), int(e.Height))
		case xproto.MotionNotifyEvent:
			k := "move"
			if e.State&(xproto.KeyButMaskButton1|xproto.KeyButMaskButton3) != 0 {
				k = "drag"
			}
			v.pointer(k, e.EventX, e.EventY, 0, 0, e.State)
		case xproto.ButtonPressEvent:
			switch e.Detail {
			case 1, 3:
				if time.Since(lastClick) > 400*time.Millisecond || abs(e.EventX-lastAt[0]) > 4 || abs(e.EventY-lastAt[1]) > 4 {
					clicks = 0
				}
				clicks, lastClick, lastAt = clicks+1, time.Now(), [2]int16{e.EventX, e.EventY}
				v.pointer("down", e.EventX, e.EventY, int(e.Detail)/2, clicks, e.State)
			case 4, 5, 6, 7:
				dx, dy := 0.0, 0.0
				switch e.Detail {
				case 4:
					dy = 48
				case 5:
					dy = -48
				case 6:
					dx = 48
				case 7:
					dx = -48
				}
				x, y := v.share(e.EventX, e.EventY)
				_ = v.l.Send("scroll", map[string]any{"x": x, "y": y, "dx": dx, "dy": dy})
			}
		case xproto.ButtonReleaseEvent:
			if e.Detail == 1 || e.Detail == 3 {
				v.pointer("up", e.EventX, e.EventY, int(e.Detail)/2, clicks, e.State)
			}
		case xproto.MappingNotifyEvent: // another keyboard layout
			if k, err := xproto.GetKeyboardMapping(v.x, v.min, byte(xproto.Setup(v.x).MaxKeycode-v.min+1)).Reply(); err == nil {
				v.keys = k
			}
		case xproto.KeyPressEvent:
			v.key(e.Detail, e.State, true)
		case xproto.KeyReleaseEvent:
			v.key(e.Detail, e.State, false)
		case xproto.FocusInEvent:
			v.clip.ask() // what was copied here meanwhile
		case xproto.ClientMessageEvent:
			if e.Type == v.protocols && xproto.Atom(e.Data.Data32[0]) == v.del {
				// As on a Mac: once asks the app, twice just closes this window.
				if time.Since(v.asked) < 6*time.Second {
					return nil
				}
				v.asked = time.Now()
				_ = v.l.Send("close", nil)
			}
		case nil:
		default:
			v.clip.event(e)
		}
	}
}

func abs(v int16) int16 { return max(v, -v) }

func (v *viewer) sized(w, h int) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.w, v.h = w, h
	if !v.mapped || v.told == [2]int{w, h} {
		return
	}
	if v.resize != nil {
		v.resize.Stop()
	}
	v.resize = time.AfterFunc(150*time.Millisecond, func() { // once it settles
		v.mu.Lock()
		w, h := v.w, v.h
		v.told = [2]int{w, h}
		v.mu.Unlock()
		_ = v.l.Send("resize", map[string]any{"width": w, "height": h})
	})
}

func (v *viewer) share(x, y int16) (float64, float64) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return float64(x) / float64(max(1, v.w)), float64(y) / float64(max(1, v.h))
}

func (v *viewer) pointer(kind string, x, y int16, button, clicks int, state uint16) {
	px, py := v.share(x, y)
	_ = v.l.SendValue("pointer", Pointer{Kind: kind, X: px, Y: py, Button: button, Clicks: clicks, Flags: macFlags(state, false)})
}

// macFlags turns X's modifiers into a Mac's. Control is Command there, so
// the shortcuts somebody at Linux knows do what they expect on a Mac, and
// another Linux turns it back. With the arrows it moves by word: Option.
func macFlags(state uint16, moving bool) (f uint64) {
	if state&xproto.ModMaskShift != 0 {
		f |= flagShift
	}
	if state&xproto.ModMaskControl != 0 {
		if moving {
			f |= flagOpt
		} else {
			f |= flagCmd
		}
	}
	if state&xproto.ModMask1 != 0 {
		f |= flagOpt
	}
	if state&xproto.ModMask4 != 0 {
		f |= flagCtrl
	}
	return f
}

var macNamed = func() map[xproto.Keysym]uint16 {
	m := map[xproto.Keysym]uint16{0xfe20: 48}
	for c, s := range namedKeys {
		m[s] = c
	}
	return m
}()

func (v *viewer) key(code xproto.Keycode, state uint16, down bool) {
	per := int(v.keys.KeysymsPerKeycode)
	row := v.keys.Keysyms[int(code-v.min)*per:][:per]
	if c, ok := macNamed[row[0]]; ok {
		moving := c >= 123 && c <= 126 || c == 51 || c == 117
		_ = v.l.Send("key", map[string]any{"code": c, "down": down, "flags": macFlags(state, moving), "text": ""})
		return
	}
	if row[0] >= 0xffe1 && row[0] <= 0xffee { // a modifier: keys carry them
		if !down {
			_ = v.l.Send("key", map[string]any{"code": 56, "down": false, "flags": 0, "text": ""})
		}
		return
	}
	shift := state&xproto.ModMaskShift != 0
	col := int(state>>13&3) * 2
	if state&xproto.ModMask5 != 0 {
		col += 4
	}
	at := func(i int) xproto.Keysym {
		if i < per && row[i] != 0 {
			return row[i]
		}
		return row[i%2%per]
	}
	sym := at(col)
	letter := sym >= 'a' && sym <= 'z' || sym >= 0xe0 && sym <= 0xfe
	if shift != (letter && state&xproto.ModMaskLock != 0) {
		if up := at(col + 1); up != 0 {
			sym = up
		}
	}
	text := ""
	switch {
	case sym >= 0x20 && sym <= 0xff:
		text = string(rune(sym))
	case sym&0xff000000 == 0x01000000:
		text = string(rune(sym & 0xffffff))
	case sym == 0x20ac:
		text = "€"
	}
	place, ok := macPlaces[byte(code)]
	if !ok && text == "" {
		return
	}
	flags := macFlags(state, false)
	if text != "" && state&xproto.ModMask5 != 0 {
		flags &^= flagOpt
	}
	_ = v.l.Send("key", map[string]any{"code": place, "down": down, "flags": flags, "text": text})
}
