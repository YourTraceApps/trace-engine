package rules

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"aigate/internal/presence"
)

func bp(b bool) *bool { return &b }
func ip(i int) *int   { return &i }

// On an owned computer a suggestion fills only what the owner has never
// set: the owner's choice stays, even when a later suggestion differs.
func TestSuggestionFillsOnlyUnsetRules(t *testing.T) {
	st := openStore(t, filepath.Join(t.TempDir(), "a.db"))
	if err := SaveChoice(st, Set{OnlyIdle: bp(false)}, time.Time{}); err != nil {
		t.Fatal(err)
	}
	sug := Set{OnlyIdle: bp(true), MaxMemoryPct: ip(50)}
	r, src, err := LoadFrom(st, true, sug, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.OnlyIdle || r.MaxMemoryPct != 50 || !r.Share || !r.NotOnBattery {
		t.Fatalf("rules %+v", r)
	}
	want := Sources{Share: FromDefault, OnlyIdle: FromMine, NotOnBattery: FromDefault, MaxMemoryPct: FromSuggested}
	if src != want {
		t.Fatalf("sources %+v", src)
	}
	// A later suggestion: the owner's choice still wins, the rest follow.
	sug = Set{OnlyIdle: bp(true), Share: bp(false), MaxMemoryPct: ip(90)}
	r, src, _ = LoadFrom(st, true, sug, nil)
	if r.OnlyIdle || r.Share || r.MaxMemoryPct != 90 || src.OnlyIdle != FromMine || src.Share != FromSuggested {
		t.Fatalf("later suggestion: %+v %+v", r, src)
	}
	// The owner then sets the memory cap: theirs from now on.
	if err := SaveChoice(st, Set{MaxMemoryPct: ip(25)}, time.Time{}); err != nil {
		t.Fatal(err)
	}
	r, src, _ = LoadFrom(st, true, sug, nil)
	if r.MaxMemoryPct != 25 || src.MaxMemoryPct != FromMine || r.OnlyIdle || src.OnlyIdle != FromMine {
		t.Fatalf("after the owner's choice: %+v %+v", r, src)
	}
	// A suggested cap outside the choices is not taken.
	r, src, _ = LoadFrom(openStore(t, filepath.Join(t.TempDir(), "b.db")), false, Set{MaxMemoryPct: ip(60)}, nil)
	if r.MaxMemoryPct != 75 || src.MaxMemoryPct != FromDefault {
		t.Fatalf("odd suggestion: %+v %+v", r, src)
	}
}

// When a source sets rules they apply for each rule it sets,
// the built-in default for the rest: the computer's own saved rules do
// not. A pause at the computer still holds.
func TestSetRulesFromSource(t *testing.T) {
	st := openStore(t, filepath.Join(t.TempDir(), "a.db"))
	until := time.Now().Add(time.Hour).UTC()
	if err := SaveChoice(st, Set{Share: bp(false), MaxMemoryPct: ip(90), NotOnBattery: bp(false)}, until); err != nil {
		t.Fatal(err)
	}
	set := &Set{MaxMemoryPct: ip(50), OnlyIdle: bp(false)}
	r, src, err := LoadFrom(st, true, Set{Share: bp(false)}, set)
	if err != nil {
		t.Fatal(err)
	}
	if !r.Share || r.OnlyIdle || !r.NotOnBattery || r.MaxMemoryPct != 50 || !r.PausedUntil.Equal(until) {
		t.Fatalf("rules %+v", r)
	}
	want := Sources{Share: FromDefault, OnlyIdle: FromSet, NotOnBattery: FromDefault, MaxMemoryPct: FromSet}
	if src != want {
		t.Fatalf("sources %+v", src)
	}
}

// With no source the rules are the computer's own.
func TestNoSourceLoadUnchanged(t *testing.T) {
	st := openStore(t, filepath.Join(t.TempDir(), "a.db"))
	if err := Save(st, Rules{Share: true, OnlyIdle: false, NotOnBattery: true, MaxMemoryPct: 50}); err != nil {
		t.Fatal(err)
	}
	a, _ := Load(st, true)
	b, src, err := LoadFrom(st, true, Set{}, nil)
	if err != nil || a != b || src.Share != FromMine {
		t.Fatalf("%+v %+v %+v %v", a, b, src, err)
	}
}

func TestSaveChoiceRejectsOddPct(t *testing.T) {
	st := openStore(t, filepath.Join(t.TempDir(), "a.db"))
	err := SaveChoice(st, Set{Share: bp(false), MaxMemoryPct: ip(60)}, time.Time{})
	if !errors.Is(err, ErrBadMemoryPct) {
		t.Fatalf("got %v", err)
	}
	if v, _ := st.Setting("rules.share"); v != "" {
		t.Fatal("nothing should be saved on a bad value")
	}
}

// The watcher reads what is set through its source, and again on Reload.
func TestWatcherSource(t *testing.T) {
	st := openStore(t, filepath.Join(t.TempDir(), "a.db"))
	fake := &presence.Fake{}
	fake.Set(presence.Reading{Idle: time.Hour, IdleKnown: true})
	w := NewWatcher(st, fake, time.Hour)
	var set *Set
	w.SetSource(func() (Set, *Set) { return Set{}, set })
	if ok, _ := w.Now(); !ok {
		t.Fatal("not sharing at start")
	}
	set = &Set{Share: bp(false)}
	w.Reload()
	if ok, why := w.Now(); ok || why != WhyOff {
		t.Fatalf("set rules not applied: %v %q", ok, why)
	}
}

// A load that began before newer rules were applied never replaces them.
func TestOlderLoadNeverCommitsOverNewer(t *testing.T) {
	fake := &presence.Fake{}
	var calls int
	block := make(chan struct{})
	started := make(chan struct{})
	old := Rules{Share: true, MaxMemoryPct: 25}
	w := newWatcher(func(bool) (Rules, error) {
		calls++
		if calls == 2 {
			close(started)
			<-block
		}
		return old, nil
	}, fake, time.Hour)
	done := make(chan struct{})
	go func() { w.Reload(); close(done) }()
	<-started
	newer := Rules{Share: false, MaxMemoryPct: 90}
	w.Set(newer)
	close(block)
	<-done
	if r, _ := w.Rules(); r != newer {
		t.Fatalf("older load won: %+v", r)
	}
}
