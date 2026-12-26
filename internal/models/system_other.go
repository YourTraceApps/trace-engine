//go:build !darwin && !linux && !windows

package models

func systemInfo() (string, uint64) { return "", 0 }
