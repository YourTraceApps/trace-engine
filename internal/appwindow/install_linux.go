package appwindow

import (
	"context"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

var flatpakID = regexp.MustCompile(`^[A-Za-z0-9_]+(\.[A-Za-z0-9_-]+){2,9}$`)

const flathub = "https://dl.flathub.org/repo/flathub.flatpakrepo"

// install adds an app from Flathub for this user alone, which needs no
// password. It goes on if the computer that asked goes away.
func (h *Host) install(l *Link, id string) {
	if _, ok := webAddress(id); ok { // a web version needs only a browser
		if _, has := webBrowser(); has {
			_ = l.Send("installed", nil)
			return
		}
		id = webBrowsers[0]
	}
	if imageLink(id) {
		h.addFromLink(l, id)
		return
	}
	if !flatpakID.MatchString(id) {
		_ = l.SendValue("problem", "That isn't an app this computer can add.")
		return
	}
	if _, err := exec.LookPath("flatpak"); err != nil {
		_ = l.SendValue("problem", "The other computer needs Flatpak to add apps. On it, run: sudo apt install flatpak")
		return
	}
	defer stillGoing(l)()
	h.adding.Lock()
	defer h.adding.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
	defer cancel()
	out, err := exec.CommandContext(ctx, "flatpak", "remote-add", "--user", "--if-not-exists", "flathub", flathub).CombinedOutput()
	if err == nil {
		out, err = exec.CommandContext(ctx, "flatpak", "install", "--user", "--noninteractive", "--or-update", "flathub", id).CombinedOutput()
	}
	if err == nil {
		_ = l.Send("installed", nil)
		return
	}
	why := "The other computer couldn't add it."
	switch t := string(out); {
	case strings.Contains(t, "Nothing matches"), strings.Contains(t, "No remote refs found"), strings.Contains(t, "not found in remote"):
		why = "There's no version of it for the other computer."
	case strings.Contains(t, "enough"), strings.Contains(t, "No space left"):
		why = "The other computer hasn't enough free storage for it."
	case strings.Contains(t, "resolve host"), strings.Contains(t, "Could not connect"):
		why = "The other computer couldn't reach the internet to get it."
	default:
		if lines := strings.Split(strings.TrimSpace(t), "\n"); lines[len(lines)-1] != "" {
			why += " It said: " + lines[len(lines)-1]
		}
	}
	_ = l.SendValue("problem", why)
}
