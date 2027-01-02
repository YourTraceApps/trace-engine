package pool

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"sort"
	"strconv"
	"sync"
	"time"

	"aigate/internal/brand"
	"aigate/internal/store"
)

// Every HeartbeatEvery each member sends its status to every other member,
// and a member not heard from for AwayAfter is shown as away. Variables so
// tests can shorten them.
var (
	HeartbeatEvery = 5 * time.Second
	AwayAfter      = 15 * time.Second
)

const (
	// statusTimeout bounds one heartbeat to one member, so a slow or
	// unreachable member never holds up the next round.
	statusTimeout = 3 * time.Second
	// maxStatusBytes caps a heartbeat body and its reply.
	maxStatusBytes = 256 << 10
)

// ModelInfo is one model installed on a member.
type ModelInfo struct {
	Name      string `json:"name"`
	SizeBytes int64  `json:"size_bytes"`
	// Context is the room the model has there, in tokens. 0 from a member
	// on 0.4.2 or before.
	Context int `json:"context,omitempty"`
}

// Status is what a member says about itself in each heartbeat. It never
// carries app approvals or keys (G5), nor the member's rules: only their
// verdict.
type Status struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Port int    `json:"port"`
	// Sharing is the member's verdict: whether its rules let it take work
	// for the others now. A member on the build before rules always sends
	// true.
	Sharing bool `json:"sharing"`
	// Why says why not when Sharing is false: a rules.Why code.
	Why      string      `json:"why,omitempty"`
	Busy     int         `json:"busy"`   // chat requests in flight
	Loaded   []string    `json:"loaded"` // models in memory
	Models   []ModelInfo `json:"models"` // models installed
	MemoryGB float64     `json:"memory_gb"`
	// Cores is how many processor cores the member has. 0 from a member
	// on an older build.
	Cores int  `json:"cores,omitempty"`
	GPU   bool `json:"gpu"`
	// AllowedGB is the memory the member's owner lets the others use. 0
	// from a member on the build before rules (see EffectiveAllowedGB).
	AllowedGB float64 `json:"allowed_gb,omitempty"`
	// FreeDiskGB is the free space where the member keeps its models.
	FreeDiskGB float64 `json:"free_disk_gb,omitempty"`
	// CanCombine is true when the member has the programs to run a model
	// together with other members and they run there (found and checked).
	CanCombine bool `json:"can_combine"`
	// FreeGB is the allowed memory not taken by the models loaded now. 0
	// from a member on an older build.
	FreeGB float64 `json:"free_gb,omitempty"`
	// System is GOOS/GOARCH plus the chip family, for example
	// darwin/arm64/apple. Empty from a member on an older build.
	System string `json:"system,omitempty"`
	// BandwidthGBs is the memory bandwidth of the chip or card that runs
	// models here. 0 from a member on an older build.
	BandwidthGBs float64 `json:"bandwidth_gbs,omitempty"`
	// Hosting is set while this member runs a combined model for the
	// others. Nil from a member on an older build: not hosting.
	Hosting *Hosting `json:"hosting,omitempty"`
	// Fetching is the model the member is downloading in the background.
	Fetching *Fetching `json:"fetching,omitempty"`
	// Jobs is true when the member's owner lets it run jobs for the
	// others, and JobSlots how many pieces it runs at once. Off from a
	// member on an older build.
	Jobs     bool `json:"jobs,omitempty"`
	JobSlots int  `json:"job_slots,omitempty"`
	// Graphics names the card or chip models run on here, and GraphicsGB
	// is its own memory. Empty with neither, or from an older build.
	Graphics   string `json:"graphics,omitempty"`
	GraphicsGB int    `json:"graphics_gb,omitempty"`
	// GPUCores is how many graphics cores it has. 0 where the system
	// doesn't say, or from an older build.
	GPUCores int `json:"gpu_cores,omitempty"`
	// Features lists what the member's build can do beyond this package.
	// Empty from a build with no extension.
	Features []string  `json:"features,omitempty"`
	At       time.Time `json:"at"`
	// Wake is the addresses of the member's network cards, so the others
	// can wake it (wake.go). Empty from a member on an older build.
	Wake []string `json:"wake,omitempty"`
	// Version is the member's Trace Engine, such as 0.4.1. Empty from 0.4.0
	// and before.
	Version string `json:"version,omitempty"`
	// Extra is what the member's extension added to its status
	// (Extension.Status). This package passes it on untouched.
	Extra Extra `json:"-"`
}

// MarshalJSON adds Extra's members to the status's own.
func (s Status) MarshalJSON() ([]byte, error) {
	type plain Status
	return withExtra(plain(s), s.Extra)
}

// UnmarshalJSON keeps the members the status has no field for as Extra.
func (s *Status) UnmarshalJSON(data []byte) error {
	type plain Status
	var p plain
	if err := json.Unmarshal(data, &p); err != nil {
		return err
	}
	*s = Status(p)
	s.Extra = extraOf(data, p)
	return nil
}

// Hosting says which combined model a member runs and who helps it.
// State is "starting" or "ready".
type Hosting struct {
	Model    string   `json:"model"`
	State    string   `json:"state"`
	Workers  []string `json:"workers,omitempty"`
	Busy     int      `json:"busy,omitempty"`
	Draining bool     `json:"draining,omitempty"`
	// SizeBytes is the model's size, and Shares the part of it each
	// computer holds: this one first, then Workers in order. Missing from
	// an older member.
	SizeBytes int64     `json:"size_bytes,omitempty"`
	Shares    []float64 `json:"shares,omitempty"`
}

// Fetching is a background download in progress.
type Fetching struct {
	Model   string  `json:"model"`
	Percent float64 `json:"percent"`
}

// StatusSource supplies this computer's status. The node fills in ID, Name,
// Port and At itself.
type StatusSource func(ctx context.Context) Status

// MemberStatus is a member with its last status. Away is true when it has
// not been heard from for AwayAfter (or ever).
type MemberStatus struct {
	Member store.Member
	Status Status
	Away   bool
}

// StatusBody is a heartbeat and its reply: the sender's status and its copy
// of the pool's shared state.
type StatusBody struct {
	Status Status `json:"status"`
	Shared Shared `json:"shared"`
}

// heard is the last status from a member and when it arrived.
type heard struct {
	status Status
	at     time.Time
}

// heartbeats is the node's heartbeat state, kept apart from the join lock.
type heartbeats struct {
	mu     sync.Mutex
	src    StatusSource
	live   map[string]heard // by member ID
	cancel context.CancelFunc
	done   chan struct{}
	nudge  chan struct{}              // a heartbeat round wanted now (Nudge)
	rtts   map[string][]time.Duration // last round trips by member ID

	follow following      // members that did not answer (follow.go)
	bg     sync.WaitGroup // background looks for moved members
}

// errNotMember is returned from inside an Update when the peer is not (or no
// longer) a member.
var errNotMember = errors.New("pool: not a member")

// errRosterSkips is returned from inside an Update when the peer is a member
// the extension's roster does not list.
var errRosterSkips = errors.New("pool: a member the roster does not list")

// SetStatusSource sets where this computer's status comes from.
func (n *Node) SetStatusSource(f StatusSource) {
	n.hb.mu.Lock()
	n.hb.src = f
	n.hb.mu.Unlock()
}

// Status is this computer's status as the next heartbeat would send it.
func (n *Node) Status(ctx context.Context) Status {
	n.hb.mu.Lock()
	src := n.hb.src
	n.hb.mu.Unlock()
	var s Status
	if src != nil {
		sctx, cancel := context.WithTimeout(ctx, statusTimeout)
		s = src(sctx)
		cancel()
	}
	n.mu.Lock()
	s.Port = n.port
	n.mu.Unlock()
	s.ID, s.Name, s.At = n.id.ID, n.id.Name, time.Now().UTC()
	s.Wake = thisCards()
	s.Version = brand.Version
	if n.ext.Paused() {
		// Paused by the extension: the others see this computer as not
		// sharing, for the same reason as its own pause (rules.WhyPaused),
		// and route and combine without it.
		s.Sharing, s.Why = false, "paused"
	}
	n.ext.Status(&s)
	return s
}

// StartHeartbeats sends this computer's status and shared state to every
// member now and every HeartbeatEvery, until ctx ends or StopHeartbeats is
// called. Calling it while heartbeats run does nothing.
func (n *Node) StartHeartbeats(ctx context.Context) {
	n.hb.mu.Lock()
	defer n.hb.mu.Unlock()
	if n.hb.cancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	nudge := make(chan struct{}, 1)
	n.hb.cancel, n.hb.done, n.hb.nudge = cancel, done, nudge
	every := HeartbeatEvery
	go func() {
		defer close(done)
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			n.beat(ctx)
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			case <-nudge:
			}
		}
	}()
}

// Nudge asks for a heartbeat round now, outside the regular tick, so the
// other members learn of a change (such as this computer stopping sharing)
// within a second. It never waits: nudges while a round is pending are one
// round. Without heartbeats running it does nothing.
func (n *Node) Nudge() {
	n.hb.mu.Lock()
	nudge := n.hb.nudge
	n.hb.mu.Unlock()
	if nudge == nil {
		return
	}
	select {
	case nudge <- struct{}{}:
	default:
	}
}

// StopHeartbeats stops the heartbeats and waits for the last one to finish.
func (n *Node) StopHeartbeats() {
	n.ext.Stop()
	n.hb.mu.Lock()
	cancel, done := n.hb.cancel, n.hb.done
	n.hb.cancel, n.hb.done, n.hb.nudge = nil, nil, nil
	n.hb.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
		n.hb.bg.Wait()
	}
}

// heartbeatBody is what this computer sends in a heartbeat or a reply.
func (n *Node) heartbeatBody(ctx context.Context) StatusBody {
	sh, err := LoadShared(n.st)
	if err != nil {
		sh = Shared{}
	}
	return StatusBody{Status: n.Status(ctx), Shared: sh}
}

// beat sends one heartbeat to every member in parallel and waits for them,
// each limited to statusTimeout.
func (n *Node) beat(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	start := wallNow()
	n.ext.BeatStart(ctx)
	members, err := n.st.Members()
	if err != nil || len(members) == 0 {
		return
	}
	body := n.heartbeatBody(ctx)
	var wg sync.WaitGroup
	for _, m := range members {
		mb, send := n.ext.BodyFor(m, body)
		if !send {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			cctx, cancel := context.WithTimeout(ctx, statusTimeout)
			defer cancel()
			n.noteBeat(ctx, m, n.sendStatus(cctx, m, mb))
		}()
	}
	wg.Wait()
	// Look at the waking gate every round, so a long gap means sleep.
	n.wakingUp(wallNow(), true)
	// Every member has been asked once in this round.
	n.ext.BeatEnd(ctx, start)
}

// sendStatus sends one heartbeat to m, pinning its certificate, and takes in
// its reply. It reports whether m answered as m (any HTTP reply on a
// connection that passed the pin).
func (n *Node) sendStatus(ctx context.Context, m store.Member, body StatusBody) bool {
	var reply StatusBody
	start := time.Now()
	res, err := n.callLimit(ctx, http.MethodPost, m.Addr, "/pool/v1/status", body, &reply,
		func(der []byte) error {
			if Fingerprint(der) != m.Fingerprint {
				return errors.New("pool: certificate does not match the member")
			}
			return nil
		}, maxStatusBytes)
	if err != nil {
		return false
	}
	now := time.Now()
	switch {
	case res.status == http.StatusOK:
		n.hb.noteRTT(m.ID, now.Sub(start))
		n.takeIn(m.Fingerprint, reply, "", now)
	case res.status == http.StatusForbidden && res.code == "removed":
		// The member took this computer out. It goes through Merge like any
		// other removal, so a removal older than this computer's latest
		// join is ignored.
		in := Shared{Removals: []store.Removal{{ID: n.id.ID, Fingerprint: n.id.Fingerprint,
			RemovedAt: store.FromMillis(res.removedAt)}}}
		var removedSelf bool
		err := n.st.Update(func(tx *store.Tx) error {
			var err error
			if _, removedSelf, err = mergeTx(tx, n.id.ID, in, now, n.ext); err != nil || !removedSelf {
				return err
			}
			// A computer the roster lists stays: a member's removal is
			// not the roster keeper's.
			if listed, err := n.selfListedTx(tx); err != nil || listed {
				removedSelf = false
				return err
			}
			return tx.ForgetPool()
		})
		if err == nil && removedSelf {
			n.forgotPool()
		} else if err == nil {
			// Kept, as far as this computer can tell.
			n.ext.TurnedAway(m, "removed")
		}
	case res.status == http.StatusForbidden:
		// The member does not count this computer (any more).
		n.ext.TurnedAway(m, res.code)
	}
	return true
}

// takeIn records a member's status and merges its shared state, in one
// Update that first checks the member still is one. addr, if set, becomes
// the member's address. It returns errNotMember if fp is not a member, and
// errRosterSkips if the extension's roster does not list it.
func (n *Node) takeIn(fp string, in StatusBody, addr string, now time.Time) error {
	var changed, removedSelf, left bool
	var id string
	err := n.st.Update(func(tx *store.Tx) error {
		members, err := tx.Members()
		if err != nil {
			return err
		}
		var self store.Member
		for _, m := range members {
			if m.Fingerprint == fp {
				self = m
			}
		}
		if self.ID == "" {
			return errNotMember
		}
		id = self.ID
		// With a roster only the computers it lists are heard: their
		// statuses and their shared state.
		roster, err := n.ext.RosterTx(tx)
		if err != nil {
			return err
		}
		if roster != nil && !roster.Computer(self.ID) {
			return errRosterSkips
		}
		// A computer cannot vouch for itself: its own entry could undo its
		// removal on members that took the removal first. Others list it.
		shared := in.Shared
		shared.Members = nil
		for _, m := range in.Shared.Members {
			if m.ID != self.ID && m.Fingerprint != fp {
				shared.Members = append(shared.Members, m)
			}
		}
		if changed, removedSelf, err = mergeWithTx(tx, n.id.ID, shared, now, n.ext, roster, self.ID); err != nil {
			return err
		}
		if roster != nil {
			// A listed computer that sent its own removal has left.
			if m, isMember, err := memberTx(tx, self.ID); err != nil {
				return err
			} else if !isMember || m.Fingerprint != fp {
				left = true
			}
		}
		if removedSelf {
			// A computer the roster lists stays: a member's removal is
			// not the roster keeper's.
			listed, err := n.selfListedTx(tx)
			if err != nil {
				return err
			}
			if !listed {
				return tx.ForgetPool()
			}
			removedSelf = false
		}
		if addr != "" && addr != self.Addr {
			// This computer's view of where the member is, not a pool
			// change, so ChangedAt stays and the address does not spread.
			if still, err := tx.Members(); err == nil {
				for _, m := range still {
					if m.ID == self.ID {
						m.Addr = addr
						if err := tx.PutMember(m); err != nil {
							return err
						}
					}
				}
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if removedSelf {
		n.forgotPool()
		return nil
	}
	if left {
		n.ext.MemberLeft(id)
	}
	st := canonicalStatus(in.Status)
	st.ID = id
	if name, ok := cleanName(st.Name); ok {
		st.Name = name
	} else {
		st.Name = ""
	}
	n.hb.mu.Lock()
	if n.hb.live == nil {
		n.hb.live = map[string]heard{}
	}
	n.hb.live[id] = heard{status: st, at: now}
	n.hb.mu.Unlock()
	n.ext.HeardFrom(id, st)
	// After the merge: phones are let through only once removals are in.
	n.noteExchange(now)
	// Saving can be slow, and phones needn't wait for it.
	n.keepCards(id, st.Wake)
	n.keepLast(id, st)
	if changed {
		n.changed()
	}
	return nil
}

// canonicalStatus is s with every model name in full ("x" is "x:latest"),
// as an older member may send them without the tag. The lists are copies.
func canonicalStatus(s Status) Status {
	if s.Models != nil {
		ms := make([]ModelInfo, len(s.Models))
		for i, m := range s.Models {
			m.Name = CanonicalModel(m.Name)
			ms[i] = m
		}
		s.Models = ms
	}
	if s.Loaded != nil {
		ls := make([]string, len(s.Loaded))
		for i, l := range s.Loaded {
			ls[i] = CanonicalModel(l)
		}
		s.Loaded = ls
	}
	if s.Hosting != nil {
		h := *s.Hosting
		h.Model = CanonicalModel(h.Model)
		s.Hosting = &h
	}
	return s
}

// forgotPool runs after this computer learned it was taken out of the pool
// and deleted its members and removals.
func (n *Node) forgotPool() {
	n.hb.mu.Lock()
	n.hb.live = nil
	n.hb.rtts = nil
	n.hb.follow = following{}
	n.hb.mu.Unlock()
	n.ext.Forgot()
	n.changed()
}

// serveStatus takes a heartbeat from a member and answers with this
// computer's status and shared state, so one round trip updates both.
func (n *Node) serveStatus(w http.ResponseWriter, r *http.Request, peer []byte) {
	fp := Fingerprint(peer)
	// The member check comes before anything else, including reading the
	// body.
	m, ok, err := n.st.MemberByFingerprint(fp)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "store"})
		return
	}
	if !ok {
		n.refuseStatus(w, fp)
		return
	}
	if n.refuseMember(w, m.ID, false) {
		return
	}
	var body StatusBody
	if err := readJSONLimit(w, r, &body, maxStatusBytes); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request"})
		return
	}
	addr := ""
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil && host != "" &&
		body.Status.Port >= 1 && body.Status.Port <= 65535 {
		addr = net.JoinHostPort(host, strconv.Itoa(body.Status.Port))
	}
	switch err := n.takeIn(fp, body, addr, time.Now()); {
	case errors.Is(err, errNotMember):
		n.refuseStatus(w, fp)
		return
	case errors.Is(err, errRosterSkips):
		n.ext.WriteNotListed(w)
		return
	case err != nil:
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "store"})
		return
	}
	if ms, err := n.st.Members(); err != nil || len(ms) == 0 {
		// This computer just learned it was taken out of the pool.
		writeError(w, "not_a_member")
		return
	}
	writeJSON(w, http.StatusOK, n.heartbeatBody(r.Context()))
}

// refuseStatus turns away a heartbeat from a computer that is not a member.
// A computer this one removed is told when, so it can forget the pool; any
// other is told nothing.
func (n *Node) refuseStatus(w http.ResponseWriter, fp string) {
	rs, err := n.st.Removals()
	if err == nil {
		for _, rm := range rs {
			if rm.Fingerprint == fp && rm.ID == fp[:16] {
				writeJSON(w, http.StatusForbidden, map[string]any{"error": "removed", "removed_at": store.Millis(rm.RemovedAt)})
				return
			}
		}
	}
	writeError(w, "not_a_member")
}

// Live lists every member with its last status, but those an extension
// says are not to be asked for work nor combined with (Routable).
func (n *Node) Live() []MemberStatus {
	members, err := n.st.Members()
	if err != nil {
		return nil
	}
	routable := n.ext.Routable()
	now := time.Now()
	n.hb.mu.Lock()
	defer n.hb.mu.Unlock()
	out := make([]MemberStatus, 0, len(members))
	for _, m := range members {
		h, ok := n.hb.live[m.ID]
		if routable != nil && !routable(m.ID, h.status, ok) {
			continue
		}
		if !ok {
			h.status = n.lastSaid(m.ID)
		}
		out = append(out, MemberStatus{Member: m, Status: h.status, Away: !ok || now.Sub(h.at) > AwayAfter})
	}
	return out
}

// Heard is every member this computer keeps, with its latest status (zero
// if never heard), routable or not. Never used to pick a computer for
// work; Live is.
func (n *Node) Heard() []MemberStatus {
	members, err := n.st.Members()
	if err != nil {
		return nil
	}
	now := time.Now()
	n.hb.mu.Lock()
	defer n.hb.mu.Unlock()
	out := make([]MemberStatus, 0, len(members))
	for _, m := range members {
		h, ok := n.hb.live[m.ID]
		if !ok {
			h.status = n.lastSaid(m.ID)
		}
		out = append(out, MemberStatus{Member: m, Status: h.status, Away: !ok || now.Sub(h.at) > AwayAfter})
	}
	return out
}

// rttKept is how many round trips per member the median is taken over.
const rttKept = 5

// noteRTT records one status round trip to member id.
func (h *heartbeats) noteRTT(id string, d time.Duration) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.rtts == nil {
		h.rtts = map[string][]time.Duration{}
	}
	r := append(h.rtts[id], d)
	if len(r) > rttKept {
		r = r[len(r)-rttKept:]
	}
	h.rtts[id] = r
}

// rtt is the median of the last round trips to member id, 0 before any.
func (h *heartbeats) rtt(id string) time.Duration {
	h.mu.Lock()
	r := append([]time.Duration(nil), h.rtts[id]...)
	h.mu.Unlock()
	if len(r) == 0 {
		return 0
	}
	sort.Slice(r, func(i, j int) bool { return r[i] < r[j] })
	return r[len(r)/2]
}

// RTT is the median of the last 5 status round trips to member id, 0 when
// none has been measured.
func (n *Node) RTT(id string) time.Duration { return n.hb.rtt(id) }

// selfListedTx reports whether the extension's roster lists this computer.
// Such a computer stays in the pool when a member removes it.
func (n *Node) selfListedTx(tx *store.Tx) (bool, error) {
	roster, err := n.ext.RosterTx(tx)
	if err != nil || roster == nil {
		return false, err
	}
	return roster.Computer(n.id.ID), nil
}

// memberTx is the member with this ID, inside an Update.
func memberTx(tx *store.Tx, id string) (store.Member, bool, error) {
	ms, err := tx.Members()
	if err != nil {
		return store.Member{}, false, err
	}
	for _, m := range ms {
		if m.ID == id {
			return m, true, nil
		}
	}
	return store.Member{}, false, nil
}
