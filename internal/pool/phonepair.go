package pool

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"aigate/internal/apierr"
	"aigate/internal/store"
)

// A phone pairs with the pool by scanning a QR code on any member. The code
// carries this computer's fingerprint (the phone pins it), a one-time secret
// and the addresses to try. The phone and this computer then agree a
// six-character code by commit and reveal, as two computers do (code.go), and
// the person allows the code here before the phone gets a key. Trace Chat
// follows this wire format byte for byte, so the handlers below are its
// reference: change them only together with the apps.

// PhoneInviteFor is how long a QR code can start a pairing. A variable so
// tests can shorten it.
var PhoneInviteFor = 5 * time.Minute

// phoneAllowWait is how long a phone holds the pairing once it has started:
// first to reveal its nonce, then for the person to allow the code shown.
// A variable so tests can shorten it.
var phoneAllowWait = 2 * time.Minute

// phoneAllowGrace is the least time left once the person allows.
const phoneAllowGrace = 15 * time.Second

const (
	// After phoneFailLimit failures (a wrong secret, a bad commitment or a
	// cancel) within phoneFailWindow, every phone pairing route is refused
	// for phoneBlockFor. This is separate from the computer join limit.
	phoneFailLimit  = 5
	phoneFailWindow = time.Minute
	phoneBlockFor   = time.Minute

	// phoneWrongSecretLimit wrong secrets on one invite void it.
	phoneWrongSecretLimit = 5

	phoneSecretLen = 16
	maxInviteAddrs = 4
)

var (
	// ErrNoPhoneWaiting means no phone's code is on screen to allow.
	ErrNoPhoneWaiting = errors.New("pool: no phone is waiting to be allowed")
	// ErrCodeChanged means the code allowed is not the one now showing: the
	// screen was out of date (another phone has started pairing since).
	ErrCodeChanged = errors.New("pool: the phone's code has changed")
)

// PhoneInvite is what the QR code holds, and until when it can be used.
type PhoneInvite struct {
	URL   string
	Until time.Time
}

// PhonePairingState is what the computer shows while a phone pairs.
type PhonePairingState struct {
	Open      bool
	URL       string    // while Open
	Until     time.Time // while Open: when the code or the pairing lapses
	PhoneName string    // once a phone has revealed its nonce
	Code      string    // the code both screens show
	Allowed   bool      // the person here allowed Code
	PhoneID   string    // set once the phone has its key
}

// phonePairing is the one phone pairing window. Guarded by Node.mu.
type phonePairing struct {
	open         bool
	gen          int
	until        time.Time // the invite can start a pairing until then
	secret       []byte
	url          string
	wrongSecrets int
	timer        *time.Timer
	pending      *pendingPhone // kept after a finish or reject, for the state and finish
}

// pendingPhone is the phone holding the pairing.
type pendingPhone struct {
	session    string
	name       string
	commit     []byte
	nonce      []byte // this computer's
	code       string // set at reveal
	deadline   time.Time
	allowed    bool
	rejected   bool
	phoneID    string // set once the phone has its key
	phoneNonce []byte
}

// OpenPhonePairing opens a phone pairing window and returns the QR code's
// URL. While a window is already open it returns the same invite. An
// extension may refuse it (Extension.Refuses).
func (n *Node) OpenPhonePairing() (PhoneInvite, error) {
	if err := n.ext.Refuses(ChangePairPhone, ""); err != nil {
		return PhoneInvite{}, err
	}
	n.mu.Lock()
	now := time.Now()
	if n.phonePairingOpenLocked(now) {
		inv := PhoneInvite{URL: n.ph.url, Until: n.ph.until}
		n.mu.Unlock()
		return inv, nil
	}
	secret := make([]byte, phoneSecretLen)
	if _, err := rand.Read(secret); err != nil {
		n.mu.Unlock()
		return PhoneInvite{}, err
	}
	n.closePhoneLocked()
	n.ph.pending = nil
	n.ph.open = true
	n.ph.secret = secret
	n.ph.until = now.Add(PhoneInviteFor)
	n.ph.wrongSecrets = 0
	n.ph.url = phoneInviteURL(n.id.Name, n.id.Fingerprint, hex.EncodeToString(secret), inviteAddrs(n.port))
	n.armPhoneTimerLocked(n.ph.until)
	inv := PhoneInvite{URL: n.ph.url, Until: n.ph.until}
	n.mu.Unlock()
	n.changed()
	return inv, nil
}

// ClosePhonePairing closes the phone pairing window and forgets any phone
// that was pairing.
func (n *Node) ClosePhonePairing() {
	n.mu.Lock()
	was := n.ph.open
	n.closePhoneLocked()
	n.ph.pending = nil
	n.mu.Unlock()
	if was {
		n.changed()
	}
}

// PhonePairingState reports the phone pairing window.
func (n *Node) PhonePairingState() PhonePairingState {
	n.mu.Lock()
	defer n.mu.Unlock()
	now := time.Now()
	var st PhonePairingState
	if n.phonePairingOpenLocked(now) {
		st.Open = true
		st.URL = n.ph.url
		st.Until = n.phoneDeadlineLocked()
	}
	if p := n.ph.pending; p != nil && p.code != "" && (st.Open || p.phoneID != "" || p.rejected) {
		st.PhoneName = p.name
		st.Code = p.code
		st.Allowed = p.allowed
		st.PhoneID = p.phoneID
	}
	return st
}

// AllowPhone records that the person here checked the phone shows code, the
// code on this screen. The phone's next finish gets its key. A code that is
// not the one now showing is refused, so a stale screen cannot allow a
// different phone.
func (n *Node) AllowPhone(code string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if !n.phonePairingOpenLocked(time.Now()) {
		return ErrNoPhoneWaiting
	}
	p := n.ph.pending
	if p == nil || p.code == "" {
		return ErrNoPhoneWaiting
	}
	if normCode(code) != normCode(p.code) {
		return ErrCodeChanged
	}
	p.allowed = true
	// The phone polls finish; give its next poll time to get the key.
	if d := time.Now().Add(phoneAllowGrace); d.After(p.deadline) {
		p.deadline = d
		n.armPhoneTimerLocked(d)
	}
	return nil
}

// RejectPhone ends the pairing: the codes did not match. The phone's next
// finish is told so, and the QR code no longer works.
func (n *Node) RejectPhone() {
	n.mu.Lock()
	p := n.ph.pending
	closed := false
	if p != nil && p.phoneID == "" && n.phonePairingOpenLocked(time.Now()) {
		p.rejected = true
		p.allowed = false
		n.closePhoneLocked() // keeps pending, so finish can say code_rejected
		closed = true
	}
	n.mu.Unlock()
	if closed {
		n.changed()
	}
}

// phonePairingOpenLocked reports whether the window is open and has not
// lapsed (the timer may not have fired yet).
func (n *Node) phonePairingOpenLocked(now time.Time) bool {
	return n.ph.open && now.Before(n.phoneDeadlineLocked())
}

// phoneDeadlineLocked is when the window lapses: the invite's end until a
// phone starts, then the phone's own deadline.
func (n *Node) phoneDeadlineLocked() time.Time {
	if p := n.ph.pending; p != nil {
		return p.deadline
	}
	return n.ph.until
}

func (n *Node) closePhoneLocked() {
	n.ph.open = false
	n.ph.secret = nil
	n.ph.url = ""
	n.ph.gen++
	if n.ph.timer != nil {
		n.ph.timer.Stop()
		n.ph.timer = nil
	}
}

// armPhoneTimerLocked closes the window at deadline unless it changes first.
func (n *Node) armPhoneTimerLocked(deadline time.Time) {
	if n.ph.timer != nil {
		n.ph.timer.Stop()
	}
	n.ph.gen++
	gen := n.ph.gen
	n.ph.timer = time.AfterFunc(time.Until(deadline), func() {
		n.mu.Lock()
		expired := n.ph.gen == gen && n.ph.open
		if expired {
			n.closePhoneLocked()
			n.ph.pending = nil
		}
		n.mu.Unlock()
		if expired {
			n.changed()
		}
	})
}

// lapsePhoneLocked closes a window whose deadline passed before its timer
// fired. It reports whether it closed one; the caller then calls changed.
func (n *Node) lapsePhoneLocked(now time.Time) bool {
	if n.ph.open && !now.Before(n.phoneDeadlineLocked()) {
		n.closePhoneLocked()
		n.ph.pending = nil
		return true
	}
	return false
}

// failPhoneLocked counts a failed phone pairing try and starts the block
// once there have been phoneFailLimit within phoneFailWindow.
func (n *Node) failPhoneLocked(now time.Time) {
	cutoff := now.Add(-phoneFailWindow)
	keep := n.phoneFails[:0]
	for _, t := range n.phoneFails {
		if t.After(cutoff) {
			keep = append(keep, t)
		}
	}
	n.phoneFails = append(keep, now)
	if len(n.phoneFails) >= phoneFailLimit {
		n.phoneBlockedUntil = now.Add(phoneBlockFor)
		n.phoneFails = nil
	}
}

// servePhone serves /phone/v1/*. No client certificate is needed: pairing is
// checked by the secret and the code, and the other routes by the phone key
// (phoneapi.go).
func (n *Node) servePhone(w http.ResponseWriter, r *http.Request) {
	// Any Origin header, even an empty one, means a web page.
	if _, ok := r.Header["Origin"]; ok {
		writePhoneError(w, "origin_refused")
		return
	}
	if r.Method == http.MethodPost {
		switch r.URL.Path {
		case "/phone/v1/pair/start":
			n.servePhoneStart(w, r)
			return
		case "/phone/v1/pair/reveal":
			n.servePhoneReveal(w, r)
			return
		case "/phone/v1/pair/finish":
			n.servePhoneFinish(w, r)
			return
		case "/phone/v1/pair/cancel":
			n.servePhoneCancel(w, r)
			return
		}
	}
	n.servePhoneAPI(w, r)
}

type phoneStartBody struct {
	Secret    string `json:"secret"`
	PhoneName string `json:"phone_name"`
	Commit    string `json:"commit"`
}

type phoneSessionBody struct {
	Session string `json:"session"`
	Nonce   string `json:"nonce,omitempty"`
}

type phoneMember struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Fingerprint string `json:"fingerprint"`
	Addr        string `json:"addr"`
}

type phoneComputer struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type phoneFinishReply struct {
	Key      string        `json:"key"`
	PhoneID  string        `json:"phone_id"`
	Computer phoneComputer `json:"computer"`
	Members  []phoneMember `json:"members"`
	Extra    Extra         `json:"-"` // what the extension adds (PhoneExtra)
}

// MarshalJSON adds Extra's members to the reply's own.
func (b phoneFinishReply) MarshalJSON() ([]byte, error) {
	type plain phoneFinishReply
	return withExtra(plain(b), b.Extra)
}

// readPhoneJSON decodes a pairing body, answering 400 or 413 itself when it
// cannot. It reports whether the body was read.
func readPhoneJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes)).Decode(v)
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig):
		writePhoneError(w, "too_large")
		return false
	case err != nil:
		writePhoneError(w, "bad_request")
		return false
	}
	return true
}

func (n *Node) phoneBlocked(w http.ResponseWriter, now time.Time) bool {
	if now.Before(n.phoneBlockedUntil) {
		writePhoneError(w, "too_many_tries")
		return true
	}
	return false
}

// sessionBlocked is the limiter check for reveal, finish and cancel. An
// extension that pairs phones its own way keeps its own limits
// (Extension.PhonePairingElsewhere). n.mu is held.
func (n *Node) sessionBlocked(w http.ResponseWriter, now time.Time) bool {
	return !n.ext.PhonePairingElsewhere() && n.phoneBlocked(w, now)
}

// startBlockedLocked is the limiter check for start: the window's one
// limit, unless an extension pairs phones its own way and limits each
// address the requests come from. n.mu is held.
func (n *Node) startBlockedLocked(w http.ResponseWriter, ip string, now time.Time) bool {
	if !n.ext.PhonePairingElsewhere() {
		return n.phoneBlocked(w, now)
	}
	return n.ext.PhoneStartBlockedLocked(w, ip, now)
}

func (n *Node) servePhoneStart(w http.ResponseWriter, r *http.Request) {
	ip := PairingIP(r)
	n.mu.Lock()
	blocked := n.startBlockedLocked(w, ip, time.Now())
	n.mu.Unlock()
	if blocked {
		return
	}
	var body phoneStartBody
	if !readPhoneJSON(w, r, &body) {
		return
	}
	name, nameOK := cleanName(body.PhoneName)
	commit, err := hex.DecodeString(body.Commit)
	if !nameOK || err != nil || len(commit) != sha256.Size {
		writePhoneError(w, "bad_request")
		return
	}

	lapsed, voided := false, false
	defer func() { // after the unlock below
		if lapsed || voided {
			n.changed()
		}
	}()
	n.mu.Lock()
	defer n.mu.Unlock()
	now := time.Now()
	if n.startBlockedLocked(w, ip, now) {
		return
	}
	n.ext.PhoneSweepLocked(now)
	if n.ext.PhonePairingElsewhere() {
		// No window here: the extension pairs phones.
		if n.ph.open {
			n.closePhoneLocked() // opened before that was so
			n.ph.pending = nil
			voided = true
		}
		n.ext.PhoneStartLocked(w, ip, body.Secret, name, commit, now)
		return
	}
	lapsed = n.lapsePhoneLocked(now)
	if !n.ph.open {
		writePhoneError(w, "pairing_closed")
		return
	}
	secret, err := hex.DecodeString(body.Secret)
	if err != nil || subtle.ConstantTimeCompare(secret, n.ph.secret) != 1 {
		n.failPhoneLocked(now)
		n.ph.wrongSecrets++
		if n.ph.wrongSecrets >= phoneWrongSecretLimit && n.ph.pending == nil {
			n.closePhoneLocked()
			voided = true
		}
		writePhoneError(w, "bad_secret")
		return
	}
	if n.ph.pending != nil {
		// The secret works once: the first phone holds the pairing.
		writePhoneError(w, "pairing_busy")
		return
	}
	p := &pendingPhone{
		session:  hex.EncodeToString(newNonce()[:16]),
		name:     name,
		commit:   commit,
		nonce:    newNonce(),
		deadline: now.Add(phoneAllowWait),
	}
	n.ph.pending = p
	n.armPhoneTimerLocked(p.deadline)
	writeJSON(w, http.StatusOK, map[string]string{"session": p.session, "nonce": hex.EncodeToString(p.nonce)})
}

// livePendingLocked is the pending phone for session while the window is
// open, or nil.
func (n *Node) livePendingLocked(session string) *pendingPhone {
	p := n.ph.pending
	if !n.ph.open || p == nil || subtle.ConstantTimeCompare([]byte(session), []byte(p.session)) != 1 {
		return nil
	}
	return p
}

func (n *Node) servePhoneReveal(w http.ResponseWriter, r *http.Request) {
	n.mu.Lock()
	blocked := n.sessionBlocked(w, time.Now())
	n.mu.Unlock()
	if blocked {
		return
	}
	var body phoneSessionBody
	if !readPhoneJSON(w, r, &body) {
		return
	}
	nonce, err := hex.DecodeString(body.Nonce)
	if err != nil || len(nonce) != nonceLen {
		writePhoneError(w, "bad_request")
		return
	}

	closed := false
	defer func() {
		if closed {
			n.changed()
		}
	}()
	n.mu.Lock()
	defer n.mu.Unlock()
	now := time.Now()
	if n.sessionBlocked(w, now) {
		return
	}
	closed = n.lapsePhoneLocked(now)
	if n.ext.PhoneRevealLocked(w, r, body.Session, nonce, now) {
		return
	}
	p := n.livePendingLocked(body.Session)
	if p == nil {
		writePhoneError(w, "pairing_closed")
		return
	}
	if p.code != "" {
		writePhoneError(w, "bad_request")
		return
	}
	if subtle.ConstantTimeCompare(phoneCommitment(nonce), p.commit) != 1 {
		// A nonce that does not match its commitment was chosen after the
		// fact: the pairing is over.
		n.failPhoneLocked(now)
		n.closePhoneLocked()
		n.ph.pending = nil
		closed = true
		writePhoneError(w, "bad_commit")
		return
	}
	p.phoneNonce = nonce
	p.code = PhoneCode(n.id.Fingerprint, n.ph.secret, p.nonce, nonce)
	p.deadline = now.Add(phoneAllowWait)
	n.armPhoneTimerLocked(p.deadline)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (n *Node) servePhoneFinish(w http.ResponseWriter, r *http.Request) {
	n.mu.Lock()
	blocked := n.sessionBlocked(w, time.Now())
	n.mu.Unlock()
	if blocked {
		return
	}
	var body phoneSessionBody
	if !readPhoneJSON(w, r, &body) {
		return
	}
	if n.ext.PhoneFinish(w, r, body.Session) {
		return
	}

	changed := false
	defer func() {
		if changed {
			n.changed()
		}
	}()
	n.mu.Lock()
	defer n.mu.Unlock()
	now := time.Now()
	if n.sessionBlocked(w, now) {
		return
	}
	if p := n.ph.pending; p != nil && p.rejected && !n.ph.open &&
		subtle.ConstantTimeCompare([]byte(body.Session), []byte(p.session)) == 1 {
		writePhoneError(w, "code_rejected")
		return
	}
	changed = n.lapsePhoneLocked(now)
	p := n.livePendingLocked(body.Session)
	if p == nil {
		writePhoneError(w, "pairing_closed")
		return
	}
	if !p.allowed {
		writeJSON(w, http.StatusAccepted, map[string]string{"status": "waiting"})
		return
	}

	key, hash := store.NewPhoneKey()
	phone := store.Phone{ID: store.NewPhoneID(), Name: p.name, KeyHash: hash, AddedBy: n.id.Name,
		AddedAt: now, ChangedAt: stamp(now)}
	members, err := n.st.Members()
	if err == nil {
		err = n.st.PutPhone(phone)
	}
	if err != nil {
		apierr.Write(w, http.StatusInternalServerError, "server_error", "store", "Trace Engine couldn't finish that. Try again.")
		return
	}
	p.phoneID = phone.ID
	n.closePhoneLocked() // keeps pending, so the state shows the phone added
	changed = true

	reply := phoneFinishReply{Key: key, PhoneID: phone.ID,
		Computer: phoneComputer{ID: n.id.ID, Name: n.id.Name},
		Members:  phoneMembers(n.id, localAddr(r), n.ext.PhoneMembers(members)),
		Extra:    n.ext.PhoneExtra(phone.ID)}
	writeJSON(w, http.StatusOK, reply)
}

func (n *Node) servePhoneCancel(w http.ResponseWriter, r *http.Request) {
	n.mu.Lock()
	blocked := n.sessionBlocked(w, time.Now())
	n.mu.Unlock()
	if blocked {
		return
	}
	var body phoneSessionBody
	if !readPhoneJSON(w, r, &body) {
		return
	}

	closed := false
	defer func() {
		if closed {
			n.changed()
		}
	}()
	n.mu.Lock()
	defer n.mu.Unlock()
	now := time.Now()
	if n.sessionBlocked(w, now) {
		return
	}
	closed = n.lapsePhoneLocked(now)
	if n.ext.PhoneCancelLocked(w, r, body.Session, now) {
		return
	}
	if p := n.livePendingLocked(body.Session); p == nil || p.phoneID != "" {
		// An unknown or lapsed session is not a failure: sessions are 128
		// random bits, so there is nothing to guess, and stray requests must
		// not block a real pairing.
		writePhoneError(w, "pairing_closed")
		return
	}
	// A cancel of the live session counts: it ends a try at matching a code.
	n.failPhoneLocked(now)
	n.closePhoneLocked()
	n.ph.pending = nil
	closed = true
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// phoneMembers lists the pool's computers for a phone, this one first at
// the address the phone reached it on.
func phoneMembers(self *Identity, selfAddr string, members []store.Member) []phoneMember {
	out := []phoneMember{{ID: self.ID, Name: self.Name, Fingerprint: self.Fingerprint, Addr: selfAddr}}
	for _, m := range members {
		out = append(out, phoneMember{ID: m.ID, Name: m.Name, Fingerprint: m.Fingerprint, Addr: m.Addr})
	}
	return out
}

// localAddr is the address a request came in on.
func localAddr(r *http.Request) string {
	if a, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr); ok {
		return a.String()
	}
	return ""
}

// phoneInviteURL builds the QR code's URL. Each value is escaped as
// url.Values does (a space becomes +, a real + becomes %2B), in the order
// the wire contract lists them.
func phoneInviteURL(name, fingerprint, secret string, addrs []string) string {
	var b strings.Builder
	b.WriteString("traceengine://pair?v=1")
	b.WriteString("&n=" + url.QueryEscape(name))
	b.WriteString("&f=" + url.QueryEscape(fingerprint))
	b.WriteString("&s=" + url.QueryEscape(secret))
	for _, a := range addrs {
		b.WriteString("&a=" + url.QueryEscape(a))
	}
	return b.String()
}

// inviteAddrs lists ip:port for each private IPv4 address of an up,
// non-loopback interface, at most maxInviteAddrs.
func inviteAddrs(port int) []string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []string
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := ifc.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipn, ok := a.(*net.IPNet)
			if !ok || !isPrivateIPv4(ipn.IP) {
				continue
			}
			out = append(out, net.JoinHostPort(ipn.IP.String(), strconv.Itoa(port)))
			if len(out) == maxInviteAddrs {
				return out
			}
		}
	}
	return out
}

// isPrivateIPv4 reports whether ip is in 10/8, 172.16/12 or 192.168/16.
func isPrivateIPv4(ip net.IP) bool {
	v4 := ip.To4()
	return v4 != nil && v4.IsPrivate()
}

// phoneErrors maps each phone error code to its status, type and message.
var phoneErrors = map[string]struct {
	status  int
	typ     string
	message string
}{
	"bad_request":    {http.StatusBadRequest, "invalid_request_error", "Trace Chat sent a request Trace Engine could not read."},
	"bad_secret":     {http.StatusForbidden, "permission_error", "That code didn't work. Show a new one on your computer."},
	"bad_commit":     {http.StatusForbidden, "permission_error", "Pairing needs to start again."},
	"code_rejected":  {http.StatusForbidden, "permission_error", "Pairing stopped. Show a new code to try again."},
	"origin_refused": {http.StatusForbidden, "permission_error", "Requests from web pages are not accepted here."},
	"not_found":      {http.StatusNotFound, "invalid_request_error", "Trace Engine can't do that."},
	"pairing_busy":   {http.StatusConflict, "invalid_request_error", "Another phone is pairing. Try again in a moment."},
	"pairing_closed": {http.StatusGone, "invalid_request_error", "That code has expired. Show a new one."},
	"too_large":      {http.StatusRequestEntityTooLarge, "invalid_request_error", "That request is too long. Shorten the conversation."},
	"too_many_tries": {http.StatusTooManyRequests, "rate_limit_error", "Too many tries. Wait a minute, then try again."},
	"missing_key":    {http.StatusUnauthorized, "authentication_error", "This phone is not connected. Scan a code on your computer to connect."},
	"unknown_phone":  {http.StatusUnauthorized, "authentication_error", "Your computers don't know this phone. Scan a code on your computer to connect."},
	"phone_removed":  {http.StatusUnauthorized, "authentication_error", "This phone was removed from your computers. Scan a new code to reconnect."},
	"waking_up":      {http.StatusServiceUnavailable, "server_error", "This computer is catching up. Try again in a moment."},
}

// writePhoneError writes a phone error in the contract's format.
func writePhoneError(w http.ResponseWriter, code string) {
	e, ok := phoneErrors[code]
	if !ok {
		e.status, e.typ, e.message = http.StatusInternalServerError, "server_error", "Trace Engine couldn't finish that. Try again."
	}
	apierr.Write(w, e.status, e.typ, code, e.message)
}

// limitKey is what the per-address limit counts against: an IPv4 address
// as it is, and an IPv6 address by its /64 network, so a device can't
// rotate through its own addresses. Anything else is kept as given.
func limitKey(host string) string {
	if h, _, zoned := strings.Cut(host, "%"); zoned {
		host = h // a link-local zone names this computer's interface
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return host
	}
	if v4 := ip.To4(); v4 != nil {
		return v4.String()
	}
	return (&net.IPNet{IP: ip.Mask(net.CIDRMask(64, 128)), Mask: net.CIDRMask(64, 128)}).String()
}

// PairingIP is the address a pairing request came from, as the limiter
// keys it (limitKey). A variable so tests can play several addresses.
var PairingIP = func(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return limitKey(r.RemoteAddr)
	}
	return limitKey(host)
}
