package desktopapp

import "syscall"

// processAlive reports whether a process with this ID is running.
func processAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}
