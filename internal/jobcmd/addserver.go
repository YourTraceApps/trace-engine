package jobcmd

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"aigate/internal/adminclient"
	"aigate/internal/brand"
)

// releases is where the server program comes from, with its checksums.
const releases = "https://github.com/YourTraceApps/trace-engine/releases/download/v"

var (
	askedCode  = regexp.MustCompile(`show the code (\S+)\?`)
	waitingFor = regexp.MustCompile(`press Connect beside "(.*)"\.`)
)

// remote is a server reached over the person's own SSH login.
type remote struct{ to string }

// command runs a shell script there. ssh asks nothing: there may be no
// terminal to ask in, and an unknown server is refused, never accepted.
func (r remote) command(ctx context.Context, script string) *exec.Cmd {
	args := []string{"-o", "BatchMode=yes", "-o", "ConnectTimeout=10"}
	if f := os.Getenv("TRACE_ENGINE_SSH_CONFIG"); f != "" { // for development
		args = append(args, "-F", f)
	}
	return exec.CommandContext(ctx, "ssh", append(args, "--", r.to, script)...)
}

func (r remote) run(ctx context.Context, script string, in io.Reader) (string, error) {
	var out, errs bytes.Buffer
	cmd := r.command(ctx, script)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = in, &out, &errs
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", r.explain(err, errs.String())
	}
	return strings.TrimSpace(out.String()), nil
}

// explain says what to do about ssh's own refusals.
func (r remote) explain(err error, said string) error {
	switch {
	case errors.Is(err, exec.ErrNotFound):
		return errors.New("This needs ssh, which isn't on this computer.")
	case strings.Contains(said, "REMOTE HOST IDENTIFICATION HAS CHANGED"):
		return fmt.Errorf("%s isn't the server it was last time, so nothing was sent to it. If you reinstalled it, remove its old key from ~/.ssh/known_hosts and try again.", r.to)
	case strings.Contains(said, "Host key verification failed"):
		return fmt.Errorf("This computer hasn't met that server. Run this once in a terminal, check the server, then try again:\n  ssh %s", r.to)
	case strings.Contains(said, "Permission denied"):
		return fmt.Errorf("That server wants a password. Give it your key once in a terminal, then try again:\n  ssh-copy-id %s", r.to)
	case strings.Contains(said, "Could not resolve"), strings.Contains(said, "timed out"), strings.Contains(said, "refused"), strings.Contains(said, "No route"):
		return fmt.Errorf("Couldn't reach %s. Check the address, and that the server is on.", r.to)
	}
	lines := strings.Split(strings.TrimSpace(said), "\n")
	return fmt.Errorf("The server said: %s", lines[len(lines)-1])
}

// theirs finds the program there, wherever the install put it.
const theirs = `T="$HOME/.local/bin/trace-engine"; [ -x "$T" ] || T=$(command -v trace-engine) || T=; `

// addServer puts Trace Engine on a server if it isn't there, and adds the
// server, with nothing to do on it. Being able to log in is what shows the
// server is the person's own; both computers must still show the same code.
func addServer(ctx context.Context, c *adminclient.Client, to string, out io.Writer) error {
	if strings.HasPrefix(to, "-") || strings.ContainsAny(to, " \t\n") {
		return errors.New("Give the server as you would to ssh, such as you@server.")
	}
	before, err := c.Pool(ctx)
	if err != nil {
		return err
	}
	r := remote{to}
	fmt.Fprintf(out, "Logging in to %s…\n", to)
	about, err := r.run(ctx, theirs+`uname -sm; [ -n "$T" ] && echo installed || echo missing`, nil)
	if err != nil {
		return err
	}
	lines := strings.Split(about, "\n")
	arch := map[string]string{"Linux x86_64": "amd64", "Linux aarch64": "arm64", "Linux arm64": "arm64"}[lines[0]]
	if arch == "" {
		return fmt.Errorf("This works with Linux servers on Intel, AMD or 64-bit ARM. That one is %s.", lines[0])
	}
	if lines[len(lines)-1] == "missing" {
		fmt.Fprintln(out, "Getting Trace Engine for it…")
		pack, err := serverPackage(ctx, arch)
		if err != nil {
			return err
		}
		fmt.Fprintln(out, "Installing it there…")
		if _, err := r.run(ctx, `set -e; D=$(mktemp -d); tar -xzf - -C "$D"; "$D"/*/install.sh >&2`, bytes.NewReader(pack)); err != nil {
			return err
		}
	}
	// It may only just have started.
	if _, err := r.run(ctx, theirs+`for i in 1 2 3 4 5 6 7 8 9 10; do "$T" status >/dev/null 2>&1 && exit 0; sleep 1; done; "$T" status >/dev/null`, nil); err != nil {
		return err
	}
	fmt.Fprintln(out, "Connecting…")
	name, err := joinOver(ctx, c, r)
	if err != nil {
		return err
	}
	// A server is there to be used. An older one doesn't know every setting.
	if _, err := r.run(ctx, theirs+`"$T" share always; "$T" apps on; "$T" storage on; true`, nil); err != nil {
		return err
	}
	after, err := c.Pool(ctx)
	if err != nil {
		return err
	}
	if len(after.Members) <= len(before.Members) {
		return errors.New("The server didn't finish joining. Try again.")
	}
	// A service of the person's own stops when they log out, unless the
	// server is told to keep it. That can need the administrator's password.
	stays, err := r.run(ctx, `U=$(id -un); on() { [ "$(loginctl show-user "$U" -p Linger --value 2>/dev/null)" = yes ]; }
[ -f "$HOME/.config/systemd/user/trace-engine.service" ] || { echo yes; exit 0; }
on || loginctl enable-linger "$U" >/dev/null 2>&1 || sudo -n loginctl enable-linger "$U" >/dev/null 2>&1
on && echo yes || echo "$U"`, nil)
	if err != nil {
		return err
	}
	if stays != "yes" {
		return fmt.Errorf("%s was added, but it stops when you log out of it. To keep it on, run this once in a terminal:\n  ssh -t %s sudo loginctl enable-linger %s", name, to, stays)
	}
	fmt.Fprintf(out, "Added. %s now works with this computer.\n", name)
	return nil
}

// joinOver runs join on the server and answers it: yes only if the server
// shows the code this computer was given.
func joinOver(ctx context.Context, c *adminclient.Client, r remote) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd := r.command(ctx, theirs+`exec "$T" join 2>&1`)
	in, err := cmd.StdinPipe()
	if err != nil {
		return "", err
	}
	said, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	if err := cmd.Start(); err != nil {
		return "", r.explain(err, "")
	}
	defer func() { cancel(); _ = cmd.Wait() }()

	names, codes, ended := make(chan string, 1), make(chan string, 1), make(chan string, 1)
	go func() {
		last := ""
		for s := bufio.NewScanner(said); s.Scan(); {
			if t := strings.TrimSpace(s.Text()); t != "" {
				last = t
			}
			if m := waitingFor.FindStringSubmatch(s.Text()); m != nil {
				select {
				case names <- m[1]:
				default:
				}
			}
			if m := askedCode.FindStringSubmatch(s.Text()); m != nil {
				select {
				case codes <- m[1]:
				default:
				}
			}
		}
		ended <- last
	}()
	stopped := func(last string) error {
		if last == "" {
			last = "The server stopped."
		}
		return errors.New(last)
	}

	var name string
	select {
	case name = <-names:
	case last := <-ended:
		return "", stopped(last)
	case <-ctx.Done():
		return "", errors.New("The server didn't answer in time. Try again.")
	}
	id, err := findWaiting(ctx, c, name)
	if err != nil {
		return "", err
	}
	mine, err := c.Hello(ctx, id)
	if err != nil {
		return "", err
	}
	select {
	case code := <-codes:
		if code != mine {
			_, _ = io.WriteString(in, "no\n")
			return "", errors.New("The codes didn't match, so nothing was added. Another computer on your network may have the same name.")
		}
	case last := <-ended:
		return "", stopped(last)
	case <-ctx.Done():
		return "", errors.New("The server didn't answer in time. Try again.")
	}
	if _, err := io.WriteString(in, "yes\n"); err != nil {
		return "", err
	}
	if err := c.ApprovePool(ctx, id); err != nil {
		return "", err
	}
	select { // let it say it has joined before the login ends
	case <-ended:
	case <-time.After(10 * time.Second):
	}
	return name, nil
}

func findWaiting(ctx context.Context, c *adminclient.Client, name string) (string, error) {
	for end := time.Now().Add(30 * time.Second); time.Now().Before(end); {
		found, err := c.Nearby(ctx)
		if err != nil {
			return "", err
		}
		for _, n := range found {
			if n.Name == name {
				return n.ID, nil
			}
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(time.Second):
		}
	}
	return "", fmt.Errorf("%s has Trace Engine now, but this computer can't find it on your network. Both need to be on the same one. If the server has a firewall, let your network reach TCP 47632 and UDP 5353.", name)
}

// serverPackage gets the program for a server from this version's release,
// checked against the release's checksums.
func serverPackage(ctx context.Context, arch string) ([]byte, error) {
	file := fmt.Sprintf("trace-engine-server-%s-linux-%s.tar.gz", brand.Version, arch)
	if dir := os.Getenv("TRACE_ENGINE_SERVER_PACKAGES"); dir != "" { // for development
		return os.ReadFile(filepath.Join(dir, file))
	}
	sums, err := fetch(ctx, releases+brand.Version+"/SHA256SUMS.txt")
	if err != nil {
		return nil, err
	}
	pack, err := fetch(ctx, releases+brand.Version+"/"+file)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(pack)
	for _, l := range strings.Split(string(sums), "\n") {
		if f := strings.Fields(l); len(f) == 2 && strings.TrimPrefix(f[1], "*") == file && f[0] == hex.EncodeToString(sum[:]) {
			return pack, nil
		}
	}
	return nil, errors.New("The download didn't match its checksum, so it wasn't used. Try again.")
}

func fetch(ctx context.Context, url string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, errors.New("Couldn't download Trace Engine for the server. Check this computer is online.")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Couldn't download Trace Engine for the server (%s).", resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 200<<20))
}
