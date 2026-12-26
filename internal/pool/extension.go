package pool

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"time"

	"aigate/internal/store"
)

// An Extension adds to a node without the node knowing what it adds. This
// build has none: every node gets noExtension, whose answers leave the pool
// exactly as the code in this package describes it. A build that wants more
// (the office edition, kept elsewhere, is one) calls Register before the
// first NewNode.
//
// The node calls its extension at fixed points. Methods whose name ends in
// Locked are called with the node's lock held and must not take it; methods
// whose name ends in Tx run inside a store Update and must use only the
// transaction. No method may keep w or r after it returns.
type Extension interface {
	// ---- who belongs ----

	// RosterTx is the list that, on top of being a member, a computer or
	// phone must be on. Nil means there is no such list.
	RosterTx(tx *store.Tx) (Roster, error)
	// MemberRemovedTx runs when member id's removal is stored.
	MemberRemovedTx(tx *store.Tx, id string) error
	// MemberAllowed reports whether member id may use the member routes;
	// forWork is true for those that ask this computer for work (chat,
	// combining).
	MemberAllowed(id string, forWork bool) bool
	// WriteNotListed answers a member MemberAllowed or the roster refuses.
	WriteNotListed(w http.ResponseWriter)
	// Listed reports which members the roster lists; nil lists them all.
	Listed() func(id string) bool
	// Routable says which members may be asked for work, given what each
	// last said (heard is false for one not heard from). Nil: all. The
	// function is called with the heartbeat lock held.
	Routable() func(id string, st Status, heard bool) bool
	// PhoneMembers is ms without the members a phone must not be told of.
	PhoneMembers(ms []store.Member) []store.Member
	// Refuses returns the error for a change the person at this computer
	// may not make here, or nil. id is the computer or phone, if any.
	Refuses(c Change, id string) error
	// Paused reports whether this computer takes no work from the others
	// and answers no phones for now.
	Paused() bool

	// ---- joining ----

	// JoinOpenedLocked and JoinClosedLocked follow the join window.
	JoinOpenedLocked()
	JoinClosedLocked()
	// JoinStateLocked may add to what JoinState reports.
	JoinStateLocked(js *JoinState)
	// ExpectedLocked reports whether the join window was opened for the
	// computer with this fingerprint, so its hello needs no code compared.
	ExpectedLocked(fp string, now time.Time) bool
	// WelcomeExtra is what a welcome sent from here carries besides the
	// pool's members and model.
	WelcomeExtra() (Extra, error)
	// WelcomeLocked looks at a welcome from the computer with fingerprint
	// fp. ok false refuses it. inTx, if not nil, runs in the Update that
	// takes the welcome in, before the approver is stored; returning
	// ErrWelcomeRefused from it refuses the welcome. after, if not nil,
	// runs once the Update has succeeded.
	WelcomeLocked(fp string, extra Extra, now time.Time) (inTx func(*store.Tx) error, after func(), ok bool)

	// ---- status and heartbeats ----

	// Status may add to this computer's status before it is sent.
	Status(s *Status)
	// BodyFor is what a heartbeat to member m carries, given the full
	// body; false sends nothing.
	BodyFor(m store.Member, full StatusBody) (StatusBody, bool)
	// RemovalBody is what tells member m of the removal of computer out.
	RemovalBody(m store.Member, full StatusBody, out string) StatusBody
	// BeatStart and BeatEnd run at the start and end of every heartbeat
	// round; start is when the round began.
	BeatStart(ctx context.Context)
	BeatEnd(ctx context.Context, start time.Time)
	// HeardFrom runs after member id's status was taken in.
	HeardFrom(id string, st Status)
	// TurnedAway runs when member m answered 403 with code, or said this
	// computer was removed and it stayed ("removed").
	TurnedAway(m store.Member, code string)
	// MemberLeft runs after a listed member's own removal was taken in.
	MemberLeft(id string)
	// Forgot runs after this computer left or was taken out of the pool.
	Forgot()
	// Reset runs first, and Changed last, each time the pool's state
	// changes (Node.OnChange's moment).
	Reset()
	Changed()
	// Stop ends anything running in the background, with the heartbeats;
	// Close runs once, when the node is done with for good.
	Stop()
	Close()

	// ---- routes ----

	// Serve answers a /pool/v1/ request the node has no route for, from a
	// computer presenting certificate peer. False: not its route either.
	Serve(w http.ResponseWriter, r *http.Request, peer []byte) bool
	// KeepOpen keeps the pool port open with no members, phones or window.
	KeepOpen() bool

	// ---- phones ----

	// PhonePairingElsewhere reports whether phones pair through the
	// extension here, not through this node's window.
	PhonePairingElsewhere() bool
	// PhoneStartBlockedLocked is the start limiter when
	// PhonePairingElsewhere: it answers w and returns true when blocked.
	PhoneStartBlockedLocked(w http.ResponseWriter, ip string, now time.Time) bool
	// PhoneSweepLocked runs at each pairing step, before it is looked at.
	PhoneSweepLocked(now time.Time)
	// PhoneStartLocked answers a pairing start when PhonePairingElsewhere.
	PhoneStartLocked(w http.ResponseWriter, ip, secretHex, name string, commit []byte, now time.Time)
	// PhoneRevealLocked, PhoneFinish and PhoneCancelLocked answer w and
	// return true when the session is one of the extension's.
	PhoneRevealLocked(w http.ResponseWriter, r *http.Request, session string, nonce []byte, now time.Time) bool
	PhoneFinish(w http.ResponseWriter, r *http.Request, session string) bool
	PhoneCancelLocked(w http.ResponseWriter, r *http.Request, session string, now time.Time) bool
	// PhoneAsked runs when a phone with a key asks anything, before the
	// waking gate; PhonesHeld may hold phones longer than the gate does.
	PhoneAsked(members []store.Member)
	PhonesHeld(now time.Time, members []store.Member) bool
	// Behind reports whether this computer knows it has not caught up, so
	// a key it does not know is answered waking_up, not unknown_phone.
	Behind(now time.Time) bool
	// RefusePhone answers w and returns true if this phone, though it
	// holds a key, is not answered on route (method, space, path) now.
	RefusePhone(w http.ResponseWriter, route, key string, p store.Phone) bool
	// PhoneExtra is what the hello and pairing replies to a phone carry
	// besides the node's own fields.
	PhoneExtra(phoneID string) Extra
}

// Roster is a list, kept by an extension, of the computers and phones that
// belong. With one, a removal of a listed computer or phone is taken only
// from the roster's keeper, a phone's grant counts only with the key hash
// listed, and the pool's model in use is not merged: the keeper holds it.
type Roster interface {
	Computer(id string) bool
	Phone(id string) (keyHash string, listed bool)
}

// Change is something the person at this computer asks of the node.
type Change int

const (
	ChangeOpenJoin    Change = iota // wait to join other computers
	ChangeApprove                   // welcome a computer by its code
	ChangeRemove                    // take a computer out
	ChangeRemovePhone               // take a phone out
	ChangePairPhone                 // show a code for a phone
	// ChangeHello: saying hello to a waiting computer, the first step of
	// adding it.
	ChangeHello
)

// ErrWelcomeRefused, from an extension's part of taking in a welcome,
// refuses the welcome.
var ErrWelcomeRefused = errors.New("pool: the welcome was refused")

// Extra is the JSON members of a message that this package neither writes
// nor reads. They travel beside the fields it knows, at the same level, so
// builds with and without an extension read each other's messages.
type Extra map[string]json.RawMessage

var (
	regMu    sync.Mutex
	register func(*Node) Extension
)

// Register sets the function that makes each new node's extension. It is
// for a build's start-up: call it before the first NewNode.
func Register(f func(*Node) Extension) {
	regMu.Lock()
	register = f
	regMu.Unlock()
}

func extensionFor(n *Node) Extension {
	regMu.Lock()
	f := register
	regMu.Unlock()
	if f != nil {
		if x := f(n); x != nil {
			return x
		}
	}
	return noExtension{}
}

// Ext is the node's extension; never nil.
func (n *Node) Ext() Extension { return n.ext }

// noExtension is the extension of a build with none.
type noExtension struct{}

func (noExtension) RosterTx(*store.Tx) (Roster, error)                         { return nil, nil }
func (noExtension) MemberRemovedTx(*store.Tx, string) error                    { return nil }
func (noExtension) MemberAllowed(string, bool) bool                            { return true }
func (noExtension) WriteNotListed(w http.ResponseWriter)                       { writeError(w, "not_a_member") }
func (noExtension) Listed() func(string) bool                                  { return nil }
func (noExtension) Routable() func(string, Status, bool) bool                  { return nil }
func (noExtension) PhoneMembers(ms []store.Member) []store.Member              { return ms }
func (noExtension) Refuses(Change, string) error                               { return nil }
func (noExtension) Paused() bool                                               { return false }
func (noExtension) JoinOpenedLocked()                                          {}
func (noExtension) JoinClosedLocked()                                          {}
func (noExtension) JoinStateLocked(*JoinState)                                 {}
func (noExtension) ExpectedLocked(string, time.Time) bool                      { return false }
func (noExtension) WelcomeExtra() (Extra, error)                               { return nil, nil }
func (noExtension) Status(*Status)                                             {}
func (noExtension) BodyFor(_ store.Member, full StatusBody) (StatusBody, bool) { return full, true }
func (noExtension) RemovalBody(_ store.Member, full StatusBody, _ string) StatusBody {
	return full
}
func (noExtension) BeatStart(context.Context)                             {}
func (noExtension) BeatEnd(context.Context, time.Time)                    {}
func (noExtension) HeardFrom(string, Status)                              {}
func (noExtension) TurnedAway(store.Member, string)                       {}
func (noExtension) MemberLeft(string)                                     {}
func (noExtension) Forgot()                                               {}
func (noExtension) Reset()                                                {}
func (noExtension) Changed()                                              {}
func (noExtension) Close()                                                {}
func (noExtension) Stop()                                                 {}
func (noExtension) Serve(http.ResponseWriter, *http.Request, []byte) bool { return false }
func (noExtension) KeepOpen() bool                                        { return false }
func (noExtension) PhonePairingElsewhere() bool                           { return false }
func (noExtension) PhoneStartBlockedLocked(http.ResponseWriter, string, time.Time) bool {
	return false
}
func (noExtension) PhoneSweepLocked(time.Time) {}
func (noExtension) PhoneStartLocked(w http.ResponseWriter, _, _, _ string, _ []byte, _ time.Time) {
	writePhoneError(w, "pairing_closed")
}
func (noExtension) PhoneRevealLocked(http.ResponseWriter, *http.Request, string, []byte, time.Time) bool {
	return false
}
func (noExtension) PhoneFinish(http.ResponseWriter, *http.Request, string) bool { return false }
func (noExtension) PhoneCancelLocked(http.ResponseWriter, *http.Request, string, time.Time) bool {
	return false
}
func (noExtension) PhoneAsked([]store.Member)                 {}
func (noExtension) PhonesHeld(time.Time, []store.Member) bool { return false }
func (noExtension) Behind(time.Time) bool                     { return false }
func (noExtension) RefusePhone(http.ResponseWriter, string, string, store.Phone) bool {
	return false
}
func (noExtension) PhoneExtra(string) Extra { return nil }
func (noExtension) WelcomeLocked(string, Extra, time.Time) (func(*store.Tx) error, func(), bool) {
	return nil, nil, true
}

// refuseMember answers w and returns true if the extension does not let
// member id use the route it called.
func (n *Node) refuseMember(w http.ResponseWriter, id string, forWork bool) bool {
	if n.ext.MemberAllowed(id, forWork) {
		return false
	}
	n.ext.WriteNotListed(w)
	return true
}

// MaxWelcomeExtra is how much a welcome may carry on top of the pool's own
// members and removals: room for an extension's WelcomeExtra.
const MaxWelcomeExtra = 260 << 10

// maxWelcomeBytes caps a welcome.
const maxWelcomeBytes = maxBodyBytes + MaxWelcomeExtra

// Close ends what the node's extension keeps running. Call it once, last.
func (n *Node) Close() { n.ext.Close() }

// Refusal is an error an extension returns from Refuses: a change that is
// not this computer's to make. Code and Message are for the person, in
// the shape the Settings window reads.
type Refusal struct{ Code, Message string }

func (r *Refusal) Error() string { return "pool: " + r.Code }

// AsRefusal is the Refusal in err's chain, if there is one.
func AsRefusal(err error) (*Refusal, bool) {
	var r *Refusal
	ok := errors.As(err, &r)
	return r, ok
}

// Paused reports whether the extension has paused answers between
// computers.
func (n *Node) Paused() bool { return n.ext.Paused() }

// Refuses is the extension's refusal of a change this computer is about
// to start, nil when it has none.
func (n *Node) Refuses(c Change, id string) error { return n.ext.Refuses(c, id) }
