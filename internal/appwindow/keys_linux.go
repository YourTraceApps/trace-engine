package appwindow

import (
	"time"
	"unicode/utf8"

	"github.com/jezek/xgb/xproto"
	"github.com/jezek/xgb/xtest"
)

const (
	symShift = 0xffe1
	symCtrl  = 0xffe3
	symAlt   = 0xffe9
)

// namedKeys are the keys that type nothing, by Mac key code.
var namedKeys = map[uint16]xproto.Keysym{
	36: 0xff0d, 76: 0xff8d, 48: 0xff09, 51: 0xff08, 53: 0xff1b, 117: 0xffff,
	123: 0xff51, 126: 0xff52, 124: 0xff53, 125: 0xff54, 115: 0xff50, 119: 0xff57, 116: 0xff55, 121: 0xff56,
	122: 0xffbe, 120: 0xffbf, 99: 0xffc0, 118: 0xffc1, 96: 0xffc2, 97: 0xffc3, 98: 0xffc4, 100: 0xffc5,
	101: 0xffc6, 109: 0xffc7, 103: 0xffc8, 111: 0xffc9,
}

// keyboard types on a screen. What was typed decides the key, not where it
// is on the keyboard, so any layout gives the letters its owner expects.
type keyboard struct {
	s     *screen
	min   xproto.Keycode
	per   int
	syms  []xproto.Keysym
	held  map[uint16]xproto.Keycode
	mods  map[xproto.Keysym]bool
	spare []xproto.Keycode
}

func newKeyboard(s *screen) (*keyboard, error) {
	setup := xproto.Setup(s.x)
	k := &keyboard{s: s, min: setup.MinKeycode, held: map[uint16]xproto.Keycode{}, mods: map[xproto.Keysym]bool{}}
	m, err := xproto.GetKeyboardMapping(s.x, k.min, byte(setup.MaxKeycode-setup.MinKeycode+1)).Reply()
	if err != nil {
		return nil, err
	}
	k.per, k.syms = int(m.KeysymsPerKeycode), m.Keysyms
	for i := 0; i+k.per <= len(k.syms); i += k.per {
		empty := true
		for _, s := range k.syms[i : i+k.per] {
			empty = empty && s == 0
		}
		if empty {
			k.spare = append(k.spare, k.min+xproto.Keycode(i/k.per))
		}
	}
	return k, nil
}

func (k *keyboard) find(sym xproto.Keysym) (code xproto.Keycode, shift, ok bool) {
	for level := range min(2, k.per) {
		for i := level; i < len(k.syms); i += k.per {
			if k.syms[i] == sym {
				return k.min + xproto.Keycode(i/k.per), level == 1, true
			}
		}
	}
	if len(k.spare) == 0 {
		return 0, false, false
	}
	// Not on this keyboard: put it on a key that has nothing.
	code = k.spare[0]
	k.spare = append(k.spare[1:], code)
	row := make([]xproto.Keysym, k.per)
	row[0], row[1%k.per] = sym, sym
	xproto.ChangeKeyboardMapping(k.s.x, 1, code, byte(k.per), row)
	copy(k.syms[int(code-k.min)*k.per:], row)
	k.s.x.Sync()
	time.Sleep(15 * time.Millisecond) // for the app to hear of it
	return code, false, true
}

func (k *keyboard) fake(down bool, code xproto.Keycode) {
	t := byte(xproto.KeyPress)
	if !down {
		t = xproto.KeyRelease
	}
	xtest.FakeInput(k.s.x, t, byte(code), 0, k.s.root, 0, 0, 0)
}

// hold presses and lets go of the modifiers so that these are down.
func (k *keyboard) hold(shift, ctrl, alt bool) {
	for sym, want := range map[xproto.Keysym]bool{symShift: shift, symCtrl: ctrl, symAlt: alt} {
		if k.mods[sym] != want {
			if code, _, ok := k.find(sym); ok {
				k.fake(want, code)
				k.mods[sym] = want
			}
		}
	}
}

// press is one key. Command becomes Control, so the shortcuts a Mac owner
// knows (copy, paste, save) do what they expect, and so do the arrows with
// Option and Command.
func (k *keyboard) press(code uint16, down bool, flags uint64, text string) {
	if code >= 54 && code <= 63 { // a modifier by itself
		if !down {
			k.hold(flags&flagShift != 0, flags&(flagCtrl|flagCmd) != 0, false)
		}
		return
	}
	if !down {
		if c, ok := k.held[code]; ok {
			delete(k.held, code)
			k.fake(false, c)
		}
		return
	}
	shift, ctrl, alt := flags&flagShift != 0, flags&(flagCtrl|flagCmd) != 0, flags&flagOpt != 0
	sym, named := namedKeys[code]
	if named {
		switch {
		case flags&flagCmd != 0 && code == 123:
			sym, ctrl = 0xff50, false // start of the line
		case flags&flagCmd != 0 && code == 124:
			sym, ctrl = 0xff57, false
		case flags&flagCmd != 0 && code == 126:
			sym = 0xff50 // start of everything
		case flags&flagCmd != 0 && code == 125:
			sym = 0xff57
		case alt:
			ctrl, alt = true, false // by word
		}
	} else {
		r, _ := utf8.DecodeRuneInString(text)
		if text == "" || r == utf8.RuneError || r < 0x20 || r == 0x7f || (r >= 0xf700 && r <= 0xf8ff) {
			return
		}
		sym = xproto.Keysym(r)
		if r > 0xff {
			sym |= 0x01000000
		}
		if !ctrl {
			alt = false // Option was part of typing it
		}
	}
	c, needs, ok := k.find(sym)
	if !ok {
		return
	}
	if !named && !ctrl {
		shift = needs
	} else if !named {
		shift = shift || needs
	}
	k.hold(shift, ctrl, alt)
	if old, ok := k.held[code]; ok {
		k.fake(false, old) // the Mac's own repeat: press it again
	}
	k.held[code] = c
	k.fake(true, c)
}

// free lets go of everything.
func (k *keyboard) free() {
	for code, c := range k.held {
		k.fake(false, c)
		delete(k.held, code)
	}
	k.hold(false, false, false)
}
