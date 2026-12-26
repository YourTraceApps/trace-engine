//go:build windows || linux

package desktopapp

import (
	"os"
	"os/exec"
)

var (
	osExecutable = os.Executable
	execCommand  = exec.Command
)
