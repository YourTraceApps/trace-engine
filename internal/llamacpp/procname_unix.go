//go:build !windows

package llamacpp

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
)

// isHelper reports whether process pid runs one of the programs at paths,
// by its full path: /proc/<pid>/exe on Linux, the full path ps gives
// elsewhere.
func isHelper(pid int, paths []string) bool {
	if exe, err := os.Readlink("/proc/" + strconv.Itoa(pid) + "/exe"); err == nil {
		return samePath(strings.TrimSuffix(exe, " (deleted)"), paths)
	}
	out, err := exec.Command("ps", "-o", "comm=", "-p", strconv.Itoa(pid)).Output()
	return err == nil && samePath(string(out), paths)
}
