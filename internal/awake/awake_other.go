//go:build !darwin && !linux && !windows

package awake

func hold() func() { return func() {} }
