// Package jobcmd is the "run" command: it gives a program to the gateway
// running on this computer as a job, shows how it goes, and saves what it
// made.
package jobcmd

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"aigate/internal/adminclient"
	"aigate/internal/jobs"
)

const usage = `Run a program on your computers.

  run photos --each <photo>... --out <folder>
  run <program.wasm> [--each <file>...] [--out <folder>] [options] [-- <arguments>]

  --each <file>...   run the program once for each file, spread across your
                     computers. Without it the program runs once.
  --out <folder>     where to save what the program makes (default: results)
  --memory <MB>      memory for each run (default 1024, at most 4096)
  --timeout <time>   time for each run, such as 90s or 5m (default 10m)
  --name <name>      what to call the job
  --state-dir <dir>  Trace Engine's folder, if it isn't the usual one

"photos" comes with Trace Engine: it saves a smaller copy of each JPEG or PNG.
Any other program is built for WebAssembly (WASI). It finds its file in /in and
saves its results in /out. In its arguments, {in} stands for the file and
{out} for the folder; those two are what it gets when you give none.
`

type options struct {
	program, out, name, stateDir string
	each, args                   []string
	memory                       int
	timeout                      time.Duration
}

func parse(args []string, stateDir string) (options, error) {
	o := options{out: "results", stateDir: stateDir}
	for i := 0; i < len(args); i++ {
		a := args[i]
		value := func() (string, error) {
			if i+1 >= len(args) {
				return "", fmt.Errorf("%s needs a value", a)
			}
			i++
			return args[i], nil
		}
		var err error
		var v string
		switch a {
		case "--":
			o.args = args[i+1:]
			i = len(args)
		case "--each":
			for i+1 < len(args) && !strings.HasPrefix(args[i+1], "--") {
				i++
				o.each = append(o.each, args[i])
			}
			if len(o.each) == 0 {
				return o, errors.New("--each found no files")
			}
		case "--out":
			o.out, err = value()
		case "--name":
			o.name, err = value()
		case "--state-dir":
			o.stateDir, err = value()
		case "--memory":
			if v, err = value(); err == nil {
				if o.memory, err = strconv.Atoi(v); err != nil || o.memory < 1 || o.memory > jobs.MaxMemoryMB {
					err = fmt.Errorf("--memory takes a number of MB up to %d", jobs.MaxMemoryMB)
				}
			}
		case "--timeout":
			if v, err = value(); err == nil {
				if o.timeout, err = time.ParseDuration(v); err != nil || o.timeout < time.Second || o.timeout > jobs.MaxTimeout {
					err = errors.New("--timeout takes a time from 1s to 60m, such as 90s or 5m")
				}
			}
		default:
			if strings.HasPrefix(a, "-") {
				return o, fmt.Errorf("%s isn't an option", a)
			}
			if o.program != "" {
				return o, fmt.Errorf("one program at a time: %q or %q? Put its arguments after --", o.program, a)
			}
			o.program = a
		}
		if err != nil {
			return o, err
		}
	}
	if o.program == "" {
		return o, errors.New("name the program to run")
	}
	if o.name == "" {
		o.name = filepath.Base(o.program)
	}
	return o, nil
}

// Run runs the command and returns its exit code.
func Run(args []string, stateDir string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprint(stderr, usage)
		return 2
	}
	o, err := parse(args, stateDir)
	if err != nil {
		fmt.Fprintf(stderr, "%v\n\n%s", err, usage)
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	c := &client{admin: adminclient.New(o.stateDir)}
	ok, err := c.run(ctx, o, stdout, stderr)
	if errors.Is(err, adminclient.ErrNotRunning) {
		err = errors.New("Trace Engine isn't running on this computer. Open it and try again.")
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
	}
	if err != nil || !ok {
		return 1
	}
	return 0
}

type client struct{ admin *adminclient.Client }

func (c *client) do(ctx context.Context, method, p string, body []byte) (*http.Response, error) {
	req, err := c.admin.Request(ctx, method, "/admin"+p, nil)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Body, req.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
	}
	resp, err := http.DefaultClient.Do(req) // no time limit: files can be large
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, adminclient.ErrNotRunning
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		return nil, adminclient.ReadError(resp)
	}
	return resp, nil
}

func (c *client) call(ctx context.Context, method, p string, body []byte, out any) error {
	resp, err := c.do(ctx, method, p, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func (c *client) run(ctx context.Context, o options, stdout, stderr io.Writer) (ok bool, err error) {
	program, err := os.ReadFile(o.program)
	_, _, ready := jobs.Ready(o.program)
	if ready = ready && err != nil; err != nil && !ready {
		return false, err
	}
	if ready && len(o.each) == 0 {
		return false, fmt.Errorf("%s needs files: add --each and their names", o.program)
	}
	for _, f := range o.each {
		if i, err := os.Stat(f); err != nil {
			return false, err
		} else if !i.Mode().IsRegular() {
			return false, fmt.Errorf("%s isn't a file", f)
		} else if i.Size() > jobs.MaxInput {
			return false, fmt.Errorf("%s is larger than the %d MB one run can read", f, jobs.MaxInput>>20)
		}
	}
	var id struct{ ID string }
	if ready {
		id.ID = o.program
	} else if err := c.call(ctx, "POST", "/v1/jobs/programs", program, &id); err != nil {
		return false, err
	}
	spec, _ := json.Marshal(map[string]any{"program": id.ID, "name": o.name, "args": o.args, "memory_mb": o.memory,
		"timeout_seconds": int(o.timeout / time.Second)})
	if err := c.call(ctx, "POST", "/v1/jobs", spec, &id); err != nil {
		return false, err
	}
	job := "/v1/jobs/" + id.ID
	defer func() {
		if ctx.Err() != nil {
			end, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if c.call(end, "DELETE", job, nil, nil) == nil {
				err = errors.New("Stopped.")
			}
		} else if err != nil {
			_ = c.call(ctx, "DELETE", job, nil, nil)
		}
	}()

	if len(o.each) == 0 {
		if err := c.call(ctx, "POST", job+"/pieces", nil, nil); err != nil {
			return false, err
		}
	}
	for _, f := range o.each {
		b, err := os.ReadFile(f)
		if err != nil {
			return false, err
		}
		if err := c.call(ctx, "POST", job+"/pieces?name="+url.QueryEscape(filepath.Base(f)), b, nil); err != nil {
			return false, fmt.Errorf("%s: %w", f, err)
		}
	}
	if err := c.call(ctx, "POST", job+"/close", nil, nil); err != nil {
		return false, err
	}

	var v jobs.View
	said := ""
	for {
		if err := c.call(ctx, "GET", job, nil, &v); err != nil {
			return false, err
		}
		if line := progress(v); line != said {
			fmt.Fprintln(stderr, line)
			said = line
		}
		if v.EndedAt != nil {
			break
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
	bad := map[int]bool{}
	for _, e := range v.Errors {
		bad[e.Piece] = true
		fmt.Fprintf(stderr, "%s: %s\n", or(e.Name, o.name), e.Message)
		if s := strings.TrimSpace(e.Stderr); s != "" {
			fmt.Fprintln(stderr, "  "+strings.ReplaceAll(s, "\n", "\n  "))
		}
	}
	saved := 0
	for n := range v.Pieces {
		if bad[n] {
			continue
		}
		p := job + "/pieces/" + strconv.Itoa(n)
		var r struct {
			Stdout string
			Files  []string
		}
		if err := c.call(ctx, "GET", p, nil, &r); err != nil {
			var e *adminclient.Error
			if v.Failed > 0 && errors.As(err, &e) && e.Status == http.StatusNotFound {
				continue // a failed piece past the errors shown
			}
			return false, err
		}
		fmt.Fprint(stdout, r.Stdout)
		if len(r.Files) == 0 {
			continue
		}
		k, err := c.save(ctx, p+"/files", o.out)
		if err != nil {
			return false, err
		}
		saved += k
	}
	if saved > 0 {
		fmt.Fprintf(stderr, "Saved %s in %s.\n", count(saved, "file"), o.out)
	}
	return v.State == jobs.StateDone, nil
}

// save unpacks a piece's files into dir. The names come from the program,
// so they are held inside dir, and a file already there is never replaced:
// the new one gets a number.
func (c *client) save(ctx context.Context, p, dir string) (int, error) {
	resp, err := c.do(ctx, "GET", p, nil)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return 0, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return 0, err
	}
	defer root.Close()
	n := 0
	for tr := tar.NewReader(resp.Body); ; n++ {
		h, err := tr.Next()
		if err == io.EOF {
			return n, nil
		}
		if err != nil {
			return n, err
		}
		if !jobs.SafeName(h.Name) {
			return n, fmt.Errorf("the program gave a file a name that can't be used: %q", h.Name)
		}
		if err := root.MkdirAll(path.Dir(h.Name), 0o755); err != nil {
			return n, err
		}
		f, err := create(root, h.Name)
		if err != nil {
			return n, err
		}
		_, err = io.Copy(f, tr)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return n, err
		}
	}
}

func create(root *os.Root, name string) (*os.File, error) {
	ext := path.Ext(name)
	for i, try := 2, name; ; i++ {
		f, err := root.OpenFile(try, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if !errors.Is(err, os.ErrExist) {
			return f, err
		}
		try = strings.TrimSuffix(name, ext) + "-" + strconv.Itoa(i) + ext
	}
}

func progress(v jobs.View) string {
	s := fmt.Sprintf("%d of %d done", v.Done, v.Pieces)
	if v.Failed > 0 {
		s += fmt.Sprintf(", %d failed", v.Failed)
	}
	if n := len(v.Computers); n > 0 {
		s += " on " + count(n, "computer") + ": " + strings.Join(v.Computers, ", ")
	}
	if v.EndedAt == nil && v.SecondsLeft != nil {
		left := time.Duration(*v.SecondsLeft) * time.Second
		s += fmt.Sprintf(" (about %s left)", left)
	}
	return s
}

func count(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}

func or(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
