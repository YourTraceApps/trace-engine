package rules

import (
	"context"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"aigate/internal/presence"
	"aigate/internal/store"
)

func openStore(t *testing.T, path string) *store.Store {
	t.Helper()
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func TestDefaultsLaptopAndDesktop(t *testing.T) {
	st := openStore(t, filepath.Join(t.TempDir(), "a.db"))
	got, err := Load(st, true)
	if err != nil {
		t.Fatal(err)
	}
	want := Rules{Share: true, OnlyIdle: true, NotOnBattery: true, MaxMemoryPct: 75, StayAwake: true, AutoWake: true}
	if got != want {
		t.Fatalf("laptop: %+v", got)
	}
	got, _ = Load(st, false)
	want.OnlyIdle = false
	if got != want {
		t.Fatalf("desktop: %+v", got)
	}
}

func TestEvaluateTable(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	away := presence.Reading{Idle: 10 * time.Minute, IdleKnown: true}
	base := Rules{Share: true, MaxMemoryPct: 75}
	cases := []struct {
		name string
		r    Rules
		rd   presence.Reading
		ok   bool
		why  Why
	}{
		{"all clear", base, away, true, WhyNone},
		{"off", Rules{MaxMemoryPct: 75}, away, false, WhyOff},
		{"paused", Rules{Share: true, PausedUntil: now.Add(time.Minute)}, away, false, WhyPaused},
		{"paused beats every other rule", Rules{Share: true, OnlyIdle: true, NotOnBattery: true, PausedUntil: now.Add(time.Minute)},
			presence.Reading{OnBattery: true}, false, WhyPaused},
		{"off beats paused", Rules{PausedUntil: now.Add(time.Minute)}, away, false, WhyOff},
		{"pause over", Rules{Share: true, PausedUntil: now.Add(-time.Second)}, away, true, WhyNone},
		{"in use: recent input", Rules{Share: true, OnlyIdle: true}, presence.Reading{Idle: time.Minute, IdleKnown: true}, false, WhyInUse},
		{"in use: just at threshold is away", Rules{Share: true, OnlyIdle: true}, presence.Reading{Idle: IdleAfter, IdleKnown: true}, true, WhyNone},
		{"in use: full screen after 10 minutes", Rules{Share: true, OnlyIdle: true}, presence.Reading{Idle: 10 * time.Minute, IdleKnown: true, FullScreen: true}, false, WhyInUse},
		{"UnknownIdleCountsAsInUse", Rules{Share: true, OnlyIdle: true}, presence.Reading{}, false, WhyInUse},
		{"idle rule off ignores use", Rules{Share: true}, presence.Reading{Idle: 0, IdleKnown: true, FullScreen: true}, true, WhyNone},
		{"battery", Rules{Share: true, NotOnBattery: true}, presence.Reading{OnBattery: true}, false, WhyBattery},
		{"battery rule on, plugged in", Rules{Share: true, NotOnBattery: true}, presence.Reading{HasBattery: true}, true, WhyNone},
		{"battery rule off", Rules{Share: true}, presence.Reading{OnBattery: true}, true, WhyNone},
		{"in use before battery", Rules{Share: true, OnlyIdle: true, NotOnBattery: true}, presence.Reading{OnBattery: true}, false, WhyInUse},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ok, why := Evaluate(c.r, c.rd, now)
			if ok != c.ok || why != c.why {
				t.Fatalf("got %v %q, want %v %q", ok, why, c.ok, c.why)
			}
		})
	}
}

func pausedRules(now time.Time) Rules {
	return Rules{Share: true, OnlyIdle: true, NotOnBattery: true, MaxMemoryPct: 75, PausedUntil: now.Add(PauseFor)}
}

func TestPauseSurvivesRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.db")
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := Save(st, pausedRules(now)); err != nil {
		t.Fatal(err)
	}
	st.Close()

	st2 := openStore(t, path)
	r, err := Load(st2, true)
	if err != nil {
		t.Fatal(err)
	}
	ok, why := Evaluate(r, presence.Reading{OnBattery: true}, now.Add(59*time.Minute))
	if ok || why != WhyPaused {
		t.Fatalf("got %v %q", ok, why)
	}
}

func TestPauseExpires(t *testing.T) {
	st := openStore(t, filepath.Join(t.TempDir(), "a.db"))
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	if err := Save(st, pausedRules(now)); err != nil {
		t.Fatal(err)
	}
	r, _ := Load(st, true)
	away := presence.Reading{Idle: time.Hour, IdleKnown: true}
	if ok, why := Evaluate(r, away, now.Add(61*time.Minute)); !ok || why != WhyNone {
		t.Fatalf("got %v %q", ok, why)
	}
}

func TestSaveRoundTripClearsPause(t *testing.T) {
	st := openStore(t, filepath.Join(t.TempDir(), "a.db"))
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	Save(st, pausedRules(now))
	r := pausedRules(now)
	r.PausedUntil = time.Time{}
	r.Share = false
	if err := Save(st, r); err != nil {
		t.Fatal(err)
	}
	got, _ := Load(st, false)
	if got != r {
		t.Fatalf("got %+v want %+v", got, r)
	}
}

func TestSaveRejectsOddPct(t *testing.T) {
	st := openStore(t, filepath.Join(t.TempDir(), "a.db"))
	err := Save(st, Rules{Share: true, MaxMemoryPct: 60})
	if !errors.Is(err, ErrBadMemoryPct) {
		t.Fatalf("got %v", err)
	}
	if v, _ := st.Setting("rules.share"); v != "" {
		t.Fatal("nothing should be saved on a bad value")
	}
}

func TestWatcherCallsOnChangeOnce(t *testing.T) {
	st := openStore(t, filepath.Join(t.TempDir(), "a.db"))
	fake := &presence.Fake{}
	fake.Set(presence.Reading{Idle: time.Hour, IdleKnown: true, HasBattery: true})
	w := NewWatcher(st, fake, 10*time.Millisecond)
	if ok, why := w.Now(); !ok || why != WhyNone {
		t.Fatalf("start: %v %q", ok, why)
	}
	var n atomic.Int32
	ctx, cancel := ctxWithCancel(t)
	done := make(chan struct{})
	go func() { w.Run(ctx, func() { n.Add(1) }); close(done) }()
	time.Sleep(25 * time.Millisecond)
	fake.Set(presence.Reading{Idle: time.Hour, IdleKnown: true, HasBattery: true, OnBattery: true})
	time.Sleep(60 * time.Millisecond)
	cancel()
	<-done
	if n.Load() != 1 {
		t.Fatalf("onChange called %d times", n.Load())
	}
	if ok, why := w.Now(); ok || why != WhyBattery {
		t.Fatalf("now: %v %q", ok, why)
	}
}

func TestWatcherReloadAfterSave(t *testing.T) {
	st := openStore(t, filepath.Join(t.TempDir(), "a.db"))
	fake := &presence.Fake{}
	fake.Set(presence.Reading{Idle: time.Hour, IdleKnown: true})
	w := NewWatcher(st, fake, time.Hour)
	r, _ := Load(st, false)
	r.Share = false
	Save(st, r)
	w.Reload()
	if ok, why := w.Now(); ok || why != WhyOff {
		t.Fatalf("got %v %q", ok, why)
	}
}

func ctxWithCancel(t *testing.T) (context.Context, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	return ctx, cancel
}

func TestWatcherAnnouncesReloadChange(t *testing.T) {
	st := openStore(t, filepath.Join(t.TempDir(), "a.db"))
	fake := &presence.Fake{}
	fake.Set(presence.Reading{Idle: time.Hour, IdleKnown: true})
	w := NewWatcher(st, fake, 10*time.Millisecond)
	ctx, cancel := ctxWithCancel(t)
	var n atomic.Int32
	done := make(chan struct{})
	go func() { w.Run(ctx, func() { n.Add(1) }); close(done) }()
	r, _ := Load(st, false)
	r.Share = false
	Save(st, r)
	w.Reload()
	time.Sleep(50 * time.Millisecond)
	cancel()
	<-done
	if n.Load() != 1 {
		t.Fatalf("onChange called %d times", n.Load())
	}
}

func TestSaveIsAllOrNothing(t *testing.T) {
	st := openStore(t, filepath.Join(t.TempDir(), "a.db"))
	orig := Rules{Share: true, OnlyIdle: true, NotOnBattery: true, MaxMemoryPct: 75}
	if err := Save(st, orig); err != nil {
		t.Fatal(err)
	}
	fail3 := func(n int) error {
		if n == 3 {
			return errors.New("disk went away")
		}
		return nil
	}
	changed := Rules{Share: false, OnlyIdle: false, NotOnBattery: false, MaxMemoryPct: 25, PausedUntil: time.Now().Add(time.Hour)}
	if err := save(st, changed, fail3); err == nil {
		t.Fatal("expected failure")
	}
	got, err := Load(st, true)
	if err != nil || got != orig {
		t.Fatalf("got %+v %v, want %+v", got, err, orig)
	}
}

func TestDamagedPauseStaysPausedUntilSaved(t *testing.T) {
	st := openStore(t, filepath.Join(t.TempDir(), "a.db"))
	st.SetSetting(keyPausedTo, "not a time")
	r, err := Load(st, false)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	away := presence.Reading{Idle: time.Hour, IdleKnown: true}
	if ok, why := Evaluate(r, away, now.Add(1000*time.Hour)); ok || why != WhyPaused {
		t.Fatalf("got %v %q", ok, why)
	}
	if err := Save(st, r); err != nil {
		t.Fatal(err)
	}
	r, _ = Load(st, false)
	if ok, _ := Evaluate(r, away, now); !ok {
		t.Fatal("saving the rules should clear a damaged pause")
	}
}

func TestWatcherClampsBadInterval(t *testing.T) {
	st := openStore(t, filepath.Join(t.TempDir(), "a.db"))
	fake := &presence.Fake{}
	w := NewWatcher(st, fake, 0)
	if w.every != defaultEvery {
		t.Fatalf("every = %v", w.every)
	}
}

func TestWatcherStartsNotSharingIfRulesUnreadable(t *testing.T) {
	fake := &presence.Fake{}
	fake.Set(presence.Reading{Idle: time.Hour, IdleKnown: true})
	var broken atomic.Bool
	broken.Store(true)
	w := newWatcher(func(bool) (Rules, error) {
		if broken.Load() {
			return Rules{}, errors.New("busy")
		}
		return Rules{Share: true, MaxMemoryPct: 75}, nil
	}, fake, 10*time.Millisecond)
	if ok, why := w.Now(); ok || why != WhyNotRead {
		t.Fatalf("must not share while the rules are unreadable, and must not say paused: %v %q", ok, why)
	}
	if _, loaded := w.Rules(); loaded {
		t.Fatal("rules reported as read")
	}
	ctx, cancel := ctxWithCancel(t)
	var n atomic.Int32
	done := make(chan struct{})
	go func() { w.Run(ctx, func() { n.Add(1) }); close(done) }()
	time.Sleep(30 * time.Millisecond)
	if ok, _ := w.Now(); ok {
		t.Fatal("still unreadable")
	}
	broken.Store(false)
	time.Sleep(50 * time.Millisecond)
	cancel()
	<-done
	if ok, why := w.Now(); !ok || why != WhyNone {
		t.Fatalf("got %v %q", ok, why)
	}
	if r, loaded := w.Rules(); !loaded || r.MaxMemoryPct != 75 {
		t.Fatalf("rules %+v loaded=%v", r, loaded)
	}
	if n.Load() != 1 {
		t.Fatalf("onChange called %d times", n.Load())
	}
}

// countingReader counts presence readings.
type countingReader struct {
	n atomic.Int32
	r presence.Reading
}

func (c *countingReader) Read() presence.Reading { c.n.Add(1); return c.r }

// With no other computers to take work for, presence is read rarely; once
// there are, it is read at the usual interval again.
func TestPresenceBacksOffWithoutMembers(t *testing.T) {
	st := openStore(t, filepath.Join(t.TempDir(), "a.db"))
	rd := &countingReader{r: presence.Reading{Idle: time.Hour, IdleKnown: true}}
	w := NewWatcher(st, rd, 10*time.Millisecond)
	if rd.n.Load() != 1 {
		t.Fatalf("read %d times at start, want 1", rd.n.Load())
	}
	var alone atomic.Bool
	alone.Store(true)
	w.SetQuiet(alone.Load, time.Hour)
	ctx, cancel := ctxWithCancel(t)
	done := make(chan struct{})
	go func() { w.Run(ctx, nil); close(done) }()
	time.Sleep(100 * time.Millisecond)
	if n := rd.n.Load(); n != 1 {
		t.Fatalf("read %d times while alone, want 1", n)
	}
	alone.Store(false)
	time.Sleep(100 * time.Millisecond)
	cancel()
	<-done
	if n := rd.n.Load(); n < 4 {
		t.Fatalf("read %d times with members, want the usual interval", n)
	}
}

// A save followed by a failed re-read still applies the rules just saved.
func TestWatcherSetAppliesRulesWhenLoadFails(t *testing.T) {
	fake := &presence.Fake{}
	fake.Set(presence.Reading{Idle: time.Hour, IdleKnown: true})
	var broken atomic.Bool
	w := newWatcher(func(bool) (Rules, error) {
		if broken.Load() {
			return Rules{}, errors.New("busy")
		}
		return Rules{Share: true, MaxMemoryPct: 75}, nil
	}, fake, time.Hour)
	if ok, _ := w.Now(); !ok {
		t.Fatal("start: want sharing")
	}
	broken.Store(true)
	w.Set(Rules{Share: false, MaxMemoryPct: 50})
	if ok, why := w.Now(); ok || why != WhyOff {
		t.Fatalf("got %v %q, want not sharing (off)", ok, why)
	}
	if r, loaded := w.Rules(); !loaded || r.MaxMemoryPct != 50 {
		t.Fatalf("rules %+v loaded=%v", r, loaded)
	}
}

// A failed Reload is retried on the following ticks until it succeeds.
func TestWatcherRetriesFailedReload(t *testing.T) {
	fake := &presence.Fake{}
	fake.Set(presence.Reading{Idle: time.Hour, IdleKnown: true})
	var broken atomic.Bool
	var saved atomic.Bool // the "saved" rules are Share off
	w := newWatcher(func(bool) (Rules, error) {
		if broken.Load() {
			return Rules{}, errors.New("busy")
		}
		return Rules{Share: !saved.Load(), MaxMemoryPct: 75}, nil
	}, fake, time.Hour)
	broken.Store(true)
	saved.Store(true)
	w.Reload() // fails: old rules stay
	if ok, _ := w.Now(); !ok {
		t.Fatal("old rules should stay after a failed reload")
	}
	broken.Store(false)
	if !w.tick() {
		t.Fatal("tick should retry the load and report the change")
	}
	if ok, why := w.Now(); ok || why != WhyOff {
		t.Fatalf("got %v %q", ok, why)
	}
}

// Functions added with OnChange are called when the verdict changes, along
// with Run's own.
func TestWatcherOnChangeSubscribers(t *testing.T) {
	st := openStore(t, filepath.Join(t.TempDir(), "a.db"))
	fake := &presence.Fake{}
	fake.Set(presence.Reading{Idle: time.Hour, IdleKnown: true, HasBattery: true})
	w := NewWatcher(st, fake, 10*time.Millisecond)
	var sub atomic.Int32
	w.OnChange(func() { sub.Add(1) })
	ctx, cancel := ctxWithCancel(t)
	done := make(chan struct{})
	go func() { w.Run(ctx, nil); close(done) }()
	fake.Set(presence.Reading{Idle: time.Hour, IdleKnown: true, HasBattery: true, OnBattery: true})
	time.Sleep(60 * time.Millisecond)
	cancel()
	<-done
	if sub.Load() != 1 {
		t.Fatalf("subscriber called %d times", sub.Load())
	}
}
