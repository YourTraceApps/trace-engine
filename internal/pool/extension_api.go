package pool

import (
	"context"
	"crypto/tls"
	"net/http"
	"sync"
	"time"

	"aigate/internal/store"
)

// What follows is for extensions (extension.go): the parts of the node an
// Extension needs to do its work beside it. Nothing else in the gateway
// should call these.

// Limits and waits an extension shares with the node.
const (
	MaxBodyBytes      = maxBodyBytes
	MaxStatusBytes    = maxStatusBytes
	CallTimeout       = callTimeout
	StatusTimeout     = statusTimeout
	TellRemoveTimeout = tellRemoveTimeout
	MaxInviteAddrs    = maxInviteAddrs
	PhoneSecretLen    = phoneSecretLen
)

// Mu is the node's lock, the one the Locked hooks are called under.
func (n *Node) Mu() *sync.Mutex { return &n.mu }

// Store is the node's store.
func (n *Node) Store() *store.Store { return n.st }

// Identity is this computer's pool identity.
func (n *Node) Identity() *Identity { return n.id }

// Port is the node's pool listener port.
func (n *Node) Port() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.port
}

// Fingerprint is this computer's certificate fingerprint.
func (n *Node) Fingerprint() string { return n.id.Fingerprint }

// NoteChanged tells the node the pool's state changed (see OnChange).
func (n *Node) NoteChanged() { n.changed() }

// WakeBehind reports whether this computer has not exchanged status with a
// member lately, changing nothing.
func (n *Node) WakeBehind(now time.Time) bool { return n.wake.behind(now) }

// MemberByID is the member with this ID.
func (n *Node) MemberByID(id string) (store.Member, bool) { return n.memberByID(id) }

// HeartbeatBody is what this computer sends in a heartbeat or a reply.
func (n *Node) HeartbeatBody(ctx context.Context) StatusBody { return n.heartbeatBody(ctx) }

// SendStatus sends one heartbeat to m and takes in its reply, reporting
// whether m answered as m.
func (n *Node) SendStatus(ctx context.Context, m store.Member, body StatusBody) bool {
	return n.sendStatus(ctx, m, body)
}

// ForgotPool runs after this computer deleted its members and removals.
func (n *Node) ForgotPool() { n.forgotPool() }

// HeardStatus is member id's latest status, false if never heard.
func (n *Node) HeardStatus(id string) (Status, bool) {
	n.hb.mu.Lock()
	defer n.hb.mu.Unlock()
	h, ok := n.hb.live[id]
	return h.status, ok
}

// Background is waited for when the heartbeats stop: work an extension
// starts beside a heartbeat round joins it.
func (n *Node) Background() *sync.WaitGroup { return &n.hb.bg }

// CallResult is the answer to a call to another computer.
type CallResult = callResult

func (r callResult) Status() int  { return r.status }
func (r callResult) Code() string { return r.code }
func (r callResult) Peer() []byte { return r.peer }

// Call sends one request to addr over mutual TLS, presenting this node's
// certificate; verify sees the server's certificate during the handshake.
func (n *Node) Call(ctx context.Context, method, addr, path string, in, out any, verify func(der []byte) error) (CallResult, error) {
	return n.call(ctx, method, addr, path, in, out, verify)
}

// CallLimit is Call with a cap on the reply read into out.
func (n *Node) CallLimit(ctx context.Context, method, addr, path string, in, out any, verify func(der []byte) error, limit int64) (CallResult, error) {
	return n.callLimit(ctx, method, addr, path, in, out, verify, limit)
}

// ClientTLS is the TLS config for reaching another computer.
func (n *Node) ClientTLS(verify func(der []byte) error) *tls.Config { return n.clientTLS(verify) }

// PinMember is a verify function that accepts only the certificate with
// this fingerprint.
func PinMember(fp string) func(der []byte) error { return pinMember(fp) }

// ---- the join window and pairing, for an extension that opens the
// window for one computer (ExpectedLocked) ----

// WindowOpenLocked reports whether the join window is open at now.
func (n *Node) WindowOpenLocked(now time.Time) bool { return n.windowOpenLocked(now) }

// CloseJoinLocked closes the join window and forgets any hello.
func (n *Node) CloseJoinLocked() {
	n.closeJoinLocked()
	n.pending = nil
}

// JoinedLocked reports whether the last join window ended in a welcome.
func (n *Node) JoinedLocked() bool { return n.joined }

// HelloSeen is what an approver captured when it said hello to a waiting
// computer.
type HelloSeen = helloSeen

func (s helloSeen) DER() []byte     { return s.der }
func (s helloSeen) ID() string      { return s.id }
func (s helloSeen) Name() string    { return s.name }
func (s helloSeen) Addr() string    { return s.addr }
func (s helloSeen) Session() string { return s.session }

// HelloTo says hello to a waiting computer and reveals, as Hello does, but
// with verify checking its certificate, and returns what was captured.
func (n *Node) HelloTo(ctx context.Context, w Waiting, verify func(der []byte) error) (HelloSeen, error) {
	if _, err := n.hello(ctx, w, verify); err != nil {
		return helloSeen{}, err
	}
	n.mu.Lock()
	s, ok := n.seen[w.ID]
	n.mu.Unlock()
	if !ok {
		return helloSeen{}, ErrNoHello
	}
	return s, nil
}

// WelcomeSeen sends the welcome to the computer seen at hello, asking
// again for at most wait while it is not ready. It does not add it as a
// member: the caller has.
func (n *Node) WelcomeSeen(ctx context.Context, s HelloSeen, wait time.Duration) error {
	welcome, err := n.welcomeFor(s)
	if err != nil {
		return err
	}
	return n.sendWelcome(ctx, s, welcome, wait)
}

// ForgetSeen drops what was captured at hello with the computer id, if it
// is still that session.
func (n *Node) ForgetSeen(id string, s HelloSeen) {
	n.mu.Lock()
	if cur, ok := n.seen[id]; ok && cur.session == s.session {
		delete(n.seen, id)
	}
	n.mu.Unlock()
}

// ---- phones ----

// PhoneFinishReply is the answer to a phone that has just been given key:
// who this computer is and the members the phone may reach.
func (n *Node) PhoneFinishReply(r *http.Request, key string, phone store.Phone) any {
	members, _ := n.st.Members()
	return phoneFinishReply{Key: key, PhoneID: phone.ID,
		Computer: phoneComputer{ID: n.id.ID, Name: n.id.Name},
		Members:  phoneMembers(n.id, localAddr(r), n.ext.PhoneMembers(members)),
		Extra:    n.ext.PhoneExtra(phone.ID)}
}

// WriteUnknownPhone answers a phone key this computer does not know.
func (n *Node) WriteUnknownPhone(w http.ResponseWriter) { n.writeUnknownPhone(w) }

// ---- small things shared with the node ----

func WriteJSON(w http.ResponseWriter, status int, v any) { writeJSON(w, status, v) }
func WriteError(w http.ResponseWriter, code string)      { writeError(w, code) }
func WritePhoneError(w http.ResponseWriter, code string) { writePhoneError(w, code) }
func ReadJSON(w http.ResponseWriter, r *http.Request, v any) error {
	return readJSON(w, r, v)
}
func ReadJSONLimit(w http.ResponseWriter, r *http.Request, v any, limit int64) error {
	return readJSONLimit(w, r, v, limit)
}

// CleanName drops control characters, trims and caps a name from the wire.
func CleanName(s string) (string, bool) { return cleanName(s) }

// IsFingerprint reports whether s looks like a certificate fingerprint.
func IsFingerprint(s string) bool { return isFingerprint(s) }

// Stamp is t as the store keeps times (whole milliseconds).
func Stamp(t time.Time) time.Time { return stamp(t) }

// WallNow is the time now without a monotonic reading, so time asleep
// counts.
func WallNow() time.Time { return wallNow() }

// NewNonce is a fresh pairing nonce.
func NewNonce() []byte { return newNonce() }

// PhoneCommitment is the commitment to a phone's pairing nonce.
func PhoneCommitment(phoneNonce []byte) []byte { return phoneCommitment(phoneNonce) }

// InviteAddrs are the addresses a phone or computer on this network can
// reach this computer's pool port at.
func InviteAddrs(port int) []string { return inviteAddrs(port) }

// MemberTx is the member with this ID, inside an Update.
func MemberTx(tx *store.Tx, id string) (store.Member, bool, error) { return memberTx(tx, id) }
