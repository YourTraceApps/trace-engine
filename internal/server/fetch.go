package server

import (
	"context"
	"errors"
	"math"
	"strings"
	"time"

	"aigate/internal/ollama"
	"aigate/internal/pool"
)

// DiskMarginGB is the free disk space, in GB, left over after a background
// download, so it never fills the disk.
const DiskMarginGB = 10

// fetchEvery is how often the fetcher looks for a model in use to download.
// It also looks at once when the pool's shared state changes. Read once per
// New.
var fetchEvery = 30 * time.Second

// fetchWatch is how often a running background download checks it is still
// allowed: the rules still allow work, and it is still the model in use.
const fetchWatch = 250 * time.Millisecond

// shouldFetch reports whether this computer should download the pool's
// model in use in the background: it is not installed here, some member
// reports its size, it fits in the memory this computer's owner lets the
// others use, the disk has room for it plus DiskMarginGB, the rules allow
// work now (sharing), and no download of the person's own is running.
func shouldFetch(model string, size int64, installed bool, allowedGB, freeDiskGB float64, sharing bool, busy bool) bool {
	return model != "" && !installed && size > 0 &&
		pool.Fits(size, allowedGB) &&
		freeDiskGB >= float64(size)/1e9+DiskMarginGB &&
		sharing && !busy
}

// fetchResult is how a background download ended.
type fetchResult struct {
	model string
	err   error
}

// fetcher downloads the pool's model in use in the background on a member
// that can take it, one at a time, through downloads' background
// slot, which any download of the person's own pre-empts.
type fetcher struct {
	cfg   Config
	rt    *router
	dl    *downloads
	every time.Duration
	wake  chan struct{}
	done  chan fetchResult

	// hostWants, if set, is the model this computer is to run with
	// others as host: downloaded whether or not it fits here.
	hostWants func() string

	// Only Run's goroutine touches these.
	running     string          // the model being downloaded, or ""
	unfetchable map[string]bool // models no library has, for this run
}

func newFetcher(cfg Config, rt *router) *fetcher {
	return &fetcher{cfg: cfg, rt: rt, dl: cfg.dl, every: fetchEvery,
		wake: make(chan struct{}, 1), done: make(chan fetchResult, 1), unfetchable: map[string]bool{}}
}

// nudge asks for a check now. It never waits.
func (f *fetcher) nudge() {
	select {
	case f.wake <- struct{}{}:
	default:
	}
}

// Run checks every fetchEvery, and at once when nudged, until ctx ends. A
// background download it started stops when ctx ends.
func (f *fetcher) Run(ctx context.Context) {
	t := time.NewTicker(f.every)
	defer t.Stop()
	watch := time.NewTicker(fetchWatch)
	defer watch.Stop()
	defer f.dl.stopBackground()
	f.check(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			f.check(ctx)
		case <-f.wake:
			f.check(ctx)
		case <-watch.C:
			if f.running != "" && !f.stillWanted(f.running) {
				// The partial download stays with Ollama and resumes
				// next time.
				f.dl.stopBackground()
			}
		case r := <-f.done:
			if r.model == f.running {
				f.running = ""
			}
			if notInLibrary(r.err) {
				f.unfetchable[r.model] = true
			}
		}
	}
}

// stillWanted reports whether a running background download of model may
// go on: the rules still allow work, the model still fits the memory cap
// as it is now, this computer is still in a pool and model is still the
// model in use.
func (f *fetcher) stillWanted(model string) bool {
	if w := f.rt.rules; w != nil {
		if ok, _ := w.Now(); !ok {
			return false
		}
		if r, loaded := w.Rules(); loaded && !f.forHost(model) {
			if size := reportedSize(f.cfg.Pool.Live(), model); size > 0 &&
				!pool.Fits(size, pool.AllowedOfGB(f.rt.memGB(), r.MaxMemoryPct)) {
				return false
			}
		}
	}
	return inPool(f.cfg.Store) && ModelInUse(f.cfg.Store, f.cfg.Pool) == model
}

// check starts a background download of the model in use if every
// condition holds.
func (f *fetcher) check(ctx context.Context) {
	if f.running != "" || ctx.Err() != nil {
		return
	}
	live := f.cfg.Pool.Live()
	if len(live) == 0 {
		return // not in a pool
	}
	model := ModelInUse(f.cfg.Store, f.cfg.Pool)
	if !validModel(model) || f.unfetchable[model] {
		return
	}
	self := f.rt.status(ctx)
	size := reportedSize(live, model)
	allowed := self.AllowedGB
	if f.forHost(model) {
		allowed = math.Inf(1) // the host holds the file; the memory is shared
	}
	if !shouldFetch(model, size, hasModel(self, model), allowed, self.FreeDiskGB, self.Sharing, f.dl.personBusy()) {
		return
	}
	started := f.dl.startBackground(f.cfg, model, func(err error) {
		select {
		case f.done <- fetchResult{model: model, err: err}:
		case <-ctx.Done():
		}
	})
	if started {
		f.running = model
	}
}

// forHost reports whether model is the one this computer is to host.
func (f *fetcher) forHost(model string) bool {
	return f.hostWants != nil && model != "" && f.hostWants() == model
}

// reportedSize is the largest size any member heard from lately reports for
// model, or 0.
func reportedSize(live []pool.MemberStatus, model string) int64 {
	var size int64
	for _, ms := range live {
		if ms.Away {
			continue
		}
		for _, m := range ms.Status.Models {
			if validModel(m.Name) && m.Name == model && m.SizeBytes > size {
				size = m.SizeBytes
			}
		}
	}
	return size
}

// notInLibrary reports whether a pull failed because Ollama's library does
// not have the model (one a member made from a file of its own).
func notInLibrary(err error) bool {
	var se *ollama.StatusError
	if !errors.As(err, &se) {
		return false
	}
	b := strings.ToLower(se.Body)
	return strings.Contains(b, "not found") || strings.Contains(b, "does not exist")
}
