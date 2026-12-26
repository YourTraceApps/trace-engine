//go:build !windows && !linux

package desktop

import "errors"

// OpensAtLogin is handled by the Mac app itself on macOS.
func OpensAtLogin() bool { return false }

// SetOpensAtLogin is handled by the Mac app itself on macOS.
func SetOpensAtLogin(bool) error { return errors.New("not on this system") }

// RegisterURLScheme is done by the Mac app's Info.plist on macOS.
func RegisterURLScheme() error { return nil }
