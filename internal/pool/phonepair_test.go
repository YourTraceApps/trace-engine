package pool

import (
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"aigate/internal/store"
)

// phoneClient follows the wire contract as Trace Chat does: TLS 1.3, no client
// certificate, and the server pinned by the SHA-256 of its whole certificate.
type phoneClient struct {
	t      *testing.T
	addr   string
	client *http.Client
}

func newPhoneClient(t *testing.T, addr, fingerprint string) *phoneClient {
	t.Helper()
	tr := &http.Transport{
		TLSClientConfig: &tls.Config{
			InsecureSkipVerify: true, // pinned below
			MinVersion:         tls.VersionTLS13,
			VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
				if len(raw) == 0 {
					return errors.New("no certificate")
				}
				sum := sha256.Sum256(raw[0])
				if hex.EncodeToString(sum[:]) != fingerprint {
					return errors.New("fingerprint does not match")
				}
				return nil
			},
		},
		DisableKeepAlives: true,
	}
	t.Cleanup(tr.CloseIdleConnections)
	return &phoneClient{t: t, addr: addr, client: &http.Client{Transport: tr, Timeout: 10 * time.Second}}
}

// do sends a request and returns the status, the error code of an error reply,
// and decodes a 200 or 202 reply into out.
func (p *phoneClient) do(method, path string, body, out any, header ...string) (int, string) {
	p.t.Helper()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		require(p.t, err == nil, err)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, "https://"+p.addr+path, rd)
	require(p.t, err == nil, err)
	req.Header.Set("Content-Type", "application/json")
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	resp, err := p.client.Do(req)
	require(p.t, err == nil, err)
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	require(p.t, err == nil, err)
	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusAccepted {
		if out != nil {
			require(p.t, json.Unmarshal(data, out) == nil, string(data))
		}
		return resp.StatusCode, ""
	}
	var e struct {
		Error struct {
			Message string `json:"message"`
			Type    string `json:"type"`
			Code    string `json:"code"`
		} `json:"error"`
	}
	require(p.t, json.Unmarshal(data, &e) == nil, "error body: "+string(data))
	require(p.t, e.Error.Message != "" && e.Error.Type != "", "error body: "+string(data))
	return resp.StatusCode, e.Error.Code
}

func (p *phoneClient) post(path string, body, out any) (int, string) {
	p.t.Helper()
	return p.do(http.MethodPost, path, body, out)
}

// inviteParts reads the fingerprint and secret out of an invite URL.
func inviteParts(t *testing.T, inv PhoneInvite) (fp string, secret string) {
	t.Helper()
	u, err := url.Parse(inv.URL)
	require(t, err == nil, err)
	q := u.Query()
	return q.Get("f"), q.Get("s")
}

type startReply struct {
	Session string `json:"session"`
	Nonce   string `json:"nonce"`
}

type finishReply struct {
	Key      string `json:"key"`
	PhoneID  string `json:"phone_id"`
	Computer struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"computer"`
	Members []struct {
		ID          string `json:"id"`
		Name        string `json:"name"`
		Fingerprint string `json:"fingerprint"`
		Addr        string `json:"addr"`
	} `json:"members"`
	Status string `json:"status"`
}

// phoneSession is a phone's side of one pairing.
type phoneSession struct {
	session string
	nC, nP  []byte
}

func startBody(secret, name string, nP []byte) map[string]string {
	return map[string]string{"secret": secret, "phone_name": name,
		"commit": hex.EncodeToString(phoneCommitment(nP))}
}

// startPhone runs pair/start and checks it succeeded.
func startPhone(t *testing.T, p *phoneClient, secret, name string) phoneSession {
	t.Helper()
	nP := newNonce()
	var r startReply
	st, code := p.post("/phone/v1/pair/start", startBody(secret, name, nP), &r)
	require(t, st == http.StatusOK, "start: "+strconv.Itoa(st)+" "+code)
	nC, err := hex.DecodeString(r.Nonce)
	require(t, err == nil && len(nC) == nonceLen && isSessionID(r.Session), "start reply")
	return phoneSession{session: r.Session, nC: nC, nP: nP}
}

func revealPhone(t *testing.T, p *phoneClient, s phoneSession) {
	t.Helper()
	var ok struct {
		OK bool `json:"ok"`
	}
	st, code := p.post("/phone/v1/pair/reveal", map[string]string{"session": s.session, "nonce": hex.EncodeToString(s.nP)}, &ok)
	require(t, st == http.StatusOK && ok.OK, "reveal: "+strconv.Itoa(st)+" "+code)
}

func finish(p *phoneClient, s phoneSession) (int, string, finishReply) {
	var r finishReply
	st, code := p.post("/phone/v1/pair/finish", map[string]string{"session": s.session}, &r)
	return st, code, r
}

// openPhone opens n's phone pairing and returns a phone pointed at n, with
// the invite's secret.
func openPhone(t *testing.T, n *Node) (*phoneClient, string) {
	t.Helper()
	inv, err := n.OpenPhonePairing()
	require(t, err == nil, err)
	t.Cleanup(n.ClosePhonePairing)
	fp, secret := inviteParts(t, inv)
	require(t, fp == n.id.Fingerprint, "invite fingerprint")
	return newPhoneClient(t, addrOf(n), fp), secret
}

func TestPhoneCodeSharedVectors(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "phone-pairing-vectors.json"))
	require(t, err == nil, err)
	var vectors []struct {
		Fingerprint, Secret, ComputerNonce, PhoneNonce, Commitment, Code string
	}
	require(t, json.Unmarshal(data, &vectors) == nil, "vectors")
	require(t, len(vectors) > 0, "no vectors")
	dec := func(s string) []byte {
		b, err := hex.DecodeString(s)
		require(t, err == nil, err)
		return b
	}
	for i, v := range vectors {
		if got := hex.EncodeToString(phoneCommitment(dec(v.PhoneNonce))); got != v.Commitment {
			t.Errorf("vector %d commitment %s, want %s", i, got, v.Commitment)
		}
		if got := PhoneCode(v.Fingerprint, dec(v.Secret), dec(v.ComputerNonce), dec(v.PhoneNonce)); got != v.Code {
			t.Errorf("vector %d code %s, want %s", i, got, v.Code)
		}
	}
}

func TestPhoneInviteURL(t *testing.T) {
	n := newTestNode(t, "Sam's Mac+Mini & more")
	inv, err := n.OpenPhonePairing()
	require(t, err == nil, err)
	t.Cleanup(n.ClosePhonePairing)
	require(t, strings.HasPrefix(inv.URL, "traceengine://pair?v=1&n="), inv.URL)
	// url.Values escaping: a space is +, a real + is %2B.
	require(t, strings.Contains(inv.URL, "n=Sam%27s+Mac%2BMini+%26+more&"), inv.URL)
	u, err := url.Parse(inv.URL)
	require(t, err == nil, err)
	q := u.Query()
	require(t, q.Get("v") == "1" && q.Get("n") == "Sam's Mac+Mini & more", "v/n")
	require(t, q.Get("f") == n.id.Fingerprint, "f")
	require(t, regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(q.Get("s")), "s: "+q.Get("s"))
	require(t, len(q["a"]) <= 4, "at most 4 addresses")
	for _, a := range q["a"] {
		host, port, err := net.SplitHostPort(a)
		require(t, err == nil && port == strconv.Itoa(n.port), "a: "+a)
		require(t, isPrivateIPv4(net.ParseIP(host)), "a not private: "+a)
	}
	require(t, time.Until(inv.Until) > PhoneInviteFor-time.Minute && time.Until(inv.Until) <= PhoneInviteFor, "until")
	st := n.PhonePairingState()
	require(t, st.Open && st.URL == inv.URL && st.Until.Equal(inv.Until) && st.Code == "", "state")

	// Opening again while open keeps the same invite.
	again, err := n.OpenPhonePairing()
	require(t, err == nil && again.URL == inv.URL, "reopen changed the invite")
	n.ClosePhonePairing()
	require(t, !n.PhonePairingState().Open, "closed")
	fresh, err := n.OpenPhonePairing()
	require(t, err == nil && fresh.URL != inv.URL, "a new window needs a new secret")
}

func TestIsPrivateIPv4(t *testing.T) {
	for _, s := range []string{"10.0.0.1", "10.255.255.255", "172.16.0.1", "172.31.255.254", "192.168.1.20"} {
		require(t, isPrivateIPv4(net.ParseIP(s)), s)
	}
	for _, s := range []string{"127.0.0.1", "172.15.0.1", "172.32.0.1", "8.8.8.8", "169.254.1.1", "fd00::1", "::1", "100.64.0.1"} {
		require(t, !isPrivateIPv4(net.ParseIP(s)), s)
	}
}

func TestPairPhone(t *testing.T) {
	n := newTestNode(t, "Mac mini")
	other := newTestNode(t, "Office PC")
	pair(t, n, other)
	p, secret := openPhone(t, n)

	s := startPhone(t, p, secret, "  Sam's iPhone  ")
	revealPhone(t, p, s)
	code := PhoneCode(n.id.Fingerprint, mustHex(t, secret), s.nC, s.nP)
	st := n.PhonePairingState()
	require(t, st.Code == code && st.PhoneName == "Sam's iPhone" && !st.Allowed, "state code "+st.Code+" vs "+code)

	status, _, r := finish(p, s)
	require(t, status == http.StatusAccepted && r.Status == "waiting", "finish before allow: "+strconv.Itoa(status))

	require(t, n.AllowPhone(code) == nil, "allow")
	require(t, n.PhonePairingState().Allowed, "allowed")
	status, ecode, r := finish(p, s)
	require(t, status == http.StatusOK, "finish: "+strconv.Itoa(status)+" "+ecode)
	require(t, strings.HasPrefix(r.Key, store.PhoneKeyPrefix), "key")
	require(t, r.Computer.ID == n.id.ID && r.Computer.Name == "Mac mini", "computer")
	require(t, len(r.Members) == 2, "members include this computer and the other")
	byID := map[string]int{}
	for i, m := range r.Members {
		byID[m.ID] = i
	}
	self := r.Members[byID[n.id.ID]]
	require(t, self.Fingerprint == n.id.Fingerprint && self.Name == "Mac mini" && self.Addr == addrOf(n), "self member: "+self.Addr)
	o := r.Members[byID[other.id.ID]]
	require(t, o.Fingerprint == other.id.Fingerprint && o.Name == "Office PC" && o.Addr != "", "other member")

	ph, ok, err := n.st.PhoneByKey(r.Key)
	require(t, err == nil && ok, "phone stored")
	require(t, ph.ID == r.PhoneID && ph.Name == "Sam's iPhone" && ph.AddedBy == "Mac mini", "phone row")
	st = n.PhonePairingState()
	require(t, !st.Open && st.PhoneID == r.PhoneID, "window closed, phone shown")

	// The key is returned once.
	status, ecode, _ = finish(p, s)
	require(t, status == http.StatusGone && ecode == "pairing_closed", "second finish")
}

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	require(t, err == nil, err)
	return b
}

func TestPhoneNameCapped(t *testing.T) {
	n := newTestNode(t, "Mac mini")
	p, secret := openPhone(t, n)
	s := startPhone(t, p, secret, strings.Repeat("é", 100))
	revealPhone(t, p, s)
	require(t, n.AllowPhone(n.PhonePairingState().Code) == nil, "allow")
	status, _, r := finish(p, s)
	require(t, status == http.StatusOK, "finish")
	ph, _, _ := n.st.PhoneByKey(r.Key)
	require(t, len([]rune(ph.Name)) == 64, "name not capped to 64")
}

func TestSecretWorksOnce(t *testing.T) {
	n := newTestNode(t, "Mac mini")
	p, secret := openPhone(t, n)
	s := startPhone(t, p, secret, "First")
	thief := newPhoneClient(t, addrOf(n), n.id.Fingerprint)
	status, code := thief.post("/phone/v1/pair/start", startBody(secret, "Thief", newNonce()), nil)
	require(t, status == http.StatusConflict && code == "pairing_busy", "while pending: "+strconv.Itoa(status)+" "+code)
	require(t, n.PhonePairingState().PhoneName == "", "nothing shown before reveal")

	revealPhone(t, p, s)
	require(t, n.PhonePairingState().PhoneName == "First", "the first phone holds the pairing")
	require(t, n.AllowPhone(n.PhonePairingState().Code) == nil, "allow")
	status, _, _ = finish(p, s)
	require(t, status == http.StatusOK, "finish")
	status, code = thief.post("/phone/v1/pair/start", startBody(secret, "Thief", newNonce()), nil)
	require(t, status == http.StatusGone && code == "pairing_closed", "after: "+strconv.Itoa(status)+" "+code)
}

func TestKeyOnlyAfterAllow(t *testing.T) {
	n := newTestNode(t, "Mac mini")
	p, secret := openPhone(t, n)
	s := startPhone(t, p, secret, "Phone")
	revealPhone(t, p, s)
	n.RejectPhone()
	status, code, _ := finish(p, s)
	require(t, status == http.StatusForbidden && code == "code_rejected", "finish after reject: "+strconv.Itoa(status)+" "+code)
	require(t, errors.Is(n.AllowPhone("ABC-DEF"), ErrNoPhoneWaiting), "allow after reject")
	phones, err := n.st.Phones()
	require(t, err == nil && len(phones) == 0, "no phone stored")
	require(t, !n.PhonePairingState().Open, "rejecting closes the pairing")
	status, code = p.post("/phone/v1/pair/start", startBody(secret, "Again", newNonce()), nil)
	require(t, status == http.StatusGone && code == "pairing_closed", "secret used: "+code)
}

func TestAllowNeedsACode(t *testing.T) {
	n := newTestNode(t, "Mac mini")
	require(t, errors.Is(n.AllowPhone("ABC-DEF"), ErrNoPhoneWaiting), "nothing open")
	p, secret := openPhone(t, n)
	require(t, errors.Is(n.AllowPhone("ABC-DEF"), ErrNoPhoneWaiting), "open, no phone")
	startPhone(t, p, secret, "Phone")
	require(t, errors.Is(n.AllowPhone("ABC-DEF"), ErrNoPhoneWaiting), "started, no code yet")
}

func TestPhoneRevealMustMatchCommit(t *testing.T) {
	n := newTestNode(t, "Mac mini")
	p, secret := openPhone(t, n)
	s := startPhone(t, p, secret, "Phone")
	status, code := p.post("/phone/v1/pair/reveal", map[string]string{"session": s.session, "nonce": hex.EncodeToString(newNonce())}, nil)
	require(t, status == http.StatusForbidden && code == "bad_commit", "reveal: "+strconv.Itoa(status)+" "+code)
	require(t, n.PhonePairingState().Code == "", "no code after a bad commit")
	status, code = p.post("/phone/v1/pair/reveal", map[string]string{"session": s.session, "nonce": hex.EncodeToString(s.nP)}, nil)
	require(t, status == http.StatusGone && code == "pairing_closed", "session over: "+code)
}

func TestPhoneInviteExpires(t *testing.T) {
	old := PhoneInviteFor
	PhoneInviteFor = 150 * time.Millisecond
	t.Cleanup(func() { PhoneInviteFor = old })
	n := newTestNode(t, "Mac mini")
	changes := make(chan struct{}, 10)
	n.OnChange(func() { changes <- struct{}{} })
	p, secret := openPhone(t, n)
	<-changes // opened
	time.Sleep(200 * time.Millisecond)
	status, code := p.post("/phone/v1/pair/start", startBody(secret, "Late", newNonce()), nil)
	require(t, status == http.StatusGone && code == "pairing_closed", "expired: "+strconv.Itoa(status)+" "+code)
	require(t, !n.PhonePairingState().Open, "state closed")
	select {
	case <-changes:
	case <-time.After(2 * time.Second):
		t.Fatal("expiry did not report a change")
	}
}

func TestCodeNotAllowedInTimeCloses(t *testing.T) {
	old := phoneAllowWait
	phoneAllowWait = 150 * time.Millisecond
	t.Cleanup(func() { phoneAllowWait = old })
	n := newTestNode(t, "Mac mini")
	p, secret := openPhone(t, n)
	s := startPhone(t, p, secret, "Phone")
	revealPhone(t, p, s)
	time.Sleep(200 * time.Millisecond)
	require(t, errors.Is(n.AllowPhone("ABC-DEF"), ErrNoPhoneWaiting), "allow too late")
	status, code, _ := finish(p, s)
	require(t, status == http.StatusGone && code == "pairing_closed", "finish: "+strconv.Itoa(status)+" "+code)
	require(t, !n.PhonePairingState().Open, "closed")
}

func TestWrongSecretsVoidInvite(t *testing.T) {
	n := newTestNode(t, "Mac mini")
	p, secret := openPhone(t, n)
	wrong := strings.Repeat("0", 32)
	if wrong == secret {
		wrong = strings.Repeat("1", 32)
	}
	for i := 0; i < phoneWrongSecretLimit; i++ {
		status, code := p.post("/phone/v1/pair/start", startBody(wrong, "Guess", newNonce()), nil)
		require(t, status == http.StatusForbidden && code == "bad_secret", "wrong secret "+strconv.Itoa(i)+": "+code)
	}
	// Five failures in a minute also block every pairing route for a minute.
	status, code := p.post("/phone/v1/pair/start", startBody(secret, "Right", newNonce()), nil)
	require(t, status == http.StatusTooManyRequests && code == "too_many_tries", "blocked: "+code)
	// Once the block is over, the right secret still gets nothing.
	n.mu.Lock()
	n.phoneBlockedUntil = time.Time{}
	n.mu.Unlock()
	status, code = p.post("/phone/v1/pair/start", startBody(secret, "Right", newNonce()), nil)
	require(t, status == http.StatusGone && code == "pairing_closed", "voided: "+strconv.Itoa(status)+" "+code)
	require(t, !n.PhonePairingState().Open, "voided invite still open")
}

func TestPhoneFailuresBlockPairing(t *testing.T) {
	n := newTestNode(t, "Mac mini")
	p, secret := openPhone(t, n)
	// A cancel of a live session counts.
	s := startPhone(t, p, secret, "Phone")
	status, _ := p.post("/phone/v1/pair/cancel", map[string]string{"session": s.session}, nil)
	require(t, status == http.StatusOK, "cancel")
	p, secret = openPhone(t, n)
	// So do wrong secrets; four failures leave the routes open.
	for i := 0; i < 3; i++ {
		status, code := p.post("/phone/v1/pair/start", startBody(strings.Repeat("f", 32), "Guess", newNonce()), nil)
		require(t, status == http.StatusForbidden && code == "bad_secret", "wrong secret")
	}
	s = startPhone(t, p, secret, "Phone")
	status, code := p.post("/phone/v1/pair/reveal", map[string]string{"session": s.session, "nonce": hex.EncodeToString(newNonce())}, nil)
	require(t, status == http.StatusForbidden && code == "bad_commit", "fifth failure")
	for _, path := range []string{"start", "reveal", "finish", "cancel"} {
		status, code := p.post("/phone/v1/pair/"+path, map[string]string{"session": s.session}, nil)
		require(t, status == http.StatusTooManyRequests && code == "too_many_tries", path+" not blocked: "+code)
	}
}

// Requests naming an unknown or lapsed session are not failures: there is
// nothing to guess, and stray requests must not block a real pairing.
func TestUnknownSessionsDoNotBlock(t *testing.T) {
	n := newTestNode(t, "Mac mini")
	p, secret := openPhone(t, n)
	junk := map[string]string{"session": strings.Repeat("a", 32), "nonce": hex.EncodeToString(newNonce())}
	for i := 0; i < 10; i++ {
		status, code := p.post("/phone/v1/pair/cancel", junk, nil)
		require(t, status == http.StatusGone && code == "pairing_closed", "junk cancel: "+code)
	}
	for _, path := range []string{"reveal", "finish"} {
		for i := 0; i < 5; i++ {
			status, code := p.post("/phone/v1/pair/"+path, junk, nil)
			require(t, status == http.StatusGone && code == "pairing_closed", "junk "+path+": "+code)
		}
	}
	s := startPhone(t, p, secret, "Phone")
	revealPhone(t, p, s)
	require(t, n.AllowPhone(n.PhonePairingState().Code) == nil, "allow")
	status, code, _ := finish(p, s)
	require(t, status == http.StatusOK, "finish: "+code)
}

// A screen still showing an earlier phone's code cannot allow a later phone.
func TestAllowPhoneStaleCodeRefused(t *testing.T) {
	n := newTestNode(t, "Mac mini")
	p, secret := openPhone(t, n)
	a := startPhone(t, p, secret, "Phone A")
	revealPhone(t, p, a)
	codeA := n.PhonePairingState().Code
	status, _ := p.post("/phone/v1/pair/cancel", map[string]string{"session": a.session}, nil)
	require(t, status == http.StatusOK, "cancel A")

	p, secret = openPhone(t, n)
	b := startPhone(t, p, secret, "Phone B")
	revealPhone(t, p, b)
	codeB := n.PhonePairingState().Code
	if codeA == codeB {
		t.Skip("codes collided (1 in 31^6)")
	}
	require(t, errors.Is(n.AllowPhone(codeA), ErrCodeChanged), "stale code allowed")
	require(t, !n.PhonePairingState().Allowed, "B allowed by a stale code")
	st, _, _ := finish(p, b)
	require(t, st == http.StatusAccepted, "B must still wait")
	// The right code, typed loosely, works.
	require(t, n.AllowPhone(" "+strings.ToLower(strings.ReplaceAll(codeB, "-", ""))+" ") == nil, "allow B")
	st, _, _ = finish(p, b)
	require(t, st == http.StatusOK, "B finishes")
}

func TestPhoneCancelStopsPairing(t *testing.T) {
	n := newTestNode(t, "Mac mini")
	p, secret := openPhone(t, n)
	s := startPhone(t, p, secret, "Phone")
	revealPhone(t, p, s)
	var ok struct {
		OK bool `json:"ok"`
	}
	status, _ := p.post("/phone/v1/pair/cancel", map[string]string{"session": s.session}, &ok)
	require(t, status == http.StatusOK && ok.OK, "cancel")
	st := n.PhonePairingState()
	require(t, !st.Open && st.Code == "", "cancel closes the pairing")
	require(t, errors.Is(n.AllowPhone("ABC-DEF"), ErrNoPhoneWaiting), "allow after cancel")
	status, code, _ := finish(p, s)
	require(t, status == http.StatusGone && code == "pairing_closed", "finish after cancel")
}

func TestPhonePairingBadRequests(t *testing.T) {
	n := newTestNode(t, "Mac mini")
	p, secret := openPhone(t, n)
	for _, body := range []any{
		map[string]string{"secret": secret, "phone_name": "", "commit": hex.EncodeToString(phoneCommitment(newNonce()))},
		map[string]string{"secret": secret, "phone_name": "Phone", "commit": "abcd"},
		"not an object",
	} {
		status, code := p.post("/phone/v1/pair/start", body, nil)
		require(t, status == http.StatusBadRequest && code == "bad_request", "start bad body: "+code)
	}
	status, code := p.post("/phone/v1/pair/start", map[string]string{"secret": secret, "phone_name": strings.Repeat("x", 70<<10)}, nil)
	require(t, status == http.StatusRequestEntityTooLarge && code == "too_large", "big body: "+code)
	// Bad requests are not failures: the right phone can still pair.
	startPhone(t, p, secret, "Phone")
}

func TestPhoneRoutesUnknownAndOrigin(t *testing.T) {
	n := newTestNode(t, "Mac mini")
	p := newPhoneClient(t, addrOf(n), n.id.Fingerprint)
	status, code := p.do(http.MethodGet, "/phone/v1/nothing", nil, nil)
	require(t, status == http.StatusNotFound && code == "not_found", "unknown: "+code)
	status, code = p.do(http.MethodGet, "/phone/v1", nil, nil)
	require(t, status == http.StatusNotFound && code == "not_found", "no slash: "+code)
	status, code = p.do(http.MethodGet, "/phone/v1/pair/start", nil, nil)
	require(t, status == http.StatusNotFound && code == "not_found", "wrong method: "+code)
	status, code = p.do(http.MethodPost, "/phone/v1/pair/start", map[string]string{}, nil, "Origin", "https://example.com")
	require(t, status == http.StatusForbidden && code == "origin_refused", "origin: "+code)
	status, code = p.post("/phone/v1/pair/start", startBody(strings.Repeat("0", 32), "Phone", newNonce()), nil)
	require(t, status == http.StatusGone && code == "pairing_closed", "nothing open: "+code)
}

func TestPoolRoutesStillNeedCert(t *testing.T) {
	n := newTestNode(t, "Mac mini")
	p := newPhoneClient(t, addrOf(n), n.id.Fingerprint)
	req, err := http.NewRequest(http.MethodGet, "https://"+addrOf(n)+"/pool/v1/ping", nil)
	require(t, err == nil, err)
	resp, err := p.client.Do(req)
	require(t, err == nil, err)
	defer resp.Body.Close()
	var e struct {
		Error string `json:"error"`
	}
	require(t, json.NewDecoder(resp.Body).Decode(&e) == nil, "body")
	require(t, resp.StatusCode == http.StatusForbidden && e.Error == "not_a_member", "ping without a certificate")
}

func TestListenerFollowsPhones(t *testing.T) {
	id, err := LoadOrCreateIdentity(t.TempDir())
	require(t, err == nil, err)
	id.Name = "Home"
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	require(t, err == nil, err)
	t.Cleanup(func() { st.Close() })
	n := NewNode(id, st, discoveryFor(t), 0)
	t.Cleanup(n.CloseJoin)
	t.Cleanup(n.ClosePhonePairing)

	l := NewListener(n, "127.0.0.1:0")
	t.Cleanup(func() { l.Close() })
	n.OnChange(func() { _ = l.Sync() })
	require(t, l.Sync() == nil && !l.Listening(), "a fresh node must not listen")

	inv, err := n.OpenPhonePairing()
	require(t, err == nil, err)
	require(t, l.Listening(), "listening while the phone pairing window is open")
	fp, secret := inviteParts(t, inv)
	p := newPhoneClient(t, l.Addr(), fp)
	s := startPhone(t, p, secret, "Phone")
	revealPhone(t, p, s)
	require(t, n.AllowPhone(n.PhonePairingState().Code) == nil, "allow")
	status, _, r := finish(p, s)
	require(t, status == http.StatusOK, "finish")
	require(t, !n.PhonePairingState().Open, "window closed")
	require(t, l.Listening(), "listening with a phone")

	require(t, n.RemovePhone(r.PhoneID) == nil, "remove phone")
	require(t, !l.Listening(), "not listening without phones or members")

	// Closing an unused window closes the listener too.
	_, err = n.OpenPhonePairing()
	require(t, err == nil && l.Listening(), "reopened")
	n.ClosePhonePairing()
	require(t, !l.Listening(), "closed with the window")
}

// Allowing late in the window still leaves the phone time for its next
// finish poll to get the key.
func TestAllowPhoneExtendsDeadline(t *testing.T) {
	n := newTestNode(t, "Mac mini")
	p, secret := openPhone(t, n)
	s := startPhone(t, p, secret, "Phone")
	revealPhone(t, p, s)
	n.mu.Lock()
	n.ph.pending.deadline = time.Now().Add(2 * time.Second)
	n.armPhoneTimerLocked(n.ph.pending.deadline)
	n.mu.Unlock()
	require(t, n.AllowPhone(n.PhonePairingState().Code) == nil, "allow")
	n.mu.Lock()
	left := time.Until(n.ph.pending.deadline)
	n.mu.Unlock()
	require(t, left > 14*time.Second, "deadline extended: "+left.String())
	time.Sleep(2500 * time.Millisecond) // past the old deadline
	status, ecode, r := finish(p, s)
	require(t, status == http.StatusOK && r.Key != "", "finish after old deadline: "+strconv.Itoa(status)+" "+ecode)
}
