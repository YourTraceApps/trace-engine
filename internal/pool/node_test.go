package pool

import (
	"context"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"aigate/internal/store"
)

var ctx = context.Background()

// Every node made in one test shares that test's fake discovery.
var testDiscoveries sync.Map // *testing.T -> *FakeDiscovery

func discoveryFor(t *testing.T) *FakeDiscovery {
	d, _ := testDiscoveries.LoadOrStore(t, NewFakeDiscovery())
	return d.(*FakeDiscovery)
}

// newTestNode starts a node on 127.0.0.1:0 serving its pool handler over TLS.
func newTestNode(t *testing.T, name string) *Node {
	t.Helper()
	id, err := LoadOrCreateIdentity(t.TempDir())
	require(t, err == nil, err)
	id.Name = name
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	require(t, err == nil, err)
	t.Cleanup(func() { st.Close() })

	n := NewNode(id, st, discoveryFor(t), 0)
	srv := httptest.NewUnstartedServer(n.Handler())
	srv.TLS = n.TLSConfig()
	srv.StartTLS()
	testServers.Store(n, srv)
	t.Cleanup(func() { currentServer(n).Close() })
	t.Cleanup(n.CloseJoin)
	t.Cleanup(n.StopHeartbeats)

	u, err := url.Parse(srv.URL)
	require(t, err == nil, err)
	port, err := strconv.Atoi(u.Port())
	require(t, err == nil, err)
	n.port = port // set before the node is used; the test owns it until then
	return n
}

func addrOf(n *Node) string { return "127.0.0.1:" + strconv.Itoa(n.port) }

func assertMembers(t *testing.T, n *Node, names ...string) {
	t.Helper()
	ms, err := n.st.Members()
	require(t, err == nil, err)
	var got []string
	for _, m := range ms {
		got = append(got, m.Name)
	}
	if len(got) != len(names) {
		t.Fatalf("members %v, want %v", got, names)
	}
	for i := range names {
		if got[i] != names[i] {
			t.Fatalf("members %v, want %v", got, names)
		}
	}
}

func memberNamed(t *testing.T, n *Node, name string) store.Member {
	t.Helper()
	ms, err := n.st.Members()
	require(t, err == nil, err)
	for _, m := range ms {
		if m.Name == name {
			return m
		}
	}
	t.Fatalf("no member named %q in %v", name, ms)
	return store.Member{}
}

// pair runs the whole pairing between approver a and joiner b.
func pair(t *testing.T, a, b *Node) {
	t.Helper()
	require(t, b.OpenJoin() == nil, "open join")
	near, err := a.Nearby(ctx)
	require(t, err == nil, err)
	var w Waiting
	for _, x := range near {
		if x.ID == b.id.ID {
			w = x
		}
	}
	require(t, w.ID != "", "joiner not nearby")
	code, err := a.Hello(ctx, w)
	require(t, err == nil, err)
	require(t, b.ConfirmCode(code) == nil, "confirm")
	require(t, a.Approve(ctx, w.ID) == nil, "approve")
}

// raw sends a request to addr as node n (presenting n's certificate) and
// returns the status code.
func raw(t *testing.T, n *Node, method, addr, path string, body any) int {
	t.Helper()
	status, _ := rawCode(t, n, method, addr, path, body)
	return status
}

// rawCode is raw that also returns the "error" code of a non-200 reply.
func rawCode(t *testing.T, n *Node, method, addr, path string, body any) (int, string) {
	t.Helper()
	res, err := n.call(ctx, method, addr, path, body, nil, func([]byte) error { return nil })
	require(t, err == nil, err)
	return res.status, res.code
}

// rawReply is rawCode that also decodes a 200 reply into out.
func rawReply(t *testing.T, n *Node, method, addr, path string, body, out any) (int, string) {
	t.Helper()
	res, err := n.call(ctx, method, addr, path, body, out, func([]byte) error { return nil })
	require(t, err == nil, err)
	return res.status, res.code
}

// helloBodyFor is a well-formed hello from n committing to nonce.
func helloBodyFor(n *Node, nonce []byte) helloBody {
	return helloBody{Name: n.id.Name, Commit: hex.EncodeToString(commitment(n.id.DER, nonce))}
}

// sessionOf is the session a's hello to b started.
func sessionOf(a, b *Node) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.seen[b.id.ID].session
}

// shortApproveWait makes Approve give up on an unconfirmed joiner quickly.
func shortApproveWait(t *testing.T, every, limit time.Duration) {
	oldEvery, oldLimit := approveRetryEvery, approveWaitLimit
	approveRetryEvery, approveWaitLimit = every, limit
	t.Cleanup(func() { approveRetryEvery, approveWaitLimit = oldEvery, oldLimit })
}

// helloFrom has a say hello to the waiting b and returns the code.
func helloFrom(t *testing.T, a, b *Node) string {
	t.Helper()
	code, err := a.Hello(ctx, Waiting{ID: b.id.ID, Name: b.id.Name, Addr: addrOf(b)})
	require(t, err == nil, err)
	return code
}

func TestPairTwoComputers(t *testing.T) {
	a, b := newTestNode(t, "Mac mini"), newTestNode(t, "Back office PC")
	require(t, b.OpenJoin() == nil, "open join")
	near, _ := a.Nearby(ctx)
	if len(near) != 1 || near[0].Name != "Back office PC" {
		t.Fatalf("nearby %v", near)
	}
	code, err := a.Hello(ctx, near[0])
	require(t, err == nil, err)
	if js := b.JoinState(); js.Code != code || js.FromName != "Mac mini" || js.Confirmed {
		t.Fatalf("codes differ: %q vs %+v", code, js)
	}
	require(t, b.ConfirmCode(code) == nil, "confirm")
	if !b.JoinState().Confirmed {
		t.Fatal("not confirmed")
	}
	require(t, a.Approve(ctx, near[0].ID) == nil, "approve")
	if !b.JoinState().Joined {
		t.Fatal("joiner not joined")
	}
	assertMembers(t, a, "Back office PC")
	assertMembers(t, b, "Mac mini")
	name, err := a.Ping(ctx, memberNamed(t, a, "Back office PC"))
	if err != nil || name != "Back office PC" {
		t.Fatalf("ping a->b: %q %v", name, err)
	}
	name, err = b.Ping(ctx, memberNamed(t, b, "Mac mini"))
	if err != nil || name != "Mac mini" {
		t.Fatalf("ping b->a: %q %v", name, err)
	}
	// Once joined, b is a member and no longer shows up as waiting.
	near, _ = a.Nearby(ctx)
	if len(near) != 0 {
		t.Fatalf("nearby after join %v", near)
	}
}

func TestStrangerRefused(t *testing.T) {
	a, b, c := newTestNode(t, "Mac mini"), newTestNode(t, "Back office PC"), newTestNode(t, "Stranger")
	pair(t, a, b)
	_, err := c.Ping(ctx, store.Member{ID: a.id.ID, Name: "Mac mini", Fingerprint: a.id.Fingerprint, Addr: addrOf(a)})
	if !errors.Is(err, ErrNotMember) {
		t.Fatalf("stranger ping: %v", err)
	}
}

func TestRemovedMemberRefused(t *testing.T) {
	a, b := newTestNode(t, "Mac mini"), newTestNode(t, "Back office PC")
	pair(t, a, b)
	mac := memberNamed(t, b, "Mac mini") // b forgets the pool once told
	require(t, a.Remove(b.id.ID) == nil, "remove")
	_, err := b.Ping(ctx, mac)
	if !errors.Is(err, ErrNotMember) {
		t.Fatalf("removed member ping: %v", err)
	}
}

func TestWelcomeFromOtherCertRefused(t *testing.T) {
	a, b, c := newTestNode(t, "Mac mini"), newTestNode(t, "Back office PC"), newTestNode(t, "Stranger")
	require(t, b.OpenJoin() == nil, "open join")
	near, _ := a.Nearby(ctx)
	require(t, len(near) == 1, near)
	code, err := a.Hello(ctx, near[0])
	require(t, err == nil, err)
	require(t, b.ConfirmCode(code) == nil, "confirm")

	status := raw(t, c, http.MethodPost, addrOf(b), "/pool/v1/welcome", map[string]any{"members": []any{}, "port": c.port})
	if status != http.StatusForbidden {
		t.Fatalf("welcome from stranger: %d", status)
	}
	if b.JoinState().Joined {
		t.Fatal("joined from a stranger's welcome")
	}
	assertMembers(t, b)
}

func TestApproveAfterJoinClosed(t *testing.T) {
	a, b := newTestNode(t, "Mac mini"), newTestNode(t, "Back office PC")
	require(t, b.OpenJoin() == nil, "open join")
	near, _ := a.Nearby(ctx)
	require(t, len(near) == 1, near)
	code, err := a.Hello(ctx, near[0])
	require(t, err == nil, err)
	require(t, b.ConfirmCode(code) == nil, "confirm")
	b.CloseJoin()
	if err := a.Approve(ctx, near[0].ID); !errors.Is(err, ErrJoinClosed) {
		t.Fatalf("approve after close: %v", err)
	}
	assertMembers(t, a)
	assertMembers(t, b)
}

func TestApproveWithoutHello(t *testing.T) {
	a := newTestNode(t, "Mac mini")
	if err := a.Approve(ctx, "nope"); !errors.Is(err, ErrNoHello) {
		t.Fatalf("approve without hello: %v", err)
	}
}

func TestJoinRateLimited(t *testing.T) {
	a, b, c := newTestNode(t, "Mac mini"), newTestNode(t, "Back office PC"), newTestNode(t, "Stranger")
	require(t, b.OpenJoin() == nil, "open join")
	near, _ := a.Nearby(ctx)
	require(t, len(near) == 1, near)
	code, err := a.Hello(ctx, near[0])
	require(t, err == nil, err)
	require(t, b.ConfirmCode(code) == nil, "confirm")
	for i := 0; i < 5; i++ {
		status := raw(t, c, http.MethodPost, addrOf(b), "/pool/v1/welcome", map[string]any{"members": []any{}, "port": c.port})
		require(t, status == http.StatusForbidden, status)
	}
	if err := a.Approve(ctx, near[0].ID); !errors.Is(err, ErrJoinClosed) {
		t.Fatalf("approve while rate limited: %v", err)
	}
	if b.JoinState().Joined {
		t.Fatal("joined while rate limited")
	}
	assertMembers(t, a)
}

func TestNoAdminOverPool(t *testing.T) {
	a, b := newTestNode(t, "Mac mini"), newTestNode(t, "Back office PC")
	pair(t, a, b)
	for _, r := range []struct{ method, path string }{
		{http.MethodGet, "/admin/status"},
		{http.MethodPost, "/v1/chat/completions"},
		{http.MethodGet, "/pool/v1/nothing-here"},
		{http.MethodPost, "/pool/v1/ping"},
	} {
		if status := raw(t, b, r.method, addrOf(a), r.path, nil); status != http.StatusForbidden {
			t.Fatalf("%s %s from a member: %d", r.method, r.path, status)
		}
	}
}

func TestWelcomeAfterWindowExpiredRefused(t *testing.T) {
	a, b := newTestNode(t, "Mac mini"), newTestNode(t, "Back office PC")
	require(t, b.OpenJoin() == nil, "open join")
	near, _ := a.Nearby(ctx)
	require(t, len(near) == 1, near)
	code, err := a.Hello(ctx, near[0])
	require(t, err == nil, err)
	require(t, b.ConfirmCode(code) == nil, "confirm")
	b.mu.Lock()
	b.joinUntil = time.Now().Add(-time.Second) // the ten minutes have passed
	b.mu.Unlock()
	if b.JoinState().Open {
		t.Fatal("window still open")
	}
	if err := a.Approve(ctx, near[0].ID); !errors.Is(err, ErrJoinClosed) {
		t.Fatalf("approve after expiry: %v", err)
	}
	assertMembers(t, a)
	assertMembers(t, b)
}

func TestHelloWhenClosedRefused(t *testing.T) {
	a, b := newTestNode(t, "Mac mini"), newTestNode(t, "Back office PC")
	_, err := a.Hello(ctx, Waiting{ID: b.id.ID, Name: "Back office PC", Addr: addrOf(b)})
	if !errors.Is(err, ErrJoinClosed) {
		t.Fatalf("hello with window closed: %v", err)
	}
	if b.JoinState().Code != "" {
		t.Fatal("closed window stored a hello")
	}
}

func TestWelcomeUnconfirmedRefused(t *testing.T) {
	a, b := newTestNode(t, "Mac mini"), newTestNode(t, "Back office PC")
	require(t, b.OpenJoin() == nil, "open join")
	helloFrom(t, a, b)
	status, code := rawCode(t, a, http.MethodPost, addrOf(b), "/pool/v1/welcome",
		map[string]any{"session": sessionOf(a, b), "members": []any{}, "port": a.port})
	if status != http.StatusConflict || code != "not_confirmed" {
		t.Fatalf("unconfirmed welcome: %d %q", status, code)
	}
	if b.JoinState().Joined {
		t.Fatal("joined without confirming the code")
	}
	assertMembers(t, b)
}

func TestStrangerCannotPairWaitingComputer(t *testing.T) {
	shortApproveWait(t, 50*time.Millisecond, 300*time.Millisecond)
	b, c := newTestNode(t, "Back office PC"), newTestNode(t, "Stranger")
	require(t, b.OpenJoin() == nil, "open join")
	helloFrom(t, c, b)
	if err := c.Approve(ctx, b.id.ID); !errors.Is(err, ErrNotConfirmed) {
		t.Fatalf("stranger approve: %v", err)
	}
	if b.JoinState().Joined {
		t.Fatal("stranger pulled the computer into its pool")
	}
	assertMembers(t, b)
	assertMembers(t, c)
}

func TestSecondHelloRefused(t *testing.T) {
	a, b, c := newTestNode(t, "Mac mini"), newTestNode(t, "Back office PC"), newTestNode(t, "Stranger")
	require(t, b.OpenJoin() == nil, "open join")
	code := helloFrom(t, a, b)
	status, ecode := rawCode(t, c, http.MethodPost, addrOf(b), "/pool/v1/hello", helloBodyFor(c, newNonce()))
	if status != http.StatusConflict || ecode != "hello_pending" {
		t.Fatalf("second hello: %d %q", status, ecode)
	}
	if _, err := c.Hello(ctx, Waiting{ID: b.id.ID, Name: b.id.Name, Addr: addrOf(b)}); err == nil {
		t.Fatal("second Hello succeeded")
	}
	if js := b.JoinState(); js.Code != code || js.FromName != "Mac mini" {
		t.Fatalf("pending hello changed: %+v", js)
	}
}

func TestConfirmWrongCode(t *testing.T) {
	a, b := newTestNode(t, "Mac mini"), newTestNode(t, "Back office PC")
	require(t, b.OpenJoin() == nil, "open join")
	if err := b.ConfirmCode("AAA-AAA"); !errors.Is(err, ErrNoHello) {
		t.Fatalf("confirm with no hello: %v", err)
	}
	code := helloFrom(t, a, b)
	wrong := "AAA-AAA"
	if code == wrong {
		wrong = "BBB-BBB"
	}
	if err := b.ConfirmCode(wrong); !errors.Is(err, ErrCodeMismatch) {
		t.Fatalf("wrong code: %v", err)
	}
	if b.JoinState().Confirmed {
		t.Fatal("confirmed with a wrong code")
	}
	// Case and the hyphen do not matter.
	require(t, b.ConfirmCode(strings.ToLower(strings.ReplaceAll(code, "-", ""))) == nil, "confirm normalised")
	require(t, b.JoinState().Confirmed, "not confirmed")
}

func TestApproveWaitsForConfirm(t *testing.T) {
	shortApproveWait(t, 50*time.Millisecond, 5*time.Second)
	a, b := newTestNode(t, "Mac mini"), newTestNode(t, "Back office PC")
	require(t, b.OpenJoin() == nil, "open join")
	code := helloFrom(t, a, b)
	done := make(chan error, 1)
	go func() {
		time.Sleep(200 * time.Millisecond)
		done <- b.ConfirmCode(code)
	}()
	require(t, a.Approve(ctx, b.id.ID) == nil, "approve")
	require(t, <-done == nil, "confirm")
	assertMembers(t, a, "Back office PC")
	assertMembers(t, b, "Mac mini")
}

func TestRejectHelloAllowsNewHello(t *testing.T) {
	a, b, c := newTestNode(t, "Mac mini"), newTestNode(t, "Back office PC"), newTestNode(t, "Other Mac")
	require(t, b.OpenJoin() == nil, "open join")
	helloFrom(t, a, b)
	b.RejectHello()
	if js := b.JoinState(); !js.Open || js.Code != "" {
		t.Fatalf("after reject: %+v", js)
	}
	code := helloFrom(t, c, b)
	if js := b.JoinState(); js.Code != code || js.FromName != "Other Mac" {
		t.Fatalf("new hello not held: %+v", js)
	}
}

func TestApproveCertChanged(t *testing.T) {
	a, b, c := newTestNode(t, "Mac mini"), newTestNode(t, "Back office PC"), newTestNode(t, "Stranger")
	require(t, b.OpenJoin() == nil, "open join")
	code := helloFrom(t, a, b)
	require(t, b.ConfirmCode(code) == nil, "confirm")
	a.mu.Lock()
	s := a.seen[b.id.ID]
	s.der = c.id.DER // as if a different computer had answered the hello
	a.seen[b.id.ID] = s
	a.mu.Unlock()
	if err := a.Approve(ctx, b.id.ID); !errors.Is(err, ErrCertChanged) {
		t.Fatalf("approve with changed certificate: %v", err)
	}
	if b.JoinState().Joined {
		t.Fatal("joined over a changed certificate")
	}
	assertMembers(t, a)
}

func TestWelcomeForOtherSessionRefused(t *testing.T) {
	a, b := newTestNode(t, "Mac mini"), newTestNode(t, "Back office PC")
	require(t, b.OpenJoin() == nil, "open join")
	code := helloFrom(t, a, b)
	require(t, b.ConfirmCode(code) == nil, "confirm")
	for _, session := range []string{"", strings.Repeat("0", 32)} {
		status := raw(t, a, http.MethodPost, addrOf(b), "/pool/v1/welcome",
			map[string]any{"session": session, "members": []any{}, "port": a.port})
		if status != http.StatusForbidden {
			t.Fatalf("welcome for session %q: %d", session, status)
		}
	}
	if b.JoinState().Joined {
		t.Fatal("joined from another session's welcome")
	}
}

// A computer in the middle says hello to the joiner as itself while the
// approver says hello to it. With fresh nonces on both legs, the two screens
// show different codes.
func TestAttackerInMiddleGetsDifferentCodes(t *testing.T) {
	a, m, j := newTestNode(t, "Mac mini"), newTestNode(t, "Mac mini"), newTestNode(t, "Back office PC")
	require(t, m.OpenJoin() == nil, "open join m")
	require(t, j.OpenJoin() == nil, "open join j")
	for i := 0; i < 5; i++ {
		codeA := helloFrom(t, a, m) // what the approver's screen shows
		helloFrom(t, m, j)          // m's own hello to the joiner
		codeJ := j.JoinState().Code // what the joiner's screen shows
		if codeJ == "" || codeA == codeJ {
			t.Fatalf("run %d: approver %q, joiner %q", i, codeA, codeJ)
		}
		if err := j.ConfirmCode(codeA); !errors.Is(err, ErrCodeMismatch) {
			t.Fatalf("run %d: joiner confirmed the approver's code: %v", i, err)
		}
		m.RejectHello()
		j.RejectHello()
		j.mu.Lock()
		j.refusals = nil // the wrong confirms above count; keep the test from being blocked
		j.mu.Unlock()
	}

	// Relaying the approver's own commitment and nonce does not work either:
	// the commitment covers the approver's certificate, not the relay's.
	nA := newNonce()
	var reply helloReply
	status, _ := rawReply(t, m, http.MethodPost, addrOf(j), "/pool/v1/hello",
		helloBody{Name: "Mac mini", Commit: hex.EncodeToString(commitment(a.id.DER, nA))}, &reply)
	require(t, status == http.StatusOK, status)
	status = raw(t, m, http.MethodPost, addrOf(j), "/pool/v1/reveal",
		revealBody{Session: reply.Session, Nonce: hex.EncodeToString(nA)})
	if status != http.StatusForbidden || j.JoinState().Code != "" {
		t.Fatalf("relayed reveal: %d %+v", status, j.JoinState())
	}
}

func TestRevealMustMatchCommit(t *testing.T) {
	a, b := newTestNode(t, "Mac mini"), newTestNode(t, "Back office PC")
	require(t, b.OpenJoin() == nil, "open join")
	nA := newNonce()
	var reply helloReply
	status, _ := rawReply(t, a, http.MethodPost, addrOf(b), "/pool/v1/hello", helloBodyFor(a, nA), &reply)
	require(t, status == http.StatusOK, status)
	if js := b.JoinState(); js.Code != "" || js.FromName != "" {
		t.Fatalf("code shown before the reveal: %+v", js)
	}
	status = raw(t, a, http.MethodPost, addrOf(b), "/pool/v1/reveal",
		revealBody{Session: reply.Session, Nonce: hex.EncodeToString(newNonce())})
	if status != http.StatusForbidden {
		t.Fatalf("reveal of another nonce: %d", status)
	}
	if js := b.JoinState(); js.Code != "" {
		t.Fatalf("code shown after a bad reveal: %+v", js)
	}
	if err := b.ConfirmCode("AAA-AAA"); !errors.Is(err, ErrNoHello) {
		t.Fatalf("confirm after a bad reveal: %v", err)
	}
	// The session is gone: even the right nonce is refused now.
	status = raw(t, a, http.MethodPost, addrOf(b), "/pool/v1/reveal",
		revealBody{Session: reply.Session, Nonce: hex.EncodeToString(nA)})
	if status != http.StatusForbidden || b.JoinState().Code != "" {
		t.Fatalf("reveal after the session ended: %d", status)
	}
	b.mu.Lock()
	failures := len(b.refusals)
	b.mu.Unlock()
	if failures == 0 {
		t.Fatal("a bad reveal was not counted as a failed join")
	}
}

func TestRevealFromOtherComputerRefused(t *testing.T) {
	a, b, c := newTestNode(t, "Mac mini"), newTestNode(t, "Back office PC"), newTestNode(t, "Stranger")
	require(t, b.OpenJoin() == nil, "open join")
	nA := newNonce()
	var reply helloReply
	status, _ := rawReply(t, a, http.MethodPost, addrOf(b), "/pool/v1/hello", helloBodyFor(a, nA), &reply)
	require(t, status == http.StatusOK, status)
	status = raw(t, c, http.MethodPost, addrOf(b), "/pool/v1/reveal",
		revealBody{Session: reply.Session, Nonce: hex.EncodeToString(nA)})
	if status != http.StatusForbidden || b.JoinState().Code != "" {
		t.Fatalf("stranger's reveal: %d", status)
	}
	// The stranger did not end a's session.
	status = raw(t, a, http.MethodPost, addrOf(b), "/pool/v1/reveal",
		revealBody{Session: reply.Session, Nonce: hex.EncodeToString(nA)})
	if status != http.StatusOK || b.JoinState().Code == "" {
		t.Fatalf("a's reveal: %d %+v", status, b.JoinState())
	}
}

func TestRepeatHelloFromSameComputerReplaces(t *testing.T) {
	a, b, c := newTestNode(t, "Mac mini"), newTestNode(t, "Back office PC"), newTestNode(t, "Stranger")
	require(t, b.OpenJoin() == nil, "open join")
	first := helloFrom(t, a, b)
	require(t, b.ConfirmCode(first) == nil, "confirm")
	oldSession := sessionOf(a, b)

	second := helloFrom(t, a, b)
	js := b.JoinState()
	if js.Code != second || js.Confirmed || js.FromName != "Mac mini" {
		t.Fatalf("after second hello: %+v (code %q)", js, second)
	}
	if sessionOf(a, b) == oldSession {
		t.Fatal("same session after a second hello")
	}
	// Another computer is still told this one is busy.
	if _, err := c.Hello(ctx, Waiting{ID: b.id.ID, Name: b.id.Name, Addr: addrOf(b)}); !errors.Is(err, ErrBusy) {
		t.Fatalf("stranger hello: %v", err)
	}
	require(t, b.ConfirmCode(second) == nil, "confirm second")
	require(t, a.Approve(ctx, b.id.ID) == nil, "approve")
	assertMembers(t, a, "Back office PC")
	assertMembers(t, b, "Mac mini")
}

// An attacker that restarts the session after each reveal must not get
// unlimited tries at matching the code the real approver shows.
func TestRepeatHelloLoopIsLimited(t *testing.T) {
	attacker, joiner := newTestNode(t, "Attacker"), newTestNode(t, "Back office PC")
	require(t, joiner.OpenJoin() == nil, "open join")
	failedAt := -1
	for i := 0; i <= joinRefusalLimit; i++ {
		_, err := attacker.Hello(ctx, Waiting{ID: joiner.id.ID, Name: joiner.id.Name, Addr: addrOf(joiner)})
		if err != nil {
			failedAt = i
			break
		}
		if joiner.JoinState().Joined {
			t.Fatal("joiner joined during the loop")
		}
	}
	if failedAt < 0 {
		t.Fatalf("%d repeat hellos in a row all succeeded", joinRefusalLimit+1)
	}
	if joiner.JoinState().Joined {
		t.Fatal("joiner joined")
	}
	// Still blocked afterwards.
	if _, err := attacker.Hello(ctx, Waiting{ID: joiner.id.ID, Name: joiner.id.Name, Addr: addrOf(joiner)}); err == nil {
		t.Fatal("hello succeeded while blocked")
	}
}

func TestRejectedWelcomeSaysRejected(t *testing.T) {
	shortApproveWait(t, 50*time.Millisecond, 5*time.Second)
	a, b := newTestNode(t, "Mac mini"), newTestNode(t, "Back office PC")
	require(t, b.OpenJoin() == nil, "open join")
	helloFrom(t, a, b)
	done := make(chan error, 1)
	go func() { done <- a.Approve(ctx, b.id.ID) }()
	time.Sleep(150 * time.Millisecond) // a is asking while b has not answered
	b.RejectHello()
	if err := <-done; !errors.Is(err, ErrRejected) {
		t.Fatalf("approve after No: %v", err)
	}
	b.mu.Lock()
	failures := len(b.refusals)
	b.mu.Unlock()
	if failures != 0 {
		t.Fatalf("a rejected welcome counted as %d failed joins", failures)
	}
	// A new hello ends the "rejected" answer.
	c := newTestNode(t, "Other Mac")
	helloFrom(t, c, b)
	status, code := rawCode(t, a, http.MethodPost, addrOf(b), "/pool/v1/welcome",
		map[string]any{"session": sessionOf(a, b), "members": []any{}, "port": a.port})
	if status != http.StatusForbidden || code != "join_closed" {
		t.Fatalf("welcome after another hello: %d %q", status, code)
	}
	assertMembers(t, a)
	assertMembers(t, b)
}
