package appwindow

import (
	"os"
	"path/filepath"
	"strings"
)

// What of a Firefox profile comes over: sign-ins, saved passwords with their
// key, bookmarks and history. All of it reads the same on every system.
var profileFiles = map[string]bool{"cookies.sqlite": true, "cookies.sqlite-wal": true, "key4.db": true,
	"logins.json": true, "logins.db": true, "logins.db-wal": true, "places.sqlite": true, "places.sqlite-wal": true}

const profileMost = 1 << 30

// profileDir is the profile made from the person's own, for an app here that
// is a Firefox. The one it had here is left as it is.
func profileDir(a desktopApp) (string, bool) {
	home, err := os.UserHomeDir()
	if err != nil || !a.Web || !strings.Contains(strings.ToLower(a.ID), "firefox") {
		return "", false
	}
	if strings.Contains(strings.Join(a.args, " "), "flatpak") { // it can only read its own folder
		return filepath.Join(home, ".var/app", a.ID, "trace-engine-profile"), true
	}
	return filepath.Join(home, ".local/share/trace-engine-profiles", a.ID), true
}

// withProfile opens the app with that profile, if one was brought.
func withProfile(a desktopApp) desktopApp {
	if d, ok := profileDir(a); ok {
		if st, err := os.Stat(d); err == nil && st.IsDir() {
			a.args = append(a.args[:len(a.args):len(a.args)], "--profile", d)
		}
	}
	return a
}

// bringing is a profile on its way here.
type bringing struct {
	to, tmp string
	size    int
}

func (b *bringing) drop() {
	if b != nil && b.tmp != "" {
		_ = os.RemoveAll(b.tmp)
	}
}

func (h *Host) bring(id string) (*bringing, string) {
	h.mu.Lock()
	open := h.screens[id] != nil
	h.mu.Unlock()
	if open {
		return nil, "It is open on the other computer. Close it there first."
	}
	for _, a := range installedApps() {
		if a.ID != id {
			continue
		}
		to, ok := profileDir(a)
		if !ok {
			break
		}
		if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
			return nil, "The other computer couldn't keep it: " + err.Error()
		}
		tmp, err := os.MkdirTemp(filepath.Dir(to), "bringing-")
		if err != nil {
			return nil, "The other computer couldn't keep it: " + err.Error()
		}
		return &bringing{to: to, tmp: tmp}, ""
	}
	return nil, "Logins can't be brought to that app."
}

func (b *bringing) add(name string, data []byte) string {
	if b.size += len(data); !profileFiles[name] || b.size > profileMost {
		return "The other computer couldn't take that."
	}
	f, err := os.OpenFile(filepath.Join(b.tmp, name), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err == nil {
		_, err = f.Write(data)
		if e := f.Close(); err == nil {
			err = e
		}
	}
	if err != nil {
		return "The other computer couldn't keep it: " + err.Error()
	}
	return ""
}

// finish puts the profile in place of one brought before.
func (b *bringing) finish() string {
	old := b.tmp + "-old"
	had := os.Rename(b.to, old) == nil
	if err := os.Rename(b.tmp, b.to); err != nil {
		if had {
			_ = os.Rename(old, b.to)
		}
		return "The other computer couldn't keep it: " + err.Error()
	}
	b.tmp = ""
	_ = os.RemoveAll(old)
	return ""
}
