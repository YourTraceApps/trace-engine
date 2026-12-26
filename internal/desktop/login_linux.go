package desktop

import (
	"os"
	"path/filepath"
)

func autostartFile() string {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "autostart", "trace-engine.desktop")
}

// OpensAtLogin reports whether Trace Engine starts when the user logs in.
func OpensAtLogin() bool {
	_, err := os.Stat(autostartFile())
	return err == nil
}

// SetOpensAtLogin adds or removes the autostart entry.
func SetOpensAtLogin(on bool) error {
	f := autostartFile()
	if !on {
		if err := os.Remove(f); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
		return err
	}
	entry := "[Desktop Entry]\nType=Application\nName=Trace Engine\nExec=" + exe + " --background" +
		"\nIcon=trace-engine\nTerminal=false\nX-GNOME-Autostart-enabled=true\n"
	return os.WriteFile(f, []byte(entry), 0o644)
}
