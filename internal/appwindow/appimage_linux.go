package appwindow

import (
	"context"
	"crypto/sha256"
	"debug/elf"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Apps that no store has often come as an AppImage: the whole app in one
// file, from the maker's own site. The person gives the link to it, and that
// link is the app's ID here.

// imageLink reports whether an app's ID is such a link.
func imageLink(id string) bool {
	u, err := url.Parse(id)
	return err == nil && u.Scheme == "https" && u.Host != "" && u.User == nil && strings.HasSuffix(strings.ToLower(u.Path), ".appimage")
}

// imageID is the name of the menu entry the app from a link gets.
func imageID(link string) string {
	return fmt.Sprintf("trace-engine-app-%x", sha256.Sum256([]byte(link)))[:33]
}

func dataHome() (string, error) {
	if d := os.Getenv("XDG_DATA_HOME"); filepath.IsAbs(d) {
		return d, nil
	}
	home, err := os.UserHomeDir()
	return filepath.Join(home, ".local/share"), err
}

// addImage gets the app at link and puts it in this person's menu.
func addImage(ctx context.Context, link string) error {
	data, err := dataHome()
	if err != nil {
		return err
	}
	id := imageID(link)
	at := filepath.Join(data, "trace-engine-apps", id)
	if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(filepath.Dir(at), ".new-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	file := filepath.Join(tmp, "app")
	if err := download(ctx, link, file); err != nil {
		return err
	}
	if err := runsHere(file); err != nil {
		return err
	}
	// Unpacked, it needs nothing else installed to run.
	cmd := exec.CommandContext(ctx, file, "--appimage-extract")
	cmd.Dir = tmp
	if err := cmd.Run(); err != nil {
		return errors.New("That download couldn't be unpacked.")
	}
	root := filepath.Join(tmp, "squashfs-root")
	start := []string{filepath.Join(at, "AppRun")}
	if lacks(ctx, root) {
		if start, err = inRuntime(ctx, at); err != nil {
			return err
		}
	}
	entries, _ := filepath.Glob(filepath.Join(root, "*.desktop"))
	if len(entries) == 0 {
		return errors.New("That download has no app in it.")
	}
	b, err := os.ReadFile(entries[0])
	if err != nil {
		return err
	}
	if err := os.RemoveAll(at); err != nil {
		return err
	}
	if err := os.Rename(root, at); err != nil {
		return err
	}
	apps := filepath.Join(data, "applications")
	if err := os.MkdirAll(apps, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(apps, id+".desktop"), []byte(imageEntry(string(b), at, start)), 0o644)
}

// lacks reports whether the app needs system libraries this computer hasn't
// got, as a server without a desktop often hasn't.
func lacks(ctx context.Context, root string) bool {
	libs := []string{filepath.Join(root, "usr/lib")}
	more, _ := filepath.Glob(filepath.Join(root, "usr/lib/*-linux-gnu"))
	libs = append(libs, more...)
	for _, dir := range []string{root, filepath.Join(root, "usr/bin")} {
		files, _ := os.ReadDir(dir)
		for _, f := range files {
			p := filepath.Join(dir, f.Name())
			if e, err := elf.Open(p); err != nil {
				continue
			} else {
				e.Close()
			}
			cmd := exec.CommandContext(ctx, "ldd", p)
			cmd.Env = append(os.Environ(), "LD_LIBRARY_PATH="+strings.Join(libs, ":"))
			if out, _ := cmd.CombinedOutput(); strings.Contains(string(out), "not found") {
				return true
			}
		}
	}
	return false
}

const runtimeName, runtimeVersion = "org.freedesktop.Platform", "24.08"

// inRuntime is how to start the app with the libraries store apps use. It
// adds those for this user if they aren't here, which needs no password.
func inRuntime(ctx context.Context, at string) ([]string, error) {
	flatpak, err := exec.LookPath("flatpak")
	if err != nil {
		return nil, errors.New("This app needs more than the other computer has. On it, run: sudo apt install flatpak")
	}
	_ = exec.CommandContext(ctx, flatpak, "remote-add", "--user", "--if-not-exists", "flathub", flathub).Run()
	ref := runtimeName + "//" + runtimeVersion
	if exec.CommandContext(ctx, flatpak, "info", ref).Run() != nil {
		if err := exec.CommandContext(ctx, flatpak, "install", "--user", "--noninteractive", "flathub", ref).Run(); err != nil {
			return nil, errors.New("The other computer couldn't get the libraries this app needs.")
		}
	}
	// A home of its own, so it sees none of this computer's files.
	home := at + "-home"
	if err := os.MkdirAll(home, 0o700); err != nil {
		return nil, err
	}
	return []string{flatpak, "run", "--user", "--share=network", "--share=ipc", "--socket=x11", "--socket=pulseaudio", "--device=dri",
		"--filesystem=" + at + ":ro", "--filesystem=" + home, "--env=HOME=" + home, "--env=XDG_CONFIG_HOME=" + home + "/.config",
		"--env=XDG_DATA_HOME=" + home + "/.local/share", "--env=XDG_CACHE_HOME=" + home + "/.cache",
		"--command=" + filepath.Join(at, "AppRun"), ref}, nil
}

// imageEntry is the app's own menu entry, starting it from where it is now.
func imageEntry(entry, at string, start []string) string {
	var out []string
	main := false
	for line := range strings.Lines(entry) {
		line = strings.TrimRight(line, "\r\n")
		if strings.HasPrefix(line, "[") {
			if main {
				break // only the app itself, not its extra actions
			}
			main = line == "[Desktop Entry]"
		}
		k, v, _ := strings.Cut(line, "=")
		switch strings.TrimSpace(k) {
		case "Exec":
			line = `Exec="` + strings.Join(start, `" "`) + `"`
			if f := strings.Fields(v); len(f) > 1 {
				line += " " + strings.Join(f[1:], " ")
			}
		case "Icon":
			if icon := imageIcon(at, strings.TrimSpace(v)); icon != "" {
				line = "Icon=" + icon
			}
		case "TryExec", "Actions", "DBusActivatable":
			continue
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n") + "\n"
}

func imageIcon(at, name string) string {
	for _, p := range []string{"usr/share/icons/hicolor/128x128/apps/" + name + ".png", "usr/share/icons/hicolor/256x256/apps/" + name + ".png", name + ".png"} {
		p = filepath.Join(at, p)
		if _, err := os.Stat(p); err == nil && strings.HasPrefix(p, at) {
			return p
		}
	}
	return ""
}

func download(ctx context.Context, link, to string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil {
		return err
	}
	c := http.Client{CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if r.URL.Scheme != "https" || len(via) > 9 {
			return errors.New("not a safe link")
		}
		return nil
	}}
	resp, err := c.Do(req)
	if err != nil {
		return errors.New("The other computer couldn't reach that link.")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("That link didn't give a download (%d).", resp.StatusCode)
	}
	f, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o700)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, io.LimitReader(resp.Body, 4<<30))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil || resp.ContentLength > 0 && n != resp.ContentLength {
		return errors.New("The download stopped part way.")
	}
	return nil
}

// runsHere says why a file is not an app for this computer's processor.
func runsHere(file string) error {
	f, err := elf.Open(file)
	if err != nil {
		return errors.New("That link isn't to a Linux app. Look for one that ends in .AppImage.")
	}
	defer f.Close()
	want, name := elf.EM_X86_64, "x86_64 (also called amd64)"
	if runtime.GOARCH == "arm64" {
		want, name = elf.EM_AARCH64, "aarch64 (also called arm64)"
	}
	if f.Machine != want {
		return errors.New("That download is for another kind of processor. The other computer needs the one for " + name + ".")
	}
	return nil
}

// addFromLink is install for a link.
func (h *Host) addFromLink(l *Link, link string) {
	defer stillGoing(l)()
	h.adding.Lock()
	defer h.adding.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
	defer cancel()
	if err := addImage(ctx, link); err != nil {
		_ = l.SendValue("problem", err.Error())
		return
	}
	_ = l.Send("installed", nil)
}
