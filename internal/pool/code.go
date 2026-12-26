package pool

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"math/big"
)

// codeAlphabet has 31 characters: no I, L, O, 0 or 1, which are easy to
// confuse when someone reads a code aloud or off a screen.
const codeAlphabet = "ABCDEFGHJKMNPQRSTUVWXYZ23456789"

// nonceLen is the size of each side's random contribution to a code.
const nonceLen = 32

// The pairing code is a short authentication string agreed by commitment, as
// in Bluetooth numeric comparison and ZRTP:
//
//  1. the approver picks a random nonce nA and sends only a commitment to it;
//  2. the joiner answers with its own random nonce nJ;
//  3. the approver reveals nA, and the joiner checks it against the
//     commitment.
//
// Neither side can choose its nonce after seeing the other's, so someone in
// the middle cannot search offline for certificates or nonces that give both
// screens the same code: each attempt is one live try with a 1 in 31^6
// chance.

// newNonce returns nonceLen random bytes.
func newNonce() []byte {
	b := make([]byte, nonceLen)
	if _, err := rand.Read(b); err != nil {
		panic("pool: no randomness: " + err.Error()) // crypto/rand does not fail
	}
	return b
}

// commitment is what the approver sends in place of its nonce.
func commitment(approverDER, nonce []byte) []byte {
	h := sha256.New()
	h.Write([]byte("trace-pool-commit-v2"))
	h.Write(approverDER)
	h.Write(nonce)
	return h.Sum(nil)
}

// commitmentMatches reports whether nonce is the one committed to.
func commitmentMatches(commit, approverDER, nonce []byte) bool {
	return len(nonce) == nonceLen && subtle.ConstantTimeCompare(commit, commitment(approverDER, nonce)) == 1
}

// PairingCode2 is the six-character code two computers show each other when
// pairing. It covers both certificates (in a fixed order, so either side
// computes the same thing) and both nonces, the approver's first.
func PairingCode2(approverDER, joinerDER, approverNonce, joinerNonce []byte) string {
	first, second := approverDER, joinerDER
	if bytes.Compare(first, second) > 0 {
		first, second = second, first
	}
	h := sha256.New()
	h.Write([]byte("trace-pool-pair-v2"))
	h.Write(first)
	h.Write(second)
	h.Write(approverNonce)
	h.Write(joinerNonce)
	return codeFromDigest(h.Sum(nil))
}

// codeFromDigest maps a digest to ABC-123 form. The digest is read as one big
// number and written in base 31, so every symbol is equally likely: the bias
// from reducing a 256-bit number mod 31^6 is below 2^-220.
func codeFromDigest(sum []byte) string {
	v := new(big.Int).SetBytes(sum)
	base := big.NewInt(int64(len(codeAlphabet)))
	digit := new(big.Int)
	out := make([]byte, 0, 7)
	for i := 0; i < 6; i++ {
		if i == 3 {
			out = append(out, '-')
		}
		v.DivMod(v, base, digit)
		out = append(out, codeAlphabet[digit.Int64()])
	}
	return string(out)
}

// PhoneCode is the code a phone and this computer both show:
// codeFromDigest(SHA-256("trace-phone-pair-v1" || fingerprint (32 bytes,
// decoded from hex) || secret (16) || computerNonce (32) || phoneNonce (32))).
func PhoneCode(fingerprint string, secret, computerNonce, phoneNonce []byte) string {
	fp, _ := hex.DecodeString(fingerprint)
	h := sha256.New()
	h.Write([]byte("trace-phone-pair-v1"))
	h.Write(fp)
	h.Write(secret)
	h.Write(computerNonce)
	h.Write(phoneNonce)
	return codeFromDigest(h.Sum(nil))
}

// phoneCommitment is what a phone sends in place of its nonce.
func phoneCommitment(phoneNonce []byte) []byte {
	h := sha256.New()
	h.Write([]byte("trace-phone-commit-v1"))
	h.Write(phoneNonce)
	return h.Sum(nil)
}
