//go:build linux

package desktopapp

import "unsafe"

// setWindowIcon: on Linux the window takes its icon from the desktop entry.
func setWindowIcon(unsafe.Pointer) {}
