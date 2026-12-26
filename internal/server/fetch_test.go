package server_test

import (
	"context"
	"net/url"
	"slices"
	"testing"
	"time"

	"aigate/internal/ollama"
	"aigate/internal/ollama/ollamatest"
	"aigate/internal/pool"
	"aigate/internal/presence"
	"aigate/internal/rules"
	"aigate/internal/server"
)

// --- When to download the model in use in the background ---

func TestShouldFetchTable(t *testing.T) {
	type in struct {
		size      int64
		installed bool
		allowed   float64
		disk      float64
		sharing   bool
		busy      bool
	}
	ok := in{size: 4 * gB, allowed: 24, disk: 100, sharing: true}
	if !server.ShouldFetch("m:4b", ok.size, ok.installed, ok.allowed, ok.disk, ok.sharing, ok.busy) {
		t.Fatal("all conditions met: want true")
	}
	for name, c := range map[string]func(*in){
		"installed":       func(c *in) { c.installed = true },
		"size unknown":    func(c *in) { c.size = 0 },
		"does not fit":    func(c *in) { c.allowed = 4 },
		"no disk room":    func(c *in) { c.disk = 10 },
		"not sharing":     func(c *in) { c.sharing = false },
		"own download on": func(c *in) { c.busy = true },
	} {
		x := ok
		c(&x)
		if server.ShouldFetch("m:4b", x.size, x.installed, x.allowed, x.disk, x.sharing, x.busy) {
			t.Errorf("%s: want false", name)
		}
	}
	if server.ShouldFetch("", ok.size, ok.installed, ok.allowed, ok.disk, ok.sharing, ok.busy) {
		t.Error("no model in use: want false")
	}
}

func TestNoFetchWithoutDiskRoom(t *testing.T) {
	if server.DiskMarginGB != 10 {
		t.Fatalf("margin %v", server.DiskMarginGB)
	}
	if server.ShouldFetch("m:9b", 9*gB, false, 64, 15, true, false) {
		t.Fatal("9 GB model, 15 GB free: want false")
	}
	if !server.ShouldFetch("m:9b", 9*gB, false, 64, 20, true, false) {
		t.Fatal("9 GB model, 20 GB free: want true")
	}
}

// --- Real gateways that download in the background ---

// fetchRig is a router rig whose Ollama is a scriptable fake that records
// pulls, with background work running until the test ends and freeGB free
// on its disk.
func fetchRig(t *testing.T, d *pool.FakeDiscovery, name string, freeGB float64, extra func(*server.Config)) (*rrig, *ollamatest.Fake) {
	t.Helper()
	f := ollamatest.New(t)
	ctx, cancel := context.WithCancel(context.Background())
	r := newRouterRigWith(t, d, name, func(cfg *server.Config) {
		u, _ := url.Parse(f.URL())
		cfg.Ollama = ollama.New(u)
		cfg.Background = ctx
		cfg.FreeDisk = func() float64 { return freeGB }
		if extra != nil {
			extra(cfg)
		}
	})
	t.Cleanup(cancel) // runs before the store closes
	return r, f
}

// waitFor polls cond for up to d.
func waitFor(t *testing.T, d time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func count(list []string, s string) int {
	n := 0
	for _, x := range list {
		if x == s {
			n++
		}
	}
	return n
}

// The pool's model in use changes on another computer: this one, which can
// fit it, starts downloading it within a second, without waiting for its
// regular check.
func TestFetchStartsWhenModelInUseChanges(t *testing.T) {
	d := pool.NewFakeDiscovery()
	a, f := fetchRig(t, d, "Mac mini", 100, nil)
	b := newRouterRig(t, d, "Office PC", model("new:2b", 2))
	pairVia(t, a.poolRig, b.poolRig)
	refresh(t, a)
	time.Sleep(50 * time.Millisecond)
	if p := f.Pulls(); len(p) != 0 {
		t.Fatalf("pulled before any model in use: %v", p)
	}

	if err := pool.SetModelInUse(b.st, "new:2b", time.Now()); err != nil {
		t.Fatal(err)
	}
	refresh(t, b) // a takes in b's newer model in use
	waitFor(t, time.Second, "a pull of new:2b", func() bool { return slices.Contains(f.Pulls(), "new:2b") })
}

// A background download is running; the person starts their own. The
// background one stops at once, theirs runs, and the background one only
// comes back once theirs is done.
func TestOwnDownloadPreemptsBackground(t *testing.T) {
	server.SetFetchEvery(t, 30*time.Millisecond)
	d := pool.NewFakeDiscovery()
	a, f := fetchRig(t, d, "Mac mini", 100, nil)
	b := newRouterRig(t, d, "Office PC", model("new:2b", 2))
	pairVia(t, a.poolRig, b.poolRig)
	f.HoldPulls()
	if err := pool.SetModelInUse(a.st, "new:2b", time.Now()); err != nil {
		t.Fatal(err)
	}
	refresh(t, a)
	waitFor(t, 2*time.Second, "the background pull", func() bool { return slices.Contains(f.Pulls(), "new:2b") })
	waitFor(t, time.Second, "fetching in the status", func() bool {
		s := a.node.Status(context.Background())
		return s.Fetching != nil && s.Fetching.Model == "new:2b"
	})
	// The person's own downloads screen does not show it.
	if got := a.do(t, "GET", "/admin/downloads", "", 200); got["active"] != false {
		t.Fatalf("background download shown as the person's: %v", got)
	}

	got := a.do(t, "POST", "/admin/downloads", `{"model":"mine:1b"}`, 200)
	if got["model"] != "mine:1b" || got["active"] != true {
		t.Fatalf("own download: %v", got)
	}
	waitFor(t, time.Second, "the background pull to stop", func() bool { return slices.Contains(f.Cancelled(), "new:2b") })
	waitFor(t, time.Second, "the person's pull", func() bool { return slices.Contains(f.Pulls(), "mine:1b") })
	if s := a.node.Status(context.Background()); s.Fetching != nil {
		t.Fatalf("still fetching: %+v", s.Fetching)
	}
	time.Sleep(200 * time.Millisecond) // several checks
	if n := count(f.Pulls(), "new:2b"); n != 1 {
		t.Fatalf("background pull restarted during the person's: %d pulls", n)
	}

	f.ReleasePulls()
	waitFor(t, 2*time.Second, "the person's download to finish", func() bool {
		return a.do(t, "GET", "/admin/downloads", "", 200)["finished"] == "mine:1b"
	})
	waitFor(t, 2*time.Second, "the background pull to resume", func() bool { return count(f.Pulls(), "new:2b") >= 2 })
}

// The setup window's streaming download pre-empts a background one too.
func TestOwnStreamingPullPreemptsBackground(t *testing.T) {
	server.SetFetchEvery(t, 30*time.Millisecond)
	d := pool.NewFakeDiscovery()
	a, f := fetchRig(t, d, "Mac mini", 100, nil)
	b := newRouterRig(t, d, "Office PC", model("new:2b", 2))
	pairVia(t, a.poolRig, b.poolRig)
	f.HoldPulls()
	if err := pool.SetModelInUse(a.st, "new:2b", time.Now()); err != nil {
		t.Fatal(err)
	}
	refresh(t, a)
	waitFor(t, 2*time.Second, "the background pull", func() bool { return slices.Contains(f.Pulls(), "new:2b") })
	done := make(chan int)
	go func() {
		rec, _ := a.req("POST", "/admin/models/pull", "application/json", `{"model":"mine:1b"}`, admin)
		done <- rec.Code
	}()
	waitFor(t, time.Second, "the background pull to stop", func() bool { return slices.Contains(f.Cancelled(), "new:2b") })
	waitFor(t, time.Second, "the person's pull", func() bool { return slices.Contains(f.Pulls(), "mine:1b") })
	time.Sleep(150 * time.Millisecond) // several checks
	if n := count(f.Pulls(), "new:2b"); n != 1 {
		t.Fatalf("background pull restarted during the person's: %d pulls", n)
	}
	f.ReleasePulls()
	if code := <-done; code != 200 {
		t.Fatalf("pull: %d", code)
	}
}

// The owner unplugs the laptop mid-download: the download stops.
func TestFetchStopsWhenRulesStop(t *testing.T) {
	server.SetFetchEvery(t, 30*time.Millisecond)
	d := pool.NewFakeDiscovery()
	fake := &presence.Fake{R: presence.Reading{Idle: time.Hour, IdleKnown: true, HasBattery: true}}
	var aw *rules.Watcher
	a, f := fetchRig(t, d, "Laptop", 100, ruled(fake, shareAll, &aw))
	b := newRouterRig(t, d, "Office PC", model("new:2b", 2))
	pairVia(t, a.poolRig, b.poolRig)
	f.HoldPulls()
	if err := pool.SetModelInUse(a.st, "new:2b", time.Now()); err != nil {
		t.Fatal(err)
	}
	refresh(t, a)
	waitFor(t, 2*time.Second, "the background pull", func() bool { return slices.Contains(f.Pulls(), "new:2b") })

	fake.Set(presence.Reading{Idle: time.Hour, IdleKnown: true, HasBattery: true, OnBattery: true})
	aw.Reload()
	if ok, why := aw.Now(); ok || why != rules.WhyBattery {
		t.Fatalf("verdict %v %q", ok, why)
	}
	waitFor(t, 2*time.Second, "the pull to be cancelled", func() bool { return slices.Contains(f.Cancelled(), "new:2b") })
	if s := a.node.Status(context.Background()); s.Fetching != nil {
		t.Fatalf("still fetching: %+v", s.Fetching)
	}
}

// The owner lowers the memory cap mid-download so the model no longer
// fits: the download stops.
func TestFetchStopsWhenCapDropsBelowModel(t *testing.T) {
	server.SetFetchEvery(t, 30*time.Millisecond)
	d := pool.NewFakeDiscovery()
	fake := &presence.Fake{R: presence.Reading{Idle: time.Hour, IdleKnown: true, HasBattery: true}}
	var aw *rules.Watcher
	a, f := fetchRig(t, d, "Laptop", 100, ruled(fake, shareAll, &aw))
	b := newRouterRig(t, d, "Office PC", model("new:8b", 8))
	pairVia(t, a.poolRig, b.poolRig)
	f.HoldPulls()
	if err := pool.SetModelInUse(a.st, "new:8b", time.Now()); err != nil {
		t.Fatal(err)
	}
	refresh(t, a)
	waitFor(t, 2*time.Second, "the background pull", func() bool { return slices.Contains(f.Pulls(), "new:8b") })

	low := shareAll
	low.MaxMemoryPct = 25 // 8 GB of 32, below the 10.6 GB the model needs
	setRules(t, a, aw, low)
	if ok, _ := aw.Now(); !ok {
		t.Fatal("still sharing: only the cap changed")
	}
	waitFor(t, 2*time.Second, "the pull to be cancelled", func() bool { return slices.Contains(f.Cancelled(), "new:8b") })
}

// Nothing starts without room on the disk, and the status says how much
// there is.
func TestNoBackgroundPullWithoutDiskRoom(t *testing.T) {
	server.SetFetchEvery(t, 20*time.Millisecond)
	d := pool.NewFakeDiscovery()
	a, f := fetchRig(t, d, "Mac mini", 11, nil) // 2.1 GB + 10 GB margin does not fit
	b := newRouterRig(t, d, "Office PC", model("new:2b", 2))
	pairVia(t, a.poolRig, b.poolRig)
	if err := pool.SetModelInUse(a.st, "new:2b", time.Now()); err != nil {
		t.Fatal(err)
	}
	refresh(t, a)
	time.Sleep(200 * time.Millisecond)
	if p := f.Pulls(); len(p) != 0 {
		t.Fatalf("pulled without disk room: %v", p)
	}
	if s := a.node.Status(context.Background()); s.FreeDiskGB != 11 {
		t.Fatalf("free disk %v", s.FreeDiskGB)
	}
}

// A model in use that only exists as a file one computer imported cannot
// be downloaded: it is tried once, not over and over.
func TestUnfetchableModelTriedOnce(t *testing.T) {
	server.SetFetchEvery(t, 20*time.Millisecond)
	d := pool.NewFakeDiscovery()
	a, f := fetchRig(t, d, "Mac mini", 100, nil)
	b := newRouterRig(t, d, "Office PC", model("mine-imported", 2))
	// Asked for under its full name, as Ollama keeps it.
	f.Missing("mine-imported:latest")
	pairVia(t, a.poolRig, b.poolRig)
	if err := pool.SetModelInUse(a.st, "mine-imported", time.Now()); err != nil {
		t.Fatal(err)
	}
	refresh(t, a)
	waitFor(t, 2*time.Second, "the pull", func() bool { return slices.Contains(f.Pulls(), "mine-imported:latest") })
	time.Sleep(200 * time.Millisecond)
	if n := count(f.Pulls(), "mine-imported:latest"); n != 1 {
		t.Fatalf("pulled %d times", n)
	}
}
