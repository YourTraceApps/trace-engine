//go:build !linux && !windows

package models

// graphicsCard is none: on Apple silicon the graphics share the computer's
// memory.
func graphicsCard() (vendor, name string, gb int) { return "", "", 0 }
