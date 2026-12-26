package server_test

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"aigate/internal/pool"
)

// phonePost sends one pairing call as a phone does: TLS pinned to the
// fingerprint from the invite, no client certificate.
func phonePost(t *testing.T, base, fp, path string, body, out any) int {
	t.Helper()
	tr := &http.Transport{DisableKeepAlives: true, TLSClientConfig: &tls.Config{
		InsecureSkipVerify: true, MinVersion: tls.VersionTLS13,
		VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
			if len(raw) == 0 {
				return errors.New("no certificate")
			}
			sum := sha256.Sum256(raw[0])
			if hex.EncodeToString(sum[:]) != fp {
				return errors.New("fingerprint mismatch")
			}
			return nil
		}}}
	defer tr.CloseIdleConnections()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest(http.MethodPost, base+path, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Transport: tr, Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if out != nil && resp.StatusCode == http.StatusOK {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			t.Fatal(err)
		}
	}
	return resp.StatusCode
}

func TestPhonePairRoutesEndToEnd(t *testing.T) {
	p := newPoolRig(t, pool.NewFakeDiscovery(), "Front desk Mac")

	got := p.do(t, "GET", "/admin/pool", "", 200)
	if ph, ok := got["phones"].([]any); !ok || len(ph) != 0 {
		t.Fatalf("phones on a fresh pool: %v", got["phones"])
	}
	if pp := got["phone_pairing"].(map[string]any); pp["open"] != false {
		t.Fatalf("phone pairing open on a fresh pool: %v", pp)
	}

	open := p.do(t, "POST", "/admin/phones/pair", "", 200)
	inv, _ := open["url"].(string)
	if !strings.HasPrefix(inv, "traceengine://pair?") || open["until"] == nil {
		t.Fatalf("open reply: %v", open)
	}
	u, _ := url.Parse(inv)
	fp, secretHex := u.Query().Get("f"), u.Query().Get("s")
	pp := p.do(t, "GET", "/admin/pool", "", 200)["phone_pairing"].(map[string]any)
	if pp["open"] != true || pp["url"] != inv || pp["code"] != "" {
		t.Fatalf("pairing state after open: %v", pp)
	}

	// A test phone pairs.
	nP := make([]byte, 32)
	rand.Read(nP)
	h := sha256.Sum256(append([]byte("trace-phone-commit-v1"), nP...))
	var start struct{ Session, Nonce string }
	if st := phonePost(t, p.pool, fp, "/phone/v1/pair/start", map[string]string{
		"secret": secretHex, "phone_name": "Sam's iPhone", "commit": hex.EncodeToString(h[:])}, &start); st != 200 {
		t.Fatalf("start: %d", st)
	}
	if st := phonePost(t, p.pool, fp, "/phone/v1/pair/reveal", map[string]string{
		"session": start.Session, "nonce": hex.EncodeToString(nP)}, nil); st != 200 {
		t.Fatalf("reveal: %d", st)
	}
	nC, _ := hex.DecodeString(start.Nonce)
	secret, _ := hex.DecodeString(secretHex)
	code := pool.PhoneCode(fp, secret, nC, nP)

	pp = p.do(t, "GET", "/admin/pool", "", 200)["phone_pairing"].(map[string]any)
	if pp["phone_name"] != "Sam's iPhone" || pp["code"] != code || pp["allowed"] != false {
		t.Fatalf("waiting state: %v", pp)
	}

	// A stale code is refused; the right one allows.
	if v := p.do(t, "POST", "/admin/phones/pair/allow", `{"code":"ZZZZZZ"}`, 409); v["code"] != "code_changed" {
		t.Fatalf("stale allow: %v", v)
	}
	p.do(t, "POST", "/admin/phones/pair/allow", `{"code":"`+code+`"}`, 200)
	if st := phonePost(t, p.pool, fp, "/phone/v1/pair/finish", map[string]string{"session": start.Session}, nil); st != 200 {
		t.Fatalf("finish: %d", st)
	}

	got = p.do(t, "GET", "/admin/pool", "", 200)
	phones := got["phones"].([]any)
	if len(phones) != 1 {
		t.Fatalf("phones: %v", phones)
	}
	ph := phones[0].(map[string]any)
	if ph["name"] != "Sam's iPhone" || ph["added_by"] != "Front desk Mac" || ph["id"] == "" || ph["added_at"] == nil {
		t.Fatalf("phone view: %v", ph)
	}
	if _, leaked := ph["key_hash"]; leaked {
		t.Fatal("phone view leaks the key hash")
	}
	pp = got["phone_pairing"].(map[string]any)
	if pp["open"] != false || pp["phone_id"] != ph["id"] {
		t.Fatalf("done state: %v", pp)
	}

	id := ph["id"].(string)
	p.do(t, "DELETE", "/admin/phones/"+id, "", 200)
	if ph, _ := p.do(t, "GET", "/admin/pool", "", 200)["phones"].([]any); len(ph) != 0 {
		t.Fatalf("phone not removed: %v", ph)
	}
	p.do(t, "DELETE", "/admin/phones/"+id, "", 404)
}

func TestAllowWithoutPhone(t *testing.T) {
	p := newPoolRig(t, pool.NewFakeDiscovery(), "A")
	// No window at all, then a window with no phone yet.
	if v := p.do(t, "POST", "/admin/phones/pair/allow", `{"code":"ABCDEF"}`, 409); v["code"] != "no_phone_waiting" {
		t.Fatalf("closed: %v", v)
	}
	p.do(t, "POST", "/admin/phones/pair", "", 200)
	if v := p.do(t, "POST", "/admin/phones/pair/allow", `{"code":"ABCDEF"}`, 409); v["code"] != "no_phone_waiting" {
		t.Fatalf("open, no phone: %v", v)
	}
	p.do(t, "POST", "/admin/phones/pair/allow", `not json`, 400)
	p.do(t, "POST", "/admin/phones/pair/reject", "", 200)
	p.do(t, "DELETE", "/admin/phones/pair", "", 200)
	if p.do(t, "GET", "/admin/pool", "", 200)["phone_pairing"].(map[string]any)["open"] != false {
		t.Fatal("still open after close")
	}
}

func TestPhoneAdminRoutesNeedSecret(t *testing.T) {
	p := newPoolRig(t, pool.NewFakeDiscovery(), "A")
	for _, r := range [][2]string{{"POST", "/admin/phones/pair"}, {"DELETE", "/admin/phones/pair"},
		{"POST", "/admin/phones/pair/allow"}, {"POST", "/admin/phones/pair/reject"}, {"DELETE", "/admin/phones/x"}} {
		if rec, _ := p.req(r[0], r[1], "application/json", "{}", nil); rec.Code != 401 {
			t.Fatalf("%s %s without the secret: %d", r[0], r[1], rec.Code)
		}
	}
}
