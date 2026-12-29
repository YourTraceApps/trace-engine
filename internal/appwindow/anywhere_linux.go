package appwindow

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jezek/xgb/xproto"
)

const symInsert = 0xff63

// useAnywhere is for an app that types into other apps, as dictation does.
// It pastes with Shift and Insert. No window here is meant to have that, so
// it is caught, and the text goes to the app in front on the person's own
// computer. The keys a person sends never include Insert.
func (s *screen) useAnywhere() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.anywhere {
		return
	}
	code, _, ok := s.kb.find(symInsert)
	if !ok {
		return
	}
	s.anywhere = true
	xproto.GrabKey(s.x, false, s.root, xproto.ModMaskAny, code, xproto.GrabModeAsync, xproto.GrabModeAsync)
}

// keep holds on to what the app copied. It is sent on as copied only if it
// turns out not to be on its way into another app.
func (s *screen) keep(t string) {
	s.copied, s.copiedAt = t, time.Now()
	at := s.copiedAt
	time.AfterFunc(pasteWait, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.l != nil && s.copiedAt.Equal(at) && at.Sub(s.pastedAt) > pasteWait {
			go s.l.SendValue("copied", t)
		}
	})
}

// pasteWait covers an app copying its text, pasting it, and putting back
// what was copied before.
const pasteWait = 1500 * time.Millisecond

func (s *screen) pasted() {
	// Held down, the key repeats.
	if s.l == nil || s.copied == "" || time.Since(s.copiedAt) > pasteWait {
		return
	}
	go s.l.SendValue("typed", s.copied)
	s.copied, s.pastedAt = "", time.Now()
}

// holds is how long the shortcut is down before letting go ends what it
// began. Less is a tap, and the next tap ends it.
const holds = 400 * time.Millisecond

// talk is the person's own shortcut going down or up. The app is told by a
// signal, so whatever shortcut is set in the app there makes no difference.
// One still starting is told once it is ready.
func (s *screen) talk(down bool) {
	s.talking.Lock()
	defer s.talking.Unlock()
	if !down {
		if s.began && time.Since(s.beganAt) >= holds {
			s.toggle(0)
		}
		s.began = false
		return
	}
	s.mu.Lock()
	on := s.records
	s.mu.Unlock()
	s.began, s.beganAt = !on, time.Now()
	s.toggle(20 * time.Second)
}

func (s *screen) toggle(wait time.Duration) {
	for end := time.Now().Add(wait); ; time.Sleep(200 * time.Millisecond) {
		if pid := listening(s.cmd.Process.Pid); pid != 0 {
			_ = syscall.Kill(pid, syscall.SIGUSR2)
			return
		}
		select {
		case <-s.done:
			return
		default:
		}
		if time.Now().After(end) {
			return
		}
	}
}

// dictation are the programs that start and stop listening on SIGUSR2.
var dictation = map[string]bool{"handy": true}

// listening finds the one among those that root started, or 0. A program
// that isn't ready for the signal would be ended by it, so it is checked.
func listening(root int) int {
	parent, found := map[int]int{}, []int{}
	dirs, _ := filepath.Glob("/proc/[0-9]*")
	for _, d := range dirs {
		pid, _ := strconv.Atoi(filepath.Base(d))
		b, err := os.ReadFile(d + "/status")
		if err != nil {
			continue
		}
		f := map[string]string{}
		for l := range strings.Lines(string(b)) {
			k, v, _ := strings.Cut(l, ":")
			f[k] = strings.TrimSpace(v)
		}
		parent[pid], _ = strconv.Atoi(f["PPid"])
		caught, _ := strconv.ParseUint(f["SigCgt"], 16, 64)
		if !dictation[f["Name"]] || caught&(1<<(uint(syscall.SIGUSR2)-1)) == 0 {
			continue
		}
		if args, _ := os.ReadFile(d + "/cmdline"); strings.Contains(string(args), "--transcribe-worker") {
			continue
		}
		found = append(found, pid)
	}
	for _, pid := range found {
		for at, n := pid, 0; at > 1 && n < 50; at, n = parent[at], n+1 {
			if at == root {
				return pid
			}
		}
	}
	return 0
}
