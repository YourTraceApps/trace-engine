// Package pool lets several computers on one network work together. Each
// computer has a long-lived identity (a self-signed certificate kept in the
// state folder) and pairs with others by comparing a short code derived from
// both certificates.
package pool

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	keyFile  = "pool-key.pem"
	certFile = "pool-cert.pem"

	maxNameLen = 64
)

// Identity is this computer's certificate and what is derived from it.
type Identity struct {
	Cert        tls.Certificate
	DER         []byte
	Fingerprint string // lowercase hex SHA-256 of DER
	ID          string // first 16 characters of Fingerprint
	Name        string
}

// Fingerprint returns the lowercase hex SHA-256 of a DER certificate.
func Fingerprint(der []byte) string {
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:])
}

// LoadOrCreateIdentity reads the identity from dir, creating it on first use.
// Peers pin the certificate itself, so it must stay the same across restarts:
// it is only ever created when neither file exists.
func LoadOrCreateIdentity(dir string) (*Identity, error) {
	keyPath := filepath.Join(dir, keyFile)
	certPath := filepath.Join(dir, certFile)

	_, keyErr := os.Stat(keyPath)
	_, certErr := os.Stat(certPath)
	if os.IsNotExist(keyErr) && os.IsNotExist(certErr) {
		if err := createIdentity(dir, keyPath, certPath); err != nil {
			return nil, err
		}
	}

	cert, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		return nil, fmt.Errorf("pool: load identity: %w", err)
	}
	der := cert.Certificate[0]
	fp := Fingerprint(der)
	return &Identity{Cert: cert, DER: der, Fingerprint: fp, ID: fp[:16], Name: ComputerName()}, nil
}

func createIdentity(dir, keyPath, certPath string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("pool: create state dir: %w", err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return fmt.Errorf("pool: generate key: %w", err)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return fmt.Errorf("pool: serial: %w", err)
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "Trace Engine pool"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.AddDate(20, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return fmt.Errorf("pool: create certificate: %w", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return fmt.Errorf("pool: marshal key: %w", err)
	}
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		return fmt.Errorf("pool: write key: %w", err)
	}
	if err := os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		return fmt.Errorf("pool: write certificate: %w", err)
	}
	return nil
}

// ComputerName is the name other computers see, never empty. On macOS it is
// the name from System Settings; elsewhere the hostname without ".local".
func ComputerName() string {
	name := ""
	if runtime.GOOS == "darwin" {
		if out, err := exec.Command("scutil", "--get", "ComputerName").Output(); err == nil {
			name = strings.TrimSpace(string(out))
		}
	}
	if name == "" {
		if h, err := os.Hostname(); err == nil {
			name = strings.TrimSpace(strings.TrimSuffix(h, ".local"))
		}
	}
	if name == "" {
		name = "This computer"
	}
	if r := []rune(name); len(r) > maxNameLen {
		name = string(r[:maxNameLen])
	}
	return name
}
