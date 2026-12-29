//go:build !linux && !windows

package appwindow

// Installed is for Windows and Linux: the Mac app lists its own.
func Installed() []App { return nil }
