package pool

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"aigate/internal/brand"
	"aigate/internal/guard"
	"aigate/internal/store"
)

// The key-checked phone routes. A phone sends its key on every request; the
// node checks it before reading the body, answers /phone/v1/hello itself and
// hands /phone/v1/models and /phone/v1/chat/completions to the server's
// phone handler (SetPhoneAPI), which runs them through the same router as an
// app's request on this computer. Phone keys work nowhere else, and keys are
// never logged.

// PhoneSyncWait is the longest a computer that has just started, or has
// heard from no member for AwayAfter, answers phones with waking_up while it
// waits to exchange status with a member, and for anything an extension
// is behind on. Waiting lets a phone removal made while
// it was away arrive before the phone is served. Tests shorten it
// (setPhoneSyncWait); it is atomic as goroutines of other nodes read it.
func PhoneSyncWait() time.Duration { return time.Duration(phoneSyncWait.Load()) }

var phoneSyncWait atomic.Int64

func init() { phoneSyncWait.Store(int64(10 * time.Second)) }

// waking tracks whether this computer has caught up with the pool lately.
// Times are wall clock (no monotonic reading), so time asleep counts.
type waking struct {
	mu        sync.Mutex
	exchanged time.Time // last status exchanged with a member
	waitFrom  time.Time // when the current wait began; zero while caught up
	observed  time.Time // when the gate was last looked at
}

// behindLocked is behind with w.mu held.
func (w *waking) behindLocked(now time.Time) bool {
	return w.exchanged.IsZero() || now.Sub(w.exchanged) > AwayAfter || now.Sub(w.observed) > AwayAfter
}

// behind reports whether this computer has not caught up at now: no
// status exchanged within AwayAfter, or not looked at for that long (it
// slept). Unlike wakingUp it changes nothing.
func (w *waking) behind(now time.Time) bool {
	now = now.Round(0)
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.behindLocked(now)
}

type phoneCtxKey struct{}

// PhoneFrom returns the phone whose key the node checked for this request.
func PhoneFrom(ctx context.Context) (store.Phone, bool) {
	p, ok := ctx.Value(phoneCtxKey{}).(store.Phone)
	return p, ok
}

// SetPhoneAPI sets the handler for /phone/v1/models and
// /phone/v1/chat/completions. It gets requests whose phone key, waking gate
// and body cap have passed, with the phone in the context (PhoneFrom).
func (n *Node) SetPhoneAPI(h http.Handler) {
	n.mu.Lock()
	n.phoneAPI = h
	n.mu.Unlock()
}

func wallNow() time.Time { return time.Now().Round(0) }

// noteExchange records a status exchange with a member.
func (n *Node) noteExchange(now time.Time) {
	now = now.Round(0)
	n.wake.mu.Lock()
	n.wake.exchanged, n.wake.waitFrom, n.wake.observed = now, time.Time{}, now
	n.wake.mu.Unlock()
}

// wakingUp reports whether phones must wait at now: this computer has
// members, has not exchanged status with one within AwayAfter, and has not
// yet waited PhoneSyncWait. A gap of more than AwayAfter since the gate was
// last looked at (heartbeats look every HeartbeatEvery) means the computer
// was asleep, so a new wait begins.
func (n *Node) wakingUp(now time.Time, hasMembers bool) bool {
	if !hasMembers {
		return false
	}
	now = now.Round(0)
	w := &n.wake
	w.mu.Lock()
	defer w.mu.Unlock()
	gap := now.Sub(w.observed) > AwayAfter
	w.observed = now
	if !gap && !w.exchanged.IsZero() && now.Sub(w.exchanged) <= AwayAfter {
		w.waitFrom = time.Time{}
		return false
	}
	if w.waitFrom.IsZero() || gap {
		w.waitFrom = now
	}
	return now.Sub(w.waitFrom) < PhoneSyncWait()
}

// phoneBearer is the key in an Authorization header, or "".
func phoneBearer(h string) string {
	parts := strings.Fields(h)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "bearer") {
		return ""
	}
	return parts[1]
}

// servePhoneAPI serves the key-checked phone routes. The Origin check has
// run already (servePhone). In order: the route; the key, before any of the
// body is read; the waking gate; the key again, as it is after the gate; in
// order, what an extension refuses; the body cap.
func (n *Node) servePhoneAPI(w http.ResponseWriter, r *http.Request) {
	// The path decides nothing about the body, so any other route is not
	// found whatever the key.
	route := r.Method + " " + r.URL.Path
	switch route {
	case "GET /phone/v1/hello", "GET /phone/v1/models", "POST /phone/v1/chat/completions":
	default:
		writePhoneError(w, "not_found")
		return
	}
	key := phoneBearer(r.Header.Get("Authorization"))
	if key == "" {
		writePhoneError(w, "missing_key")
		return
	}
	if !strings.HasPrefix(key, store.PhoneKeyPrefix) {
		// An app key, or anything else: never a phone's.
		writePhoneError(w, "unknown_phone")
		return
	}
	phone, ok, err := n.st.PhoneByKey(key)
	if err != nil {
		writePhoneError(w, "server_error")
		return
	}
	if !ok {
		removed, err := n.st.PhoneRemovedByKey(key)
		if err != nil {
			writePhoneError(w, "server_error")
			return
		}
		if removed {
			writePhoneError(w, "phone_removed")
			return
		}
	}
	members, err := n.st.Members()
	if err != nil {
		writePhoneError(w, "server_error")
		return
	}
	n.ext.PhoneAsked(members)
	if n.wakingUp(wallNow(), len(members) > 0) || n.ext.PhonesHeld(wallNow(), members) {
		// A key this computer does not know may be a phone allowed on
		// another while this one was away: the phone stops on 401, so only
		// a computer that has caught up says unknown_phone. Phones wait too
		// while an extension is behind (Extension.Behind).
		writePhoneError(w, "waking_up")
		return
	}
	// Look again: a heartbeat may have merged a removal (or the phone)
	// while the gate was checked, and only this answer may be served.
	phone, ok, err = n.st.PhoneByKey(key)
	if err != nil {
		writePhoneError(w, "server_error")
		return
	}
	if !ok {
		removed, err := n.st.PhoneRemovedByKey(key)
		switch {
		case err != nil:
			writePhoneError(w, "server_error")
		case removed:
			writePhoneError(w, "phone_removed")
		default:
			n.writeUnknownPhone(w)
		}
		return
	}
	// An extension may refuse a phone this computer knows. Checked after
	// the gate, as what it decides by may be on its way too.
	if n.ext.RefusePhone(w, route, key, phone) {
		return
	}

	n.mu.Lock()
	api := n.phoneAPI
	n.mu.Unlock()
	if route == "GET /phone/v1/hello" {
		n.servePhoneHello(w, r, phone, members)
		return
	}
	if api == nil {
		writePhoneError(w, "not_found")
		return
	}
	if !capPhoneBody(w, r) {
		return
	}
	api.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), phoneCtxKey{}, phone)))
}

// capPhoneBody reads the body into memory, up to guard.MaxBody, answering
// 413 too_large itself when it is larger.
func capPhoneBody(w http.ResponseWriter, r *http.Request) bool {
	if r.ContentLength > guard.MaxBody {
		writePhoneError(w, "too_large")
		return false
	}
	if r.Body == nil || r.Body == http.NoBody {
		return true
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, guard.MaxBody))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writePhoneError(w, "too_large")
		} else {
			writePhoneError(w, "bad_request")
		}
		return false
	}
	r.Body = io.NopCloser(bytes.NewReader(data))
	r.ContentLength = int64(len(data))
	r.TransferEncoding = nil
	return true
}

type phoneHelloBody struct {
	Computer phoneComputer `json:"computer"`
	Phone    phoneComputer `json:"phone"`
	Version  string        `json:"version"`
	Members  []phoneMember `json:"members"`
	Extra    Extra         `json:"-"` // what the extension adds (PhoneExtra)
}

// MarshalJSON adds Extra's members to the hello's own.
func (b phoneHelloBody) MarshalJSON() ([]byte, error) {
	type plain phoneHelloBody
	return withExtra(plain(b), b.Extra)
}

func (n *Node) servePhoneHello(w http.ResponseWriter, r *http.Request, p store.Phone, members []store.Member) {
	writeJSON(w, http.StatusOK, phoneHelloBody{
		Computer: phoneComputer{ID: n.id.ID, Name: n.id.Name},
		Phone:    phoneComputer{ID: p.ID, Name: p.Name},
		Version:  brand.Version,
		Members:  phoneMembers(n.id, localAddr(r), n.ext.PhoneMembers(members)),
		Extra:    n.ext.PhoneExtra(p.ID),
	})
}

// writeUnknownPhone answers a key this computer does not know, or the
// extension does not list: waking_up while it knows it has not caught up,
// else unknown_phone.
func (n *Node) writeUnknownPhone(w http.ResponseWriter) {
	if n.ext.Behind(wallNow()) {
		writePhoneError(w, "waking_up")
		return
	}
	writePhoneError(w, "unknown_phone")
}
