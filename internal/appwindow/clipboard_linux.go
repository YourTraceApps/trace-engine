package appwindow

import (
	"encoding/binary"
	"strings"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/xfixes"
	"github.com/jezek/xgb/xproto"
)

// clipboard is one side of copying between two computers: it offers what
// was copied on the other, and reports what is copied here.
type clipboard struct {
	x     *xgb.Conn
	win   xproto.Window
	text  string
	atoms [5]xproto.Atom // CLIPBOARD, UTF8_STRING, TARGETS, TRACE_CLIP, x-kde-passwordManagerHint
	// onAsk leaves alone what is copied here until ask is called: on the
	// person's own computer, that is when they come to the window.
	onAsk  bool
	copied func(string)
}

func newClipboard(x *xgb.Conn, copied func(string)) (*clipboard, error) {
	info := xproto.Setup(x).DefaultScreen(x)
	c := &clipboard{x: x, copied: copied}
	for i, n := range []string{"CLIPBOARD", "UTF8_STRING", "TARGETS", "TRACE_CLIP", "x-kde-passwordManagerHint"} {
		r, err := xproto.InternAtom(x, false, uint16(len(n)), n).Reply()
		if err != nil {
			return nil, err
		}
		c.atoms[i] = r.Atom
	}
	var err error
	if c.win, err = xproto.NewWindowId(x); err != nil {
		return nil, err
	}
	xproto.CreateWindow(x, 0, c.win, info.Root, -10, -10, 1, 1, 0, xproto.WindowClassInputOutput, info.RootVisual, xproto.CwOverrideRedirect, []uint32{1})
	if xfixes.Init(x) == nil {
		if _, err := xfixes.QueryVersion(x, 5, 0).Reply(); err == nil {
			xfixes.SelectSelectionInput(x, c.win, c.atoms[0], xfixes.SelectionEventMaskSetSelectionOwner)
		}
	}
	return c, nil
}

func (c *clipboard) offer(t string) {
	c.text = t
	xproto.SetSelectionOwner(c.x, c.win, c.atoms[0], xproto.TimeCurrentTime)
}

// ask fetches what is on the clipboard now, unless it came from here.
func (c *clipboard) ask() {
	if r, err := xproto.GetSelectionOwner(c.x, c.atoms[0]).Reply(); err == nil && r.Owner != 0 && r.Owner != c.win {
		c.fetch(xproto.TimeCurrentTime)
	}
}

// fetch first asks whether it is a password, as password managers say. The
// text is asked for once the answer is no.
func (c *clipboard) fetch(at xproto.Timestamp) {
	xproto.ConvertSelection(c.x, c.win, c.atoms[0], c.atoms[4], c.atoms[3], at)
}

// event deals with e if it is about the clipboard.
func (c *clipboard) event(e xgb.Event) {
	switch e := e.(type) {
	case xproto.SelectionRequestEvent:
		c.give(e)
	case xfixes.SelectionNotifyEvent:
		if !c.onAsk && e.Owner != c.win && e.Owner != 0 {
			c.fetch(e.Timestamp)
		}
	case xproto.SelectionNotifyEvent:
		if e.Target == c.atoms[4] {
			if e.Property != 0 {
				r, err := xproto.GetProperty(c.x, true, c.win, e.Property, xproto.GetPropertyTypeAny, 0, 64).Reply()
				if err != nil || string(r.Value) == "secret" {
					return
				}
			}
			xproto.ConvertSelection(c.x, c.win, c.atoms[0], c.atoms[1], c.atoms[3], e.Time)
			return
		}
		if e.Property == 0 {
			return
		}
		r, err := xproto.GetProperty(c.x, true, c.win, e.Property, xproto.GetPropertyTypeAny, 0, 1<<18).Reply()
		if err == nil && r.Type == c.atoms[1] && len(r.Value) > 0 {
			c.copied(string(r.Value))
		}
	}
}

func (c *clipboard) give(e xproto.SelectionRequestEvent) {
	prop := e.Property
	if prop == 0 {
		prop = e.Target
	}
	switch e.Target {
	case c.atoms[2]:
		b := binary.LittleEndian.AppendUint32(nil, uint32(c.atoms[2]))
		b = binary.LittleEndian.AppendUint32(b, uint32(c.atoms[1]))
		xproto.ChangeProperty(c.x, xproto.PropModeReplace, e.Requestor, prop, xproto.AtomAtom, 32, 2, b)
	case c.atoms[1]:
		t := c.text
		if len(t) > 200<<10 { // X's limit for one go
			t = strings.ToValidUTF8(t[:200<<10], "")
		}
		xproto.ChangeProperty(c.x, xproto.PropModeReplace, e.Requestor, prop, e.Target, 8, uint32(len(t)), []byte(t))
	default:
		prop = 0
	}
	n := xproto.SelectionNotifyEvent{Time: e.Time, Requestor: e.Requestor, Selection: e.Selection, Target: e.Target, Property: prop}
	xproto.SendEvent(c.x, false, e.Requestor, 0, string(n.Bytes()))
}
