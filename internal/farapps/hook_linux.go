package farapps

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"aigate/internal/appwindow"
)

// On Linux an app opens through its menu entry, and one in the person's own
// folder comes before the system's. So a moved app keeps its icon, its place
// in the dock and the links it opens; the entry starts it from the other
// computer instead.

func entryPath(id string) (string, error) {
	data := os.Getenv("XDG_DATA_HOME")
	if !filepath.IsAbs(data) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		data = filepath.Join(home, ".local/share")
	}
	return filepath.Join(data, "applications", id+".desktop"), nil
}

// kept is where the person's own entry waits while ours is in its place.
func kept(dir, id string) string { return filepath.Join(dir, "app-entries", id+".desktop") }

func ownID(key string) string {
	return "trace-engine-far-" + strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			return r
		}
		return '-'
	}, key)
}

func hook(dir, key string, r Rule, icon []byte) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	id := r.Local
	var entry string
	if id == "" { // it isn't on this computer: an entry of its own
		id = ownID(key)
		at := filepath.Join(dir, "app-entries", id+".png")
		entry = "[Desktop Entry]\nType=Application\nName=" + oneLine(r.Name) + "\nComment=On " + oneLine(r.ComputerName) + "\nExec=x\n"
		if len(icon) > 0 && os.MkdirAll(filepath.Dir(at), 0o700) == nil && os.WriteFile(at, icon, 0o600) == nil {
			entry += "Icon=" + at + "\n"
		}
	} else {
		from := appwindow.EntryFile(id)
		b, err := os.ReadFile(from)
		if err != nil {
			return err
		}
		entry = string(b)
	}
	to, err := entryPath(id)
	if err != nil {
		return err
	}
	if b, err := os.ReadFile(to); err == nil && !strings.Contains(string(b), appwindow.MovedMark) {
		if err := os.MkdirAll(filepath.Dir(kept(dir, id)), 0o700); err != nil {
			return err
		}
		if err := os.Rename(to, kept(dir, id)); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(to, []byte(movedEntry(entry, exe, key)), 0o644); err != nil {
		return err
	}
	refresh(filepath.Dir(to))
	return nil
}

func oneLine(s string) string { return strings.NewReplacer("\n", " ", "\r", " ", `\`, "").Replace(s) }

// movedEntry is an app's menu entry, opening it from where it runs now.
func movedEntry(entry, exe, key string) string {
	q := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "`", "\\`", `$`, `\$`, "%", "%%")
	var out []string
	main := false
	for line := range strings.Lines(entry) {
		line = strings.TrimRight(line, "\r\n")
		if strings.HasPrefix(line, "[") {
			if main {
				break // its extra actions start the copy here
			}
			main = line == "[Desktop Entry]"
			out = append(out, line)
			if main {
				out = append(out, appwindow.MovedMark, `Exec="`+q.Replace(exe)+`" --app "`+q.Replace(key)+`" %u`)
			}
			continue
		}
		name, _, _ := strings.Cut(line, "=")
		switch strings.TrimSpace(name) {
		case "Exec", "TryExec", "Actions", "DBusActivatable", "Path", "Terminal":
			continue
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n") + "\n"
}

func unhook(dir, key string, r Rule) error {
	id := r.Local
	if id == "" {
		id = ownID(key)
	}
	at, err := entryPath(id)
	if err != nil {
		return err
	}
	if b, err := os.ReadFile(at); err == nil && strings.Contains(string(b), appwindow.MovedMark) {
		if err := os.Remove(at); err != nil {
			return err
		}
	}
	if _, err := os.Stat(at); os.IsNotExist(err) {
		_ = os.Rename(kept(dir, id), at)
	}
	refresh(filepath.Dir(at))
	return nil
}

func refresh(folder string) {
	if p, err := exec.LookPath("update-desktop-database"); err == nil {
		_ = exec.Command(p, "-q", folder).Run()
	}
}

// openHere opens the copy on this computer, whatever the choice.
func openHere(dir, id, page string) error {
	args := appwindow.EntryArgs(id)
	if len(args) == 0 {
		args = appwindow.EntryArgsIn(kept(dir, id))
	}
	if len(args) == 0 {
		return errors.New("That app isn't on this computer any more.")
	}
	if page != "" {
		args = append(args, page)
	}
	cmd := exec.Command(args[0], args[1:]...)
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

func firefoxFolders() []string {
	home, _ := os.UserHomeDir()
	return []string{filepath.Join(home, ".mozilla/firefox"), filepath.Join(home, ".config/mozilla/firefox"),
		filepath.Join(home, "snap/firefox/common/.mozilla/firefox"), filepath.Join(home, ".var/app/org.mozilla.firefox/.mozilla/firefox"),
		filepath.Join(home, ".var/app/org.mozilla.firefox/config/mozilla/firefox")}
}

// firefoxOpen reports whether Firefox has the profile open: it keeps a link
// there that names its process.
func firefoxOpen(profile string) bool {
	to, err := os.Readlink(filepath.Join(profile, "lock"))
	if err != nil {
		return false
	}
	_, pid, _ := strings.Cut(to, "+")
	_, err = os.Stat(filepath.Join("/proc", pid))
	return pid != "" && err == nil
}
