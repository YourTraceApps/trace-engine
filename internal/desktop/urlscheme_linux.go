package desktop

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// RegisterURLScheme makes traceengine:// links open Trace Engine, so an app
// with a Connect Trace button can start it. Per user. Run at every start.
func RegisterURLScheme() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	dir := os.Getenv("XDG_DATA_HOME")
	if dir == "" {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".local", "share")
	}
	apps := filepath.Join(dir, "applications")
	if err := os.MkdirAll(apps, 0o755); err != nil {
		return err
	}
	entry := "[Desktop Entry]\nType=Application\nName=Trace Engine\nExec=" + execQuote(exe) + " %u\n" +
		"Icon=trace-engine\nTerminal=false\nNoDisplay=true\nMimeType=x-scheme-handler/traceengine;\n"
	if err := os.WriteFile(filepath.Join(apps, "trace-engine-url.desktop"), []byte(entry), 0o644); err != nil {
		return err
	}
	if p, err := exec.LookPath("xdg-mime"); err == nil {
		_ = exec.Command(p, "default", "trace-engine-url.desktop", "x-scheme-handler/traceengine").Run()
	}
	return nil
}

// execQuote quotes a path for a desktop entry's Exec line, as the
// freedesktop spec asks: double quotes, with \ " ` $ escaped.
func execQuote(path string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "`", "\\`", `$`, `\$`)
	return `"` + r.Replace(path) + `"`
}
