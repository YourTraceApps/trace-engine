package farapps

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"aigate/internal/appwindow"
)

// Firefox keeps the person's logins in files that read the same on every
// system, so they can go with it.
var loginFiles = []string{"cookies.sqlite", "cookies.sqlite-wal", "key4.db", "logins.json", "logins.db", "logins.db-wal", "places.sqlite", "places.sqlite-wal"}

func isFirefox(id string) bool {
	l := strings.ToLower(id)
	return l != "" && strings.Contains(l, "firefox")
}

// Bring copies this computer's Firefox logins to the one it runs on now.
func (a *Apps) Bring(key string) error {
	r, ok := Rules(a.Dir)[key]
	if !ok || !isFirefox(r.Local) {
		return errors.New("Only Firefox's logins can be brought.")
	}
	from := firefoxProfile()
	if from == "" {
		return errors.New("No Firefox logins were found on this computer.")
	}
	if firefoxOpen(from) {
		return errors.New("Quit Firefox on this computer first, so its logins can be copied whole.")
	}
	a.say("", "Bringing your logins to "+r.ComputerName+"…")
	go func() {
		if err := a.bring(r, from); err != nil {
			a.say("Your logins couldn't be brought to "+r.ComputerName+". "+err.Error(), "")
			return
		}
		a.say("", "Done. "+r.Name+" on "+r.ComputerName+" opens with your logins.")
	}()
	return nil
}

func (a *Apps) bring(r Rule, from string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	l, err := a.link(ctx, r.Computer)
	if err != nil {
		return err
	}
	defer l.Close()
	return ask(l, 5*time.Minute, func() error {
		for _, name := range loginFiles {
			if err := sendFile(l, r.App, filepath.Join(from, name)); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
		return l.Send("brought", nil)
	}, "installed", nil)
}

func sendFile(l *appwindow.Link, app, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	b := make([]byte, 4<<20)
	for {
		n, err := io.ReadFull(f, b)
		if n > 0 {
			if err := l.Send("bring", map[string]any{"bundleID": app, "name": filepath.Base(path), "data": b[:n]}); err != nil {
				return err
			}
		}
		if err != nil {
			if err == io.EOF || err == io.ErrUnexpectedEOF {
				return nil
			}
			return err
		}
	}
}

// firefoxProfile is the folder of the profile Firefox opens with here.
func firefoxProfile() string {
	for _, base := range firefoxFolders() {
		b, err := os.ReadFile(filepath.Join(base, "profiles.ini"))
		if err != nil {
			continue
		}
		var install, plain, path, section string
		for line := range strings.Lines(string(b)) {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "[") {
				section, path = line, ""
			}
			if v, ok := strings.CutPrefix(line, "Path="); ok {
				path = v
			}
			if v, ok := strings.CutPrefix(line, "Default="); ok && strings.HasPrefix(section, "[Install") && install == "" {
				install = v
			}
			if line == "Default=1" && strings.HasPrefix(section, "[Profile") {
				plain = path
			}
		}
		if install != "" {
			plain = install
		}
		if plain == "" {
			continue
		}
		if p := filepath.FromSlash(plain); filepath.IsAbs(p) {
			return p
		}
		return filepath.Join(base, filepath.FromSlash(plain))
	}
	return ""
}
