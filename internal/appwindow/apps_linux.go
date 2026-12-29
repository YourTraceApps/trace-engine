package appwindow

import (
	"bufio"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

// desktopApp is an app from its .desktop file.
type desktopApp struct {
	App
	args     []string
	terminal bool
}

func dataDirs() []string {
	home, _ := os.UserHomeDir()
	dirs := []string{filepath.Join(home, ".local/share"), filepath.Join(home, ".local/share/flatpak/exports/share"),
		"/var/lib/flatpak/exports/share", "/var/lib/snapd/desktop", "/usr/local/share", "/usr/share"}
	return append(dirs, filepath.SplitList(os.Getenv("XDG_DATA_DIRS"))...)
}

// installedApps lists the apps a desktop would show in its menu.
func installedApps() []desktopApp {
	seen, out := map[string]bool{}, []desktopApp{}
	for _, d := range dataDirs() {
		files, _ := filepath.Glob(filepath.Join(d, "applications", "*.desktop"))
		for _, f := range files {
			id := strings.TrimSuffix(filepath.Base(f), ".desktop")
			if seen[id] {
				continue // the earlier folder's says what it is, even hidden
			}
			if moved(f) {
				continue // the app itself is in a later folder
			}
			seen[id] = true
			if a, ok := readDesktop(f); ok {
				a.ID = id
				out = append(out, a)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out
}

// MovedMark is the line that marks a menu entry as opening the app from
// another computer.
const MovedMark = "X-TraceEngine-Moved=true"

func moved(path string) bool {
	b, err := os.ReadFile(path)
	return err == nil && strings.Contains(string(b), MovedMark)
}

// Installed lists the apps on this computer, for its owner.
func Installed() []App {
	out := []App{}
	for _, a := range installedApps() {
		if a.ID != "trace-engine" {
			out = append(out, a.App)
		}
	}
	return out
}

// EntryFile is where an app's own menu entry is, or "".
func EntryFile(id string) string {
	if id != filepath.Base(id) {
		return ""
	}
	for _, d := range dataDirs() {
		f := filepath.Join(d, "applications", id+".desktop")
		if _, err := os.Stat(f); err == nil && !moved(f) {
			return f
		}
	}
	return ""
}

// EntryArgs is the command that starts an app on this computer.
func EntryArgs(id string) []string { return EntryArgsIn(EntryFile(id)) }

// EntryArgsIn is the command in one menu entry.
func EntryArgsIn(path string) []string {
	a, _ := readDesktop(path)
	return a.args
}

func readDesktop(path string) (a desktopApp, ok bool) {
	f, err := os.Open(path)
	if err != nil {
		return a, false
	}
	defer f.Close()
	v, in := map[string]string{}, false
	for s := bufio.NewScanner(f); s.Scan(); {
		line := strings.TrimSpace(s.Text())
		if strings.HasPrefix(line, "[") {
			in = line == "[Desktop Entry]"
			continue
		}
		if k, val, found := strings.Cut(line, "="); in && found {
			v[strings.TrimSpace(k)] = strings.TrimSpace(val)
		}
	}
	if v["Type"] != "Application" || v["NoDisplay"] == "true" || v["Hidden"] == "true" || v["Name"] == "" {
		return a, false
	}
	// Settings panels are part of an app or a desktop, not apps to move.
	if slices.Contains(strings.Split(v["Categories"], ";"), "Settings") {
		return a, false
	}
	a.args = execArgs(v["Exec"])
	a.Name, a.terminal = v["Name"], v["Terminal"] == "true"
	a.Icon = iconFile(v["Icon"])
	a.Web = strings.Contains(v["MimeType"], "x-scheme-handler/http")
	return a, len(a.args) > 0
}

// execArgs splits an Exec line, dropping the places for files to open.
func execArgs(s string) (out []string) {
	var cur strings.Builder
	quoted, any := false, false
	end := func() {
		if w := cur.String(); any && !(len(w) == 2 && w[0] == '%') {
			out = append(out, strings.ReplaceAll(w, "%%", "%"))
		}
		cur.Reset()
		any = false
	}
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '"':
			quoted, any = !quoted, true
		case c == '\\' && i+1 < len(s):
			i++
			cur.WriteByte(s[i])
			any = true
		case c == ' ' && !quoted:
			end()
		default:
			cur.WriteByte(c)
			any = true
		}
	}
	end()
	return out
}

func iconFile(name string) []byte {
	if name == "" {
		return nil
	}
	try := []string{name}
	if !filepath.IsAbs(name) {
		try = nil
		for _, d := range dataDirs() {
			for _, size := range []string{"128x128", "64x64", "96x96", "48x48", "256x256", "32x32"} {
				try = append(try, filepath.Join(d, "icons/hicolor", size, "apps", name+".png"))
			}
			try = append(try, filepath.Join(d, "pixmaps", name+".png"))
		}
	}
	for _, p := range try {
		if st, err := os.Stat(p); err == nil && strings.HasSuffix(p, ".png") && st.Size() < 200<<10 {
			if b, err := os.ReadFile(p); err == nil {
				return b
			}
		}
	}
	return nil
}
