package server

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/url"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"

	"aigate/internal/models"
	"aigate/internal/pool"
	"aigate/internal/rules"
	"aigate/internal/store"
	"aigate/internal/usage"
)

// Scores for choosing which computer answers. Higher is better.
const (
	scoreIdle   = 100
	scoreLoaded = 40
	scoreGPU    = 20
	scoreBusy   = -10 // per request in flight
	scoreLocal  = 1   // the tie-break: this computer wins a tie
	// scoreInUse is taken off this computer when the person is at it or it
	// runs on battery: an idle sharing member answers instead, but a busy
	// one does not, and this computer stays the last resort for its own
	// apps. Sharing off, paused or rules not read yet are about work for
	// the others, so they cost nothing here.
	scoreInUse = -60
)

const (
	// maxBusy bounds a member's reported Busy, so its score cannot
	// overflow.
	maxBusy = 1 << 20
	// thisComputer is how the Computers tab names this computer as the
	// one that answered.
	thisComputer = "This computer"
)

// statusCacheFor is how long this computer's own status (the Ollama
// questions behind it) is reused, so heartbeats and routing do not ask
// Ollama on every call. Read once per New.
var statusCacheFor = time.Second

// candidate is a computer that could answer a question.
type candidate struct {
	local  bool
	member store.Member
	score  int
}

// validModel reports whether a model name from a status may be used. The
// pool's model in use is checked by the same rule.
func validModel(name string) bool { return pool.ValidModelName(name) }

func clampBusy(b int) int {
	if b < 0 {
		return 0
	}
	if b > maxBusy {
		return maxBusy
	}
	return b
}

// hasModel reports whether s lists model, compared exactly.
func hasModel(s pool.Status, model string) bool {
	for _, m := range s.Models {
		if validModel(m.Name) && m.Name == model {
			return true
		}
	}
	return false
}

func score(s pool.Status, model string) int {
	busy := clampBusy(s.Busy)
	n := busy * scoreBusy
	if busy == 0 {
		n += scoreIdle
	}
	for _, l := range s.Loaded {
		if validModel(l) && l == model {
			n += scoreLoaded
			break
		}
	}
	if s.GPU {
		n += scoreGPU
	}
	return n
}

// awake reports whether a member can be asked: heard from lately and
// sharing (its rules let it take work now; a member on the build before
// rules always says it is).
func awake(ms pool.MemberStatus) bool { return !ms.Away && ms.Status.Sharing }

// fits reports whether model, as s lists it, fits in the memory s's owner
// lets the others use (75% of its memory if it says nothing). A member that
// says nothing of its memory at all is not judged.
func fits(s pool.Status, model string) bool {
	allowed := pool.EffectiveAllowedGB(s)
	if allowed <= 0 {
		return true
	}
	for _, m := range s.Models {
		if validModel(m.Name) && m.Name == model {
			return pool.Fits(m.SizeBytes, allowed)
		}
	}
	return false
}

// pickCandidates lists the computers that have model, best first. This
// computer always counts if it has the model (its own apps come first),
// marked down when the person is at it or it runs on battery. Members count
// only while awake and when the model fits the memory their owner allows.
// sent, if set, is how many questions this computer is passing to a member
// right now; they count as that member's Busy on top of its last status,
// which is up to a heartbeat old, so a burst spreads out.
func pickCandidates(model string, self pool.Status, live []pool.MemberStatus, sent func(id string) int) []candidate {
	var out []candidate
	if hasModel(self, model) {
		sc := score(self, model) + scoreLocal
		if !self.Sharing && (self.Why == string(rules.WhyInUse) || self.Why == string(rules.WhyBattery)) {
			sc += scoreInUse
		}
		out = append(out, candidate{local: true, score: sc})
	}
	for _, ms := range live {
		if !awake(ms) || !hasModel(ms.Status, model) || !fits(ms.Status, model) {
			continue
		}
		s := ms.Status
		if sent != nil {
			s.Busy = clampBusy(s.Busy) + sent(ms.Member.ID)
		}
		out = append(out, candidate{member: ms.Member, score: score(s, model)})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].score > out[j].score })
	return out
}

// largestModel is the largest valid model s lists, or "".
func largestModel(s pool.Status) (string, int64) {
	name, size := "", int64(-1)
	for _, m := range s.Models {
		if validModel(m.Name) && m.SizeBytes > size {
			name, size = m.Name, m.SizeBytes
		}
	}
	return name, size
}

// largestFitting is the largest valid model s lists that fits the memory
// its owner allows, or "".
func largestFitting(s pool.Status) (string, int64) {
	name, size := "", int64(-1)
	for _, m := range s.Models {
		if validModel(m.Name) && m.SizeBytes > size && fits(s, m.Name) {
			name, size = m.Name, m.SizeBytes
		}
	}
	return name, size
}

// sizeOf is model's size on any of the computers, awake or not, 0 if unknown.
func sizeOf(model string, self pool.Status, live []pool.MemberStatus) int64 {
	size := int64(0)
	look := func(s pool.Status) {
		for _, m := range s.Models {
			if validModel(m.Name) && m.Name == model {
				size = max(size, m.SizeBytes)
			}
		}
	}
	look(self)
	for _, ms := range live {
		look(ms.Status)
	}
	return size
}

// standIn is the one of have to use in place of a model of size bytes: the
// closest in size, so a small quick model isn't replaced by the slowest one
// here. When the size isn't known (0) it is the largest within a quarter of
// memoryGB. What needs over 75% of memoryGB is used only if nothing else is here.
func standIn(have []pool.ModelInfo, size int64, memoryGB float64) string {
	most := math.Inf(1)
	if memoryGB > 0 {
		most = memoryGB * 0.75e9
		if size == 0 {
			most = memoryGB * 0.25e9
		}
	}
	best, small := "", ""
	var bestSize, smallSize int64
	closer := func(n int64) bool {
		if size == 0 {
			return n > bestSize
		}
		off := func(n int64) float64 { return math.Abs(math.Log(float64(max(n, 1)) / float64(size))) }
		return off(n) < off(bestSize)
	}
	for _, m := range have {
		if !validModel(m.Name) {
			continue
		}
		if small == "" || m.SizeBytes < smallSize {
			small, smallSize = m.Name, m.SizeBytes
		}
		if float64(m.SizeBytes) <= most && (best == "" || closer(m.SizeBytes)) {
			best, bestSize = m.Name, m.SizeBytes
		}
	}
	if best == "" {
		return small
	}
	return best
}

// fallbackModel is the model to use when asked is on no computer that can
// answer: the best stand-in on this computer, else the largest among awake
// members that fits the member it is on.
func fallbackModel(asked string, self pool.Status, live []pool.MemberStatus) string {
	if name := standIn(self.Models, sizeOf(asked, self, live), self.MemoryGB); name != "" {
		return name
	}
	best, bestSize := "", int64(-1)
	for _, ms := range live {
		if !awake(ms) {
			continue
		}
		if name, size := largestFitting(ms.Status); name != "" && size > bestSize {
			best, bestSize = name, size
		}
	}
	return best
}

// answered is who answered the last question an app asked here.
type answered struct {
	by string
	at time.Time
}

// fallback records that the pool's model in use was nowhere to be had.
// why is fallbackCombine when it needs more computers than are helping.
type fallback struct {
	asked, using string
	why          string
}

// fallbackCombine is fallback.why while the model in use needs more of the
// person's computers than are helping now.
const fallbackCombine = "combine"

// router picks the computer that answers each app's question. Its hot path
// takes no locks: counters and records are atomics.
type router struct {
	active activity // which computers answered which apps
	node   *pool.Node
	log    func(msg string, args ...any)
	rules  *rules.Watcher       // nil: always sharing, at the default cap
	sys    func() models.System // this computer, read once
	memGB  func() float64       // its memory in GB (Config.MemoryGB when set)
	disk   func() float64       // free GB where models are kept
	comb   func() bool          // the combining programs are there; nil: no
	dl     *downloads           // for the background download in progress
	cmb    *combiner            // running a model together; nil: off
	jobs   *jobHost             // running pieces of jobs; nil: off
	big    *biggerSide          // models too big for memory; nil: off
	self   *statusCache
	busy   atomic.Int64
	last   atomic.Pointer[answered]
	fallb  atomic.Pointer[fallback]
	sent   sync.Map // member ID -> *atomic.Int64: questions being passed to it now
}

// sending counts one question being passed to member id until the
// returned func is called.
func (rt *router) sending(id string) func() {
	v, _ := rt.sent.LoadOrStore(id, new(atomic.Int64))
	c := v.(*atomic.Int64)
	c.Add(1)
	return func() { c.Add(-1) }
}

// sentTo is how many questions are being passed to member id now.
func (rt *router) sentTo(id string) int {
	if v, ok := rt.sent.Load(id); ok {
		return int(v.(*atomic.Int64).Load())
	}
	return 0
}

// currentFallback is the fallback record if it still applies: it is
// dropped once the model in use is not the one it was for.
func (rt *router) currentFallback(inUse string) *fallback {
	f := rt.fallb.Load()
	if f == nil {
		return nil
	}
	if f.asked != inUse {
		rt.fallb.CompareAndSwap(f, nil)
		return nil
	}
	return f
}

func newRouter(cfg Config) *router {
	rt := &router{node: cfg.Pool, log: func(string, ...any) {}, rules: cfg.Rules, disk: cfg.FreeDisk, dl: cfg.dl, comb: cfg.CanCombine, big: cfg.big}
	if cfg.Log != nil {
		rt.log = cfg.Log.Warn
	}
	sys := cfg.System
	if sys == nil {
		sys = thisSystem
	}
	rt.sys = sync.OnceValue(sys)
	rt.memGB = func() float64 { return memoryGB(cfg, rt.sys) }
	rt.self = &statusCache{ttl: statusCacheFor, load: ollamaStatus(cfg, rt.sys)}
	return rt
}

// defaultMemoryPct is the memory cap used before the rules are read, and
// without rules: the rules' default.
const defaultMemoryPct = 75

// status is this computer's status: the cached Ollama view with the live
// count of requests in flight and the rules' verdict as it is now.
func (rt *router) status(ctx context.Context) pool.Status {
	s := rt.self.get(ctx)
	s.Busy = int(rt.busy.Load())
	pct := defaultMemoryPct
	s.Sharing, s.Why = true, ""
	if rt.rules != nil {
		ok, why := rt.rules.Now()
		s.Sharing, s.Why = ok, string(why)
		if r, loaded := rt.rules.Rules(); loaded {
			pct = r.MaxMemoryPct
		}
	}
	if rt.node != nil && rt.node.Paused() {
		// The extension paused answers between computers: this computer
		// is not sharing, as under its own pause, so the combiner plans
		// without it.
		s.Sharing, s.Why = false, string(rules.WhyPaused)
	}
	if s.Sharing && rt.big.active() {
		// A bigger model fills this computer's memory: the others go
		// elsewhere, and nothing is planned to run together here.
		s.Sharing, s.Why = false, string(rules.WhyInUse)
	}
	s.AllowedGB = pool.AllowedOfGB(rt.memGB(), pct)
	// Free memory: what the owner allows, less the models loaded now.
	free := s.AllowedGB
	for _, name := range s.Loaded {
		for _, m := range s.Models {
			if m.Name == name {
				free -= float64(m.SizeBytes) / 1e9 * pool.FitFactor
			}
		}
	}
	s.FreeGB = math.Round(math.Max(free, 0)*10) / 10
	s.System = runtime.GOOS + "/" + runtime.GOARCH + "/" + chipFamily(rt.sys().Chip)
	if rt.disk != nil {
		s.FreeDiskGB = math.Round(rt.disk()*10) / 10
	}
	if rt.dl != nil {
		s.Fetching = rt.dl.fetching()
	}
	s.CanCombine = rt.comb != nil && rt.comb()
	s.BandwidthGBs = models.BandwidthGBs(rt.sys())
	if rt.cmb != nil {
		s.Hosting = rt.cmb.hostingNow()
	}
	if rt.jobs != nil && rt.jobs.on() {
		s.Jobs, s.JobSlots = true, rt.jobs.slots(s.AllowedGB)
	}
	return s
}

// running counts one request answered by this computer's own model server
// until the returned func is called.
func (rt *router) running() func() {
	if rt == nil {
		return func() {}
	}
	rt.busy.Add(1)
	return func() { rt.busy.Add(-1) }
}

// wakeWait is how long a question, an app or a folder waits for the
// computer it needs to wake up.
const wakeWait = 25 * time.Second

// ComputerHeader tells the app which computer answers, percent-encoded.
const ComputerHeader = "X-Trace-Computer"

func nameComputer(w http.ResponseWriter, name string) {
	w.Header().Set(ComputerHeader, url.PathEscape(name))
}

// nameThis is nameComputer for this one.
func (rt *router) nameThis(w http.ResponseWriter) {
	if rt != nil && rt.node != nil {
		_, name := rt.node.Self()
		nameComputer(w, name)
	}
}

func (rt *router) answeredBy(ctx context.Context, name string) {
	rt.active.add(ctx, name)
	rt.last.Store(&answered{by: name, at: time.Now().UTC()})
}

// route sends an app's question to the best computer for it. It returns
// handled == true when the answer (or the app's departure) has been dealt
// with; otherwise the caller answers locally with model, which may differ
// from asked (the default alias resolved, or a fallback).
func (rt *router) route(cfg Config, w http.ResponseWriter, r *http.Request, body []byte, asked string) (model string, handled bool) {
	live := rt.node.Live()
	if len(live) == 0 {
		rt.fallb.Store(nil) // not in a pool: nothing to fall back from
		return asked, false
	}
	ctx := r.Context()
	inUse := ModelInUse(cfg.Store, rt.node)
	rt.currentFallback(inUse)
	target, isInUse := asked, inUse != "" && asked == inUse
	if asked == DefaultAlias {
		if inUse == "" {
			rt.fallb.Store(nil)
			self := rt.status(ctx)
			if name, _ := largestModel(self); name != "" || rt.node.Paused() {
				return asked, false // today's default: this computer's own choice
			}
			// None here and none chosen: one the others can answer with.
			if target = fallbackModel("", self, live); target == "" {
				return asked, false
			}
		} else {
			target, isInUse = inUse, true
		}
	}
	if rt.node.Paused() {
		// The extension paused answers between computers: this
		// computer's own apps are answered here, and only here.
		rt.fallb.Store(nil)
		return target, false
	}
	self := rt.status(ctx)
	combined := false
	if isInUse {
		// A model in use that fits no single computer goes to the
		// computers running it together, or falls back.
		switch m, how := rt.routeCombined(cfg, w, r, body, target, self, live); how {
		case combinedDone:
			return "", true
		case combinedHere:
			return target, false
		case combinedFellBack:
			target, combined = m, true
		}
	}
	need := tokensNeeded(body)
	pick := func() []candidate {
		return withRoom(pickCandidates(target, self, live, rt.sentTo), need, target, codingRoom(cfg, r, self, target), live)
	}
	cands := pick()
	if len(cands) == 0 && !combined && !hasModel(self, target) {
		// Only a computer that is asleep has it. Another model answers
		// meanwhile; with none, this question waits for it.
		for _, ms := range live {
			if !ms.Away || !hasModel(ms.Status, target) {
				continue
			}
			if fallbackModel(target, self, live) != "" {
				rt.node.WakeSoon(ms.Member)
			} else if rt.node.WakeWait(ctx, ms.Member, wakeWait) {
				live = rt.node.Live()
				cands = pick()
			}
			break
		}
	}
	// A model no computer has is an error, unless it is the one in use.
	if !combined && len(cands) == 0 && (isInUse || sizeOf(target, self, live) > 0) {
		if fb := fallbackModel(target, self, live); fb != "" {
			if isInUse {
				rt.fallb.Store(&fallback{asked: target, using: fb})
			}
			target = fb
			cands = pick()
		}
	} else if isInUse && !combined && rt.fallb.Load() != nil {
		rt.fallb.Store(nil)
	}
	if len(cands) == 0 || cands[0].local {
		return target, false
	}
	if pool.CanonicalModel(gjson.GetBytes(body, "model").Str) != target {
		var err error
		if body, err = sjson.SetBytes(body, "model", target); err != nil {
			return target, false
		}
	}
	stream := gjson.GetBytes(body, "stream").Bool()
	localHas := false
	for _, c := range cands {
		if c.local {
			localHas = true
			continue // this computer is the last resort
		}
		if ctx.Err() != nil {
			return "", true // the app went away
		}
		name := c.member.Name
		aw := &appWriter{ResponseWriter: w, r: r, cfg: cfg, onAnswer: func() {
			rt.answeredBy(r.Context(), name)
			nameComputer(w, name)
		}}
		done := rt.sending(c.member.ID)
		wrote, err := rt.node.Forward(ctx, c.member, body, aw)
		done()
		aw.done()
		if !wrote {
			// Includes a member that stopped sharing since its last
			// status (503 not_sharing): the next computer is asked and
			// the app sees nothing of it.
			rt.logForward(c.member.Name, err)
			continue
		}
		if err != nil && ctx.Err() == nil {
			rt.logForward(c.member.Name, err)
			wentToSleep(w, c.member.Name, stream)
		}
		return "", true
	}
	if ctx.Err() != nil {
		return "", true
	}
	if !localHas && !combined {
		// Every member that had the model failed before answering and this
		// computer lacks it: another one here answers rather than fail.
		if fb := standIn(self.Models, sizeOf(target, self, live), self.MemoryGB); fb != "" {
			if isInUse {
				rt.fallb.Store(&fallback{asked: inUse, using: fb})
			}
			return fb, false
		}
	}
	return target, false
}

func (rt *router) logForward(name string, err error) {
	if err == nil {
		return
	}
	var fe *pool.ForwardError
	if errors.As(err, &fe) {
		rt.log("pool: member did not answer", "member", fe.Member, "status", fe.Status, "err", fe.Msg)
		return
	}
	rt.log("pool: member did not answer", "member", name, "err", err.Error())
}

// wentToSleep ends an answer that broke part way. A stream gets a last
// error chunk and [DONE]; any other answer may have its status sent
// already, so the connection is closed.
func wentToSleep(w http.ResponseWriter, name string, stream bool) {
	if !stream {
		panic(http.ErrAbortHandler)
	}
	msg, _ := json.Marshal(map[string]any{"error": map[string]string{"message": name + " went to sleep. Ask again."}})
	_, _ = w.Write([]byte("data: " + string(msg) + "\n\n"))
	_, _ = w.Write([]byte("data: [DONE]\n\n"))
	_ = http.NewResponseController(w).Flush()
}

// appWriter passes a member's answer to the app (or phone) and counts its
// usage here against the app's grant or the phone, as tapUsage does for
// local answers.
type appWriter struct {
	http.ResponseWriter
	r        *http.Request
	cfg      Config
	onAnswer func() // runs as the answer starts
	tap      interface {
		Write([]byte) (int, error)
		Close() error
	}
	wroteHeader bool
}

func (a *appWriter) WriteHeader(code int) {
	if a.wroteHeader {
		return
	}
	a.wroteHeader = true
	if a.onAnswer != nil {
		a.onAnswer()
	}
	sse := strings.HasPrefix(a.Header().Get("Content-Type"), "text/event-stream")
	if sse {
		// An error chunk may follow if the member breaks off.
		a.Header().Del("Content-Length")
	}
	if code/100 == 2 {
		if id, ok := usageID(a.r.Context()); ok {
			cfg := a.cfg
			a.tap = usage.Writer(sse, func(c usage.Counts) {
				if err := cfg.Store.AddUsage(id, c.PromptTokens, c.CompletionTokens); err != nil && cfg.Log != nil {
					cfg.Log.Warn("could not record usage", "grant", id, "err", err)
				}
			})
		}
	}
	a.ResponseWriter.WriteHeader(code)
}

func (a *appWriter) Write(b []byte) (int, error) {
	if !a.wroteHeader {
		a.WriteHeader(http.StatusOK)
	}
	if a.tap != nil {
		_, _ = a.tap.Write(b)
	}
	return a.ResponseWriter.Write(b)
}

// done records the usage seen, once.
func (a *appWriter) done() {
	if a.tap != nil {
		_ = a.tap.Close()
		a.tap = nil
	}
}

func (a *appWriter) Unwrap() http.ResponseWriter { return a.ResponseWriter }

// statusCache keeps this computer's status for ttl. One caller refreshes
// it at a time; others meanwhile use the previous one.
type statusCache struct {
	ttl  time.Duration
	load func(ctx context.Context) pool.Status
	cur  atomic.Pointer[cachedStatus]
	mu   sync.Mutex
}

type cachedStatus struct {
	s  pool.Status
	at time.Time
}

func (c *statusCache) fresh() (pool.Status, bool, bool) {
	p := c.cur.Load()
	if p == nil {
		return pool.Status{}, false, false
	}
	return p.s, time.Since(p.at) < c.ttl, true
}

func (c *statusCache) get(ctx context.Context) pool.Status {
	s, ok, have := c.fresh()
	if ok {
		return s
	}
	if have {
		if !c.mu.TryLock() {
			return s // someone is refreshing it; the last one will do
		}
	} else {
		c.mu.Lock()
	}
	defer c.mu.Unlock()
	if s, ok, _ := c.fresh(); ok {
		return s
	}
	// The app or heartbeat that asked may go away; the status is still
	// worth having, so its end does not cut the questions short.
	s = c.load(context.WithoutCancel(ctx))
	c.cur.Store(&cachedStatus{s: s, at: time.Now()})
	return s
}

// chipFamily is the maker of a chip, for telling systems apart: apple,
// nvidia-less x86 as intel or amd, or unknown.
func chipFamily(chip string) string {
	c := strings.ToLower(chip)
	switch {
	case strings.Contains(c, "apple"), strings.HasPrefix(c, "m1"), strings.HasPrefix(c, "m2"),
		strings.HasPrefix(c, "m3"), strings.HasPrefix(c, "m4"), strings.HasPrefix(c, "m5"):
		return "apple"
	case strings.Contains(c, "intel"):
		return "intel"
	case strings.Contains(c, "amd"), strings.Contains(c, "ryzen"):
		return "amd"
	}
	return "other"
}
