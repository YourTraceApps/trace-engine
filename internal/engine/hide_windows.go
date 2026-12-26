package engine

import (
	"os"
	"os/exec"
	"syscall"
)

// hide keeps Ollama from opening a console window.
func hide(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
}

func stopProcess(p *os.Process) { _ = p.Kill() }
