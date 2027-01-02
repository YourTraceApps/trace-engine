package desktopapp

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"aigate/internal/desktop"
	"aigate/internal/runfile"
)

func trayIcon() []byte { return desktop.IconPNG(64) }

func hideWindow(*exec.Cmd) {}

func stopProcess(_ string, p *os.Process) { _ = p.Signal(syscall.SIGTERM) }

func readPID(dir string) (int, error) { return runfile.PID(dir) }

// ask uses zenity (GNOME and most desktops) or kdialog (KDE). It reports
// answered=false when neither is installed, and the tray menu takes over.
func ask(title, text, yes, no string) (bool, bool) {
	if path, err := exec.LookPath("zenity"); err == nil {
		err := exec.Command(path, "--question", "--title="+title, "--text="+text,
			"--ok-label="+yes, "--cancel-label="+no, "--width=420").Run()
		return err == nil, answered(err)
	}
	if path, err := exec.LookPath("kdialog"); err == nil {
		err := exec.Command(path, "--title", title, "--yesno", text, "--yes-label", yes, "--no-label", no).Run()
		return err == nil, answered(err)
	}
	if path, err := exec.LookPath("notify-send"); err == nil {
		_ = exec.Command(path, title, "Open the Trace Engine tray menu to choose: "+yes+" or "+no+".").Run()
	}
	return false, false
}

// answered is true for a clean yes (nil) or no (exit status 1).
func answered(err error) bool {
	var ee *exec.ExitError
	return err == nil || (errors.As(err, &ee) && ee.ExitCode() == 1)
}

func tell(title, text string) {
	if path, err := exec.LookPath("zenity"); err == nil {
		_ = exec.Command(path, "--info", "--title="+title, "--text="+text, "--width=420").Run()
		return
	}
	if path, err := exec.LookPath("kdialog"); err == nil {
		_ = exec.Command(path, "--title", title, "--msgbox", text).Run()
		return
	}
	if path, err := exec.LookPath("notify-send"); err == nil {
		_ = exec.Command(path, title, text).Run()
	}
}

func openURL(u string) { _ = exec.Command("xdg-open", u).Start() }

// saveDialog asks where to save a file with zenity or kdialog, suggesting
// name in the home folder. False if the person cancelled or neither is
// installed.
func saveDialog(_ unsafe.Pointer, name string) (string, bool) {
	start := name
	if home, err := os.UserHomeDir(); err == nil {
		start = filepath.Join(home, name)
	}
	var out []byte
	var err error
	if path, lerr := exec.LookPath("zenity"); lerr == nil {
		out, err = exec.Command(path, "--file-selection", "--save", "--confirm-overwrite", "--title=Save as File", "--filename="+start).Output()
	} else if path, lerr := exec.LookPath("kdialog"); lerr == nil {
		out, err = exec.Command(path, "--title", "Save as File", "--getsavefilename", start).Output()
	} else {
		return "", false
	}
	dest := strings.TrimRight(string(out), "\r\n")
	if err != nil || dest == "" {
		return "", false
	}
	return dest, true
}
