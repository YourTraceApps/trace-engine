package pool

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"regexp"
	"testing"
	"time"
)

func newDER(t *testing.T) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require(t, err == nil, err)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "test"},
		NotBefore:    time.Now(),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require(t, err == nil, err)
	return der
}

func TestPairingCode2(t *testing.T) {
	a, b, c := newDER(t), newDER(t), newDER(t)
	nA, nJ := newNonce(), newNonce()
	code := PairingCode2(a, b, nA, nJ)
	if !regexp.MustCompile(`^[A-HJKMNP-Z2-9]{3}-[A-HJKMNP-Z2-9]{3}$`).MatchString(code) {
		t.Fatalf("format %q", code)
	}
	if code != PairingCode2(a, b, nA, nJ) {
		t.Fatal("not deterministic")
	}
	if code == PairingCode2(a, c, nA, nJ) {
		t.Fatal("different peer, same code")
	}
	if code == PairingCode2(a, b, newNonce(), nJ) || code == PairingCode2(a, b, nA, newNonce()) {
		t.Fatal("different nonce, same code")
	}
	if code == PairingCode2(a, b, nJ, nA) {
		t.Fatal("nonce roles swapped, same code")
	}
}

func TestCommitment(t *testing.T) {
	a, b := newDER(t), newDER(t)
	n := newNonce()
	c := commitment(a, n)
	if !commitmentMatches(c, a, n) {
		t.Fatal("own nonce refused")
	}
	if commitmentMatches(c, a, newNonce()) || commitmentMatches(c, b, n) || commitmentMatches(c, a, n[:16]) {
		t.Fatal("wrong nonce or certificate accepted")
	}
}

// Every symbol is reachable in every position, and nothing outside the
// alphabet ever comes out.
func TestCodeFromDigestUsesWholeAlphabet(t *testing.T) {
	base := big.NewInt(int64(len(codeAlphabet)))
	positions := []int{0, 1, 2, 4, 5, 6} // index in "ABC-123"
	for p := 0; p < 6; p++ {
		place := new(big.Int).Exp(base, big.NewInt(int64(p)), nil)
		for s := 0; s < len(codeAlphabet); s++ {
			v := new(big.Int).Mul(place, big.NewInt(int64(s)))
			digest := v.FillBytes(make([]byte, 32))
			got := codeFromDigest(digest)
			for q, at := range positions {
				want := codeAlphabet[0]
				if q == p {
					want = codeAlphabet[s]
				}
				if got[at] != want {
					t.Fatalf("symbol %d at %d: %q", s, p, got)
				}
			}
		}
	}
	format := regexp.MustCompile(`^[A-HJKMNP-Z2-9]{3}-[A-HJKMNP-Z2-9]{3}$`)
	all := make([]byte, 32)
	for i := range all {
		all[i] = 0xff
	}
	for _, d := range [][]byte{make([]byte, 32), all} {
		if c := codeFromDigest(d); !format.MatchString(c) {
			t.Fatalf("format %q", c)
		}
	}
	for i := 0; i < 5000; i++ {
		if c := codeFromDigest(newNonce()); !format.MatchString(c) {
			t.Fatalf("format %q", c)
		}
	}
}
