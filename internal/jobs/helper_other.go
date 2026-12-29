//go:build !windows

package jobs

import "os/exec"

func noWindow(*exec.Cmd) {}
