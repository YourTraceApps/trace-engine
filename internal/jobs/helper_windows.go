package jobs

import (
	"os/exec"
	"syscall"
)

// noWindow keeps a helper from opening a console window.
func noWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000 /* CREATE_NO_WINDOW */}
}
