//go:build windows

package llamacpp

import (
	"golang.org/x/sys/windows"
)

// isHelper reports whether process pid runs one of the programs at paths,
// by its full path.
func isHelper(pid int, paths []string) bool {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &n); err != nil {
		return false
	}
	return samePath(windows.UTF16ToString(buf[:n]), paths)
}
