package desktopapp

import (
	"os"
	"os/exec"
	"syscall"
	"unsafe"

	"aigate/internal/desktop"
	"aigate/internal/runfile"
)

func trayIcon() []byte { return desktop.IconICO() }

// hideWindow keeps the gateway from opening a console window.
func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000 /* CREATE_NO_WINDOW */}
}

// stopProcess ends the gateway. Windows has no SIGTERM, so the gateway can't
// clear its own port file in dir: this does it.
func stopProcess(dir string, p *os.Process) {
	pid := p.Pid
	_ = p.Kill()
	_ = runfile.RemoveStopped(dir, pid)
}

func readPID(dir string) (int, error) { return runfile.PID(dir) }

var messageBox = syscall.NewLazyDLL("user32.dll").NewProc("MessageBoxW")

const (
	mbOK            = 0x0
	mbYesNo         = 0x4
	mbIconQuestion  = 0x20
	mbIconInfo      = 0x40
	mbSetForeground = 0x10000
	mbTopMost       = 0x40000
	idYes           = 6
)

func box(title, text string, flags uintptr) uintptr {
	t, _ := syscall.UTF16PtrFromString(title)
	m, _ := syscall.UTF16PtrFromString(text)
	r, _, _ := messageBox.Call(0, uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(t)), flags|mbSetForeground|mbTopMost)
	return r
}

// ask shows a native Yes/No box. Windows labels the buttons Yes and No, so
// the question is written to read correctly with them.
func ask(title, text, yes, no string) (bool, bool) {
	return box(title, text+"\n\nYes: "+yes+"    No: "+no, mbYesNo|mbIconQuestion) == idYes, true
}

func tell(title, text string) { box(title, text, mbOK|mbIconInfo) }

func openURL(u string) { _ = exec.Command("rundll32", "url.dll,FileProtocolHandler", u).Start() }

var getSaveFileName = syscall.NewLazyDLL("comdlg32.dll").NewProc("GetSaveFileNameW")

// openFileName is OPENFILENAMEW.
type openFileName struct {
	structSize    uint32
	owner         uintptr
	instance      uintptr
	filter        *uint16
	customFilter  *uint16
	maxCustFilter uint32
	filterIndex   uint32
	file          *uint16
	maxFile       uint32
	fileTitle     *uint16
	maxFileTitle  uint32
	initialDir    *uint16
	title         *uint16
	flags         uint32
	fileOffset    uint16
	fileExtension uint16
	defExt        *uint16
	custData      uintptr
	hook          uintptr
	templateName  *uint16
	reserved      uintptr
	reserved2     uint32
	flagsEx       uint32
}

const (
	ofnOverwritePrompt = 0x2
	ofnNoChangeDir     = 0x8
	ofnPathMustExist   = 0x800
)

// saveDialog shows Windows' Save As dialog over the window, suggesting
// name. False if the person cancelled.
func saveDialog(owner unsafe.Pointer, name string) (string, bool) {
	buf := make([]uint16, 1024)
	n, _ := syscall.UTF16FromString(name)
	if len(n) > len(buf) {
		n = n[:len(buf)-1]
	}
	copy(buf, n)
	filter := utf16z("Text files", "*.txt", "All files", "*.*")
	title, _ := syscall.UTF16PtrFromString("Save as File")
	ext, _ := syscall.UTF16PtrFromString("txt")
	ofn := openFileName{
		owner: uintptr(owner), filter: &filter[0], filterIndex: 1,
		file: &buf[0], maxFile: uint32(len(buf)), title: title, defExt: ext,
		flags: ofnOverwritePrompt | ofnNoChangeDir | ofnPathMustExist,
	}
	ofn.structSize = uint32(unsafe.Sizeof(ofn))
	if r, _, _ := getSaveFileName.Call(uintptr(unsafe.Pointer(&ofn))); r == 0 {
		return "", false
	}
	return syscall.UTF16ToString(buf), true
}

// utf16z is strings joined by NULs and ended by two, as a dialog filter.
func utf16z(parts ...string) []uint16 {
	var out []uint16
	for _, p := range parts {
		u, _ := syscall.UTF16FromString(p) // ends in one NUL
		out = append(out, u...)
	}
	return append(out, 0)
}
