package appwindow

import (
	"context"
	"encoding/json"
	"errors"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	gdi32    = windows.NewLazySystemDLL("gdi32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")

	pRegisterClass     = user32.NewProc("RegisterClassExW")
	pCreateWindow      = user32.NewProc("CreateWindowExW")
	pDefWindowProc     = user32.NewProc("DefWindowProcW")
	pGetMessage        = user32.NewProc("GetMessageW")
	pDispatchMessage   = user32.NewProc("DispatchMessageW")
	pPostMessage       = user32.NewProc("PostMessageW")
	pPostQuit          = user32.NewProc("PostQuitMessage")
	pDestroyWindow     = user32.NewProc("DestroyWindow")
	pShowWindow        = user32.NewProc("ShowWindow")
	pSetForeground     = user32.NewProc("SetForegroundWindow")
	pIsIconic          = user32.NewProc("IsIconic")
	pSetWindowPos      = user32.NewProc("SetWindowPos")
	pSetWindowText     = user32.NewProc("SetWindowTextW")
	pInvalidate        = user32.NewProc("InvalidateRect")
	pBeginPaint        = user32.NewProc("BeginPaint")
	pEndPaint          = user32.NewProc("EndPaint")
	pGetClientRect     = user32.NewProc("GetClientRect")
	pScreenToClient    = user32.NewProc("ScreenToClient")
	pAdjustRect        = user32.NewProc("AdjustWindowRectEx")
	pAdjustRectDPI     = user32.NewProc("AdjustWindowRectExForDpi")
	pLoadCursor        = user32.NewProc("LoadCursorW")
	pLoadIcon          = user32.NewProc("LoadIconW")
	pSetCapture        = user32.NewProc("SetCapture")
	pReleaseCapture    = user32.NewProc("ReleaseCapture")
	pGetKeyState       = user32.NewProc("GetKeyState")
	pGetKeyboardState  = user32.NewProc("GetKeyboardState")
	pToUnicode         = user32.NewProc("ToUnicode")
	pGetDoubleClick    = user32.NewProc("GetDoubleClickTime")
	pSystemParameters  = user32.NewProc("SystemParametersInfoW")
	pDPIAware          = user32.NewProc("SetProcessDpiAwarenessContext")
	pDPIForWindow      = user32.NewProc("GetDpiForWindow")
	pOpenClipboard     = user32.NewProc("OpenClipboard")
	pCloseClipboard    = user32.NewProc("CloseClipboard")
	pEmptyClipboard    = user32.NewProc("EmptyClipboard")
	pGetClipboard      = user32.NewProc("GetClipboardData")
	pSetClipboard      = user32.NewProc("SetClipboardData")
	pFormatAvailable   = user32.NewProc("IsClipboardFormatAvailable")
	pRegisterFormat    = user32.NewProc("RegisterClipboardFormatW")
	pClipboardSequence = user32.NewProc("GetClipboardSequenceNumber")
	pStretchDIBits     = gdi32.NewProc("StretchDIBits")
	pStretchMode       = gdi32.NewProc("SetStretchBltMode")
	pGetStockObject    = gdi32.NewProc("GetStockObject")
	pGlobalAlloc       = kernel32.NewProc("GlobalAlloc")
	pGlobalLock        = kernel32.NewProc("GlobalLock")
	pGlobalUnlock      = kernel32.NewProc("GlobalUnlock")
	pGlobalSize        = kernel32.NewProc("GlobalSize")
	pGlobalFree        = kernel32.NewProc("GlobalFree")
	pMoveMemory        = kernel32.NewProc("RtlMoveMemory")
	pGetModule         = kernel32.NewProc("GetModuleHandleW")
)

const (
	wmDestroy, wmSize, wmSetFocus, wmKillFocus, wmPaint, wmClose, wmErase = 0x02, 0x05, 0x07, 0x08, 0x0f, 0x10, 0x14
	wmKeyDown, wmKeyUp, wmSysKeyDown, wmSysKeyUp                          = 0x100, 0x101, 0x104, 0x105
	wmMove, wmLeftDown, wmLeftUp, wmRightDown, wmRightUp                  = 0x200, 0x201, 0x202, 0x204, 0x205
	wmWheel, wmWheelAcross, wmDPIChanged                                  = 0x20a, 0x20e, 0x2e0
	wmDo                                                                  = 0x8001 // run what is waiting in v.todo

	vkBack, vkTab, vkShift, vkControl, vkAlt, vkCapital = 0x08, 0x09, 0x10, 0x11, 0x12, 0x14
	vkLWin, vkRWin, vkF4, vkLControl, vkRAlt            = 0x5b, 0x5c, 0x73, 0xa2, 0xa5

	windowStyle   = 0x00cf0000 // an ordinary window
	unicodeText   = 13
	useDefault    = 0x80000000
	dibRGB        = 0
	srcCopy       = 0x00cc0020
	halftone      = 4
	swpNoMove     = 0x2
	swpNoZ        = 0x4
	swpNoActivate = 0x10
)

type point struct{ x, y int32 }
type rect struct{ left, top, right, bottom int32 }
type winMsg struct {
	hwnd    uintptr
	message uint32
	wparam  uintptr
	lparam  uintptr
	time    uint32
	pt      point
	private uint32
}
type wndClass struct {
	size, style                        uint32
	proc                               uintptr
	clsExtra, wndExtra                 int32
	instance, icon, cursor, background uintptr
	menu, name                         *uint16
	iconSmall                          uintptr
}
type paint struct {
	dc              uintptr
	erase           int32
	area            rect
	restore, update int32
	reserved        [32]byte
}
type bitmapInfo struct {
	size                     uint32
	width, height            int32
	planes, bits             uint16
	compression, imageSize   uint32
	xPerMeter, yPerMeter     int32
	coloursUsed, coloursKept uint32
	colours                  [4]byte
}

// View shows an app that runs on another computer in a window here, until
// either closes.
func View(ctx context.Context, l *Link, s Shown) error {
	runtime.LockOSThread() // a window belongs to the thread that made it
	defer runtime.UnlockOSThread()
	if pDPIAware.Find() == nil {
		pDPIAware.Call(^uintptr(3)) // sharp on every screen: per monitor, version 2
	}
	v := &viewer{l: l, shown: s, end: make(chan struct{})}
	if err := v.create(); err != nil {
		return err
	}
	var sp speaker
	defer sp.stop()
	l.Sound = sp.play
	defer context.AfterFunc(ctx, func() { v.finish(nil) })()
	area := rect{right: 1440, bottom: 900}
	pSystemParameters.Call(0x30 /* the space for windows */, 0, uintptr(unsafe.Pointer(&area)), 0)
	scale := v.scale()
	_ = l.Send("screen", map[string]any{"width": min(1100, float64(area.right-area.left)/scale), "height": min(720, float64(area.bottom-area.top)/scale-40), "scale": scale, "h264": true})
	_ = l.Send("open", map[string]any{"bundleID": s.App})
	read := make(chan struct{})
	go func() { defer close(read); v.receive() }()
	var m winMsg
	for {
		r, _, _ := pGetMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		// Keys are read where they arrive, so nothing turns them into text here.
		pDispatchMessage.Call(uintptr(unsafe.Pointer(&m)))
	}
	close(v.end)
	l.Close()
	<-read
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.why
}

type viewer struct {
	l     *Link
	shown Shown
	hwnd  uintptr
	end   chan struct{}

	mu     sync.Mutex
	todo   []func() // for the window's own thread
	why    error
	over   bool
	pw, ph int    // the picture's size
	px     []byte // and its pixels, BGRX

	// The rest is only used by the window's thread.
	up        bool
	told      [2]int // the size last heard from, or sent to, the other computer
	resize    *time.Timer
	asked     time.Time
	clicks    int
	lastClick time.Time
	lastAt    point
	lastMove  [2]int16
	texts     map[uint32]string // what each key held down typed
	sequence  uintptr           // the clipboard as last seen
	sent      string
}

// showing is the one window this process has.
var showing *viewer

func wide(s string) *uint16 {
	p, err := windows.UTF16PtrFromString(s)
	if err != nil {
		p, _ = windows.UTF16PtrFromString("")
	}
	return p
}

func (v *viewer) create() error {
	v.texts = map[uint32]string{}
	v.sequence, _, _ = pClipboardSequence.Call()
	showing = v
	mod, _, _ := pGetModule.Call(0)
	cursor, _, _ := pLoadCursor.Call(0, 32512)
	icon, _, _ := pLoadIcon.Call(mod, 1)
	if icon == 0 {
		icon, _, _ = pLoadIcon.Call(0, 32512)
	}
	black, _, _ := pGetStockObject.Call(4)
	name := wide("TraceEngineApp")
	c := wndClass{proc: syscall.NewCallback(windowProc), instance: mod, icon: icon, iconSmall: icon, cursor: cursor, background: black, name: name}
	c.size = uint32(unsafe.Sizeof(c))
	pRegisterClass.Call(uintptr(unsafe.Pointer(&c)))
	h, _, err := pCreateWindow.Call(0, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(wide(v.shown.Name))), windowStyle,
		useDefault, useDefault, 640, 480, 0, 0, mod, 0)
	if h == 0 {
		return err
	}
	v.hwnd = h
	return nil
}

func (v *viewer) scale() float64 {
	if pDPIForWindow.Find() == nil {
		if d, _, _ := pDPIForWindow.Call(v.hwnd); d >= 96 {
			return min(3, float64(d)/96)
		}
	}
	return 1
}

// do runs f on the window's thread.
func (v *viewer) do(f func()) {
	v.mu.Lock()
	v.todo = append(v.todo, f)
	v.mu.Unlock()
	pPostMessage.Call(v.hwnd, wmDo, 0, 0)
}

// finish closes the window. The first reason given is the one kept.
func (v *viewer) finish(why error) {
	v.mu.Lock()
	first := !v.over
	if first {
		v.over, v.why = true, why
	}
	v.mu.Unlock()
	if first {
		v.do(func() { pDestroyWindow.Call(v.hwnd) })
	}
}

func (v *viewer) receive() {
	runtime.LockOSThread() // the decoder stays on one thread
	defer runtime.UnlockOSThread()
	var dec *decoder
	defer func() { dec.stop() }()
	why := errors.New("The connection to " + v.shown.From + " ended. The app is still open there.")
	came := false
	for {
		m, p, err := v.l.Receive()
		if err != nil {
			v.finish(why)
			return
		}
		if p != nil {
			if p.Codec != H264 || p.Width <= 0 || p.Height <= 0 || p.Width > 1<<14 || p.Height > 1<<14 || p.Width%2 != 0 || p.Height%2 != 0 {
				continue
			}
			if p.Setup != nil && (dec == nil || dec.w != p.Width || dec.h != p.Height) {
				dec.stop()
				if dec, err = newDecoder(p.Width, p.Height); err != nil {
					dec = nil
					v.finish(err)
					return
				}
			}
			if dec != nil && !v.draw(dec, p) {
				dec.stop()
				dec = nil
				_ = v.l.Send("needPicture", nil)
			}
			continue
		}
		switch m.Name {
		case "window":
			a := m.Args()
			var t struct{ Title string }
			_ = json.Unmarshal(m.Body, &t)
			if t.Title == "" {
				t.Title = v.shown.Name
			}
			if !came {
				came = true
				go v.pages()
			}
			v.do(func() { v.window(t.Title, a.Width, a.Height) })
		case "problem":
			var t string
			m.Value(&t)
			why = errors.New(t)
			if !came {
				v.finish(why)
				return
			}
		case "copied":
			var t string
			if m.Value(&t) {
				v.do(func() { v.copied(t) })
			}
		case "closed":
			v.finish(nil)
			return
		}
	}
}

// draw decodes one picture and shows it. It is false when the decoder can't
// go on without a picture that stands on its own.
func (v *viewer) draw(dec *decoder, p *Picture) bool {
	var b []byte
	for _, s := range p.Setup {
		b = append(append(b, 0, 0, 0, 1), s...)
	}
	for d := p.Data; len(d) >= 4; {
		n := int(d[0])<<24 | int(d[1])<<16 | int(d[2])<<8 | int(d[3])
		if n < 0 || n > len(d)-4 {
			break
		}
		b = append(append(b, 0, 0, 0, 1), d[4:4+n]...)
		d = d[4+n:]
	}
	v.mu.Lock()
	if v.pw != p.Width || v.ph != p.Height {
		v.pw, v.ph, v.px = p.Width, p.Height, make([]byte, p.Width*p.Height*4)
	}
	ok, err := dec.feed(b, v.px)
	v.mu.Unlock()
	if ok {
		pInvalidate.Call(v.hwnd, 0, 0)
	}
	return err == nil
}

func (v *viewer) pages() {
	for {
		select {
		case p, ok := <-v.shown.Pages:
			if !ok {
				return
			}
			if p != "" {
				_ = v.l.SendValue("visit", p)
			}
			v.do(v.front)
		case <-v.end:
			return
		}
	}
}

func (v *viewer) front() {
	if small, _, _ := pIsIconic.Call(v.hwnd); small != 0 {
		pShowWindow.Call(v.hwnd, 9)
	}
	pSetForeground.Call(v.hwnd)
}

// window is the app's window as it is there: its title and size.
func (v *viewer) window(title string, width, height float64) {
	pSetWindowText.Call(v.hwnd, uintptr(unsafe.Pointer(wide(title+" (on "+v.shown.From+")"))))
	if width > 0 && height > 0 && width < 1<<14 && height < 1<<14 && v.told != [2]int{int(width), int(height)} {
		v.told = [2]int{int(width), int(height)}
		s := v.scale()
		r := rect{right: int32(width * s), bottom: int32(height * s)}
		if pAdjustRectDPI.Find() == nil {
			pAdjustRectDPI.Call(uintptr(unsafe.Pointer(&r)), windowStyle, 0, 0, uintptr(s*96))
		} else {
			pAdjustRect.Call(uintptr(unsafe.Pointer(&r)), windowStyle, 0, 0)
		}
		pSetWindowPos.Call(v.hwnd, 0, 0, 0, uintptr(r.right-r.left), uintptr(r.bottom-r.top), swpNoMove|swpNoZ|swpNoActivate)
	}
	if !v.up {
		v.up = true
		pShowWindow.Call(v.hwnd, 5)
		pSetForeground.Call(v.hwnd)
		if v.shown.Opened != nil {
			v.shown.Opened()
		}
	}
}

func windowProc(h uintptr, m uint32, w, l uintptr) uintptr {
	v := showing
	if v == nil || v.hwnd != h {
		r, _, _ := pDefWindowProc.Call(h, uintptr(m), w, l)
		return r
	}
	x, y := int16(l), int16(l>>16)
	switch m {
	case wmDo:
		v.mu.Lock()
		todo := v.todo
		v.todo = nil
		v.mu.Unlock()
		for _, f := range todo {
			f()
		}
		return 0
	case wmErase:
		return 1
	case wmPaint:
		v.paint()
		return 0
	case wmSize:
		if w != 1 { // not when it is minimised
			v.sized(int(uint16(x)), int(uint16(y)))
		}
		pInvalidate.Call(h, 0, 0)
		return 0
	case wmDPIChanged:
		r := (*rect)(ptr(l))
		pSetWindowPos.Call(h, 0, uintptr(r.left), uintptr(r.top), uintptr(r.right-r.left), uintptr(r.bottom-r.top), swpNoZ|swpNoActivate)
		return 0
	case wmMove:
		if v.lastMove != [2]int16{x, y} { // Windows repeats these
			v.lastMove = [2]int16{x, y}
			k := "move"
			if w&3 != 0 {
				k = "drag"
			}
			v.pointer(k, x, y, 0, 0)
		}
		return 0
	case wmLeftDown, wmRightDown:
		pSetCapture.Call(h)
		v.copyAcross()
		long, _, _ := pGetDoubleClick.Call()
		if time.Since(v.lastClick) > time.Duration(long)*time.Millisecond || abs16(x-int16(v.lastAt.x)) > 4 || abs16(y-int16(v.lastAt.y)) > 4 {
			v.clicks = 0
		}
		v.clicks, v.lastClick, v.lastAt = v.clicks+1, time.Now(), point{int32(x), int32(y)}
		v.pointer("down", x, y, button(m), v.clicks)
		return 0
	case wmLeftUp, wmRightUp:
		if w&3 == 0 {
			pReleaseCapture.Call()
		}
		v.pointer("up", x, y, button(m), v.clicks)
		return 0
	case wmWheel, wmWheelAcross:
		at := point{int32(x), int32(y)}
		pScreenToClient.Call(h, uintptr(unsafe.Pointer(&at)))
		px, py := v.share(int16(at.x), int16(at.y))
		by := float64(int16(w>>16)) / 120 * 48
		dx, dy := 0.0, by
		if m == wmWheelAcross {
			dx, dy = -by, 0
		}
		_ = v.l.Send("scroll", map[string]any{"x": px, "y": py, "dx": dx, "dy": dy})
		return 0
	case wmSysKeyDown, wmKeyDown:
		if m == wmSysKeyDown && w == vkF4 {
			break // Alt+F4 closes this window
		}
		v.key(uint32(w), l, true)
		return 0
	case wmSysKeyUp, wmKeyUp:
		v.key(uint32(w), l, false)
		return 0
	case wmSetFocus:
		v.copyAcross()
		return 0
	case wmKillFocus: // nothing stays held down on the other computer
		for k := range v.texts {
			_ = v.l.Send("key", map[string]any{"code": macCode(k, 0), "down": false, "flags": 0, "text": ""})
		}
		clear(v.texts)
		_ = v.l.Send("key", map[string]any{"code": 56, "down": false, "flags": 0, "text": ""})
		return 0
	case wmClose:
		// As on a Mac: once asks the app, twice just closes this window.
		if !v.up || time.Since(v.asked) < 6*time.Second {
			v.finish(nil)
			return 0
		}
		v.asked = time.Now()
		_ = v.l.Send("close", nil)
		return 0
	case wmDestroy:
		pPostQuit.Call(0)
		return 0
	}
	r, _, _ := pDefWindowProc.Call(h, uintptr(m), w, l)
	return r
}

// ptr is an address Windows gave, as a pointer.
func ptr(a uintptr) unsafe.Pointer { return *(*unsafe.Pointer)(unsafe.Pointer(&a)) }

func abs16(v int16) int16 { return max(v, -v) }

func button(m uint32) int {
	if m == wmRightDown || m == wmRightUp {
		return 1
	}
	return 0
}

func (v *viewer) client() (int, int) {
	var r rect
	pGetClientRect.Call(v.hwnd, uintptr(unsafe.Pointer(&r)))
	return int(r.right), int(r.bottom)
}

func (v *viewer) paint() {
	var ps paint
	dc, _, _ := pBeginPaint.Call(v.hwnd, uintptr(unsafe.Pointer(&ps)))
	defer pEndPaint.Call(v.hwnd, uintptr(unsafe.Pointer(&ps)))
	w, h := v.client()
	v.mu.Lock()
	defer v.mu.Unlock()
	if len(v.px) == 0 || w == 0 || h == 0 {
		return
	}
	bi := bitmapInfo{size: 40, width: int32(v.pw), height: int32(-v.ph), planes: 1, bits: 32}
	pStretchMode.Call(dc, halftone)
	pStretchDIBits.Call(dc, 0, 0, uintptr(w), uintptr(h), 0, 0, uintptr(v.pw), uintptr(v.ph),
		uintptr(unsafe.Pointer(&v.px[0])), uintptr(unsafe.Pointer(&bi)), dibRGB, srcCopy)
}

func (v *viewer) sized(w, h int) {
	s := v.scale()
	now := [2]int{int(float64(w)/s + .5), int(float64(h)/s + .5)}
	if !v.up || now[0] == 0 || now[1] == 0 || near(v.told, now) {
		return
	}
	if v.resize != nil {
		v.resize.Stop()
	}
	v.resize = time.AfterFunc(150*time.Millisecond, func() { // once it settles
		v.do(func() {
			v.told = now
			_ = v.l.Send("resize", map[string]any{"width": now[0], "height": now[1]})
		})
	})
}

// near allows for sizes rounded on the way to a screen's own dots and back.
func near(a, b [2]int) bool {
	return max(a[0]-b[0], b[0]-a[0]) <= 1 && max(a[1]-b[1], b[1]-a[1]) <= 1
}

func (v *viewer) share(x, y int16) (float64, float64) {
	w, h := v.client()
	return min(1, max(0, float64(x)/float64(max(1, w)))), min(1, max(0, float64(y)/float64(max(1, h))))
}

func (v *viewer) pointer(kind string, x, y int16, button, clicks int) {
	px, py := v.share(x, y)
	_ = v.l.SendValue("pointer", Pointer{Kind: kind, X: px, Y: py, Button: button, Clicks: clicks, Flags: heldFlags(false)})
}

func down(vk uintptr) bool { s, _, _ := pGetKeyState.Call(vk); return s&0x8000 != 0 }

// heldFlags is the modifiers held now, as a Mac's: see macFlags on Linux.
func heldFlags(moving bool) (f uint64) {
	if down(vkShift) {
		f |= flagShift
	}
	altGr := down(vkRAlt) && down(vkLControl)
	if down(vkControl) && !altGr {
		if moving {
			f |= flagOpt
		} else {
			f |= flagCmd
		}
	}
	if down(vkAlt) && !altGr {
		f |= flagOpt
	}
	if down(vkLWin) || down(vkRWin) {
		f |= flagCtrl
	}
	return f
}

// macKeys are the Mac's codes for the keys that type nothing.
var macKeys = map[uint32]uint16{
	0x0d: 36, vkTab: 48, vkBack: 51, 0x1b: 53, 0x2e: 117, 0x25: 123, 0x27: 124, 0x28: 125, 0x26: 126, 0x24: 115, 0x23: 119, 0x21: 116, 0x22: 121,
	0x70: 122, 0x71: 120, 0x72: 99, 0x73: 118, 0x74: 96, 0x75: 97, 0x76: 98, 0x77: 100, 0x78: 101, 0x79: 109, 0x7a: 103, 0x7b: 111,
}

// macCode is the Mac's code for a key: by its name, else by its place, which
// a keyboard's own code for it gives. X's codes are those and 8.
func macCode(vk uint32, scan byte) uint16 {
	if c, ok := macKeys[vk]; ok {
		return c
	}
	return macPlaces[scan+8]
}

func (v *viewer) key(vk uint32, l uintptr, isDown bool) {
	if vk == vkShift || vk == vkControl || vk == vkAlt || vk == vkCapital || vk == vkLWin || vk == vkRWin { // keys carry them
		if !isDown {
			_ = v.l.Send("key", map[string]any{"code": 56, "down": false, "flags": 0, "text": ""})
		}
		return
	}
	if c, ok := macKeys[vk]; ok {
		moving := c >= 123 && c <= 126 || c == 51 || c == 117
		_ = v.l.Send("key", map[string]any{"code": c, "down": isDown, "flags": heldFlags(moving), "text": ""})
		if isDown {
			v.texts[vk] = ""
		} else {
			delete(v.texts, vk)
		}
		return
	}
	scan := byte(l >> 16)
	text := v.texts[vk]
	if isDown {
		text = typed(vk, uint32(scan))
		v.texts[vk] = text
	} else {
		delete(v.texts, vk)
	}
	code, placed := macPlaces[scan+8]
	if !placed && text == "" {
		return
	}
	_ = v.l.Send("key", map[string]any{"code": code, "down": isDown, "flags": heldFlags(false), "text": text})
}

// typed is what a key types on this keyboard, accents included. With Control
// held it is the letter alone, which the shortcut is made of.
func typed(vk, scan uint32) string {
	var state [256]byte
	pGetKeyboardState.Call(uintptr(unsafe.Pointer(&state[0])))
	if altGr := down(vkRAlt) && down(vkLControl); !altGr {
		for _, k := range []int{vkControl, vkAlt, 0xa2, 0xa3, 0xa4, 0xa5} {
			state[k] = 0
		}
	}
	var out [8]uint16
	n, _, _ := pToUnicode.Call(uintptr(vk), uintptr(scan), uintptr(unsafe.Pointer(&state[0])), uintptr(unsafe.Pointer(&out[0])), 8, 0)
	if c := int32(n); c > 0 && out[0] >= 0x20 && out[0] != 0x7f {
		return windows.UTF16ToString(out[:min(8, c)])
	}
	return ""
}

// MARK: the clipboard

func (v *viewer) openClipboard() bool {
	for range 10 { // another program may have it for a moment
		if r, _, _ := pOpenClipboard.Call(v.hwnd); r != 0 {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	return false
}

// copyAcross sends what was copied here, once the person uses the window.
func (v *viewer) copyAcross() {
	now, _, _ := pClipboardSequence.Call()
	if now == v.sequence {
		return
	}
	v.sequence = now
	// Password managers mark what no other program should pass on.
	secret, _, _ := pRegisterFormat.Call(uintptr(unsafe.Pointer(wide("ExcludeClipboardContentFromMonitorProcessing"))))
	if hidden, _, _ := pFormatAvailable.Call(secret); hidden != 0 || !v.openClipboard() {
		return
	}
	defer pCloseClipboard.Call()
	h, _, _ := pGetClipboard.Call(unicodeText)
	if h == 0 {
		return
	}
	size, _, _ := pGlobalSize.Call(h)
	p, _, _ := pGlobalLock.Call(h)
	if p == 0 {
		return
	}
	defer pGlobalUnlock.Call(h)
	if size < 2 || size > 4<<20 {
		return
	}
	b := make([]uint16, size/2)
	pMoveMemory.Call(uintptr(unsafe.Pointer(&b[0])), p, uintptr(len(b)*2))
	if t := windows.UTF16ToString(b); t != "" && t != v.sent && len(t) < 1<<20 {
		v.sent = t
		_ = v.l.SendValue("copied", t)
	}
}

// copied puts what was copied in the app on this computer's clipboard.
func (v *viewer) copied(t string) {
	b, err := windows.UTF16FromString(t)
	if err != nil || !v.openClipboard() {
		return
	}
	pEmptyClipboard.Call()
	if h, _, _ := pGlobalAlloc.Call(2, uintptr(len(b)*2)); h != 0 {
		if p, _, _ := pGlobalLock.Call(h); p != 0 {
			pMoveMemory.Call(p, uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)*2))
			pGlobalUnlock.Call(h)
			if r, _, _ := pSetClipboard.Call(unicodeText, h); r == 0 {
				pGlobalFree.Call(h)
			}
		}
	}
	pCloseClipboard.Call()
	v.sent = t
	v.sequence, _, _ = pClipboardSequence.Call()
}
