package bigger

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"

	"aigate/internal/engine"
	"aigate/packaging"
)

// ReleaseBase is where the package is downloaded from. Tests point it at a
// local server.
var ReleaseBase = "https://github.com/magnitudedev/magnitude/releases/download"

type release struct {
	tag, version string
	sums         map[string]string
	sizes        map[string]int64
}

func parseRelease(text string) release {
	r := release{sums: map[string]string{}, sizes: map[string]int64{}}
	for _, line := range strings.Split(text, "\n") {
		f := strings.Fields(line)
		switch {
		case len(f) == 2 && f[0] == "tag":
			r.tag = f[1]
		case len(f) == 2 && f[0] == "version":
			r.version = f[1]
		case len(f) == 3 && len(f[0]) == 64:
			r.sums[f[1]] = strings.ToLower(f[0])
			r.sizes[f[1]], _ = strconv.ParseInt(f[2], 10, 64)
		}
	}
	return r
}

// pinned is packaging/magnitude.sums. A variable for tests.
var pinned = sync.OnceValue(func() release { return parseRelease(packaging.MagnitudeSums) })

// asset is the package for a system, or "" if there is none.
func asset(goos, goarch string) string {
	arch := map[string]string{"arm64": "arm64", "amd64": "x64"}[goarch]
	tail := map[string]string{"darwin": "", "linux": "-gnu", "windows": "-msvc"}
	t, ok := tail[goos]
	if arch == "" || !ok {
		return ""
	}
	return "magnitude-cli-only-" + goos + "-" + arch + t + ".tar.gz"
}

// Supported reports whether bigger models can be set up on this system.
func Supported() bool { return asset(runtime.GOOS, runtime.GOARCH) != "" }

// setupMB is roughly what setting up downloads: the package, and the part
// that runs models, which it fetches itself (126 to 202 MB by system).
func setupMB() int {
	extra := map[string]int64{"darwin/arm64": 126, "darwin/amd64": 153, "linux/arm64": 176, "linux/amd64": 202,
		"windows/arm64": 167, "windows/amd64": 189}[runtime.GOOS+"/"+runtime.GOARCH]
	return int(pinned().sizes[asset(runtime.GOOS, runtime.GOARCH)]/1e6 + extra)
}

func root(stateDir string) string    { return filepath.Join(stateDir, "bigger") }
func home(stateDir string) string    { return filepath.Join(root(stateDir), "home") }
func dataDir(stateDir string) string { return filepath.Join(home(stateDir), ".magnitude") }
func cliDir(stateDir string) string  { return filepath.Join(dataDir(stateDir), "cli", pinned().version) }

// maxSocket is the longest path the program's own local socket may have (its
// limit, from the system's).
const maxSocket = 103

// shortHome is home by a name short enough for the program's socket. Where
// home's own path is too long (a long user name), it is a link in a new
// private folder, which done removes.
func shortHome(stateDir string) (dir string, done func(), err error) {
	h := home(stateDir)
	if runtime.GOOS == "windows" || len(filepath.Join(h, ".magnitude", "state", "application.sock")) <= maxSocket {
		return h, func() {}, nil
	}
	tmp, err := os.MkdirTemp("", "te")
	if err != nil {
		return "", nil, err
	}
	done = func() { os.RemoveAll(tmp) } // the link goes, not what it names
	link := filepath.Join(tmp, "h")
	if err := os.Symlink(h, link); err != nil {
		done()
		return "", nil, err
	}
	return link, done, nil
}

func exeName() string {
	if runtime.GOOS == "windows" {
		return "magnitude.exe"
	}
	return "magnitude"
}

// program is the installed program, if it is there and complete.
func program(stateDir string) (string, bool) {
	dir := cliDir(stateDir)
	if _, err := os.Stat(filepath.Join(dir, ".complete")); err != nil {
		return "", false
	}
	p := filepath.Join(dir, exeName())
	st, err := os.Stat(p)
	return p, err == nil && !st.IsDir()
}

// Errors a person may see.
var (
	errStopped = errors.New("The download stopped. Check the connection and try again.")
	errDamaged = errors.New("The download was damaged, so it was not used. Try again.")
	errSaving  = errors.New("There was no room to save the download, or the folder can't be written to.")
)

// install downloads, checks and unpacks the pinned package. It is safe to call
// again after a failure; a finished install is left alone. The error is for a
// person; detail goes to logf.
func install(ctx context.Context, stateDir string, progress engine.Progress, logf func(string, ...any)) error {
	if _, ok := program(stateDir); ok {
		return nil
	}
	fail := func(plain error, step string, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		logf("bigger models: set-up failed", "step", step, "err", err)
		return plain
	}
	rel, name := pinned(), asset(runtime.GOOS, runtime.GOARCH)
	want := rel.sums[name]
	if want == "" {
		return fail(errStopped, "no pinned sum", errors.New(name))
	}
	dir := cliDir(stateDir)
	parent := filepath.Dir(dir)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return fail(errSaving, "make folder", err)
	}
	tmp, err := os.CreateTemp(parent, "download-*")
	if err != nil {
		return fail(errSaving, "temp file", err)
	}
	defer os.Remove(tmp.Name())
	got, err := fetch(ctx, ReleaseBase+"/"+url.PathEscape(rel.tag)+"/"+name, tmp, progress)
	if cerr := tmp.Close(); err == nil && cerr != nil {
		return fail(errSaving, "write", cerr)
	}
	if err != nil {
		return fail(errStopped, "download", err)
	}
	if got != want {
		return fail(errDamaged, "checksum", fmt.Errorf("got %s, want %s", got, want))
	}
	staging := dir + ".partial"
	os.RemoveAll(staging)
	if err := engine.Extract(tmp.Name(), name, staging); err != nil {
		os.RemoveAll(staging)
		return fail(errDamaged, "unpack", err)
	}
	_ = os.WriteFile(filepath.Join(staging, "LICENSE"), []byte(packaging.MagnitudeLicense), 0o644)
	os.RemoveAll(dir)
	if err := os.Rename(staging, dir); err != nil {
		return fail(errSaving, "rename", err)
	}
	// "current" names the version, as the program's own installer does.
	// Windows needs a privilege for links; the program runs without it.
	current := filepath.Join(parent, "current")
	os.Remove(current)
	if err := os.Symlink(rel.version, current); err != nil && runtime.GOOS != "windows" {
		return fail(errSaving, "link", err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".complete"), []byte(want+"\n"), 0o600); err != nil {
		return fail(errSaving, "mark complete", err)
	}
	return nil
}

// fetch downloads address into to and returns its SHA-256.
func fetch(ctx context.Context, address string, to io.Writer, progress engine.Progress) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return "", err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("answered %d", resp.StatusCode)
	}
	h := sha256.New()
	var done int64
	buf := make([]byte, 1<<20)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, err := to.Write(buf[:n]); err != nil {
				return "", err
			}
			h.Write(buf[:n])
			done += int64(n)
			progress("downloading", done, resp.ContentLength)
		}
		if rerr == io.EOF {
			return hex.EncodeToString(h.Sum(nil)), nil
		}
		if rerr != nil {
			return "", rerr
		}
	}
}
