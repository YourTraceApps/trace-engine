package desktopapp

import (
	"syscall"
	"unsafe"

	"aigate/internal/desktop"
)

var (
	user32                  = syscall.NewLazyDLL("user32.dll")
	createIconFromResourceE = user32.NewProc("CreateIconFromResourceEx")
	sendMessage             = user32.NewProc("SendMessageW")
)

const (
	wmSetIcon = 0x0080
	iconSmall = 0
	iconBig   = 1
)

// setWindowIcon gives a window the Trace Engine icon, for its title bar and
// the taskbar. The .exe has no icon resource yet, so without this Windows
// shows its generic one.
func setWindowIcon(hwnd unsafe.Pointer) {
	if hwnd == nil {
		return
	}
	set := func(which uintptr, png []byte, size int) {
		if len(png) == 0 {
			return
		}
		// PNG image data is accepted as icon bits since Windows Vista.
		h, _, _ := createIconFromResourceE.Call(uintptr(unsafe.Pointer(&png[0])), uintptr(len(png)), 1, 0x00030000,
			uintptr(size), uintptr(size), 0)
		if h != 0 {
			sendMessage.Call(uintptr(hwnd), wmSetIcon, which, h)
		}
	}
	set(iconSmall, desktop.IconPNG(32), 32)
	set(iconBig, desktop.IconPNG(256), 256)
}
