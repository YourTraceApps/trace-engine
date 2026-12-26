package desktop_test

import (
	"bytes"
	"encoding/binary"
	"image/png"
	"strings"
	"testing"
	"time"

	"aigate/internal/adminclient"
	"aigate/internal/desktop"
)

func find(items []desktop.Item, id string) *desktop.Item {
	for i := range items {
		if items[i].ID == id {
			return &items[i]
		}
		if f := find(items[i].Children, id); f != nil {
			return f
		}
	}
	return nil
}

func TestMenuWhenRunning(t *testing.T) {
	st := &adminclient.Status{Models: []string{"a:1b"}}
	st.Ollama.OK = true
	items := desktop.Menu(desktop.State{
		GatewayUp: true, Status: st, Now: time.Now(), Download: "Downloading big:27b · 42%",
		Models:  []adminclient.Model{{Name: "a:1b", SizeBytes: 2e9, Default: true}, {Name: "b:2b", SizeBytes: 3e9}},
		Pending: []adminclient.Pending{{UserCode: "TULIP-42", AppName: "Script"}},
	})
	if m := find(items, "model:a:1b"); m == nil || !m.Checked {
		t.Fatal("current model not ticked")
	}
	if m := find(items, "model:b:2b"); m == nil || m.Checked {
		t.Fatal("other model wrong")
	}
	if p := find(items, "window:approve"); p == nil || !strings.Contains(p.Title, "Script") {
		t.Fatal("pending approval missing")
	}
	for _, id := range []string{"window:try", "window:settings", "window:settings:models", "toggle", "quit"} {
		if find(items, id) == nil {
			t.Fatalf("%s missing", id)
		}
	}
	if !strings.Contains(desktop.Signature(items), "42%") {
		t.Fatal("download line missing")
	}
}

func TestMenuOllamaDownAndStopped(t *testing.T) {
	st := &adminclient.Status{}
	st.Ollama.Message = "The AI engine is not running."
	items := desktop.Menu(desktop.State{GatewayUp: true, Status: st})
	if find(items, "window:settings:models") == nil || find(items, "models") != nil {
		t.Fatal("expected Set Up the AI Engine and no model menu")
	}
	off := desktop.Menu(desktop.State{Stopped: true})
	if !strings.Contains(off[0].Title, "off") || find(off, "toggle").Title != "Turn On" {
		t.Fatalf("stopped menu %+v", off)
	}
	if desktop.Signature(items) == desktop.Signature(off) {
		t.Fatal("signatures should differ")
	}
}

func TestIcons(t *testing.T) {
	for _, s := range []int{16, 32, 64, 256} {
		img, err := png.Decode(bytes.NewReader(desktop.IconPNG(s)))
		if err != nil || img.Bounds().Dx() != s {
			t.Fatalf("icon %d: %v", s, err)
		}
	}
	ico := desktop.IconICO()
	var hdr [3]uint16
	binary.Read(bytes.NewReader(ico), binary.LittleEndian, &hdr)
	if hdr != [3]uint16{0, 1, 4} {
		t.Fatalf("ico header %v", hdr)
	}
	if ico[6+16*3] != 0 { // the 256 entry is written as 0
		t.Fatal("256 px entry should have width 0")
	}
}

// In a pool the tray menu says which computer answered last and, while
// another model stands in, a note; on its own it says neither.
func TestMenuPoolLines(t *testing.T) {
	st := &adminclient.Status{}
	st.Ollama.OK = true
	p := &adminclient.PoolState{Members: []adminclient.PoolMember{{ID: "m1", Name: "Laptop"}},
		LastAnswer: &adminclient.PoolAnswer{By: "This computer"},
		Fallback:   &adminclient.PoolFallback{Asked: "big:70b", Using: "mid:12b"}}
	sig := desktop.Signature(desktop.Menu(desktop.State{GatewayUp: true, Status: st, Pool: p}))
	for _, want := range []string{"Last answer: This computer", "Answers use mid:12b while big:70b is away."} {
		if !strings.Contains(sig, want) {
			t.Fatalf("menu lacks %q: %s", want, sig)
		}
	}
	p.Members = nil
	sig = desktop.Signature(desktop.Menu(desktop.State{GatewayUp: true, Status: st, Pool: p}))
	if strings.Contains(sig, "Last answer") || strings.Contains(sig, "Answers use") {
		t.Fatalf("pool lines without a pool: %s", sig)
	}
}

func TestMenuPauseItem(t *testing.T) {
	st := &adminclient.Status{}
	st.Ollama.OK = true
	p := &adminclient.PoolState{Members: []adminclient.PoolMember{{ID: "m1", Name: "Laptop"}}}
	p.SharingNow.OK = true
	items := desktop.Menu(desktop.State{GatewayUp: true, Status: st, Pool: p})
	if it := find(items, "pool:pause"); it == nil || it.Title != "Pause Sharing for an Hour" || find(items, "pool:resume") != nil {
		t.Fatalf("in a group: %v", desktop.Signature(items))
	}
	p.SharingNow.OK, p.SharingNow.Why = false, "paused"
	items = desktop.Menu(desktop.State{GatewayUp: true, Status: st, Pool: p})
	if it := find(items, "pool:resume"); it == nil || it.Title != "Resume Sharing" || find(items, "pool:pause") != nil {
		t.Fatalf("paused: %v", desktop.Signature(items))
	}
	p.Members = nil
	items = desktop.Menu(desktop.State{GatewayUp: true, Status: st, Pool: p})
	if find(items, "pool:pause") != nil || find(items, "pool:resume") != nil {
		t.Fatalf("no group: %v", desktop.Signature(items))
	}
}
