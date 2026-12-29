// Package desktop is the part of the Windows and Linux app that does not
// touch the screen: what the tray menu shows for a given state, and the
// icons. The tray itself is in internal/desktopapp.
package desktop

import (
	"bytes"
	"embed"
	"encoding/binary"
	"fmt"
	"strings"
	"time"

	"aigate/internal/adminclient"
)

//go:embed icons/*.png
var icons embed.FS

// IconPNG returns the app icon at size 16, 32, 64 or 256 pixels.
func IconPNG(size int) []byte {
	b, _ := icons.ReadFile(fmt.Sprintf("icons/icon-%d.png", size))
	return b
}

// IconICO returns the app icon as a Windows .ico holding 16, 32, 64 and
// 256 pixel PNGs (PNG-in-ICO, supported since Windows Vista).
func IconICO() []byte { return ICO(IconPNG(16), IconPNG(32), IconPNG(64), IconPNG(256)) }

// ICO wraps square PNG images in an .ico container.
func ICO(pngs ...[]byte) []byte {
	var b bytes.Buffer
	binary.Write(&b, binary.LittleEndian, [3]uint16{0, 1, uint16(len(pngs))})
	offset := 6 + 16*len(pngs)
	for _, p := range pngs {
		side := pngSide(p)
		wh := byte(side)
		if side >= 256 {
			wh = 0 // 0 means 256
		}
		b.Write([]byte{wh, wh, 0, 0})
		binary.Write(&b, binary.LittleEndian, [2]uint16{1, 32})
		binary.Write(&b, binary.LittleEndian, [2]uint32{uint32(len(p)), uint32(offset)})
		offset += len(p)
	}
	for _, p := range pngs {
		b.Write(p)
	}
	return b.Bytes()
}

// pngSide reads the width from a PNG's header.
func pngSide(p []byte) int {
	if len(p) < 24 {
		return 0
	}
	return int(binary.BigEndian.Uint32(p[16:20]))
}

// Item is one entry in the tray menu. Clicking it sends ID back to the app.
type Item struct {
	ID        string
	Title     string
	Checked   bool
	Checkable bool
	Disabled  bool
	Separator bool
	Children  []Item
}

// State is everything the menu reflects.
type State struct {
	GatewayUp bool
	Stopped   bool
	Status    *adminclient.Status
	Models    []adminclient.Model
	Apps      []adminclient.App
	Pending   []adminclient.Pending
	System    *adminclient.System
	// Download is the progress line while a model downloads, else "".
	Download string
	// Pool is what the gateway says about the computers working with this
	// one, nil if it could not be read.
	Pool *adminclient.PoolState
	Now  time.Time
	// Moved is the apps the person runs on another computer.
	Moved []MovedApp
}

// MovedApp is an app that runs on another computer.
type MovedApp struct{ Key, Name, Computer string }

// appsItem opens an app from another computer, or the page to choose them.
func appsItem(s State) Item {
	page := Item{ID: "window:settings:run", Title: "Apps…", Disabled: !s.GatewayUp}
	if len(s.Moved) == 0 {
		return page
	}
	it := Item{ID: "moved", Title: "Apps"}
	for _, m := range s.Moved {
		it.Children = append(it.Children, Item{ID: "app:" + m.Key, Title: m.Name + " on " + m.Computer, Disabled: !s.GatewayUp})
	}
	page.Title = "Choose Where Apps Run…"
	it.Children = append(it.Children, sep(), page)
	return it
}

// PoolLines are the lines about the computers working with this one: which
// answered last ("This computer" for this one) and, while another model
// stands in for the one chosen, a note saying so. None while this computer
// is on its own.
func PoolLines(p *adminclient.PoolState) []string {
	if p == nil || len(p.Members) == 0 {
		return nil
	}
	var out []string
	if p.LastAnswer != nil && p.LastAnswer.By != "" {
		out = append(out, "Last answer: "+p.LastAnswer.By)
	}
	if f := p.Fallback; f != nil && f.Asked != "" && f.Using != "" {
		out = append(out, FallbackNote(f.Asked, f.Using))
	}
	return out
}

// PauseItem is the tray item that pauses sharing for an hour, or ends the
// pause. Only while this computer is in a group.
func PauseItem(p *adminclient.PoolState) (Item, bool) {
	if p == nil || len(p.Members) == 0 {
		return Item{}, false
	}
	if p.Paused() {
		return Item{ID: "pool:resume", Title: "Resume Sharing"}, true
	}
	return Item{ID: "pool:pause", Title: "Pause Sharing for an Hour"}, true
}

// FallbackNote is the note shown while model using stands in for asked.
func FallbackNote(asked, using string) string {
	return "Answers use " + using + " while " + asked + " is away."
}

func sep() Item { return Item{Separator: true} }

// Menu builds the tray menu for s. Everything beyond switching the model
// lives in the windows (Settings, Try It, setup, approval).
func Menu(s State) []Item {
	var out []Item
	switch {
	case s.Stopped:
		out = append(out, Item{Title: "Trace Engine is off", Disabled: true})
	case s.GatewayUp:
		out = append(out, Item{Title: "Trace Engine is on · on your own computers", Disabled: true})
	default:
		out = append(out, Item{Title: "Starting Trace Engine…", Disabled: true})
	}
	if n := len(s.Pending); n > 0 {
		title := fmt.Sprintf("“%s” wants to connect…", s.Pending[0].AppName)
		if n > 1 {
			title = fmt.Sprintf("%d apps want to connect…", n)
		}
		out = append(out, Item{ID: "window:approve", Title: title})
	}
	out = append(out, sep())
	if s.GatewayUp && s.Status != nil {
		out = append(out, modelSection(s)...)
		for _, line := range PoolLines(s.Pool) {
			out = append(out, Item{Title: line, Disabled: true})
		}
		if it, ok := PauseItem(s.Pool); ok {
			out = append(out, it)
		}
		out = append(out, sep())
	}
	out = append(out,
		appsItem(s),
		Item{ID: "window:try", Title: "Try It…", Disabled: !s.GatewayUp},
		Item{ID: "window:settings", Title: "Settings…"},
		sep())
	if s.Stopped {
		out = append(out, Item{ID: "toggle", Title: "Turn On"})
	} else {
		out = append(out, Item{ID: "toggle", Title: "Turn Off"})
	}
	out = append(out, Item{ID: "quit", Title: "Quit Trace Engine"})
	return out
}

func modelSection(s State) []Item {
	if !s.Status.Ollama.OK {
		msg := s.Status.Ollama.Message
		if msg == "" {
			msg = "The AI engine isn't ready."
		}
		return []Item{
			{Title: msg, Disabled: true},
			{ID: "window:settings:models", Title: "Set Up the AI Engine…"},
		}
	}
	var out []Item
	if s.Download != "" {
		out = append(out, Item{Title: s.Download, Disabled: true})
	}
	current := "none yet"
	var models []Item
	for _, m := range s.Models {
		if m.Default {
			current = m.Name
		}
		models = append(models, Item{ID: "model:" + m.Name, Title: fmt.Sprintf("%s  (%s)", m.Name, SizeText(m.SizeBytes)),
			Checkable: true, Checked: m.Default})
	}
	if len(models) > 0 {
		models = append(models, sep())
	}
	models = append(models, Item{ID: "window:settings:models", Title: "Manage Models…"})
	out = append(out, Item{ID: "models", Title: "Model: " + current, Children: models})
	return out
}

func appsSection(s State) Item {
	var live []adminclient.App
	for _, a := range s.Apps {
		if !a.Revoked {
			live = append(live, a)
		}
	}
	if len(live) == 0 {
		return Item{ID: "apps", Title: "Connected apps", Children: []Item{
			{Title: "None yet. Apps ask with a Connect Trace button.", Disabled: true},
		}}
	}
	var children []Item
	for _, a := range live {
		children = append(children, Item{ID: "app:" + a.ID, Title: a.AppName + " · " + UsedText(a.LastUsedAt, s.Now),
			Children: []Item{{ID: "remove:" + a.ID, Title: "Remove " + a.AppName}}})
	}
	return Item{ID: "apps", Title: fmt.Sprintf("Connected apps (%d)", len(live)), Children: children}
}

// SizeText is "13 GB" or "2.0 GB".
func SizeText(bytes int64) string { return gb(float64(bytes) / 1e9) }

func gb(v float64) string {
	if v >= 10 {
		return fmt.Sprintf("%.0f GB", v)
	}
	return fmt.Sprintf("%.1f GB", v)
}

// UsedText is "used just now", "used 5 min ago", "not used yet".
func UsedText(t *time.Time, now time.Time) string {
	if t == nil {
		return "not used yet"
	}
	d := now.Sub(*t)
	switch {
	case d < time.Minute:
		return "used just now"
	case d < time.Hour:
		return fmt.Sprintf("used %d min ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("used %d h ago", int(d.Hours()))
	default:
		return "used " + t.Format("2 Jan")
	}
}

// Signature is a compact text form of a menu, to tell when it has changed.
func Signature(items []Item) string {
	var b strings.Builder
	var walk func([]Item, int)
	walk = func(items []Item, depth int) {
		for _, it := range items {
			fmt.Fprintf(&b, "%d|%s|%s|%v|%v|%v\n", depth, it.ID, it.Title, it.Checked, it.Disabled, it.Separator)
			walk(it.Children, depth+1)
		}
	}
	walk(items, 0)
	return b.String()
}
