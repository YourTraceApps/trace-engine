//go:build !windows

package runfile

import (
	"errors"
	"syscall"
)

// alive reports whether a process with this ID is running.
func alive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
