package pool

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"aigate/internal/brand"
	"aigate/internal/store"
)

// addPhone allows a phone on n, as a finished pairing would, and returns
// its key.
func addPhone(t *testing.T, n *Node, name string) (store.Phone, string) {
	t.Helper()
	key, hash := store.NewPhoneKey()
	now := time.Now()
	p := store.Phone{ID: store.NewPhoneID(), Name: name, KeyHash: hash, AddedBy: n.id.Name,
		AddedAt: now, ChangedAt: stamp(now)}
	require(t, n.st.PutPhone(p) == nil, "put phone")
	n.changed()
	return p, key
}

func hasPhone(n *Node, key string) bool {
	_, ok, err := n.st.PhoneByKey(key)
	return err == nil && ok
}

// hello asks n for /phone/v1/hello with key.
func hello(t *testing.T, n *Node, key string) (int, string, phoneHelloReply) {
	t.Helper()
	p := newPhoneClient(t, addrOf(n), n.id.Fingerprint)
	var r phoneHelloReply
	st, code := p.do(http.MethodGet, "/phone/v1/hello", nil, &r, "Authorization", "Bearer "+key)
	return st, code, r
}

type phoneHelloReply struct {
	Computer struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"computer"`
	Phone struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"phone"`
	Version string `json:"version"`
	Members []struct {
		ID          string `json:"id"`
		Name        string `json:"name"`
		Fingerprint string `json:"fingerprint"`
		Addr        string `json:"addr"`
	} `json:"members"`
}

// restartAsNew stops n and starts a new node on the same identity and
// store, as the computer coming back after a restart or a long sleep.
func restartAsNew(t *testing.T, n *Node) *Node {
	t.Helper()
	stopNode(n)
	n2 := NewNode(n.id, n.st, discoveryFor(t), 0)
	srv := httptest.NewUnstartedServer(n2.Handler())
	srv.TLS = n2.TLSConfig()
	srv.StartTLS()
	testServers.Store(n2, srv)
	t.Cleanup(func() { currentServer(n2).Close() })
	t.Cleanup(func() { n2.StopHeartbeats() })
	u, err := url.Parse(srv.URL)
	require(t, err == nil, err)
	port, err := strconv.Atoi(u.Port())
	require(t, err == nil, err)
	n2.port = port
	return n2
}

func TestPhoneHello(t *testing.T) {
	a, b := newTestNode(t, "Mac mini"), newTestNode(t, "Office PC")
	pair(t, a, b)
	phone, key := addPhone(t, a, "Sam's iPhone")
	// a has members but no status exchanged yet: let it count as caught up.
	a.noteExchange(time.Now())

	st, code, r := hello(t, a, key)
	require(t, st == http.StatusOK, "hello: "+strconv.Itoa(st)+" "+code)
	require(t, r.Computer.ID == a.id.ID && r.Computer.Name == "Mac mini", r.Computer)
	require(t, r.Phone.ID == phone.ID && r.Phone.Name == "Sam's iPhone", r.Phone)
	require(t, r.Version == brand.Version, r.Version)
	require(t, len(r.Members) == 2, r.Members)
	require(t, r.Members[0].ID == a.id.ID && r.Members[0].Fingerprint == a.id.Fingerprint && r.Members[0].Addr == addrOf(a), r.Members[0])
	require(t, r.Members[1].ID == b.id.ID && r.Members[1].Fingerprint == b.id.Fingerprint, r.Members[1])
}

func TestPhoneKeyChecks(t *testing.T) {
	n := newTestNode(t, "Mac mini")
	_, key := addPhone(t, n, "Phone")
	p := newPhoneClient(t, addrOf(n), n.id.Fingerprint)
	for _, c := range []struct{ authz, want string }{
		{"", "missing_key"},
		{"Basic abc", "missing_key"},
		{"Bearer ", "missing_key"},
		{"Bearer sk-local-abc", "unknown_phone"},
		{"Bearer sk-phone-nobodyknowsthis", "unknown_phone"},
	} {
		var hdr []string
		if c.authz != "" {
			hdr = []string{"Authorization", c.authz}
		}
		for _, path := range []string{"/phone/v1/hello", "/phone/v1/models"} {
			st, code := p.do(http.MethodGet, path, nil, nil, hdr...)
			require(t, st == http.StatusUnauthorized && code == c.want, c.authz+" "+path+": "+strconv.Itoa(st)+" "+code)
		}
	}
	// Any other phone route is not found, with a known key or none.
	for _, path := range []string{"/phone/v1/nothing", "/phone/v1/admin/status", "/phone/v1"} {
		st, code := p.do(http.MethodGet, path, nil, nil, "Authorization", "Bearer "+key)
		require(t, st == http.StatusNotFound && code == "not_found", path+": "+code)
		st, code = p.do(http.MethodGet, path, nil, nil)
		require(t, st == http.StatusNotFound && code == "not_found", path+" without a key: "+code)
	}
	st, code := p.do(http.MethodPost, "/phone/v1/hello", nil, nil, "Authorization", "Bearer "+key)
	require(t, st == http.StatusNotFound && code == "not_found", "POST hello: "+code)
	// Without a server handler the two server routes are not found either.
	st, code = p.do(http.MethodGet, "/phone/v1/models", nil, nil, "Authorization", "Bearer "+key)
	require(t, st == http.StatusNotFound && code == "not_found", "models without a handler: "+code)
}

func TestPhoneRoutesPassPhoneToHandler(t *testing.T) {
	n := newTestNode(t, "Mac mini")
	phone, key := addPhone(t, n, "Phone")
	var gotPhone store.Phone
	var gotOK bool
	var gotBody string
	var gotPath string
	n.SetPhoneAPI(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPhone, gotOK = PhoneFrom(r.Context())
		b, _ := io.ReadAll(r.Body)
		gotBody, gotPath = string(b), r.URL.Path
		w.Write([]byte(`{}`))
	}))
	p := newPhoneClient(t, addrOf(n), n.id.Fingerprint)
	st, _ := p.do(http.MethodPost, "/phone/v1/chat/completions", map[string]string{"model": "default"}, nil,
		"Authorization", "Bearer "+key)
	require(t, st == http.StatusOK, st)
	require(t, gotOK && gotPhone.ID == phone.ID, "phone not in the context")
	need(t, gotPath == "/phone/v1/chat/completions" && gotBody == `{"model":"default"}`, gotPath, gotBody)
	gotOK = false
	p.do(http.MethodGet, "/phone/v1/models", nil, nil, "Authorization", "Bearer "+key)
	require(t, gotOK && gotPath == "/phone/v1/models", "models not passed on")
	gotOK = false
	p.do(http.MethodGet, "/phone/v1/chat/completions", nil, nil, "Authorization", "Bearer "+key)
	require(t, !gotOK, "GET chat passed on")
}

// A caller without a phone key is turned away before a byte of its body is
// read: the network twin of the loopback TestNoKeyBodyIsNeverRead.
func TestPhoneNoKeyBodyNeverRead(t *testing.T) {
	n := newTestNode(t, "Mac mini")
	_, key := addPhone(t, n, "Phone")
	n.SetPhoneAPI(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.Copy(io.Discard, r.Body) }))
	appKey, _, err := n.st.CreateGrant("Ledger")
	require(t, err == nil, err)
	for _, authz := range []string{"", "Bearer sk-phone-unknown", "Bearer " + appKey} {
		body := &trackedBody{r: bytes.NewReader(make([]byte, 1<<20))}
		req := httptest.NewRequest(http.MethodPost, "/phone/v1/chat/completions", body)
		if authz != "" {
			req.Header.Set("Authorization", authz)
		}
		rec := httptest.NewRecorder()
		n.Handler().ServeHTTP(rec, req)
		require(t, rec.Code == http.StatusUnauthorized, authz+": "+strconv.Itoa(rec.Code))
		require(t, !body.read, authz+": the body was read before the key was checked")
	}
	// With a key, an oversize body is still refused cleanly.
	req := httptest.NewRequest(http.MethodPost, "/phone/v1/chat/completions", bytes.NewReader(nil))
	req.ContentLength = 65 << 20
	req.Header.Set("Authorization", "Bearer "+key)
	rec := httptest.NewRecorder()
	n.Handler().ServeHTTP(rec, req)
	need(t, rec.Code == http.StatusRequestEntityTooLarge && strings.Contains(rec.Body.String(), `"too_large"`), rec.Code, rec.Body.String())
	// And so is one that turns out larger than it said.
	req = httptest.NewRequest(http.MethodPost, "/phone/v1/chat/completions", io.LimitReader(zeros{}, 64<<20+1))
	req.ContentLength = -1
	req.Header.Set("Authorization", "Bearer "+key)
	rec = httptest.NewRecorder()
	n.Handler().ServeHTTP(rec, req)
	require(t, rec.Code == http.StatusRequestEntityTooLarge, rec.Code)
}

type trackedBody struct {
	r    io.Reader
	read bool
}

func (b *trackedBody) Read(p []byte) (int, error) { b.read = true; return b.r.Read(p) }
func (b *trackedBody) Close() error               { return nil }

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }

func TestPhoneOriginRefused(t *testing.T) {
	n := newTestNode(t, "Mac mini")
	_, key := addPhone(t, n, "Phone")
	called := false
	n.SetPhoneAPI(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
	p := newPhoneClient(t, addrOf(n), n.id.Fingerprint)
	for _, path := range []string{"/phone/v1/hello", "/phone/v1/models", "/phone/v1/chat/completions"} {
		method := http.MethodGet
		if strings.HasSuffix(path, "completions") {
			method = http.MethodPost
		}
		st, code := p.do(method, path, map[string]string{"model": "m"}, nil,
			"Authorization", "Bearer "+key, "Origin", "https://example.com")
		require(t, st == http.StatusForbidden && code == "origin_refused", path+": "+code)
	}
	// An empty Origin is still an Origin: over the network and straight
	// into the handler, on the key-checked routes and a pairing route.
	st, code := p.do(http.MethodGet, "/phone/v1/hello", nil, nil, "Authorization", "Bearer "+key, "Origin", "")
	require(t, st == http.StatusForbidden && code == "origin_refused", "empty Origin over the network: "+code)
	for _, path := range []string{"/phone/v1/hello", "/phone/v1/chat/completions", "/phone/v1/pair/start"} {
		method := http.MethodGet
		if path != "/phone/v1/hello" {
			method = http.MethodPost
		}
		req := httptest.NewRequest(method, path, strings.NewReader(`{"model":"m"}`))
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header["Origin"] = []string{""}
		rec := httptest.NewRecorder()
		n.Handler().ServeHTTP(rec, req)
		require(t, rec.Code == http.StatusForbidden && strings.Contains(rec.Body.String(), `"origin_refused"`),
			path+" with an empty Origin: "+rec.Body.String())
	}
	require(t, !called, "a request with an Origin reached the server")
}

// A known phone's request while the gate is closed gets waking_up, and its
// body is never read.
func TestWakingBodyNeverRead(t *testing.T) {
	a, b := newTestNode(t, "A"), newTestNode(t, "B")
	pair(t, a, b) // members, but no status exchanged since a started
	_, key := addPhone(t, a, "Phone")
	called := false
	a.SetPhoneAPI(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
	body := &trackedBody{r: bytes.NewReader(make([]byte, 1<<20))}
	req := httptest.NewRequest(http.MethodPost, "/phone/v1/chat/completions", body)
	req.Header.Set("Authorization", "Bearer "+key)
	rec := httptest.NewRecorder()
	a.Handler().ServeHTTP(rec, req)
	need(t, rec.Code == http.StatusServiceUnavailable && strings.Contains(rec.Body.String(), `"waking_up"`), rec.Code, rec.Body.String())
	require(t, !body.read, "the body was read while waking up")
	require(t, !called, "passed on while waking up")
}

// Removing a phone on one computer reaches the others with the next
// heartbeats, and each then refuses it as removed.
func TestRemovedPhoneGets401Everywhere(t *testing.T) {
	shortHeartbeats(t)
	a, b := newTestNode(t, "A"), newTestNode(t, "B")
	pair(t, a, b)
	phone, key := addPhone(t, a, "Phone")
	startAll(a, b)
	eventually(t, 5*time.Second, func() bool { return hasPhone(b, key) }, "the phone never reached B")
	eventually(t, 5*time.Second, func() bool { st, _, _ := hello(t, b, key); return st == http.StatusOK }, "B never served the phone")

	require(t, a.RemovePhone(phone.ID) == nil, "remove")
	st, code, _ := hello(t, a, key)
	require(t, st == http.StatusUnauthorized && code == "phone_removed", "A: "+code)
	removed := time.Now()
	eventually(t, 5*time.Second, func() bool {
		st, code, _ := hello(t, b, key)
		return st == http.StatusUnauthorized && code == "phone_removed"
	}, "B still serves the removed phone")
	// Two heartbeat rounds, plus room for TLS handshakes under -race.
	need(t, time.Since(removed) < 2*HeartbeatEvery+time.Second, "too slow", time.Since(removed))
}

// A computer coming back with a stale phone list answers phones with
// waking_up until it has caught up with a member, so a phone removed while
// it was away is never served.
func TestWokenMemberSyncsBeforePhone(t *testing.T) {
	shortHeartbeats(t)
	a, b := newTestNode(t, "A"), newTestNode(t, "B")
	pair(t, a, b)
	phone, key := addPhone(t, a, "Phone")
	startAll(a, b)
	eventually(t, 5*time.Second, func() bool { return hasPhone(b, key) }, "the phone never reached B")

	stopNode(b)
	require(t, a.RemovePhone(phone.ID) == nil, "remove")
	b2 := restartAsNew(t, b)
	require(t, hasPhone(b2, key), "B's list should be stale")

	started := time.Now()
	st, code, _ := hello(t, b2, key)
	require(t, time.Since(started) < time.Second, "slow first request")
	require(t, st == http.StatusServiceUnavailable && code == "waking_up", "first request: "+strconv.Itoa(st)+" "+code)
	// An unknown key is not called unknown while catching up either: it may
	// be a phone allowed elsewhere meanwhile.
	st, code, _ = hello(t, b2, "sk-phone-addedwhileaway")
	require(t, st == http.StatusServiceUnavailable && code == "waking_up", "unknown while waking: "+code)

	b2.StartHeartbeats(ctx)
	eventually(t, 5*time.Second, func() bool {
		st, code, _ := hello(t, b2, key)
		require(t, st != http.StatusOK, "the removed phone was served")
		return st == http.StatusUnauthorized && code == "phone_removed"
	}, "B never learned the phone was removed")
	require(t, time.Since(started) < PhoneSyncWait(), "only let through by the wait")
}

// Without members there is nobody to catch up with; with members that never
// answer, phones are served once PhoneSyncWait has passed.
func TestWakingGate(t *testing.T) {
	alone := newTestNode(t, "Alone")
	_, key := addPhone(t, alone, "Phone")
	st, code, _ := hello(t, alone, key)
	require(t, st == http.StatusOK, "alone: "+code)

	// Default timings: the checks below step a clock by seconds.
	a, b := newTestNode(t, "A"), newTestNode(t, "B")
	pair(t, a, b)
	stopNode(b)
	_, key = addPhone(t, a, "Phone")
	a2 := restartAsNew(t, a)
	st, code, _ = hello(t, a2, key)
	require(t, st == http.StatusServiceUnavailable && code == "waking_up", "before the wait: "+code)
	now := time.Now()
	require(t, a2.wakingUp(now.Add(PhoneSyncWait()-time.Second), true), "let through too soon")
	require(t, !a2.wakingUp(now.Add(PhoneSyncWait()+time.Millisecond), true), "still waiting after PhoneSyncWait")
	require(t, !a2.wakingUp(now, false), "no members, yet waiting")

	// Caught up, then silent for AwayAfter: waiting again.
	a2.noteExchange(now)
	require(t, !a2.wakingUp(now.Add(AwayAfter/2), true), "waiting while caught up")
	later := now.Add(AwayAfter + time.Millisecond)
	require(t, a2.wakingUp(later, true), "not waiting after AwayAfter of silence")
	require(t, a2.wakingUp(later.Add(PhoneSyncWait()-time.Second), true), "the wait restarted too soon")
	require(t, !a2.wakingUp(later.Add(PhoneSyncWait()+time.Millisecond), true), "still waiting")

	// A gap longer than AwayAfter with nobody looking (the computer slept)
	// starts a new wait.
	asleep := later.Add(time.Hour)
	require(t, a2.wakingUp(asleep, true), "served straight after a sleep")
}

// setPhoneSyncWait sets PhoneSyncWait for one test.
func setPhoneSyncWait(t *testing.T, d time.Duration) {
	t.Helper()
	old := phoneSyncWait.Swap(int64(d))
	t.Cleanup(func() { phoneSyncWait.Store(old) })
}
