package pool

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"aigate/internal/store"
)

const (
	// JoinWindow is how long a computer stays open to joining a pool.
	JoinWindow = 10 * time.Minute

	// After joinRefusalLimit refused hello/welcome requests within
	// joinRefusalWindow, every join route is refused for joinBlockFor.
	joinRefusalLimit  = 5
	joinRefusalWindow = time.Minute
	joinBlockFor      = time.Minute

	nearbyWait   = 2 * time.Second
	callTimeout  = 10 * time.Second
	maxBodyBytes = 64 << 10
)

// While the joiner answers not_confirmed, Approve asks again every
// approveRetryEvery, for at most approveWaitLimit. Variables so tests can
// shorten them.
var (
	approveRetryEvery = time.Second
	approveWaitLimit  = 2 * time.Minute
)

var (
	// ErrJoinClosed means the other computer is not (or no longer) waiting to
	// join, refused the request, or could not be reached.
	ErrJoinClosed = errors.New("pool: that computer is not waiting to join")
	// ErrBusy means the other computer is already pairing with another one.
	ErrBusy = errors.New("pool: that computer is already pairing with another computer")
	// ErrNoHello means Approve was called for a computer this node has not
	// said hello to.
	ErrNoHello = errors.New("pool: say hello to that computer first")
	// ErrNotMember means the other computer does not count this one as a
	// member of its pool.
	ErrNotMember = errors.New("pool: not a member of that computer's pool")
	// ErrModelNotFound means a member answered that it does not have the
	// model asked for (its last status was out of date).
	ErrModelNotFound = errors.New("pool: the member does not have that model")
	// ErrNotSharing means a member's rules do not let it take work for the
	// others now (it stopped sharing since its last status).
	ErrNotSharing = errors.New("pool: the member is not sharing now")
	// ErrCertChanged means the computer answering at Approve is not the one
	// that answered at Hello.
	ErrCertChanged = errors.New("pool: that computer's certificate changed since hello")
	// ErrCodeMismatch means the code typed or confirmed on the joining
	// computer is not the one its pending hello produced.
	ErrCodeMismatch = errors.New("pool: the codes do not match")
	// ErrNotConfirmed means the person at the joining computer did not
	// confirm the code in time.
	ErrNotConfirmed = errors.New("pool: the other computer did not confirm the code")
	// ErrRejected means the person at the joining computer said the codes
	// do not match.
	ErrRejected = errors.New("pool: the other computer said the codes do not match")
)

// JoinState is what the joining computer shows while it waits.
type JoinState struct {
	Open      bool
	Code      string // set once an existing member has said hello and revealed its nonce
	FromName  string // the name of that member
	Confirmed bool   // the person here confirmed Code matches the other screen
	Joined    bool
	Until     time.Time
	// Expected is set while the window was opened for one computer, which
	// is confirmed without a code (Extension.ExpectedLocked).
	Expected bool
	// Asked is set when the window opened because another computer asked
	// to connect, rather than from this one.
	Asked bool
	// Error is why the last such window ended, if it failed; a code the
	// extension chose.
	Error string
}

// pendingHello is the one pairing session a waiting computer remembers.
type pendingHello struct {
	der       []byte
	fp        string
	name      string
	session   string // this computer's random ID for the session, hex
	commit    []byte // the approver's commitment to its nonce
	nonce     []byte // this computer's nonce
	code      string // set once the approver revealed a nonce matching commit
	confirmed bool
	at        time.Time
}

// helloSeen is what an approver captured at Hello, keyed by the waiting ID.
type helloSeen struct {
	der     []byte
	id      string
	name    string
	addr    string
	session string
	at      time.Time
}

type wireMember struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Fingerprint string `json:"fingerprint"`
	Addr        string `json:"addr"`
	ChangedAt   int64  `json:"changed_at"` // Unix milliseconds
}

type helloBody struct {
	Name   string `json:"name"`
	Commit string `json:"commit"` // hex SHA-256 commitment to the approver's nonce
}

type helloReply struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Nonce   string `json:"nonce"`   // the joiner's nonce, hex
	Session string `json:"session"` // the joiner's session ID, hex
}

type revealBody struct {
	Session string `json:"session"`
	Nonce   string `json:"nonce"` // the approver's nonce, hex
}

type welcomeBody struct {
	Session        string        `json:"session"`
	Members        []wireMember  `json:"members"`
	Removals       []wireRemoval `json:"removals"`
	ModelInUse     string        `json:"model_in_use"`
	ModelChangedAt int64         `json:"model_changed_at"` // Unix milliseconds
	Port           int           `json:"port"`
	// Extra is what the approver's extension added (WelcomeExtra).
	Extra Extra `json:"-"`
}

// MarshalJSON adds Extra's members to the welcome's own.
func (b welcomeBody) MarshalJSON() ([]byte, error) {
	type plain welcomeBody
	return withExtra(plain(b), b.Extra)
}

// UnmarshalJSON keeps the members the welcome has no field for as Extra.
func (b *welcomeBody) UnmarshalJSON(data []byte) error {
	type plain welcomeBody
	var p plain
	if err := json.Unmarshal(data, &p); err != nil {
		return err
	}
	*b = welcomeBody(p)
	b.Extra = extraOf(data, p)
	return nil
}

type whoBody struct {
	Name string `json:"name"`
	ID   string `json:"id"`
}

// Node is this computer's side of the pool: the join window, the pairing
// protocol and the member checks on /pool/v1/*.
type Node struct {
	id   *Identity
	st   *store.Store
	d    Discovery
	port int // this node's pool listener port

	mu         sync.Mutex
	joinOpen   bool
	joinUntil  time.Time
	joinGen    int
	stopAdv    func()
	timer      *time.Timer
	pending    *pendingHello
	rejectedFP string // the approver of the session the person here said No to
	joined     bool

	refusals     []time.Time
	blockedUntil time.Time
	seen         map[string]helloSeen
	onChange     []func()
	localChat    http.Handler // answers forwarded chat requests (route.go)
	jobs         http.Handler // runs a piece of a member's job (SetJobs)
	accept       func() bool  // whether this computer takes forwarded work now (route.go)

	ext Extension // what this build adds to the node (extension.go)

	wk wakes      // waking members that are asleep (wake.go)
	hb heartbeats // status heartbeats and what members last said (status.go)

	ph                phonePairing // the phone pairing window (phonepair.go)
	phoneFails        []time.Time  // failed phone pairing tries, for the block
	phoneBlockedUntil time.Time
	phoneAPI          http.Handler // the server's phone models and chat (phoneapi.go)

	wake waking // whether this computer has caught up with the pool (phoneapi.go)

	vis visibility // whether other computers can find this one (visible.go)

	worker workerTunnels // the tunnels to this computer's combining worker (tunnel.go)
	host   hostTunnels   // the tunnels this computer opened to workers (tunnel.go)

	windows windowSide // apps used from another computer (window.go)
	files   windowSide // files kept for another computer (window.go)
}

// NewNode makes a node. port is the port its pool listener uses.
func NewNode(id *Identity, st *store.Store, d Discovery, port int) *Node {
	n := &Node{id: id, st: st, d: d, port: port, seen: map[string]helloSeen{}}
	// Just started: phones wait until a member has been heard from.
	now := wallNow()
	n.wake.waitFrom, n.wake.observed = now, now
	n.ext = extensionFor(n)
	return n
}

// OnChange adds a function called after the join window opens or closes
// (including when it expires) and after the pool's shared state (its
// members or the model in use) changes. Each is called, in the order
// added, without the node's lock held, so it may call back into the node.
func (n *Node) OnChange(f func()) {
	n.mu.Lock()
	n.onChange = append(n.onChange, f)
	n.mu.Unlock()
}

func (n *Node) changed() {
	n.ext.Reset()
	n.closeTunnelsOfFormerMembers()
	if n.ext.Paused() {
		// Paused: tunnels already open end now, and new ones are refused
		// (serveTunnel).
		n.closeAllTunnels()
	}
	n.mu.Lock()
	fs := n.onChange
	n.mu.Unlock()
	for _, f := range fs {
		f()
	}
	n.ext.Changed()
}

// Self is this computer's pool ID and name.
func (n *Node) Self() (id, name string) { return n.id.ID, n.id.Name }

// OpenJoin advertises this computer as waiting to join for JoinWindow.
// While the window is already open it does nothing, so a pending hello and
// its code stay as they are. An extension may refuse it (Refuses).
func (n *Node) OpenJoin() error {
	if err := n.ext.Refuses(ChangeOpenJoin, ""); err != nil {
		return err
	}
	n.mu.Lock()
	if n.windowOpenLocked(time.Now()) {
		n.vis.asked = false // the person is waiting for it now
		n.mu.Unlock()
		return nil
	}
	n.closeJoinLocked()
	n.pending = nil
	announced := n.vis.stop != nil || n.vis.starting
	n.mu.Unlock()

	var stop func() // a findable computer is announced already
	if !announced {
		var err error
		stop, err = n.d.Advertise(context.Background(), Waiting{
			ID:   n.id.ID,
			Name: n.id.Name,
			Addr: net.JoinHostPort("", strconv.Itoa(n.port)),
		})
		if err != nil {
			return fmt.Errorf("pool: advertise: %w", err)
		}
	}

	n.mu.Lock()
	defer n.changed()
	defer n.mu.Unlock()
	n.closeJoinLocked() // in case another OpenJoin raced in
	n.joinGen++
	gen := n.joinGen
	n.joinOpen = true
	n.joinUntil = time.Now().Add(JoinWindow)
	n.stopAdv = stop
	n.pending = nil
	n.joined = false
	n.vis.asked = false
	n.ext.JoinOpenedLocked()
	n.timer = time.AfterFunc(JoinWindow, func() {
		n.mu.Lock()
		expired := n.joinGen == gen
		if expired {
			n.closeJoinLocked()
			n.pending = nil
		}
		n.mu.Unlock()
		if expired {
			n.changed()
		}
	})
	return nil
}

// CloseJoin stops waiting to join and forgets any hello.
func (n *Node) CloseJoin() {
	n.mu.Lock()
	n.closeJoinLocked()
	n.pending = nil
	n.mu.Unlock()
	n.changed()
}

func (n *Node) closeJoinLocked() {
	n.joinOpen = false
	n.rejectedFP = ""
	n.ext.JoinClosedLocked()
	n.joinGen++
	if n.timer != nil {
		n.timer.Stop()
		n.timer = nil
	}
	if n.stopAdv != nil {
		n.stopAdv()
		n.stopAdv = nil
	}
}

func (n *Node) windowOpenLocked(now time.Time) bool {
	return n.joinOpen && now.Before(n.joinUntil)
}

// pendingLocked is the pending hello, or nil once the window has closed or
// lapsed (the expiry timer may not have fired yet).
func (n *Node) pendingLocked(now time.Time) *pendingHello {
	if !n.windowOpenLocked(now) {
		return nil
	}
	return n.pending
}

// ConfirmCode records that the person at this (joining) computer checked the
// code on screen matches the other computer's. Only a confirmed hello can be
// followed by a welcome. A wrong code counts as a failed join.
func (n *Node) ConfirmCode(code string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	now := time.Now()
	p := n.pendingLocked(now)
	if p == nil || p.code == "" {
		return ErrNoHello
	}
	if normCode(code) != normCode(p.code) {
		n.refuseJoinLocked(now)
		return ErrCodeMismatch
	}
	p.confirmed = true
	return nil
}

// RejectHello drops the pending hello. The window stays open, so another
// computer may say hello. The approver's welcome is then answered "rejected"
// until another hello arrives or the window closes.
func (n *Node) RejectHello() {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.pending != nil {
		n.rejectedFP = n.pending.fp
		if n.vis.asked {
			// Nobody here opened this window: asking over and over ends
			// in the same block as failed tries.
			n.vis.rejectedAt = time.Now()
			n.refuseJoinLocked(n.vis.rejectedAt)
		}
	}
	n.pending = nil
}

func normCode(s string) string {
	return strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(s), "-", ""))
}

// JoinState reports the join window.
func (n *Node) JoinState() JoinState {
	n.mu.Lock()
	defer n.mu.Unlock()
	now := time.Now()
	js := JoinState{Open: n.windowOpenLocked(now), Joined: n.joined, Asked: n.vis.asked}
	if js.Open {
		js.Until = n.joinUntil
	}
	n.ext.JoinStateLocked(&js)
	if p := n.pendingLocked(now); p != nil && p.code != "" {
		js.Code = p.code
		js.FromName = p.name
		js.Confirmed = p.confirmed
	}
	return js
}

// Nearby lists computers waiting to join, minus this one and current members.
func (n *Node) Nearby(ctx context.Context) ([]Waiting, error) {
	ws, err := n.d.Browse(ctx, nearbyWait)
	if err != nil {
		return nil, err
	}
	members, err := n.st.Members()
	if err != nil {
		return nil, err
	}
	skip := map[string]bool{n.id.ID: true}
	for _, m := range members {
		skip[m.ID] = true
	}
	out := []Waiting{}
	for _, w := range ws {
		if !skip[w.ID] {
			out = append(out, w)
		}
	}
	found := map[string]Waiting{}
	for _, w := range out {
		found[w.ID] = w
	}
	n.mu.Lock()
	n.vis.found, n.vis.foundAt = found, time.Now()
	n.mu.Unlock()
	return out, nil
}

// Hello introduces this computer to a waiting one and returns the pairing
// code both screens show. It commits to a fresh nonce, takes the waiting
// computer's nonce, then reveals its own (see code.go). The certificate is
// not verified here: the person comparing the two codes is the check, and
// Approve pins the certificate seen now.
func (n *Node) Hello(ctx context.Context, w Waiting) (string, error) {
	return n.hello(ctx, w, func([]byte) error { return nil })
}

// hello is Hello with verify seeing the waiting computer's certificate at
// the first call, so a caller can pin it to the one it expects.
func (n *Node) hello(ctx context.Context, w Waiting, verify func(der []byte) error) (string, error) {
	nA := newNonce()
	var reply helloReply
	res, err := n.call(ctx, http.MethodPost, w.Addr, "/pool/v1/hello",
		helloBody{Name: n.id.Name, Commit: hex.EncodeToString(commitment(n.id.DER, nA))}, &reply,
		verify)
	if errors.Is(err, ErrCertChanged) {
		return "", ErrCertChanged
	}
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrJoinClosed, err)
	}
	switch {
	case res.status == http.StatusConflict && res.code == "hello_pending":
		return "", ErrBusy
	case res.status == http.StatusForbidden:
		return "", ErrJoinClosed
	case res.status != http.StatusOK:
		return "", fmt.Errorf("pool: hello: unexpected status %d", res.status)
	}
	captured := res.peer
	if captured == nil {
		return "", errors.New("pool: hello: no certificate")
	}
	fp := Fingerprint(captured)
	if fp == n.id.Fingerprint {
		return "", errors.New("pool: hello: that is this computer")
	}
	if reply.ID != fp[:16] || w.ID != fp[:16] {
		return "", fmt.Errorf("pool: hello: the computer at %s is not the one advertised", w.Addr)
	}
	name, ok := cleanName(reply.Name)
	if !ok {
		return "", errors.New("pool: hello: bad name in reply")
	}
	nJ, err := hex.DecodeString(reply.Nonce)
	if err != nil || len(nJ) != nonceLen || !isSessionID(reply.Session) {
		return "", errors.New("pool: hello: bad reply")
	}

	var revealed struct {
		OK bool `json:"ok"`
	}
	res, err = n.call(ctx, http.MethodPost, w.Addr, "/pool/v1/reveal",
		revealBody{Session: reply.Session, Nonce: hex.EncodeToString(nA)}, &revealed,
		func(der []byte) error {
			if !bytes.Equal(der, captured) {
				return ErrCertChanged
			}
			return nil
		})
	if errors.Is(err, ErrCertChanged) {
		return "", ErrCertChanged
	}
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrJoinClosed, err)
	}
	switch {
	case res.status == http.StatusForbidden:
		return "", ErrJoinClosed
	case res.status != http.StatusOK || !revealed.OK:
		return "", fmt.Errorf("pool: reveal: unexpected status %d", res.status)
	}

	n.mu.Lock()
	n.seen[w.ID] = helloSeen{der: captured, id: fp[:16], name: name, addr: w.Addr, session: reply.Session, at: time.Now()}
	n.mu.Unlock()
	return PairingCode2(n.id.DER, captured, nA, nJ), nil
}

// Approve welcomes a computer this node said hello to, after the person has
// checked the codes match, and adds it as a member.
func (n *Node) Approve(ctx context.Context, id string) error {
	if err := n.ext.Refuses(ChangeApprove, id); err != nil {
		return err
	}
	n.mu.Lock()
	s, ok := n.seen[id]
	if ok && time.Since(s.at) > JoinWindow {
		delete(n.seen, id)
		ok = false
	}
	n.mu.Unlock()
	if !ok {
		return ErrNoHello
	}
	fp := Fingerprint(s.der)
	welcome, err := n.welcomeFor(s)
	if err != nil {
		return err
	}
	if err := n.sendWelcome(ctx, s, welcome, approveWaitLimit); err != nil {
		return err
	}

	now := time.Now()
	if err := n.st.PutMember(store.Member{ID: s.id, Name: s.name, Fingerprint: fp, Addr: s.addr, AddedAt: now, ChangedAt: stamp(now)}); err != nil {
		return err
	}
	n.mu.Lock()
	delete(n.seen, id)
	n.mu.Unlock()
	n.changed()
	n.Nudge() // so each sees how the other is at once
	return nil
}

// welcomeFor is the welcome for the computer seen at hello: the pool's
// members but that computer, the removals but its own, the model in use and
// what the extension adds.
func (n *Node) welcomeFor(s helloSeen) (welcomeBody, error) {
	fp := Fingerprint(s.der)
	// The pool's model starts as this computer's choice if it has none yet.
	if _, err := SeedModelInUse(n.st); err != nil {
		return welcomeBody{}, err
	}
	sh, err := LoadShared(n.st)
	if err != nil {
		return welcomeBody{}, err
	}
	welcome := welcomeBody{Session: s.session, Members: []wireMember{}, Removals: []wireRemoval{},
		ModelInUse: sh.ModelInUse, ModelChangedAt: store.Millis(sh.ModelChangedAt), Port: n.port}
	for _, m := range sh.Members {
		if m.Fingerprint != fp {
			welcome.Members = append(welcome.Members, toWireMember(m))
		}
	}
	for _, r := range sh.Removals {
		if r.ID != s.id { // an old removal of the computer joining now no longer holds
			welcome.Removals = append(welcome.Removals, toWireRemoval(r))
		}
	}
	extra, err := n.ext.WelcomeExtra()
	if err != nil {
		return welcomeBody{}, err
	}
	welcome.Extra = extra
	return welcome, nil
}

// sendWelcome sends welcome to the computer seen at hello, pinned to its
// certificate, asking again while its person has not confirmed the code,
// for at most wait.
func (n *Node) sendWelcome(ctx context.Context, s helloSeen, welcome welcomeBody, wait time.Duration) error {
	pin := func(der []byte) error {
		if !bytes.Equal(der, s.der) {
			return ErrCertChanged
		}
		return nil
	}
	deadline := time.Now().Add(wait)
	for {
		var reply struct {
			OK bool `json:"ok"`
		}
		res, err := n.call(ctx, http.MethodPost, s.addr, "/pool/v1/welcome",
			welcome, &reply, pin)
		if errors.Is(err, ErrCertChanged) {
			return ErrCertChanged
		}
		if err != nil {
			return fmt.Errorf("%w: %v", ErrJoinClosed, err)
		}
		if res.status == http.StatusOK && reply.OK {
			if !bytes.Equal(res.peer, s.der) { // the pin above already checked this
				return ErrCertChanged
			}
			break
		}
		if res.status == http.StatusConflict && res.code == "not_confirmed" {
			if time.Now().Add(approveRetryEvery).After(deadline) {
				return ErrNotConfirmed
			}
			t := time.NewTimer(approveRetryEvery)
			select {
			case <-ctx.Done():
				t.Stop()
				return fmt.Errorf("%w: %v", ErrNotConfirmed, ctx.Err())
			case <-t.C:
			}
			continue
		}
		if res.status == http.StatusConflict && res.code == "rejected" {
			return ErrRejected
		}
		if res.status == http.StatusForbidden {
			return ErrJoinClosed
		}
		return fmt.Errorf("pool: welcome: unexpected status %d", res.status)
	}
	return nil
}

// Remove takes a computer out of this node's pool. It is refused on member
// routes straight away, and the removal is recorded so it spreads to the
// other members. It returns store.ErrNoMember if there is no such member.
// An extension may refuse it (Refuses).
//
// The removed computer is told straight away, in one heartbeat carrying the
// removal, so it forgets the pool. Without this, in a pool of two it would
// never learn: this computer has no members left, so it sends no heartbeats
// and stops serving, and the removed one would keep its pool side open and
// show this computer as away forever. If the removed computer cannot be
// reached (asleep, say), it learns when it next reaches any member that
// knows of the removal, or never if there is none; waiting for it here
// would mean a computer that is away could not be removed (G7), so that is
// accepted.
func (n *Node) Remove(id string) error {
	if err := n.ext.Refuses(ChangeRemove, id); err != nil {
		return err
	}
	var removed store.Member
	err := n.st.Update(func(tx *store.Tx) error {
		members, err := tx.Members()
		if err != nil {
			return err
		}
		for _, m := range members {
			if m.ID == id {
				removed = m
				if err := n.ext.MemberRemovedTx(tx, m.ID); err != nil {
					return err
				}
				return tx.PutRemoval(store.Removal{ID: m.ID, Fingerprint: m.Fingerprint, RemovedAt: stamp(time.Now())})
			}
		}
		return store.ErrNoMember
	})
	if err != nil {
		return err
	}
	n.tellRemoved(removed)
	n.changed()
	return nil
}

// RemovePhone takes a phone out of the pool. The removal spreads to the other
// members with the shared state, like a removed computer's. It returns
// store.ErrNoPhone if there is no such phone. An extension may refuse it
// (Refuses).
func (n *Node) RemovePhone(id string) error {
	if err := n.ext.Refuses(ChangeRemovePhone, id); err != nil {
		return err
	}
	err := n.st.Update(func(tx *store.Tx) error {
		phones, err := tx.Phones()
		if err != nil {
			return err
		}
		for _, p := range phones {
			if p.ID == id {
				// Never earlier than the phone's own change, or a computer whose
				// clock runs ahead would send the phone back past the removal.
				at := stamp(time.Now())
				if floor := p.ChangedAt.Add(time.Millisecond); floor.After(at) {
					at = floor
				}
				return tx.PutPhoneRemoval(store.Removal{ID: p.ID, Fingerprint: p.KeyHash, RemovedAt: at})
			}
		}
		return store.ErrNoPhone
	})
	if err != nil {
		return err
	}
	n.changed()
	return nil
}

// tellRemoveTimeout bounds the one call telling a removed computer.
const tellRemoveTimeout = 2500 * time.Millisecond

// tellRemoved makes one best-effort heartbeat to a computer just removed,
// pinned to its certificate. The shared state it carries holds the removal;
// the removed computer still counts this one as a member, so it takes the
// removal in and forgets the pool.
func (n *Node) tellRemoved(m store.Member) {
	if m.Addr == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), tellRemoveTimeout)
	defer cancel()
	n.sendStatus(ctx, m, n.ext.RemovalBody(m, n.heartbeatBody(ctx), m.ID))
}

// Ping asks a member for its name over mutual TLS, pinning its certificate.
func (n *Node) Ping(ctx context.Context, m store.Member) (string, error) {
	var reply whoBody
	res, err := n.call(ctx, http.MethodGet, m.Addr, "/pool/v1/ping", nil, &reply, pinMember(m.Fingerprint))
	if err != nil {
		return "", fmt.Errorf("pool: ping %s: %w", m.Name, err)
	}
	if res.status == http.StatusForbidden {
		return "", ErrNotMember
	}
	if res.status != http.StatusOK {
		return "", fmt.Errorf("pool: ping %s: unexpected status %d", m.Name, res.status)
	}
	name, ok := cleanName(reply.Name)
	if !ok {
		return "", fmt.Errorf("pool: ping %s: bad name in reply", m.Name)
	}
	return name, nil
}

// TLSConfig is the pool listener's TLS config. It asks every client for a
// certificate but does not need one, and accepts any at the handshake: the
// handler decides what the certificate may do. Computers present theirs;
// phones present none.
func (n *Node) TLSConfig() *tls.Config {
	return &tls.Config{
		Certificates: []tls.Certificate{n.id.Cert},
		ClientAuth:   tls.RequestClientCert,
		MinVersion:   tls.VersionTLS13,
	}
}

// Handler serves /phone/v1/* to phones (phonepair.go) and /pool/v1/* to
// computers presenting a certificate, and refuses everything else with 403.
func (n *Node) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/phone/v1" || strings.HasPrefix(r.URL.Path, "/phone/v1/") {
			n.servePhone(w, r)
			return
		}
		if r.TLS == nil || len(r.TLS.PeerCertificates) == 0 {
			writeError(w, "not_a_member")
			return
		}
		peer := r.TLS.PeerCertificates[0].Raw
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/pool/v1/hello":
			n.serveHello(w, r, peer)
		case r.Method == http.MethodPost && r.URL.Path == "/pool/v1/reveal":
			n.serveReveal(w, r, peer)
		case r.Method == http.MethodPost && r.URL.Path == "/pool/v1/welcome":
			n.serveWelcome(w, r, peer)

		case r.Method == http.MethodGet && r.URL.Path == "/pool/v1/ping":
			n.servePing(w, peer)
		case r.Method == http.MethodPost && r.URL.Path == "/pool/v1/status":
			n.serveStatus(w, r, peer)
		case r.Method == http.MethodPost && r.URL.Path == "/pool/v1/chat":
			n.serveChat(w, r, peer)
		case r.Method == http.MethodPost && r.URL.Path == "/pool/v1/job":
			n.serveJob(w, r, peer)
		case r.Method == http.MethodGet && r.URL.Path == "/pool/v1/rpc":
			n.serveTunnel(w, r, peer)
		case r.Method == http.MethodGet && r.URL.Path == WindowPath:
			n.serveSide(w, r, peer, &n.windows, WindowProtocol, "apps_off")
		case r.Method == http.MethodGet && r.URL.Path == FilesPath:
			n.serveSide(w, r, peer, &n.files, FilesProtocol, "storage_off")
		default:
			if !n.ext.Serve(w, r, peer) {
				writeError(w, "not_a_member")
			}
		}
	})
}

func (n *Node) serveHello(w http.ResponseWriter, r *http.Request, peer []byte) {
	var body helloBody
	decodeErr := readJSON(w, r, &body)
	name, nameOK := cleanName(body.Name)
	commit, commitErr := hex.DecodeString(body.Commit)
	commitOK := commitErr == nil && len(commit) == sha256.Size
	fp := Fingerprint(peer)

	n.mu.Lock()
	now := time.Now()
	if now.Before(n.blockedUntil) || (n.vis.asked && fp == n.rejectedFP && now.Sub(n.vis.rejectedAt) < askAgainAfter) {
		n.mu.Unlock()
		writeError(w, "join_closed")
		return
	}
	if !n.windowOpenLocked(now) && n.vis.stop != nil && now.Before(n.vis.until) &&
		decodeErr == nil && nameOK && commitOK && fp != n.id.Fingerprint {
		n.openAskedLocked(now) // findable: the app here asks its person
	}
	if !n.windowOpenLocked(now) || decodeErr != nil || !nameOK || !commitOK || fp == n.id.Fingerprint {
		n.refuseJoinLocked(now)
		n.mu.Unlock()
		writeError(w, "join_closed")
		return
	}
	if p := n.pending; p != nil && p.fp != fp && n.ext.ExpectedLocked(fp, now) && !p.confirmed {
		// The computer this window was opened for takes the place of
		// another's hello the person has not confirmed: that one only
		// stood in its way.
		n.pending = nil
	}
	if p := n.pending; p != nil && p.fp != fp && n.vis.asked && p.code == "" && now.Sub(p.at) > unrevealedFor {
		n.pending = nil // it asked and never finished asking
	}
	if p := n.pending; p != nil {
		if p.fp != fp {
			// The first computer's session holds until it is rejected, joined
			// or the window closes, so nobody can swap the code the person is
			// comparing.
			n.mu.Unlock()
			writeJSON(w, http.StatusConflict, map[string]string{"error": "hello_pending"})
			return
		}
		// The same computer again: start a fresh session. Every
		// replacement counts as a failed join, revealed or not, because
		// each new session is one more try at matching a code chosen
		// elsewhere. Without this a device could restart sessions at
		// network speed until its code equals the one shown. The computer
		// the window was opened for is not counted: its hello is
		// confirmed by its pinned certificate, not by a code.
		if !n.ext.ExpectedLocked(fp, now) {
			n.refuseJoinLocked(now)
		}
		if now.Before(n.blockedUntil) {
			n.mu.Unlock()
			writeError(w, "join_closed")
			return
		}
	}
	session := hex.EncodeToString(newNonce()[:16])
	nonce := newNonce()
	n.rejectedFP = ""
	n.pending = &pendingHello{der: bytes.Clone(peer), fp: fp, name: name,
		session: session, commit: commit, nonce: nonce, at: now}
	n.mu.Unlock()

	writeJSON(w, http.StatusOK, helloReply{Name: n.id.Name, ID: n.id.ID,
		Nonce: hex.EncodeToString(nonce), Session: session})
}

// serveReveal takes the approver's nonce, checks it against the commitment
// from its hello, and only then works out the code to show.
func (n *Node) serveReveal(w http.ResponseWriter, r *http.Request, peer []byte) {
	var body revealBody
	decodeErr := readJSON(w, r, &body)
	nonce, nonceErr := hex.DecodeString(body.Nonce)
	fp := Fingerprint(peer)

	n.mu.Lock()
	defer n.mu.Unlock()
	now := time.Now()
	if now.Before(n.blockedUntil) {
		writeError(w, "join_closed")
		return
	}
	p := n.pendingLocked(now)
	if p == nil || fp != p.fp {
		n.refuseJoinLocked(now)
		writeError(w, "join_closed")
		return
	}
	if decodeErr != nil || nonceErr != nil || body.Session != p.session || p.code != "" ||
		!commitmentMatches(p.commit, peer, nonce) {
		// The session is over: a nonce that does not match its commitment
		// was chosen after the fact.
		n.refuseJoinLocked(now)
		n.pending = nil
		writeError(w, "join_closed")
		return
	}
	p.code = PairingCode2(p.der, n.id.DER, nonce, p.nonce)
	if n.ext.ExpectedLocked(p.fp, now) {
		// The hello comes from the computer this window was opened for:
		// that stands in for the person's Confirm.
		p.confirmed = true
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (n *Node) serveWelcome(w http.ResponseWriter, r *http.Request, peer []byte) {
	var body welcomeBody
	decodeErr := readJSONLimit(w, r, &body, maxWelcomeBytes)
	fp := Fingerprint(peer)
	host, _, hostErr := net.SplitHostPort(r.RemoteAddr)

	joined := false
	defer func() { // runs after the unlock below
		if joined {
			n.changed()
		}
	}()
	n.mu.Lock()
	defer n.mu.Unlock()
	now := time.Now()
	if now.Before(n.blockedUntil) {
		writeError(w, "join_closed")
		return
	}
	p := n.pendingLocked(now)
	if p == nil || fp != p.fp {
		if fp == n.rejectedFP && n.windowOpenLocked(now) {
			// The person here said the codes don't match. Not a failure:
			// the approver is told and stops asking.
			writeJSON(w, http.StatusConflict, map[string]string{"error": "rejected"})
			return
		}
		n.refuseJoinLocked(now)
		writeError(w, "join_closed")
		return
	}
	if body.Session != p.session || p.code == "" {
		n.refuseJoinLocked(now)
		writeError(w, "join_closed")
		return
	}
	if !p.confirmed {
		// The right computer, but the person here has not confirmed the
		// code yet. Not a failure: the approver asks again.
		writeJSON(w, http.StatusConflict, map[string]string{"error": "not_confirmed"})
		return
	}
	listed, listOK := n.welcomeMembers(body.Members, fp)
	if decodeErr != nil || hostErr != nil || host == "" ||
		body.Port < 1 || body.Port > 65535 || !listOK {
		n.refuseJoinLocked(now)
		writeError(w, "join_closed")
		return
	}

	// The listed members and removals go through the pool's merge. A
	// removal of this computer is ignored: the welcome itself shows it is
	// in the pool now. The pool's model is taken whatever this computer
	// chose before, so joining never changes the pool's model. The
	// approver goes in last, dated now, because it just vouched for this
	// computer. All of it is one change, with the time this computer
	// joined, so an older removal of it is not taken as current.
	in := Shared{Members: listed, Removals: fromWireRemovals(body.Removals)}
	approver := store.Member{
		ID:          fp[:16],
		Name:        p.name,
		Fingerprint: fp,
		Addr:        net.JoinHostPort(host, strconv.Itoa(body.Port)),
		AddedAt:     now,
		ChangedAt:   stamp(now),
	}
	extTx, extAfter, extOK := n.ext.WelcomeLocked(fp, body.Extra, now)
	if !extOK {
		n.refuseJoinLocked(now)
		writeError(w, "join_closed")
		return
	}
	err := n.st.Update(func(tx *store.Tx) error {
		had, err := tx.Members()
		if err != nil {
			return err
		}
		if err := tx.SetPoolSetting(JoinedAtKey, "", stamp(now)); err != nil {
			return err
		}
		if _, _, err := mergeTx(tx, n.id.ID, in, now, n.ext); err != nil {
			return err
		}
		// A computer already working with others keeps their model when
		// one more connects to it.
		if len(had) == 0 && ValidModelName(body.ModelInUse) {
			at := clampTime(store.FromMillis(body.ModelChangedAt), now)
			if at.IsZero() {
				at = stamp(now)
			}
			if err := tx.SetPoolSetting(ModelInUseKey, body.ModelInUse, at); err != nil {
				return err
			}
			if err := tx.SetSetting(LocalModelKey, body.ModelInUse); err != nil {
				return err
			}
		}
		if extTx != nil {
			if err := extTx(tx); err != nil {
				return err
			}
		}
		return tx.PutMember(approver)
	})
	if errors.Is(err, ErrWelcomeRefused) {
		n.refuseJoinLocked(now)
		writeError(w, "join_closed")
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "store"})
		return
	}
	if extAfter != nil {
		extAfter()
	}
	n.joined = true
	joined = true
	n.closeJoinLocked()
	n.pending = nil
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// welcomeMembers checks the members listed in a welcome and turns them into
// store rows, leaving out this computer and the approver.
func (n *Node) welcomeMembers(in []wireMember, approverFP string) ([]store.Member, bool) {
	now := time.Now()
	var out []store.Member
	for _, m := range in {
		name, ok := cleanName(m.Name)
		if !ok || !isFingerprint(m.Fingerprint) || m.ID != m.Fingerprint[:16] {
			return nil, false
		}
		if h, p, err := net.SplitHostPort(m.Addr); err != nil || h == "" || p == "" {
			return nil, false
		}
		if m.Fingerprint == n.id.Fingerprint || m.Fingerprint == approverFP {
			continue
		}
		out = append(out, store.Member{ID: m.ID, Name: name, Fingerprint: m.Fingerprint, Addr: m.Addr,
			AddedAt: now, ChangedAt: store.FromMillis(m.ChangedAt)})
	}
	return out, true
}

func (n *Node) servePing(w http.ResponseWriter, peer []byte) {
	m, ok, err := n.st.MemberByFingerprint(Fingerprint(peer))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "store"})
		return
	}
	if !ok {
		writeError(w, "not_a_member")
		return
	}
	if n.refuseMember(w, m.ID, false) {
		return
	}
	writeJSON(w, http.StatusOK, whoBody{Name: n.id.Name, ID: n.id.ID})
}

// refuseJoinLocked counts a refused hello or welcome and starts the block
// once there have been joinRefusalLimit within joinRefusalWindow.
func (n *Node) refuseJoinLocked(now time.Time) {
	cutoff := now.Add(-joinRefusalWindow)
	keep := n.refusals[:0]
	for _, t := range n.refusals {
		if t.After(cutoff) {
			keep = append(keep, t)
		}
	}
	n.refusals = append(keep, now)
	if len(n.refusals) >= joinRefusalLimit {
		n.blockedUntil = now.Add(joinBlockFor)
		n.refusals = nil
	}
}

// clientTLS is the TLS config for reaching another computer: it presents
// this node's certificate, and verify sees the server's certificate during
// the handshake (to pin or capture it). Chain verification is off; verify is
// the whole check.
func (n *Node) clientTLS(verify func(der []byte) error) *tls.Config {
	return &tls.Config{
		Certificates:       []tls.Certificate{n.id.Cert},
		InsecureSkipVerify: true, // verify pins or captures the certificate
		MinVersion:         tls.VersionTLS13,
		VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
			if len(raw) == 0 {
				return errors.New("pool: no server certificate")
			}
			return verify(raw[0])
		},
	}
}

// pinMember is a clientTLS verify that accepts only the certificate whose
// fingerprint is fp.
func pinMember(fp string) func(der []byte) error {
	return func(der []byte) error {
		if Fingerprint(der) != fp {
			return errors.New("pool: certificate does not match the member")
		}
		return nil
	}
}

// callResult is what came back from call: the status, the "error" code of a
// non-200 JSON reply, and the server's certificate.
type callResult struct {
	status    int
	code      string
	removedAt int64 // with code "removed": when, in Unix milliseconds
	peer      []byte
}

// call sends one request to addr over mutual TLS, presenting this node's
// certificate. verify sees the server's certificate during the handshake; an
// error it returns comes back from call (errors.Is works). A 200 reply is
// decoded into out. Connections are never reused, so verify runs on every
// call.
func (n *Node) call(ctx context.Context, method, addr, path string, in, out any, verify func(der []byte) error) (callResult, error) {
	return n.callLimit(ctx, method, addr, path, in, out, verify, maxBodyBytes)
}

// callLimit is call with a cap on the reply body other than maxBodyBytes.
func (n *Node) callLimit(ctx context.Context, method, addr, path string, in, out any, verify func(der []byte) error, limit int64) (callResult, error) {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return callResult{}, err
		}
		body = bytes.NewReader(b)
	}
	tr := &http.Transport{
		TLSClientConfig:     n.clientTLS(verify),
		DisableKeepAlives:   true,
		TLSHandshakeTimeout: callTimeout,
	}
	defer tr.CloseIdleConnections()
	client := &http.Client{
		Transport:     tr,
		Timeout:       callTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	p, q, _ := strings.Cut(path, "?")
	u := url.URL{Scheme: "https", Host: addr, Path: p, RawQuery: q}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return callResult{}, err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		return callResult{}, err
	}
	defer resp.Body.Close()
	res := callResult{status: resp.StatusCode}
	if resp.TLS != nil && len(resp.TLS.PeerCertificates) > 0 {
		res.peer = bytes.Clone(resp.TLS.PeerCertificates[0].Raw)
	}
	dec := json.NewDecoder(io.LimitReader(resp.Body, limit))
	if resp.StatusCode == http.StatusOK {
		if out != nil {
			if err := dec.Decode(out); err != nil {
				return res, fmt.Errorf("pool: bad reply: %w", err)
			}
		}
	} else {
		var e struct {
			Error     string `json:"error"`
			RemovedAt int64  `json:"removed_at"`
		}
		if dec.Decode(&e) == nil {
			res.code, res.removedAt = e.Error, e.RemovedAt
		}
	}
	return res, nil
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) error {
	return readJSONLimit(w, r, v, maxBodyBytes)
}

func readJSONLimit(w http.ResponseWriter, r *http.Request, v any, limit int64) error {
	return json.NewDecoder(http.MaxBytesReader(w, r.Body, limit)).Decode(v)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code string) {
	writeJSON(w, http.StatusForbidden, map[string]string{"error": code})
}

// cleanName drops control characters, trims and caps a name from the wire.
func cleanName(s string) (string, bool) {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s))
	if r := []rune(s); len(r) > maxNameLen {
		s = string(r[:maxNameLen])
	}
	return s, s != ""
}

// isSessionID reports whether s looks like a session ID from serveHello.
func isSessionID(s string) bool {
	if len(s) != 32 || strings.ToLower(s) != s {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func isFingerprint(s string) bool {
	if len(s) != 64 || strings.ToLower(s) != s {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}
