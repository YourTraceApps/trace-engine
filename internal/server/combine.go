package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"

	"aigate/internal/apierr"
	"aigate/internal/llamacpp"
	"aigate/internal/models"
	"aigate/internal/pool"
	"aigate/internal/store"
)

// Running a model on several computers together. Every member
// computes the same plan from live status; the computer the plan names as
// host runs the model server with one entry per helper, each the loopback
// end of a pool tunnel to that helper's worker, and announces itself in its
// status. Helpers start their worker only when a host names them. Routers
// send the model's questions to a host that says it is ready.

// WorkerGrace is the longest a helper whose owner's rules stop allowing
// work keeps helping with the answer in progress (G3).
var WorkerGrace = 2 * time.Minute

var (
	// combineEvery is how often the combiner looks, besides each change
	// to the pool's shared state or this computer's rules.
	combineEvery = 5 * time.Second
	// combinePoll is how often it looks while starting or draining.
	combinePoll = 250 * time.Millisecond
	// loadTimeout bounds the model server's load, from its start until
	// /health answers 200.
	loadTimeout = 10 * time.Minute
)

const (
	// workerWait is how long the host waits for its helpers to answer
	// before it plans without the ones that do not.
	workerWait = time.Minute
	// excludeFor is how long the host leaves out a helper that stopped
	// answering while its status still looked fine.
	excludeFor = 5 * time.Minute
	// probeTimeout bounds one check that a helper answers.
	probeTimeout = 2 * time.Second
	// togetherName is how the Computers tab names the computers that
	// answered together.
	togetherName = "Your computers together"
)

// changedPlans ends a combined answer when the host stops for a reason
// that is no helper's doing: the model in use changed, another computer
// hosts it now, or it fits one computer.
const changedPlans = "Your computers changed plans. Ask again."

// couldNotAnswer replaces the model server's own error replies, which may
// name the runtime.
const couldNotAnswer = "Your computers couldn't answer that. Ask again."

// gettingReady is the reply while no combined model server can take a
// question.
const gettingReady = "Your computers are getting ready. Ask again in a moment."

// Backoff after a helper does not answer or a tunnel cannot be opened.
const (
	backoffFirst = 5 * time.Second
	backoffMax   = 2 * time.Minute
)

// probeBackoff is the first wait; tests shorten it.
var probeBackoff = backoffFirst

// nextBackoff doubles d, from first up to backoffMax.
func nextBackoff(d, first time.Duration) time.Duration {
	if d <= 0 {
		return first
	}
	return min(2*d, backoffMax)
}

// A model server that stops after it was ready is started again after the
// backoff; only maxCrashes such stops within crashWindow mark the model
// as not to be run together for this run.
const (
	maxCrashes  = 3
	crashWindow = 30 * time.Minute
)

// fitsLooks is how many looks in a row the model in use must fit one
// computer before the host acts on it, so a status that flickers does not
// stop the model.
const fitsLooks = 3

// stoppedHelping is the error a combined answer ends with when a helper
// leaves part way.
func stoppedHelping(name string) string {
	return name + " stopped helping with this answer. Ask again."
}

// Runner runs the programs of a combined model on this computer. The real
// one uses llama.cpp (NewLlamaRunner); tests use a fake.
type Runner interface {
	// StartWorker starts this computer's worker on loopback port. Starting
	// it while it runs does nothing.
	StartWorker(port int) error
	StopWorker()
	// StartServer starts the model server and returns its loopback port.
	StartServer(o llamacpp.ServerOpts) (port int, err error)
	StopServer()
	// Healthy reports whether the model server answers /health with 200.
	Healthy() bool
	// Exited reports whether the model server is not running.
	Exited() bool
	// Key is the model server's API key for this run.
	Key() string
}

// CombineOptions turns on running a model together with other computers.
type CombineOptions struct {
	Runner Runner
	// ModelFile is the model file Ollama downloaded for a model;
	// llamacpp.OllamaBlob in models.ModelsDir() if nil.
	ModelFile func(name string) (string, error)
	// HasGPU reports whether the model server has a graphics card here;
	// the status's GPU if nil.
	HasGPU func() bool
	// StateDir holds the worker's cache of model parts. Empty: the cache
	// is not trimmed.
	StateDir string
}

// The host's phases.
const (
	phaseWaiting = iota // announced; waiting for every helper to answer
	phaseLoading        // the model server is loading
	phaseReady
)

type hostState struct {
	plan        pool.Plan
	file        string
	phase       int
	since       time.Time // announced
	serverAt    time.Time // the model server started
	stops       []func()  // the tunnels
	localWorker bool      // this computer's own share runs in a worker
	draining    bool
	drainSince  time.Time
	drainWho    pool.Part
	unhealthy   int // looks in a row at which /health did not answer 200
	fitsOne     int // looks in a row at which the model fit one computer
}

// unhealthyLooks is how many looks in a row /health may fail while the
// model server runs before the host acts: one slow answer under load is
// not a failure.
const unhealthyLooks = 3

type workerState struct {
	host       string
	draining   bool
	drainSince time.Time
	hostAt     time.Time // the host's status time when the drain began
}

// combiner runs this computer's part in combined models.
type combiner struct {
	cfg       Config
	node      *pool.Node
	run       Runner
	rt        *router
	modelFile func(string) (string, error)
	gpu       func() bool
	wake      chan struct{}
	fetchNow  func() // asks the fetcher to look now; nil: none
	client    *http.Client
	// Read once from the package's settings.
	every, poll, load, grace, heartbeat time.Duration

	tickMu sync.Mutex // one Tick at a time; Tick's own state below
	model  string
	bad    map[string]bool      // models that failed to load, for this run
	left   map[string]time.Time // helpers left out of plans until then
	port   int                  // the worker's loopback port, chosen once
	// After a helper did not answer or a tunnel could not be opened, the
	// host tries again no sooner than retryAt; backoff doubles each time.
	retryAt     time.Time
	backoff     time.Duration
	backoffBase time.Duration
	crashes     []time.Time // the model server stopping after it was ready
	host        *hostState
	worker      *workerState

	mu      sync.Mutex // the state requests and the status read
	hosting *pool.Hosting
	srvPort int
	key     string
	gen     int            // model servers started, for naming who ended one
	endedBy map[int]string // model server -> the message its answers end with
	parts   []pool.Part    // the current helpers
	needs   string         // the model in use, when it needs combining
	fetch   string         // the model the host needs on disk
	busy    atomic.Int64   // combined answers in progress here
	helping atomic.Bool    // this computer helps another host
}

func newCombiner(cfg Config, n *pool.Node, run Runner) *combiner {
	c := &combiner{cfg: cfg, node: n, run: run, wake: make(chan struct{}, 1),
		bad: map[string]bool{}, left: map[string]time.Time{}, endedBy: map[int]string{},
		client: &http.Client{Transport: &http.Transport{DisableCompression: true, Proxy: nil}},
		every:  combineEvery, poll: combinePoll, load: loadTimeout, grace: WorkerGrace, heartbeat: pool.HeartbeatEvery, backoffBase: probeBackoff}
	if o := cfg.Combine; o != nil {
		c.modelFile, c.gpu = o.ModelFile, o.HasGPU
	}
	if c.modelFile == nil {
		c.modelFile = func(name string) (string, error) { return llamacpp.OllamaBlob(models.ModelsDir(), name) }
	}
	if c.gpu == nil {
		c.gpu = hasGPU
	}
	return c
}

// nudge asks for a Tick now. It never waits.
func (c *combiner) nudge() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// Run ticks every combineEvery (combinePoll while starting or draining)
// and when nudged, until ctx ends; then everything it started stops.
func (c *combiner) Run(ctx context.Context) {
	defer c.stopAll()
	for {
		c.Tick(ctx)
		wait := c.every
		if c.busyPhase() {
			wait = c.poll
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-c.wake:
			t.Stop()
		case <-t.C:
		}
	}
}

func (c *combiner) busyPhase() bool {
	c.tickMu.Lock()
	defer c.tickMu.Unlock()
	return (c.host != nil && (c.host.phase != phaseReady || c.host.draining)) ||
		(c.worker != nil && c.worker.draining)
}

func (c *combiner) stopAll() {
	c.tickMu.Lock()
	defer c.tickMu.Unlock()
	c.stopHosting(pool.Part{})
	c.stopWorker(0)
}

// Tick looks at the pool and does this computer's part: host, helper or
// neither.
func (c *combiner) Tick(ctx context.Context) {
	c.tickMu.Lock()
	defer c.tickMu.Unlock()
	if ctx.Err() != nil {
		return
	}
	if model := ModelInUse(c.cfg.Store, c.node); model != c.model {
		c.useModel(model)
	}
	model := c.model
	live := c.node.Live()
	if len(live) == 0 || !validModel(model) {
		c.setNeeds("")
		c.setFetch("")
		c.stopHosting(pool.Part{})
		c.stopWorker(0)
		return
	}
	self := c.rt.status(ctx)
	self.ID, self.Name = c.node.Self()
	size := modelSize(model, self, live)
	needs := size > 0 && pool.NeedsCombining(size, self, live)
	if needs {
		c.setNeeds(model)
	} else {
		c.setNeeds("")
	}
	c.hostTick(ctx, model, size, needs, self, live)
	c.workerTick(model, size, self, live)
}

// useModel starts on a new model in use: it is tried afresh, with no
// helpers left out, no crashes counted and no wait from the last one's
// backoff.
func (c *combiner) useModel(model string) {
	c.model, c.bad, c.left = model, map[string]bool{}, map[string]time.Time{}
	c.crashes, c.retryAt, c.backoff = nil, time.Time{}, 0
}

// --- Helping ---

// workerTick runs the worker while a live host names this computer: for
// that host only, and only while this computer's rules allow work. When
// they stop allowing it, the worker keeps its tunnels while the host is
// busy, for at most WorkerGrace, then stops.
func (c *combiner) workerTick(model string, size int64, self pool.Status, live []pool.MemberStatus) {
	var hostID string
	var hostBusy int
	var hostAt time.Time
	if c.host == nil {
		for _, m := range live {
			h := m.Status.Hosting
			if m.Away || h == nil || h.Model != model || !slices.Contains(h.Workers, self.ID) {
				continue
			}
			if hostID == "" || m.Member.ID < hostID {
				hostID, hostBusy, hostAt = m.Member.ID, h.Busy, m.Status.At
			}
		}
	}
	if hostID == "" {
		c.stopWorker(size)
		return
	}
	// Another computer naming this one is not enough: its owner must have
	// said it may combine (CanCombine).
	if !self.Sharing || !self.CanCombine {
		w := c.worker
		if w == nil {
			return // never start while the rules forbid work
		}
		if !w.draining {
			w.draining, w.drainSince, w.hostAt = true, time.Now(), hostAt
		}
		// The host's Busy is up to a heartbeat old: until a status it sent
		// since has arrived (or a heartbeat's time has passed), an answer
		// may have just started, so the worker keeps helping.
		fresh := !hostAt.Equal(w.hostAt) || time.Since(w.drainSince) >= c.heartbeat
		if (hostBusy > 0 || !fresh) && time.Since(w.drainSince) < c.grace {
			return
		}
		c.stopWorker(size)
		return
	}
	if w := c.worker; w != nil {
		w.draining = false
		if w.host == hostID {
			return
		}
		// Another host now: the old one's tunnels end.
		c.node.SetWorker(0, nil)
	} else {
		port, err := c.workerPort()
		if err != nil {
			c.logf("combining: no port for helping", "err", err.Error())
			return
		}
		if size > 0 && c.cacheDir() != "" {
			llamacpp.TrimCache(c.cacheDir(), llamacpp.CacheCap(size))
		}
		if err := c.run.StartWorker(port); err != nil {
			c.logf("combining: could not start helping", "err", err.Error())
			return
		}
	}
	c.worker = &workerState{host: hostID}
	c.helping.Store(true)
	host := hostID
	c.node.SetWorker(c.port, func(id string) bool { return id == host })
}

// stopWorker stops helping, if this computer was.
func (c *combiner) stopWorker(size int64) {
	if c.worker == nil {
		return
	}
	c.worker = nil
	c.helping.Store(false)
	c.node.SetWorker(0, nil)
	c.run.StopWorker()
	if size > 0 && c.cacheDir() != "" {
		llamacpp.TrimCache(c.cacheDir(), llamacpp.CacheCap(size))
	}
}

func (c *combiner) cacheDir() string {
	if c.cfg.Combine == nil || c.cfg.Combine.StateDir == "" {
		return ""
	}
	return llamacpp.CacheDir(c.cfg.Combine.StateDir)
}

// workerPort is this computer's worker port: a free loopback port, chosen
// once per run.
func (c *combiner) workerPort() (int, error) {
	if c.port != 0 {
		return c.port, nil
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	c.port = ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	return c.port, nil
}

// --- Hosting ---

// hostTick hosts the model while this computer is the plan's host.
func (c *combiner) hostTick(ctx context.Context, model string, size int64, needs bool, self pool.Status, live []pool.MemberStatus) {
	now := time.Now()
	for id, until := range c.left {
		if now.After(until) {
			delete(c.left, id)
		}
	}
	plan, ok := c.plan(model, size, self, live)
	want := needs && ok && plan.Host == self.ID && !c.bad[model]
	if h := c.host; h != nil {
		// Helpers first: a plan without them would stop the server without
		// saying who left, or cut a drain short.
		gone, draining := c.helpersNow(h, live)
		switch {
		case gone.ID != "":
			c.stopHosting(gone)
		case draining.ID != "":
			c.drainStart(h, draining)
			if c.busy.Load() > 0 && now.Sub(h.drainSince) < c.grace {
				return
			}
			who := pool.Part{}
			if c.busy.Load() > 0 {
				who = h.drainWho
			}
			c.stopHosting(who)
		case h.plan.Model != model:
			// The model in use changed: the old one's answers end now.
			c.stopHosting(pool.Part{})
		case !needs && h.fitsOne+1 < fitsLooks:
			// It fits one computer, as of this look: acted on only when
			// that holds for a few looks.
			h.fitsOne++
		case !want:
			// Another host won, the model fits one computer now, or this
			// computer's own rules stopped allowing work: the answers in
			// progress finish first, within the grace.
			if h.phase == phaseReady && c.busy.Load() > 0 &&
				now.Sub(c.drainStart(h, pool.Part{})) < c.grace {
				return
			}
			c.stopHosting(pool.Part{})
		default:
			// Whatever caused a drain has passed within the grace: new
			// questions may come again.
			h.fitsOne = 0
			c.drainEnd(h)
		}
		if c.host == nil {
			plan, ok = c.plan(model, size, self, c.node.Live())
			want = needs && ok && plan.Host == self.ID && !c.bad[model]
		}
	}
	if h := c.host; h != nil {
		c.advance(ctx, h)
		if c.host != nil {
			return
		}
		// advance stopped it (a helper stopped answering, or the model
		// server stopped): plan again now, while this computer's own
		// status still names it the incumbent, so the host stays here if
		// it may rather than moving to a computer that would download the
		// model first.
		plan, ok = c.plan(model, size, self, c.node.Live())
		want = needs && ok && plan.Host == self.ID && !c.bad[model]
	}
	if !want {
		c.setFetch("")
		return
	}
	if !hasModel(self, model) {
		c.setFetch(model) // downloaded first, whether or not it fits here
		return
	}
	file, err := c.modelFile(model)
	if err != nil {
		c.logf("combining: model file not found", "model", model, "err", err.Error())
		c.setFetch(model)
		return
	}
	c.setFetch("")
	if now.Before(c.retryAt) {
		return
	}
	c.startHosting(ctx, plan, file)
}

// plan is PlanCombine without the helpers left out for now.
func (c *combiner) plan(model string, size int64, self pool.Status, live []pool.MemberStatus) (pool.Plan, bool) {
	if len(c.left) > 0 {
		var keep []pool.MemberStatus
		for _, m := range live {
			if _, out := c.left[m.Member.ID]; !out {
				keep = append(keep, m)
			}
		}
		live = keep
	}
	return pool.PlanCombine(model, size, self, live)
}

// helpersNow finds a helper of h's that has left (removed, away, unable
// to combine or left out) and one whose rules no longer allow work.
func (c *combiner) helpersNow(h *hostState, live []pool.MemberStatus) (gone, draining pool.Part) {
	for _, p := range h.plan.Parts[1:] {
		i := slices.IndexFunc(live, func(m pool.MemberStatus) bool { return m.Member.ID == p.ID })
		_, out := c.left[p.ID]
		switch {
		case i < 0 || live[i].Away || !live[i].Status.CanCombine || out:
			if gone.ID == "" {
				gone = p
			}
		case !live[i].Status.Sharing:
			if draining.ID == "" {
				draining = p
			}
		}
	}
	return gone, draining
}

// drainStart marks h draining because of who, announcing it so no new
// combined questions arrive, and returns when the drain began.
func (c *combiner) drainStart(h *hostState, who pool.Part) time.Time {
	if !h.draining {
		h.draining, h.drainSince, h.drainWho = true, time.Now(), who
		c.mu.Lock()
		if c.hosting != nil {
			c.hosting.Draining = true
		}
		c.mu.Unlock()
		c.node.Nudge()
	}
	return h.drainSince
}

// drainEnd calls off h's drain, announcing it.
func (c *combiner) drainEnd(h *hostState) {
	if !h.draining {
		return
	}
	h.draining, h.drainWho = false, pool.Part{}
	c.mu.Lock()
	if c.hosting != nil {
		c.hosting.Draining = false
	}
	c.mu.Unlock()
	c.node.Nudge()
}

// startHosting announces this computer as host of plan, so its helpers
// start, and moves on as far as it can now.
func (c *combiner) startHosting(ctx context.Context, plan pool.Plan, file string) {
	c.stopWorker(0) // a host does not also help
	h := &hostState{plan: plan, file: file, phase: phaseWaiting, since: time.Now()}
	if !c.gpu() {
		port, err := c.workerPort()
		if err == nil {
			err = c.run.StartWorker(port)
		}
		if err != nil {
			c.logf("combining: could not start this computer's share", "err", err.Error())
			c.bad[plan.Model] = true
			return
		}
		h.localWorker = true
	}
	c.host = h
	var ids []string
	for _, p := range plan.Parts[1:] {
		ids = append(ids, p.ID)
	}
	var shares []float64
	for _, p := range plan.Parts {
		shares = append(shares, p.Share)
	}
	var size int64
	if fi, err := os.Stat(file); err == nil {
		size = fi.Size()
	}
	c.mu.Lock()
	c.hosting = &pool.Hosting{Model: plan.Model, State: "starting", Workers: ids, SizeBytes: size, Shares: shares}
	c.parts = append([]pool.Part(nil), plan.Parts[1:]...)
	c.mu.Unlock()
	c.node.Nudge()
	c.advance(ctx, h)
}

// advance moves h on: start the model server once every helper answers,
// then wait for it to load.
func (c *combiner) advance(ctx context.Context, h *hostState) {
	switch h.phase {
	case phaseWaiting:
		if time.Now().Before(c.retryAt) {
			return
		}
		if len(c.unreachable(ctx, h.plan.Parts[1:], false)) > 0 || (h.localWorker && !dialable(c.port)) {
			c.failed()
			if time.Since(h.since) > workerWait {
				for _, p := range c.unreachable(ctx, h.plan.Parts[1:], false) {
					c.left[p.ID] = time.Now().Add(excludeFor)
				}
				c.stopHosting(pool.Part{})
			}
			return
		}
		var rpc []string
		var split []float64
		if h.localWorker {
			rpc = append(rpc, "127.0.0.1:"+strconv.Itoa(c.port))
		}
		for _, p := range h.plan.Parts {
			split = append(split, p.Share)
		}
		for _, p := range h.plan.Parts[1:] {
			m, ok := c.member(p.ID)
			if !ok {
				c.stopHosting(p)
				return
			}
			addr, stop, err := c.node.ServeTunnels(ctx, m)
			if err != nil {
				c.logf("combining: could not open a connection to a helper", "member", p.Name, "err", err.Error())
				c.failed()
				c.stopHosting(pool.Part{})
				return
			}
			h.stops = append(h.stops, stop)
			rpc = append(rpc, addr)
		}
		port, err := c.run.StartServer(llamacpp.ServerOpts{Model: h.file, RPC: rpc, Split: split, NoLocalDevice: h.localWorker})
		if err != nil {
			c.logf("combining: could not start the model server", "err", err.Error())
			c.bad[h.plan.Model] = true
			c.stopHosting(pool.Part{})
			return
		}
		c.backoff, c.retryAt = 0, time.Time{}
		h.phase, h.serverAt = phaseLoading, time.Now()
		c.mu.Lock()
		c.srvPort, c.key = port, c.run.Key()
		c.gen++
		c.mu.Unlock()
	case phaseLoading:
		switch {
		case c.run.Healthy():
			h.phase = phaseReady
			c.mu.Lock()
			if c.hosting != nil {
				c.hosting.State = "ready"
			}
			c.mu.Unlock()
			c.node.Nudge()
		case c.run.Exited() || time.Since(h.serverAt) > c.load:
			// Most likely a file only Ollama reads: not again this run.
			c.logf("combining: the model did not load", "model", h.plan.Model)
			c.bad[h.plan.Model] = true
			c.stopHosting(pool.Part{})
		}
	case phaseReady:
		if c.run.Healthy() {
			h.unhealthy = 0
			return
		}
		if h.unhealthy++; h.unhealthy < unhealthyLooks && !c.run.Exited() {
			return
		}
		if gone := c.unreachable(ctx, h.plan.Parts[1:], true); len(gone) > 0 {
			c.left[gone[0].ID] = time.Now().Add(excludeFor)
			c.stopHosting(gone[0])
			return
		}
		c.stopHosting(pool.Part{})
		// It was ready, so the file loads: started again after the
		// backoff, unless it keeps stopping.
		now := time.Now()
		c.crashes = slices.DeleteFunc(append(c.crashes, now), func(t time.Time) bool { return now.Sub(t) > crashWindow })
		c.logf("combining: the model server stopped", "model", h.plan.Model, "times", len(c.crashes))
		if len(c.crashes) >= maxCrashes {
			c.bad[h.plan.Model] = true
			return
		}
		c.failed()
	}
}

// failed puts off the next try at reaching the helpers.
func (c *combiner) failed() {
	c.backoff = nextBackoff(c.backoff, c.backoffBase)
	c.retryAt = time.Now().Add(c.backoff)
}

// stopHosting stops the model server and the tunnels and takes back the
// announcement. Answers still running end naming who, if set.
func (c *combiner) stopHosting(who pool.Part) {
	h := c.host
	if h == nil {
		return
	}
	c.host = nil
	c.mu.Lock()
	if who.ID != "" {
		c.endedBy[c.gen] = stoppedHelping(who.Name)
	} else {
		c.endedBy[c.gen] = changedPlans
	}
	for g := range c.endedBy {
		if g < c.gen-8 {
			delete(c.endedBy, g)
		}
	}
	c.hosting, c.srvPort, c.key, c.parts = nil, 0, "", nil
	c.mu.Unlock()
	if h.phase != phaseWaiting {
		c.run.StopServer()
	}
	for _, stop := range h.stops {
		stop()
	}
	if h.localWorker {
		c.run.StopWorker()
	}
	c.node.Nudge()
}

func (c *combiner) member(id string) (store.Member, bool) {
	ms, err := c.cfg.Store.Members()
	if err != nil {
		return store.Member{}, false
	}
	for _, m := range ms {
		if m.ID == id {
			return m, true
		}
	}
	return store.Member{}, false
}

// unreachable lists the helpers that do not answer now: gone from the
// pool, away, or (with probe, or for all when checking readiness) whose
// worker cannot be reached through a tunnel. Checked in parallel.
func (c *combiner) unreachable(ctx context.Context, parts []pool.Part, statusFirst bool) []pool.Part {
	var out []pool.Part
	if statusFirst {
		live := c.node.Live()
		for _, p := range parts {
			i := slices.IndexFunc(live, func(m pool.MemberStatus) bool { return m.Member.ID == p.ID })
			if i < 0 || live[i].Away || !live[i].Status.Sharing || !live[i].Status.CanCombine {
				out = append(out, p)
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	failed := make([]bool, len(parts))
	var wg sync.WaitGroup
	for i, p := range parts {
		m, ok := c.member(p.ID)
		if !ok {
			failed[i] = true
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			pctx, cancel := context.WithTimeout(ctx, probeTimeout)
			defer cancel()
			conn, err := c.node.OpenTunnel(pctx, m)
			if err != nil {
				failed[i] = true
				return
			}
			conn.Close()
		}()
	}
	wg.Wait()
	for i, p := range parts {
		if failed[i] {
			out = append(out, p)
		}
	}
	return out
}

func dialable(port int) bool {
	c, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(port), time.Second)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

// --- What requests and the status read ---

func (c *combiner) setNeeds(model string) {
	c.mu.Lock()
	c.needs = model
	c.mu.Unlock()
}

func (c *combiner) setFetch(model string) {
	c.mu.Lock()
	changed := c.fetch != model
	c.fetch = model
	c.mu.Unlock()
	if changed && model != "" && c.fetchNow != nil {
		c.fetchNow()
	}
}

// wantsFile is the model the host needs downloaded, or "".
func (c *combiner) wantsFile() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.fetch
}

// needsCombining reports whether model is the model in use and, as of the
// last look, fits no single computer.
func (c *combiner) needsCombining(model string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.needs != "" && c.needs == model
}

// hostingNow is the announcement for this computer's status, or nil.
func (c *combiner) hostingNow() *pool.Hosting {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.hosting == nil {
		return nil
	}
	h := *c.hosting
	h.Workers = append([]string(nil), c.hosting.Workers...)
	h.Busy = int(c.busy.Load())
	return &h
}

// splitView is one AI model running on several computers together, for the
// Computers page.
type splitView struct {
	Model string      `json:"model"`
	Ready bool        `json:"ready"`
	Busy  bool        `json:"busy"`
	Parts []splitPart `json:"parts"`
}

// splitPart is what one computer holds of it. GB is 0 when the computer
// running it is on an older version, which doesn't say.
type splitPart struct {
	ID string  `json:"id"` // "" for this computer
	GB float64 `json:"gb"`
}

// splitNow is the model running on this computer and others together, or
// nil: the one this computer runs, else one another computer runs.
func splitNow(selfID string, own *pool.Hosting, live []pool.MemberStatus) *splitView {
	host, h := selfID, own
	for _, m := range live {
		if h == nil && !m.Away && m.Status.Hosting != nil {
			host, h = m.Member.ID, m.Status.Hosting
		}
	}
	if h == nil || len(h.Workers) == 0 {
		return nil
	}
	v := &splitView{Model: h.Model, Ready: h.State == "ready", Busy: h.Busy > 0}
	for i, id := range append([]string{host}, h.Workers...) {
		p := splitPart{ID: id}
		if id == selfID {
			p.ID = ""
		}
		if len(h.Shares) == len(h.Workers)+1 {
			p.GB = h.Shares[i] * float64(h.SizeBytes) / 1e9
		}
		v.Parts = append(v.Parts, p)
	}
	return v
}

// serves reports whether this computer hosts model (ready or not).
func (c *combiner) serves(model string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hosting != nil && c.hosting.Model == model
}

// takesNew reports whether new questions for model may start here: it is
// hosted, ready and not draining.
func (c *combiner) takesNew(model string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hosting != nil && c.hosting.Model == model && c.hosting.State == "ready" && !c.hosting.Draining
}

// whoEnded is the message an answer from model server gen ends with when
// it breaks: the one recorded when the host stopped it, else naming the
// first helper that does not answer now, else the first helper.
func (c *combiner) whoEnded(ctx context.Context, gen int, parts []pool.Part) string {
	c.mu.Lock()
	msg, ok := c.endedBy[gen]
	c.mu.Unlock()
	if ok {
		return msg
	}
	if gone := c.unreachable(context.WithoutCancel(ctx), parts, true); len(gone) > 0 {
		return stoppedHelping(gone[0].Name)
	}
	if len(parts) > 0 {
		return stoppedHelping(parts[0].Name)
	}
	return changedPlans
}

// serve answers a chat request with the combined model's server. body is
// the request as prepared; usage is counted as for a member's answer.
func (c *combiner) serve(cfg Config, rt *router, w http.ResponseWriter, r *http.Request, body []byte, forwarded bool) {
	c.mu.Lock()
	ready := c.hosting != nil && c.hosting.State == "ready" && !(forwarded && c.hosting.Draining)
	port, key, gen := c.srvPort, c.key, c.gen
	parts := append([]pool.Part(nil), c.parts...)
	c.mu.Unlock()
	if !ready {
		apierr.Write(w, http.StatusServiceUnavailable, "server_error", "not_ready",
			gettingReady)
		return
	}
	if c.busy.Add(1) == 1 {
		// Helpers learn at once that an answer runs, before their owners'
		// rules can make them stop.
		c.node.Nudge()
	}
	defer c.busy.Add(-1)
	stream := gjson.GetBytes(body, "stream").Bool()
	if stream && !gjson.GetBytes(body, "stream_options.include_usage").Exists() {
		if b, err := sjson.SetBytes(body, "stream_options.include_usage", true); err == nil {
			body = b
		}
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost,
		"http://127.0.0.1:"+strconv.Itoa(port)+"/v1/chat/completions", bytes.NewReader(body))
	if err != nil {
		apierr.Write(w, http.StatusInternalServerError, "server_error", "rewrite_failed", "The request could not be prepared.")
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := c.client.Do(req)
	if err != nil {
		if r.Context().Err() == nil {
			apierr.Write(w, http.StatusServiceUnavailable, "server_error", "not_ready",
				gettingReady)
		}
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		// Its own words may name the runtime: logged, never passed on.
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		c.logf("combining: the model server refused a question", "status", resp.StatusCode, "body", string(b))
		apierr.Write(w, resp.StatusCode, "server_error", "combined_error", couldNotAnswer)
		return
	}
	aw := &appWriter{ResponseWriter: w, r: r, cfg: cfg, onAnswer: func() {
		if !forwarded {
			rt.answeredBy(r.Context(), togetherName)
		}
	}}
	defer aw.done()
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		aw.Header().Set("Content-Type", ct)
	}
	aw.WriteHeader(resp.StatusCode)
	rc := http.NewResponseController(w)
	buf := make([]byte, 32<<10)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, err := aw.Write(buf[:n]); err != nil {
				return // the app went away
			}
			_ = rc.Flush()
		}
		if rerr == io.EOF {
			return
		}
		if rerr != nil {
			if r.Context().Err() != nil {
				return
			}
			msg := c.whoEnded(r.Context(), gen, parts)
			if !stream {
				panic(http.ErrAbortHandler)
			}
			chunk, _ := json.Marshal(map[string]any{"error": map[string]string{"message": msg}})
			_, _ = aw.Write([]byte("data: " + string(chunk) + "\n\n"))
			_, _ = aw.Write([]byte("data: [DONE]\n\n"))
			_ = rc.Flush()
			return
		}
	}
}

func (c *combiner) logf(msg string, args ...any) {
	if c.cfg.Log != nil {
		c.cfg.Log.Warn(msg, args...)
	}
}

// --- Routing ---

// modelSize is the largest size this computer or any member heard from
// lately reports for model, or 0.
func modelSize(model string, self pool.Status, live []pool.MemberStatus) int64 {
	size := reportedSize(live, model)
	for _, m := range self.Models {
		if validModel(m.Name) && m.Name == model && m.SizeBytes > size {
			size = m.SizeBytes
		}
	}
	return size
}

// canAnyCombine reports whether this computer or any member has the
// programs to run a model together.
func canAnyCombine(self pool.Status, live []pool.MemberStatus) bool {
	if self.CanCombine {
		return true
	}
	for _, m := range live {
		if !m.Away && m.Status.CanCombine {
			return true
		}
	}
	return false
}

// largestFittingExcept is the largest valid model s lists, other than
// except, that fits the memory its owner allows, or "".
func largestFittingExcept(s pool.Status, except string) (string, int64) {
	name, size := "", int64(-1)
	for _, m := range s.Models {
		if validModel(m.Name) && m.Name != except && m.SizeBytes > size && fits(s, m.Name) {
			name, size = m.Name, m.SizeBytes
		}
	}
	return name, size
}

// combineFallback is the model to use while the model in use needs more
// computers than are helping: the largest that fits this computer, else
// the largest that fits an awake member.
func combineFallback(model string, self pool.Status, live []pool.MemberStatus) string {
	if name, _ := largestFittingExcept(self, model); name != "" {
		return name
	}
	best, bestSize := "", int64(-1)
	for _, ms := range live {
		if !awake(ms) {
			continue
		}
		if name, size := largestFittingExcept(ms.Status, model); name != "" && size > bestSize {
			best, bestSize = name, size
		}
	}
	return best
}

// ownFits reports whether this computer has model and it fits here: its own
// apps come first, whether or not its owner shares it now. The
// Models tab says "here" by the same measure.
func ownFits(model string, size int64, self pool.Status) bool {
	return hasModel(self, model) && pool.Fits(size, pool.EffectiveAllowedGB(self))
}

// How routeCombined dealt with a question.
type combinedRoute int

const (
	notCombined      combinedRoute = iota // an ordinary question
	combinedHere                          // this computer hosts it: answer here
	combinedDone                          // answered, or the app went away
	combinedFellBack                      // answer with the fallback model
)

// routeCombined sends a question for the model in use, when it fits no
// single computer, to a host that is ready for it. With combinedFellBack,
// model is the model to answer with instead, and the fallback is recorded.
func (rt *router) routeCombined(cfg Config, w http.ResponseWriter, r *http.Request, body []byte, target string,
	self pool.Status, live []pool.MemberStatus) (model string, how combinedRoute) {
	size := modelSize(target, self, live)
	if size <= 0 || ownFits(target, size, self) || !canAnyCombine(self, live) || !pool.NeedsCombining(size, self, live) {
		return "", notCombined
	}
	if rt.cmb != nil && rt.cmb.takesNew(target) {
		rt.fallb.Store(nil)
		return target, combinedHere
	}
	ctx := r.Context()
	var hosts []store.Member
	for _, ms := range live {
		h := ms.Status.Hosting
		if awake(ms) && h != nil && h.Model == target && h.State == "ready" && !h.Draining {
			hosts = append(hosts, ms.Member)
		}
	}
	sort.Slice(hosts, func(i, j int) bool { return hosts[i].ID < hosts[j].ID })
	if len(hosts) > 0 && pool.CanonicalModel(gjson.GetBytes(body, "model").Str) != target {
		if b, err := sjson.SetBytes(body, "model", target); err == nil {
			body = b
		} else {
			hosts = nil
		}
	}
	stream := gjson.GetBytes(body, "stream").Bool()
	for _, m := range hosts {
		if ctx.Err() != nil {
			return "", combinedDone
		}
		aw := &appWriter{ResponseWriter: w, r: r, cfg: cfg, onAnswer: func() { rt.answeredBy(r.Context(), togetherName) }}
		done := rt.sending(m.ID)
		wrote, err := rt.node.Forward(ctx, m, body, aw)
		done()
		aw.done()
		if !wrote {
			rt.logForward(m.Name, err)
			continue
		}
		rt.fallb.Store(nil)
		if err != nil && ctx.Err() == nil {
			rt.logForward(m.Name, err)
			wentToSleep(w, m.Name, stream)
		}
		return "", combinedDone
	}
	if ctx.Err() != nil {
		return "", combinedDone
	}
	fb := combineFallback(target, self, live)
	if fb == "" {
		// Never loaded on one computer that cannot hold it.
		rt.fallb.Store(nil)
		apierr.Write(w, http.StatusServiceUnavailable, "server_error", "not_ready", gettingReady)
		return "", combinedDone
	}
	rt.fallb.Store(&fallback{asked: target, using: fb, why: fallbackCombine})
	return fb, combinedFellBack
}

// --- The real runner ---

// llamaRunner runs llama.cpp's worker and server.
type llamaRunner struct {
	ctx      context.Context
	paths    llamacpp.Paths
	stateDir string
	client   *http.Client

	mu     sync.Mutex
	worker *exec.Cmd
	server *exec.Cmd
	port   int
	key    string
}

// NewLlamaRunner runs the programs at paths until ctx ends, with their logs
// and the worker's cache in stateDir.
func NewLlamaRunner(ctx context.Context, paths llamacpp.Paths, stateDir string) Runner {
	r := &llamaRunner{ctx: ctx, paths: paths, stateDir: stateDir, client: &http.Client{Timeout: 2 * time.Second}}
	go r.capLogs()
	return r
}

func (r *llamaRunner) logPath(name string) string {
	return filepath.Join(r.stateDir, "llamacpp", "logs", name)
}

// capLogs keeps each log under llamacpp.MaxLogBytes while the programs
// run.
func (r *llamaRunner) capLogs() {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-r.ctx.Done():
			return
		case <-t.C:
			llamacpp.CapLog(r.logPath("worker.log"), llamacpp.MaxLogBytes)
			llamacpp.CapLog(r.logPath("server.log"), llamacpp.MaxLogBytes)
		}
	}
}

func (r *llamaRunner) StartWorker(port int) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.worker != nil {
		select {
		case <-llamacpp.Exited(r.worker):
			r.worker = nil
		default:
			return nil
		}
	}
	cmd, err := llamacpp.Start(r.ctx, r.paths.Worker, llamacpp.WorkerArgs(port), r.logPath("worker.log"),
		llamacpp.WorkerEnv(llamacpp.CacheDir(r.stateDir))...)
	if err != nil {
		return err
	}
	_ = llamacpp.RecordPID(r.stateDir, cmd.Process.Pid)
	r.worker = cmd
	return nil
}

func (r *llamaRunner) stop(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	_ = cmd.Process.Kill()
	<-llamacpp.Exited(cmd)
	llamacpp.ForgetPID(r.stateDir, cmd.Process.Pid)
}

func (r *llamaRunner) StopWorker() {
	r.mu.Lock()
	cmd := r.worker
	r.worker = nil
	r.mu.Unlock()
	r.stop(cmd)
}

func (r *llamaRunner) StartServer(o llamacpp.ServerOpts) (int, error) {
	r.StopServer()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	o.Port = ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	args, err := llamacpp.ServerArgs(o)
	if err != nil {
		return 0, err
	}
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return 0, err
	}
	key := hex.EncodeToString(b[:])
	// The key goes in the environment, never on the command line or in a
	// log.
	cmd, err := llamacpp.Start(r.ctx, r.paths.Server, args, r.logPath("server.log"), "LLAMA_API_KEY="+key)
	if err != nil {
		return 0, err
	}
	_ = llamacpp.RecordPID(r.stateDir, cmd.Process.Pid)
	r.mu.Lock()
	r.server, r.port, r.key = cmd, o.Port, key
	r.mu.Unlock()
	return o.Port, nil
}

func (r *llamaRunner) StopServer() {
	r.mu.Lock()
	cmd := r.server
	r.server, r.port, r.key = nil, 0, ""
	r.mu.Unlock()
	r.stop(cmd)
}

func (r *llamaRunner) Healthy() bool {
	r.mu.Lock()
	port, cmd := r.port, r.server
	r.mu.Unlock()
	if cmd == nil {
		return false
	}
	resp, err := r.client.Get("http://127.0.0.1:" + strconv.Itoa(port) + "/health")
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

func (r *llamaRunner) Exited() bool {
	r.mu.Lock()
	cmd := r.server
	r.mu.Unlock()
	if cmd == nil {
		return true
	}
	select {
	case <-llamacpp.Exited(cmd):
		return true
	default:
		return false
	}
}

func (r *llamaRunner) Key() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.key
}
