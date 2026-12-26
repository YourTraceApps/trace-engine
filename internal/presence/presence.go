// Package presence reads, on each system, whether someone is using this
// computer (time since the last keyboard or pointer input, and whether a
// full-screen app is in front) and whether it runs on battery.
//
// Readings are cheap and bounded: every call returns within about a second.
// When a system cannot say how long it has been idle, IdleKnown is false and
// callers treat the computer as in use.
package presence

import (
	"sync"
	"time"
)

// Reading is one look at this computer.
type Reading struct {
	// Idle is the time since the last keyboard or pointer input. Zero when
	// IdleKnown is false.
	Idle time.Duration
	// IdleKnown is false when the system could not say; treat as in use.
	IdleKnown bool
	// FullScreen is true when a full-screen app (a video, a game, a
	// presentation) is in front. When the check could not finish (it timed
	// out or was killed), the state is unknown and reads true, so the
	// computer is treated as in use. Where the system can't tell at all (on
	// Linux: no systemd-inhibit, or it exits with an error status) it reads
	// false and idle alone decides.
	FullScreen bool
	// OnBattery is true when the computer is running from its battery.
	OnBattery bool
	// HasBattery is true when the computer has its own battery, which is how
	// a laptop is told from a desktop.
	HasBattery bool
}

// Reader gives a Reading of a computer.
type Reader interface {
	Read() Reading
}

// System returns the Reader for this computer.
func System() Reader { return systemReader{} }

// Fake is a Reader for tests: Read returns R, which Set changes.
type Fake struct {
	mu sync.Mutex
	R  Reading
}

// Read returns the current fake Reading.
func (f *Fake) Read() Reading {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.R
}

// Set changes what Read returns.
func (f *Fake) Set(r Reading) {
	f.mu.Lock()
	f.R = r
	f.mu.Unlock()
}
