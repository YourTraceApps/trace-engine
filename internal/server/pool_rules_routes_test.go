package server_test

import (
	"context"
	"testing"
	"time"

	"aigate/internal/pool"
	"aigate/internal/presence"
	"aigate/internal/rules"
	"aigate/internal/server"
)

// withRules gives a rig a rules watcher reading fake as its presence.
func withRules(fake *presence.Fake) func(*server.Config) {
	return func(cfg *server.Config) {
		cfg.Rules = rules.NewWatcher(cfg.Store, fake, time.Hour)
	}
}

func rulesOf(t *testing.T, p *poolRig) (map[string]any, map[string]any) {
	t.Helper()
	v := p.do(t, "GET", "/admin/pool", "", 200)
	r, _ := v["rules"].(map[string]any)
	s, _ := v["sharing_now"].(map[string]any)
	if r == nil || s == nil {
		t.Fatalf("no rules or sharing_now: %v", v)
	}
	return r, s
}

func TestRulesRoundTrip(t *testing.T) {
	fake := &presence.Fake{R: presence.Reading{Idle: time.Hour, IdleKnown: true, HasBattery: true}}
	p := newPoolRig(t, pool.NewFakeDiscovery(), "A", withRules(fake))
	v := p.do(t, "GET", "/admin/pool", "", 200)
	if v["laptop"] != true || v["idle_known"] != true {
		t.Fatalf("laptop/idle_known: %v", v)
	}
	r, s := rulesOf(t, p)
	if r["share"] != true || r["only_idle"] != true || r["max_memory_pct"] != float64(75) || s["ok"] != true {
		t.Fatalf("defaults: %v %v", r, s)
	}
	p.do(t, "PUT", "/admin/pool/rules", `{"only_idle":false,"max_memory_pct":50}`, 200)
	r, _ = rulesOf(t, p)
	if r["only_idle"] != false || r["max_memory_pct"] != float64(50) || r["share"] != true || r["not_on_battery"] != true {
		t.Fatalf("after PUT: %v", r)
	}
	p.do(t, "PUT", "/admin/pool/rules", `{"share":false}`, 200)
	r, s = rulesOf(t, p)
	if r["share"] != false || r["max_memory_pct"] != float64(50) || s["ok"] != false || s["why"] != "off" {
		t.Fatalf("share off: %v %v", r, s)
	}
}

func TestBadMemoryPct(t *testing.T) {
	p := newPoolRig(t, pool.NewFakeDiscovery(), "A", withRules(&presence.Fake{}))
	for _, body := range []string{`{"max_memory_pct":80}`, `{"max_memory_pct":0}`} {
		v := p.do(t, "PUT", "/admin/pool/rules", body, 400)
		if v["code"] != "bad_memory_pct" {
			t.Fatalf("%s: %v", body, v)
		}
	}
	p.do(t, "PUT", "/admin/pool/rules", `not json`, 400)
	if r, _ := rulesOf(t, p); r["max_memory_pct"] != float64(75) {
		t.Fatalf("a bad value changed the rules: %v", r)
	}
}

func TestPauseAndResume(t *testing.T) {
	fake := &presence.Fake{R: presence.Reading{Idle: time.Hour, IdleKnown: true}}
	p := newPoolRig(t, pool.NewFakeDiscovery(), "A", withRules(fake))
	if _, s := rulesOf(t, p); s["ok"] != true {
		t.Fatalf("not sharing at start: %v", s)
	}
	before := time.Now()
	p.do(t, "POST", "/admin/pool/pause", "", 200)
	r, s := rulesOf(t, p)
	if s["ok"] != false || s["why"] != "paused" {
		t.Fatalf("after pause: %v", s)
	}
	until, err := time.Parse(time.RFC3339Nano, r["paused_until"].(string))
	if err != nil || until.Before(before.Add(59*time.Minute)) || until.After(time.Now().Add(61*time.Minute)) {
		t.Fatalf("paused_until %v (%v)", r["paused_until"], err)
	}
	p.do(t, "DELETE", "/admin/pool/pause", "", 200)
	r, s = rulesOf(t, p)
	if s["ok"] != true || s["why"] != "" || r["paused_until"] != nil {
		t.Fatalf("after resume: %v %v", r, s)
	}
}

// A rules change reaches the other computers within a heartbeat round,
// because the route nudges the node (the regular round is 5 s).
func TestRulesChangeIsNudged(t *testing.T) {
	d := pool.NewFakeDiscovery()
	a := newPoolRig(t, d, "A", withRules(&presence.Fake{R: presence.Reading{Idle: time.Hour, IdleKnown: true}}))
	b := newPoolRig(t, d, "B")
	pairVia(t, a, b)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a.node.StartHeartbeats(ctx)
	b.node.StartHeartbeats(ctx)
	aID, _ := a.node.Self()
	whyOf := func() string {
		for _, x := range b.node.Live() {
			if x.Member.ID == aID {
				return x.Status.Why
			}
		}
		return "?"
	}
	deadline := time.Now().Add(2 * time.Second)
	for !func() bool {
		for _, x := range b.node.Live() {
			if x.Member.ID == aID && !x.Away {
				return true
			}
		}
		return false
	}() {
		if time.Now().After(deadline) {
			t.Fatal("b never heard from a")
		}
		time.Sleep(20 * time.Millisecond)
	}
	for _, step := range []struct{ method, path, body, why string }{
		{"POST", "/admin/pool/pause", "", "paused"},
		{"DELETE", "/admin/pool/pause", "", ""},
		{"PUT", "/admin/pool/rules", `{"share":false}`, "off"},
	} {
		a.do(t, step.method, step.path, step.body, 200)
		deadline = time.Now().Add(time.Second)
		for whyOf() != step.why {
			if time.Now().After(deadline) {
				t.Fatalf("%s %s: b sees %q, want %q within 1 s", step.method, step.path, whyOf(), step.why)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
}
