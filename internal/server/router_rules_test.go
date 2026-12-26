package server_test

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"aigate/internal/pool"
	"aigate/internal/presence"
	"aigate/internal/rules"
	"aigate/internal/server"
)

// --- Choosing a computer, with each computer's rules ---

const gB = int64(1e9)

// sized is a sharing member status with one model of the given size and a
// memory cap of allowed GB.
func sized(busy int, model string, size int64, allowed float64) pool.Status {
	return pool.Status{Sharing: true, Busy: busy, MemoryGB: 32, AllowedGB: allowed,
		Models: []pool.ModelInfo{{Name: model, SizeBytes: size}}}
}

func TestPickSkipsNotSharing(t *testing.T) {
	self := st(0, false, nil, "other:1b")
	inUse := sized(0, "m:8b", 8*gB, 24)
	inUse.Sharing, inUse.Why = false, "in_use"
	live := []pool.MemberStatus{
		ms("Laptop", false, inUse),
		ms("Desktop", false, sized(0, "m:8b", 8*gB, 24)),
	}
	if got := server.PickCandidates("m:8b", self, live); !reflect.DeepEqual(got, []string{"Desktop:100"}) {
		t.Fatalf("got %v", got)
	}
}

func TestPickSkipsTooSmallCap(t *testing.T) {
	self := st(0, false, nil, "other:1b")
	live := []pool.MemberStatus{
		ms("Capped", false, sized(0, "m:8b", 8*gB, 9.6)),
		ms("Roomy", false, sized(0, "m:8b", 8*gB, 12)),
	}
	if got := server.PickCandidates("m:8b", self, live); !reflect.DeepEqual(got, []string{"Roomy:100"}) {
		t.Fatalf("got %v", got)
	}
}

func TestPickPenalisesLocalInUse(t *testing.T) {
	self := st(0, false, nil, "m:8b")
	self.Sharing, self.Why = false, "in_use"
	idle := []pool.MemberStatus{ms("Desktop", false, sized(0, "m:8b", 8*gB, 24))}
	if got := server.PickCandidates("m:8b", self, idle); !reflect.DeepEqual(got, []string{"Desktop:100", "local:41"}) {
		t.Fatalf("idle member: got %v", got)
	}
	busy := []pool.MemberStatus{ms("Desktop", false, sized(1, "m:8b", 8*gB, 24))}
	if got := server.PickCandidates("m:8b", self, busy); !reflect.DeepEqual(got, []string{"local:41", "Desktop:-10"}) {
		t.Fatalf("busy member: got %v", got)
	}
	// Alone, this computer still answers its own apps.
	if got := server.PickCandidates("m:8b", self, nil); !reflect.DeepEqual(got, []string{"local:41"}) {
		t.Fatalf("alone: got %v", got)
	}
}

// Only the person at this computer, or its battery, marks it down for its
// own apps. Sharing switched off, paused or rules not read yet are about
// work for the others, so its own apps are answered here as usual.
func TestLocalPenaltyOnlyWhenInUseOrOnBattery(t *testing.T) {
	idle := []pool.MemberStatus{ms("Desktop", false, sized(0, "m:8b", 8*gB, 24))}
	for why, want := range map[string][]string{
		"in_use":         {"Desktop:100", "local:41"},
		"on_battery":     {"Desktop:100", "local:41"},
		"off":            {"local:101", "Desktop:100"},
		"paused":         {"local:101", "Desktop:100"},
		"rules_not_read": {"local:101", "Desktop:100"},
	} {
		self := st(0, false, nil, "m:8b")
		self.Sharing, self.Why = false, why
		if got := server.PickCandidates("m:8b", self, idle); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %v, want %v", why, got, want)
		}
	}
}

// A member still on the build before rules sends no why and no allowed_gb.
// It stays a candidate, as sharing with 75% of its memory.
func TestOldMemberStatusStillRoutable(t *testing.T) {
	var s pool.Status
	old := `{"id":"x","name":"Old PC","port":47632,"sharing":true,"busy":0,"loaded":[],` +
		`"models":[{"name":"m:8b","size_bytes":8000000000}],"memory_gb":16,"gpu":false,"at":"2026-12-01T00:00:00Z"}`
	if err := json.Unmarshal([]byte(old), &s); err != nil {
		t.Fatal(err)
	}
	got := server.PickCandidates("m:8b", st(0, false, nil), []pool.MemberStatus{ms("Old PC", false, s)})
	if !reflect.DeepEqual(got, []string{"Old PC:100"}) {
		t.Fatalf("got %v", got)
	}
	// 75% of 8 GB is too little for the same model.
	s.MemoryGB = 8
	if got := server.PickCandidates("m:8b", st(0, false, nil), []pool.MemberStatus{ms("Old PC", false, s)}); len(got) != 0 {
		t.Fatalf("too small old member: got %v", got)
	}
}

// --- Real gateways with rules ---

// ruled gives a rig rules r, saved before it starts, read with fake as
// this computer's presence. The watcher is put in *w.
func ruled(fake *presence.Fake, r rules.Rules, w **rules.Watcher) func(*server.Config) {
	return func(cfg *server.Config) {
		if err := rules.Save(cfg.Store, r); err != nil {
			panic(err)
		}
		*w = rules.NewWatcher(cfg.Store, fake, time.Hour)
		cfg.Rules = *w
	}
}

func setRules(t *testing.T, r *rrig, w *rules.Watcher, rl rules.Rules) {
	t.Helper()
	if err := rules.Save(r.st, rl); err != nil {
		t.Fatal(err)
	}
	w.Reload()
}

var (
	away     = presence.Reading{Idle: time.Hour, IdleKnown: true}
	atDesk   = presence.Reading{Idle: time.Second, IdleKnown: true}
	shareAll = rules.Rules{Share: true, NotOnBattery: true, MaxMemoryPct: 75}
)

// The memory cap on the only computer with the model in use goes below the
// model's size: that computer is no longer asked, and this computer falls
// back to its own largest model, saying so on the Computers tab.
func TestCapBelowModelFallsBack(t *testing.T) {
	d := pool.NewFakeDiscovery()
	a := newRouterRig(t, d, "Mac mini", model("mid:4b", 3))
	var bw *rules.Watcher
	b := newRouterRigWith(t, d, "Office PC", ruled(&presence.Fake{R: away}, shareAll, &bw), model("big:8b", 8))
	pairVia(t, a.poolRig, b.poolRig)
	if err := pool.SetModelInUse(a.st, "big:8b", time.Now()); err != nil {
		t.Fatal(err)
	}
	refresh(t, a)

	// 75% of 32 GB: the 8.6 GB model fits, so b answers.
	b.up.ReplyJSON(200, []byte(`{"from":"b"}`))
	if body := readBody(t, a.ask(t, context.Background(), `{"model":"default"}`)); body != `{"from":"b"}` {
		t.Fatalf("before: %q", body)
	}

	capped := shareAll
	capped.MaxMemoryPct = 25 // 8 GB
	setRules(t, b, bw, capped)
	refresh(t, a)
	if s := b.node.Status(context.Background()); s.AllowedGB != 8 || !s.Sharing {
		t.Fatalf("b's status %+v", s)
	}

	resp := a.ask(t, context.Background(), `{"model":"default"}`)
	if body := readBody(t, resp); resp.StatusCode != 200 || b.up.Calls() != 1 ||
		!strings.Contains(string(a.up.Last().Body), `"model":"mid:4b"`) {
		t.Fatalf("%d %q, b calls %d, sent %s", resp.StatusCode, body, b.up.Calls(), a.up.Last().Body)
	}
	fb, _ := a.do(t, "GET", "/admin/pool", "", 200)["fallback"].(map[string]any)
	if fb["asked"] != "big:8b" || fb["using"] != "mid:4b" {
		t.Fatalf("fallback %v", fb)
	}
}

// A member stops sharing after its last status: the question it is sent is
// refused before it is read, and the next computer answers with no error
// for the app.
func TestStoppedMemberFailsOverQuietly(t *testing.T) {
	d := pool.NewFakeDiscovery()
	a := newRouterRig(t, d, "Mac mini")
	fake := &presence.Fake{R: away}
	var bw *rules.Watcher
	laptop := shareAll
	laptop.OnlyIdle = true
	b := newRouterRigWith(t, d, "Laptop", ruled(fake, laptop, &bw), model("m:1b", 1))
	c := newRouterRig(t, d, "Back room", model("m:1b", 1))
	b.ps.load("m:1b") // b is the better choice
	pairVia(t, a.poolRig, b.poolRig)
	pairVia(t, a.poolRig, c.poolRig)
	refresh(t, a)

	// The owner sits down; a has not heard yet.
	fake.Set(atDesk)
	bw.Reload()
	if ok, why := bw.Now(); ok || why != rules.WhyInUse {
		t.Fatalf("verdict %v %q", ok, why)
	}

	c.up.ReplyJSON(200, []byte(`{"from":"c"}`))
	resp := a.ask(t, context.Background(), `{"model":"m:1b"}`)
	if body := readBody(t, resp); resp.StatusCode != 200 || body != `{"from":"c"}` {
		t.Fatalf("%d %q", resp.StatusCode, body)
	}
	if b.up.Calls() != 0 {
		t.Fatalf("b's model server was asked %d times", b.up.Calls())
	}

	// Once a hears, b is not even tried, and the Computers tab says why.
	refresh(t, a)
	resp = a.ask(t, context.Background(), `{"model":"m:1b"}`)
	readBody(t, resp)
	if b.up.Calls() != 0 || c.up.Calls() != 2 {
		t.Fatalf("calls b=%d c=%d", b.up.Calls(), c.up.Calls())
	}
	for _, m := range a.do(t, "GET", "/admin/pool", "", 200)["members"].([]any) {
		mv := m.(map[string]any)
		if mv["name"] != "Laptop" {
			continue
		}
		s := mv["status"].(map[string]any)
		if s["sharing"] != false || s["why"] != "in_use" {
			t.Fatalf("laptop status %v", s)
		}
	}
}

// This computer is not sharing, but its own apps are still answered here.
func TestNotSharingStillAnswersOwnApps(t *testing.T) {
	d := pool.NewFakeDiscovery()
	var aw *rules.Watcher
	off := shareAll
	off.Share = false
	a := newRouterRigWith(t, d, "Mac mini", ruled(&presence.Fake{R: away}, off, &aw), model("m:1b", 1))
	b := newRouterRig(t, d, "Office PC")
	pairVia(t, a.poolRig, b.poolRig)
	refresh(t, a)

	if s := a.node.Status(context.Background()); s.Sharing || s.Why != "off" || s.AllowedGB != 24 {
		t.Fatalf("a's status %+v", s)
	}
	a.up.ReplyJSON(200, []byte(`{"from":"a"}`))
	if body := readBody(t, a.ask(t, context.Background(), `{"model":"m:1b"}`)); body != `{"from":"a"}` {
		t.Fatalf("got %q", body)
	}
}
