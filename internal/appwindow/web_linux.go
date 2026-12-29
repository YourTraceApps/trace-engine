package appwindow

import (
	"database/sql"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	_ "modernc.org/sqlite"
)

// webPrefix starts the ID of an app that runs as its web version: the rest
// is its address.
const webPrefix = "web:"

// webBrowsers can show one site in a window of its own, best first.
var webBrowsers = []string{"org.chromium.Chromium", "chromium", "chromium-browser", "google-chrome", "com.google.Chrome",
	"brave-browser", "com.brave.Browser", "microsoft-edge", "com.microsoft.Edge"}

var notPlain = regexp.MustCompile(`[^a-z0-9]+`)

func webAddress(id string) (*url.URL, bool) {
	at, ok := strings.CutPrefix(id, webPrefix)
	if !ok {
		return nil, false
	}
	u, err := url.Parse(at)
	return u, err == nil && u.Scheme == "https" && u.Host != "" && u.User == nil
}

func webBrowser() (desktopApp, bool) {
	all := installedApps()
	for _, id := range webBrowsers {
		for _, a := range all {
			if a.ID == id {
				return a, true
			}
		}
	}
	return desktopApp{}, false
}

// webApp is a site as an app: a window with no address bar, and a sign-in
// of its own that is kept for next time.
func webApp(id string) (a desktopApp, why string) {
	u, ok := webAddress(id)
	if !ok {
		return a, "That isn't an app this computer can open."
	}
	b, ok := webBrowser()
	if !ok {
		return a, "The other computer needs Chromium to open this."
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return a, "The other computer couldn't open it: " + err.Error()
	}
	// One from Flathub can only write to its own folder.
	base := filepath.Join(home, ".local/share/trace-engine-web")
	if own := filepath.Join(home, ".var/app", b.ID); strings.Contains(strings.Join(b.args, " "), "flatpak") {
		base = filepath.Join(own, "trace-engine-web")
	}
	all := filepath.Join(base, account(u.Hostname()))
	dir := filepath.Join(all, strings.Trim(notPlain.ReplaceAllString(strings.ToLower(u.Host+u.Path), "-"), "-"))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return a, "The other computer couldn't open it: " + err.Error()
	}
	signIn(all, dir)
	a.ID, a.Name = id, u.Hostname()
	a.args = append(b.args[:len(b.args):len(b.args)], "--app="+u.String(), "--user-data-dir="+dir,
		"--no-first-run", "--no-default-browser-check", "--password-store=basic")
	return a, ""
}

// account names the sign-in a site uses, so apps that share one, such as
// Word and Excel, are signed in to once.
func account(host string) string {
	parts := strings.Split(strings.ToLower(host), ".")
	name := parts[0]
	if len(parts) > 1 {
		name = parts[len(parts)-2] + "-" + parts[len(parts)-1]
	}
	switch name {
	case "office-com", "microsoft-com", "onenote-com", "cloud-microsoft", "live-com":
		return "microsoft"
	}
	return strings.Trim(notPlain.ReplaceAllString(name, "-"), "-")
}

// signIn gives an app about to start the fullest sign-in among those that
// share its account, so signing in to one is enough for all of them.
func signIn(all, dir string) {
	const cookies = "Default/Cookies"
	mine := filepath.Join(dir, cookies)
	best, most := "", kept(mine)
	found, _ := filepath.Glob(filepath.Join(all, "*", cookies))
	for _, f := range found {
		if n := kept(f); f != mine && n > most {
			best, most = f, n
		}
	}
	if best == "" {
		return
	}
	tmp := mine + ".new"
	_ = os.Remove(tmp)
	if copyFile(best, tmp) != nil || kept(tmp) != most {
		_ = os.Remove(tmp)
		return
	}
	_ = os.Remove(mine + "-journal") // the old one's
	_ = os.Rename(tmp, mine)
}

// kept counts the sign-ins and choices a site keeps for next time.
func kept(file string) (n int) {
	if _, err := os.Stat(file); err != nil {
		return 0
	}
	db, err := sql.Open("sqlite", "file:"+file+"?mode=ro")
	if err != nil {
		return 0
	}
	defer db.Close()
	_ = db.QueryRow("SELECT count(*) FROM cookies WHERE is_persistent = 1").Scan(&n)
	return n
}

func copyFile(from, to string) error {
	r, err := os.Open(from)
	if err != nil {
		return err
	}
	defer r.Close()
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return err
	}
	w, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(w, r)
	if e := w.Close(); err == nil {
		err = e
	}
	return err
}
