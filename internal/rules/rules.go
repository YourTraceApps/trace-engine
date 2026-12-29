// Package rules holds this computer's own sharing rules and the verdict they
// give: may this computer take work for the others right now, and if not,
// why. Rules live only in this computer's local settings table and never
// leave it; only the verdict travels, inside the status other members see.
package rules

import (
	"context"
	"errors"
	"log"
	"strconv"
	"sync"
	"time"

	"aigate/internal/presence"
	"aigate/internal/store"
)

// IdleAfter is how long without keyboard or pointer input counts as away.
const IdleAfter = 3 * time.Minute

// PauseFor is how long "Pause" lasts.
const PauseFor = time.Hour

// MemoryChoices are the memory caps a person can pick, in percent.
var MemoryChoices = []int{25, 50, 75, 90}

const defaultMemoryPct = 75

// defaultEvery is how often a Watcher looks when given no usable interval.
const defaultEvery = 2 * time.Second

// ErrBadMemoryPct is returned by Save for a cap outside MemoryChoices.
var ErrBadMemoryPct = errors.New("memory limit must be 25, 50, 75 or 90 percent")

// Rules are this computer's sharing rules.
type Rules struct {
	Share        bool      `json:"share"`
	OnlyIdle     bool      `json:"only_idle"`
	NotOnBattery bool      `json:"not_on_battery"`
	MaxMemoryPct int       `json:"max_memory_pct"`
	PausedUntil  time.Time `json:"paused_until"`
	// StayAwake keeps this computer from sleeping by itself while it shares
	// and has power (package awake). Always the owner's own choice.
	StayAwake bool `json:"stay_awake"`
	// Combine lets this computer run part of a model with the others, which
	// starts a helper program they can reach. Off until its owner says so.
	Combine bool `json:"combine"`
	// AutoWake lets this computer wake another that is asleep when it needs
	// it (pool.WakeWait).
	AutoWake bool `json:"auto_wake"`

	// pauseUnreadable: the saved pause time was damaged, so this computer
	// stays paused until the rules are saved again.
	pauseUnreadable bool
}

const (
	keyShare    = "rules.share"
	keyIdle     = "rules.only_idle"
	keyBattery  = "rules.not_on_battery"
	keyMemory   = "rules.max_memory_pct"
	keyPausedTo = "rules.paused_until"
	keyAwake    = "rules.stay_awake"
	keyCombine  = "rules.combine"
	keyAutoWake = "rules.auto_wake" // also read by package pool
)

func validPct(p int) bool {
	for _, c := range MemoryChoices {
		if c == p {
			return true
		}
	}
	return false
}

// Load reads the rules in one look, without waiting on anything. Anything
// never set takes its default: share on, only when away on for a laptop
// (hasBattery) and off for a desktop, not on battery on, and at most 75% of
// memory. A pause time that cannot be read stays paused until the person
// changes the rules.
func Load(st *store.Store, hasBattery bool) (Rules, error) {
	r, _, err := LoadFrom(st, hasBattery, Set{}, nil)
	return r, err
}

// From says where a rule in use comes from.
type From string

const (
	FromMine      From = "mine"      // the person at this computer chose it
	FromSuggested From = "suggested" // the source suggests it
	FromSet       From = "business"  // the source sets it; the word is the one on the wire
	FromDefault   From = "default"   // the built-in default
)

// Sources says where each rule in use comes from.
type Sources struct {
	Share        From `json:"share"`
	OnlyIdle     From `json:"only_idle"`
	NotOnBattery From `json:"not_on_battery"`
	MaxMemoryPct From `json:"max_memory_pct"`
}

// Set is a set of sharing rules, each optional.
type Set struct {
	Share        *bool `json:"share,omitempty"`
	OnlyIdle     *bool `json:"only_idle,omitempty"`
	NotOnBattery *bool `json:"not_on_battery,omitempty"`
	MaxMemoryPct *int  `json:"max_memory_pct,omitempty"`
	StayAwake    *bool `json:"stay_awake,omitempty"`
	Combine      *bool `json:"combine,omitempty"`
	AutoWake     *bool `json:"auto_wake,omitempty"`
}

// Source is what something outside this computer says about its rules:
// suggestions, which the owner's own choices outrank, and rules it sets,
// which outrank the owner's (nil when it sets none). The gateway has no
// source of its own; an edition built on it may give one
// (server.Extension).
type Source func() (suggested Set, set *Set)

// LoadFrom is Load with a source (Source). Where the source sets rules
// (set not nil) each rule is the one it sets, else
// the built-in default: the rules saved here do not count. On any other
// computer each rule is the one its owner saved, else the source.s
// suggestion, else the built-in default, so an owner's choice always
// stays. The pause is this computer's own either way.
func LoadFrom(st *store.Store, hasBattery bool, suggested Set, set *Set) (Rules, Sources, error) {
	m, err := st.Settings(keyShare, keyIdle, keyBattery, keyMemory, keyPausedTo, keyAwake, keyCombine, keyAutoWake)
	if err != nil {
		return Rules{}, Sources{}, err
	}
	saved := func(key string) *bool {
		switch m[key] {
		case "true":
			return boolp(true)
		case "false":
			return boolp(false)
		}
		return nil
	}
	mine := Set{Share: saved(keyShare), OnlyIdle: saved(keyIdle), NotOnBattery: saved(keyBattery)}
	if n, perr := strconv.Atoi(m[keyMemory]); perr == nil && validPct(n) {
		mine.MaxMemoryPct = &n
	}
	first, firstFrom, second, secondFrom := mine, FromMine, suggested, FromSuggested
	if set != nil {
		first, firstFrom, second = *set, FromSet, Set{}
	}
	pickBool := func(a, b *bool, def bool) (bool, From) {
		switch {
		case a != nil:
			return *a, firstFrom
		case b != nil:
			return *b, secondFrom
		}
		return def, FromDefault
	}
	var r Rules
	var src Sources
	r.StayAwake = m[keyAwake] != "false"
	r.Combine = m[keyCombine] == "true"
	r.AutoWake = m[keyAutoWake] != "false"
	r.Share, src.Share = pickBool(first.Share, second.Share, true)
	r.OnlyIdle, src.OnlyIdle = pickBool(first.OnlyIdle, second.OnlyIdle, hasBattery)
	r.NotOnBattery, src.NotOnBattery = pickBool(first.NotOnBattery, second.NotOnBattery, true)
	r.MaxMemoryPct, src.MaxMemoryPct = defaultMemoryPct, FromDefault
	switch {
	case first.MaxMemoryPct != nil && validPct(*first.MaxMemoryPct):
		r.MaxMemoryPct, src.MaxMemoryPct = *first.MaxMemoryPct, firstFrom
	case second.MaxMemoryPct != nil && validPct(*second.MaxMemoryPct):
		r.MaxMemoryPct, src.MaxMemoryPct = *second.MaxMemoryPct, secondFrom
	}
	if v := m[keyPausedTo]; v != "" {
		t, perr := time.Parse(time.RFC3339Nano, v)
		if perr != nil {
			r.pauseUnreadable = true
			damagedOnce.Do(func() { log.Printf("rules: saved pause time unreadable; staying paused until the rules are changed") })
		} else {
			r.PausedUntil = t
		}
	}
	return r, src, nil
}

func boolp(b bool) *bool { return &b }

var damagedOnce sync.Once

// Save stores all the rules together or none of them. A memory cap outside
// MemoryChoices returns ErrBadMemoryPct and stores nothing. Saving clears a
// pause that could not be read.
//
// Save runs its own store.Update, so it must not be called from inside an
// Update callback (that lock is not re-entrant).
func Save(st *store.Store, r Rules) error { return save(st, r, nil) }

// save is Save with a seam for tests: afterWrite, when set, is called after
// each write with the number of writes so far, and an error aborts the save.
func save(st *store.Store, r Rules, afterWrite func(n int) error) error {
	if !validPct(r.MaxMemoryPct) {
		return ErrBadMemoryPct
	}
	paused := ""
	if !r.PausedUntil.IsZero() {
		paused = r.PausedUntil.UTC().Format(time.RFC3339Nano)
	}
	return st.Update(func(tx *store.Tx) error {
		for i, kv := range [][2]string{
			{keyShare, strconv.FormatBool(r.Share)},
			{keyIdle, strconv.FormatBool(r.OnlyIdle)},
			{keyBattery, strconv.FormatBool(r.NotOnBattery)},
			{keyMemory, strconv.Itoa(r.MaxMemoryPct)},
			{keyPausedTo, paused},
			{keyAwake, strconv.FormatBool(r.StayAwake)},
			{keyCombine, strconv.FormatBool(r.Combine)},
			{keyAutoWake, strconv.FormatBool(r.AutoWake)},
		} {
			if err := tx.SetSetting(kv[0], kv[1]); err != nil {
				return err
			}
			if afterWrite != nil {
				if err := afterWrite(i + 1); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// SaveChoice saves the rules the person at this computer chose, only
// those set in c, and the pause, together or not at all. The rules c
// leaves out stay as they were: never chosen, they keep following the
// source.s suggestion or the default. A memory cap outside
// MemoryChoices returns ErrBadMemoryPct and stores nothing. Like Save, it
// clears a pause that could not be read, and must not be called from
// inside an Update callback.
func SaveChoice(st *store.Store, c Set, pausedUntil time.Time) error {
	if c.MaxMemoryPct != nil && !validPct(*c.MaxMemoryPct) {
		return ErrBadMemoryPct
	}
	var kvs [][2]string
	for _, b := range []struct {
		key string
		v   *bool
	}{{keyShare, c.Share}, {keyIdle, c.OnlyIdle}, {keyBattery, c.NotOnBattery}, {keyAwake, c.StayAwake}, {keyCombine, c.Combine}, {keyAutoWake, c.AutoWake}} {
		if b.v != nil {
			kvs = append(kvs, [2]string{b.key, strconv.FormatBool(*b.v)})
		}
	}
	if c.MaxMemoryPct != nil {
		kvs = append(kvs, [2]string{keyMemory, strconv.Itoa(*c.MaxMemoryPct)})
	}
	paused := ""
	if !pausedUntil.IsZero() {
		paused = pausedUntil.UTC().Format(time.RFC3339Nano)
	}
	kvs = append(kvs, [2]string{keyPausedTo, paused})
	return st.Update(func(tx *store.Tx) error {
		for _, kv := range kvs {
			if err := tx.SetSetting(kv[0], kv[1]); err != nil {
				return err
			}
		}
		return nil
	})
}

// Why says why this computer is not taking work. It is a code, not copy.
type Why string

const (
	WhyNone    Why = ""
	WhyOff     Why = "off"
	WhyPaused  Why = "paused"
	WhyInUse   Why = "in_use"
	WhyBattery Why = "on_battery"
	// WhyNotRead: the saved rules could not be read yet (just started, or
	// the settings are busy), so this computer is not taking work. Not
	// paused: the person did not ask for it.
	WhyNotRead Why = "rules_not_read"
)

// Evaluate gives the verdict, checking off, paused, in use, then battery.
// Unknown idle time counts as in use.
func Evaluate(r Rules, rd presence.Reading, now time.Time) (ok bool, why Why) {
	if !r.Share {
		return false, WhyOff
	}
	if r.pauseUnreadable || now.Before(r.PausedUntil) {
		return false, WhyPaused
	}
	if r.OnlyIdle && (!rd.IdleKnown || rd.Idle < IdleAfter || rd.FullScreen) {
		return false, WhyInUse
	}
	if r.NotOnBattery && rd.OnBattery {
		return false, WhyBattery
	}
	return true, WhyNone
}

// Watcher keeps the current verdict, re-checking this computer every so
// often.
type Watcher struct {
	load func(hasBattery bool) (Rules, error)
	// source, when set (SetSource), is what the source says; read
	// under mu.
	source Source
	rd     presence.Reader
	every  time.Duration

	mu     sync.Mutex
	rules  Rules
	loaded bool // false until the saved rules have been read once
	// gen counts the loads begun (Reload) and rules applied (Set): a
	// load commits only if nothing began or was applied after it, so an
	// older read never replaces newer rules.
	gen   uint64
	dirty bool // the last Reload failed: tick retries the load until it works
	subs  []func()
	ok    bool
	why   Why
	last  presence.Reading // the latest reading (Reading)

	// notified is the last verdict onChange has been told about, so a
	// Reload that changes the verdict is still announced on the next tick.
	notOK  bool
	notWhy Why

	// quiet, while it returns true, slows the readings to quietEvery
	// (SetQuiet). lastRead is when presence was last read.
	quiet      func() bool
	quietEvery time.Duration
	lastRead   time.Time
}

// SetQuiet slows the readings while quiet returns true (no other computer
// could ask this one for work): presence is then read every quietEvery
// instead of every interval, and at the usual interval again as soon as
// quiet returns false. Call it before Run.
func (w *Watcher) SetQuiet(quiet func() bool, quietEvery time.Duration) {
	w.mu.Lock()
	w.quiet, w.quietEvery = quiet, quietEvery
	w.mu.Unlock()
}

// resting reports whether this tick may be skipped: quiet, and read
// within quietEvery.
func (w *Watcher) resting() bool {
	w.mu.Lock()
	quiet, every, last := w.quiet, w.quietEvery, w.lastRead
	w.mu.Unlock()
	return quiet != nil && time.Since(last) < every && quiet()
}

// NewWatcher loads the rules and takes a first reading. If the saved rules
// cannot be read, it starts not sharing and tries again on each check.
func NewWatcher(st *store.Store, rd presence.Reader, every time.Duration) *Watcher {
	var w *Watcher
	w = newWatcher(func(hasBattery bool) (Rules, error) {
		var src Source
		if w != nil {
			w.mu.Lock()
			src = w.source
			w.mu.Unlock()
		}
		if src == nil {
			return Load(st, hasBattery)
		}
		suggested, set := src()
		r, _, err := LoadFrom(st, hasBattery, suggested, set)
		return r, err
	}, rd, every)
	return w
}

// SetSource makes the rules follow a source (LoadFrom),
// and reloads them at once. Call Reload again whenever what s says may
// have changed. It only matters for a Watcher made by NewWatcher.
func (w *Watcher) SetSource(s Source) {
	w.mu.Lock()
	w.source = s
	w.mu.Unlock()
	w.Reload()
}

func newWatcher(load func(bool) (Rules, error), rd presence.Reader, every time.Duration) *Watcher {
	if every <= 0 {
		every = defaultEvery
	}
	w := &Watcher{load: load, rd: rd, every: every}
	w.Reload()
	w.notOK, w.notWhy = w.ok, w.why
	return w
}

// Now returns the latest verdict. It does no reading itself.
func (w *Watcher) Now() (ok bool, why Why) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.ok, w.why
}

// Rules returns the rules in use, and false when none have been read yet.
func (w *Watcher) Rules() (Rules, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.rules, w.loaded
}

// Reload re-reads the saved rules and updates the verdict at once. Call it
// after the rules are saved. If they cannot be read, the rules in use stay,
// or, when none were ever read, the computer is not sharing.
func (w *Watcher) Reload() {
	w.mu.Lock()
	w.gen++
	gen := w.gen
	w.mu.Unlock()
	reading := w.rd.Read()
	r, err := w.load(reading.HasBattery)
	w.mu.Lock()
	defer w.mu.Unlock()
	w.lastRead = time.Now()
	if gen != w.gen {
		return // a newer load or Set has the last word
	}
	if err == nil {
		w.rules, w.loaded, w.dirty = r, true, false
	} else {
		w.dirty = true
	}
	w.verdict(reading)
}

// Set applies r as the rules in use and updates the verdict at once, the
// same as a successful Reload. Call it with the rules just saved, so a
// failed re-read cannot leave the old rules in force.
func (w *Watcher) Set(r Rules) {
	reading := w.rd.Read()
	r.pauseUnreadable = false // saving rules writes a readable pause time
	w.mu.Lock()
	defer w.mu.Unlock()
	w.gen++
	w.lastRead = time.Now()
	w.rules, w.loaded, w.dirty = r, true, false
	w.verdict(reading)
}

// OnChange adds a function Run calls, besides its own, whenever the verdict
// changes. Call it before Run.
func (w *Watcher) OnChange(f func()) {
	w.mu.Lock()
	w.subs = append(w.subs, f)
	w.mu.Unlock()
}

// Reading returns the latest presence reading, without reading again.
func (w *Watcher) Reading() presence.Reading {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.last
}

// verdict sets ok and why; the caller holds mu.
func (w *Watcher) verdict(reading presence.Reading) {
	w.last = reading
	if !w.loaded {
		w.ok, w.why = false, WhyNotRead
		return
	}
	w.ok, w.why = Evaluate(w.rules, reading, time.Now())
}

// tick re-evaluates (retrying the load if it never succeeded) and reports
// whether the verdict changed since onChange was last told.
func (w *Watcher) tick() bool {
	reading := w.rd.Read()
	w.mu.Lock()
	retry := !w.loaded || w.dirty
	gen := w.gen
	w.mu.Unlock()
	var r Rules
	var err error
	if retry {
		r, err = w.load(reading.HasBattery)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.lastRead = time.Now()
	if retry && gen == w.gen && (!w.loaded || w.dirty) && err == nil {
		w.rules, w.loaded, w.dirty = r, true, false
	}
	w.verdict(reading)
	changed := w.ok != w.notOK || w.why != w.notWhy
	w.notOK, w.notWhy = w.ok, w.why
	return changed
}

// Run re-evaluates every interval until ctx ends, calling onChange only when
// the verdict changes.
func (w *Watcher) Run(ctx context.Context, onChange func()) {
	t := time.NewTicker(w.every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if w.resting() {
				continue
			}
			if w.tick() {
				if onChange != nil {
					onChange()
				}
				w.mu.Lock()
				subs := append([]func(){}, w.subs...)
				w.mu.Unlock()
				for _, f := range subs {
					f()
				}
			}
		}
	}
}
