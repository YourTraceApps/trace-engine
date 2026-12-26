// Package runfile writes gateway.json, the small file that tells apps which
// port the running gateway is on. It holds no secrets.
package runfile

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// FileName is the name of the file inside the state directory.
const FileName = "gateway.json"

type contents struct {
	Port    int    `json:"port"`
	PID     int    `json:"pid"`
	Version string `json:"version"`
}

// InUseError means another gateway that is still running owns the folder.
type InUseError struct{ PID int }

func (e *InUseError) Error() string {
	return fmt.Sprintf("another gateway (process %d) is using this state folder", e.PID)
}

// Write records the running gateway's port, process ID and version. A file
// left by an earlier run is replaced; a file naming another process that is
// still running is not, and Write returns an *InUseError.
func Write(dir string, port int, version string) error {
	path := filepath.Join(dir, FileName)
	if raw, err := os.ReadFile(path); err == nil {
		var old contents
		if json.Unmarshal(raw, &old) == nil && old.PID != os.Getpid() && alive(old.PID) {
			return &InUseError{PID: old.PID}
		}
	}
	data, err := json.Marshal(contents{Port: port, PID: os.Getpid(), Version: version})
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Remove deletes the file. A missing file is not an error.
func Remove(dir string) error {
	err := os.Remove(filepath.Join(dir, FileName))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// SecretFile holds the admin secret for this run of the gateway.
const SecretFile = "admin.secret"

// WriteSecret makes a new admin secret, writes it readable by the user only,
// and returns it.
func WriteSecret(dir string) (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	secret := base64.RawURLEncoding.EncodeToString(b)
	path := filepath.Join(dir, SecretFile)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(secret), 0o600); err != nil {
		return "", err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		return "", err
	}
	return secret, os.Rename(tmp, path)
}

// ReadSecret returns the running gateway's admin secret.
func ReadSecret(dir string) (string, error) {
	b, err := os.ReadFile(filepath.Join(dir, SecretFile))
	return string(b), err
}

// ReadPort returns the running gateway's port from gateway.json.
func ReadPort(dir string) (int, error) {
	raw, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil {
		return 0, err
	}
	var c contents
	if err := json.Unmarshal(raw, &c); err != nil {
		return 0, err
	}
	return c.Port, nil
}

// RemoveSecret deletes the admin secret. A missing file is not an error.
func RemoveSecret(dir string) error {
	err := os.Remove(filepath.Join(dir, SecretFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// Running reports whether gateway.json names a process that is still running.
func Running(dir string) bool {
	raw, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil {
		return false
	}
	var c contents
	if json.Unmarshal(raw, &c) != nil {
		return false
	}
	return alive(c.PID)
}

// PID returns the running gateway's process ID from gateway.json.
func PID(dir string) (int, error) {
	raw, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil {
		return 0, err
	}
	var c contents
	if err := json.Unmarshal(raw, &c); err != nil {
		return 0, err
	}
	return c.PID, nil
}
