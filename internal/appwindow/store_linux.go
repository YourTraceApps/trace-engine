package appwindow

import (
	"bufio"
	"compress/gzip"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// store sends every app this computer can add, for its kind of processor.
// The person's other computer searches the list itself, so nobody is told
// which apps they have or look for.
func (h *Host) store(l *Link) {
	if _, err := exec.LookPath("flatpak"); err != nil {
		_ = l.SendValue("problem", "The other computer needs Flatpak to add apps. On it, run: sudo apt install flatpak")
		return
	}
	defer stillGoing(l)()
	h.listing.Lock()
	defer h.listing.Unlock()
	if time.Since(h.listedAt) > 6*time.Hour {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		_ = exec.CommandContext(ctx, "flatpak", "remote-add", "--user", "--if-not-exists", "flathub", flathub).Run()
		if !freshNames() {
			// The apps' proper names and what they are for.
			_ = exec.CommandContext(ctx, "flatpak", "update", "--user", "--noninteractive", "--appstream", "flathub").Run()
		}
		out, err := exec.CommandContext(ctx, "flatpak", "remote-ls", "--user", "--app", "--columns=application,name,description", "flathub").Output()
		if err != nil || len(out) == 0 {
			if h.listed == nil {
				_ = l.SendValue("problem", "The other computer couldn't reach the internet to see which apps it can add.")
				return
			}
		} else {
			h.listed, h.listedAt = readStore(string(out)), time.Now()
			makers := storeMakers()
			for i := range h.listed {
				h.listed[i].Maker = makers[h.listed[i].ID]
			}
		}
	}
	_ = l.SendValue("stored", h.listed)
}

func freshNames() bool {
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}
	found, _ := filepath.Glob(filepath.Join(home, ".local/share/flatpak/appstream/flathub/*/active"))
	for _, f := range found {
		if st, err := os.Lstat(f); err == nil && time.Since(st.ModTime()) < 7*24*time.Hour {
			return true
		}
	}
	return false
}

// storeMakers is who made each app the store has checked, by its ID.
func storeMakers() map[string]string {
	out := map[string]string{}
	home, _ := os.UserHomeDir()
	found, _ := filepath.Glob(filepath.Join(home, ".local/share/flatpak/appstream/flathub/*/active/appstream.xml.gz"))
	for _, path := range found {
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		z, err := gzip.NewReader(f)
		if err != nil {
			f.Close()
			continue
		}
		id, maker, checked := "", "", false
		s := bufio.NewScanner(z)
		s.Buffer(nil, 4<<20)
		for s.Scan() {
			line := s.Text()
			// The first ID after a component starts is its own.
			if strings.Contains(line, "<component") {
				if checked && id != "" {
					out[id] = maker
				}
				id, maker, checked = "", "its maker", false
			}
			if v, ok := between(line, "<id>", "</id>"); ok && id == "" {
				id = strings.TrimSuffix(v, ".desktop")
			}
			if v, ok := between(line, `"flathub::verification::verified">`, "<"); ok {
				checked = v == "true"
			}
			for _, k := range []string{"website", "login_name"} {
				if v, ok := between(line, `"flathub::verification::`+k+`">`, "<"); ok && v != "" {
					maker = v
				}
			}
		}
		if checked && id != "" {
			out[id] = maker
		}
		f.Close()
	}
	return out
}

func between(s, a, b string) (string, bool) {
	_, s, ok := strings.Cut(s, a)
	if !ok {
		return "", false
	}
	s, _, ok = strings.Cut(s, b)
	return s, ok
}

func readStore(out string) []StoreApp {
	apps := []StoreApp{}
	for line := range strings.Lines(out) {
		f := strings.SplitN(strings.TrimRight(line, "\r\n"), "\t", 3)
		if len(f) < 2 || !flatpakID.MatchString(f[0]) {
			continue
		}
		a := StoreApp{ID: f[0], Name: f[1]}
		if len(f) == 3 {
			a.About = f[2]
		}
		apps = append(apps, a)
	}
	return apps
}

// stillGoing tells the other side every few seconds that this is still
// being worked on, until the function it returns is called.
func stillGoing(l *Link) func() {
	_ = l.Send("installing", nil)
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-done:
				return
			case <-time.After(3 * time.Second):
				if l.Send("installing", nil) != nil {
					return
				}
			}
		}
	}()
	return func() { close(done) }
}
