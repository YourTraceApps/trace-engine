//go:build !windows

package engine

import (
	"os"
	"os/exec"
	"syscall"
)

func hide(*exec.Cmd) {}

func stopProcess(p *os.Process) { _ = p.Signal(syscall.SIGTERM) }
