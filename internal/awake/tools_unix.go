//go:build darwin || linux

package awake

import "os/exec"

// tools starts each command that is installed, and returns what ends them.
func tools(cmds ...[]string) func() {
	var ends []func()
	for _, c := range cmds {
		cmd := exec.Command(c[0], c[1:]...)
		in, err := cmd.StdinPipe()
		if err != nil {
			continue
		}
		if cmd.Start() != nil {
			continue
		}
		done := make(chan struct{})
		go func() { _ = cmd.Wait(); close(done) }()
		ends = append(ends, func() {
			_ = in.Close()
			_ = cmd.Process.Kill()
			<-done
		})
	}
	return func() {
		for _, end := range ends {
			end()
		}
	}
}
