// Package connect runs the connect flow: an app asks, the user approves in
// Trace Engine's own window, and the app collects its key. It has the shape
// of the OAuth device flow (RFC 8628) over loopback.
//
// Requests live in memory only. An approved app's key is made when it collects
// it, and its earlier key works until the new one has reached it.
package connect

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"sort"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"aigate/internal/store"
)

// Lifetime is how long a request waits for a decision.
const Lifetime = 5 * time.Minute

// MaxPending is how many requests may wait at once.
const MaxPending = 8

var (
	ErrPending = errors.New("authorization_pending")
	ErrDenied  = errors.New("access_denied")
	ErrExpired = errors.New("expired_token")
	ErrInvalid = errors.New("invalid_grant")
	ErrTooMany = errors.New("too many requests are waiting")
	ErrBadName = errors.New("the app name must be 1 to 64 printable characters")
	ErrNoSuch  = errors.New("no request with that code is waiting")
	ErrDecided = errors.New("that request was already decided")
)

type status int

const (
	waiting status = iota
	approved
	denied
	collected
)

type flow struct {
	deviceHash string
	userCode   string
	appName    string
	expires    time.Time
	status     status
	grantID    string
	decided    chan struct{}
}

// Pending is a request as the approval window shows it.
type Pending struct {
	UserCode string    `json:"user_code"`
	AppName  string    `json:"app_name"`
	Expires  time.Time `json:"expires_at"`
	// Replaces is true when an app of this name is already connected;
	// approving replaces that connection.
	Replaces bool `json:"replaces"`
}

// Flows holds the requests in progress.
type Flows struct {
	st  *store.Store
	now func() time.Time

	mu       sync.Mutex
	byDevice map[string]*flow
	byUser   map[string]*flow
}

// New returns an empty set of flows that create grants in st.
func New(st *store.Store) *Flows {
	return &Flows{st: st, now: time.Now, byDevice: map[string]*flow{}, byUser: map[string]*flow{}}
}

// SetClock replaces the clock, for tests.
func (f *Flows) SetClock(now func() time.Time) { f.mu.Lock(); f.now = now; f.mu.Unlock() }

func hash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// ValidName reports whether name may be shown in the approval window.
func ValidName(name string) bool {
	if name == "" || utf8.RuneCountInString(name) > 64 || !utf8.ValidString(name) {
		return false
	}
	for _, r := range name {
		if !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}

// sweep forgets expired requests. Callers hold f.mu.
func (f *Flows) sweep() {
	now := f.now()
	for d, fl := range f.byDevice {
		if now.After(fl.expires.Add(time.Minute)) {
			delete(f.byDevice, d)
			if f.byUser[fl.userCode] == fl {
				delete(f.byUser, fl.userCode)
			}
		}
	}
}

// Start records a request from appName and returns the app's secret
// device code and the code to show people.
func (f *Flows) Start(appName string) (deviceCode, userCode string, err error) {
	if !ValidName(appName) {
		return "", "", ErrBadName
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sweep()
	n := 0
	for _, fl := range f.byDevice {
		if fl.status == waiting && f.now().Before(fl.expires) {
			n++
		}
	}
	if n >= MaxPending {
		return "", "", ErrTooMany
	}
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return "", "", err
	}
	deviceCode = base64.RawURLEncoding.EncodeToString(secret)
	for {
		userCode, err = newUserCode()
		if err != nil {
			return "", "", err
		}
		if _, taken := f.byUser[userCode]; !taken {
			break
		}
	}
	fl := &flow{deviceHash: hash(deviceCode), userCode: userCode, appName: appName,
		expires: f.now().Add(Lifetime), decided: make(chan struct{})}
	f.byDevice[fl.deviceHash] = fl
	f.byUser[userCode] = fl
	return deviceCode, userCode, nil
}

var words = []string{
	"TULIP", "MAPLE", "RIVER", "CEDAR", "AMBER", "OTTER", "HERON", "COMET",
	"BIRCH", "CORAL", "DUNE", "EMBER", "FERN", "GROVE", "HAZEL", "IVORY",
	"JADE", "KITE", "LARK", "MOSS", "NOVA", "OLIVE", "PEARL", "QUAIL",
	"ROBIN", "SAGE", "TIDE", "UMBER", "VALE", "WREN", "YARROW", "ZEPHYR",
	"ASPEN", "BEACON", "CLOVER", "DELTA", "EAGLE", "FROST", "GLADE", "HARBOR",
	"IRIS", "JUNIPER", "KESTREL", "LOTUS", "MEADOW", "NUTMEG", "ORCHID", "PINE",
}

func newUserCode() (string, error) {
	w, err := rand.Int(rand.Reader, big.NewInt(int64(len(words))))
	if err != nil {
		return "", err
	}
	d, err := rand.Int(rand.Reader, big.NewInt(90))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s-%d", words[w.Int64()], d.Int64()+10), nil
}

// Pending lists the requests waiting for a decision, oldest first.
func (f *Flows) Pending() []Pending {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sweep()
	out := []Pending{}
	for _, fl := range f.byDevice {
		if fl.status == waiting && f.now().Before(fl.expires) {
			n, _ := f.st.CountLive(fl.appName)
			out = append(out, Pending{UserCode: fl.userCode, AppName: fl.appName, Expires: fl.expires, Replaces: n > 0})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Expires.Before(out[j].Expires) })
	return out
}

func (f *Flows) decide(userCode string, approve bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sweep()
	fl, ok := f.byUser[userCode]
	if !ok || !f.now().Before(fl.expires) {
		return ErrNoSuch
	}
	if fl.status != waiting {
		return ErrDecided
	}
	if approve {
		fl.status = approved
	} else {
		fl.status = denied
	}
	close(fl.decided)
	return nil
}

// Approve lets the app collect a key. Once it has (see Delivered), that
// replaces any earlier grant of the same name.
func (f *Flows) Approve(userCode string) error { return f.decide(userCode, true) }

// Deny refuses the request.
func (f *Flows) Deny(userCode string) error { return f.decide(userCode, false) }

// Poll returns the key once the request is approved, waiting up to wait for
// a decision. It returns ErrPending, ErrDenied, ErrExpired or ErrInvalid
// otherwise. Call Delivered when the key was sent: a device code yields a key
// once, unless it got lost on the way.
func (f *Flows) Poll(ctx context.Context, deviceCode string, wait time.Duration) (key, grantID string, err error) {
	h := hash(deviceCode)
	f.mu.Lock()
	fl, ok := f.byDevice[h]
	f.mu.Unlock()
	if !ok {
		return "", "", ErrInvalid
	}
	if wait > 0 {
		t := time.NewTimer(wait)
		defer t.Stop()
		select {
		case <-fl.decided:
		case <-t.C:
		case <-ctx.Done():
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	switch fl.status {
	case approved:
		if err := ctx.Err(); err != nil {
			return "", "", err // the app went away; the key waits for it
		}
		key, g, err := f.st.CreateGrant(fl.appName)
		if err != nil {
			return "", "", err
		}
		fl.grantID, fl.status = g.ID, collected
		return key, g.ID, nil
	case denied:
		return "", "", ErrDenied
	case collected:
		return "", "", ErrInvalid
	}
	if !f.now().Before(fl.expires) {
		return "", "", ErrExpired
	}
	return "", "", ErrPending
}

// Delivered says whether the key Poll gave reached the app. If it did, the
// app's earlier grants end. If not, that key ends instead, and the app may
// collect another.
func (f *Flows) Delivered(deviceCode string, ok bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	fl := f.byDevice[hash(deviceCode)]
	if fl == nil || fl.status != collected || fl.grantID == "" {
		return ErrInvalid
	}
	id := fl.grantID
	fl.grantID = ""
	if ok {
		_, err := f.st.RevokeOthers(fl.appName, id)
		return err
	}
	fl.status = approved
	return f.st.Revoke(id)
}
