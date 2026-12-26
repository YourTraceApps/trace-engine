// Package llamacpp runs llama.cpp, shipped next to Ollama, for a model that
// runs on several computers together: the RPC worker ("ggml-rpc-server") on
// each helper and "llama-server" on the computer that holds the model file.
//
// llama.cpp's RPC traffic has no authentication or encryption of its own,
// so everything here binds 127.0.0.1 only; the gateways carry the traffic
// between computers over the pool's mutual TLS.
//
// Nothing in this package's errors may reach a person with llama.cpp, RPC
// or other runtime names in it; logs may name them.
package llamacpp

import (
	"bufio"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"

	"aigate/internal/engine"
	"aigate/internal/models"
	"aigate/packaging"
)

// The program names at the pinned build.
const (
	serverName = "llama-server"
	workerName = "ggml-rpc-server"
)

// goos and goarch are the system; tests change them.
var goos, goarch = runtime.GOOS, runtime.GOARCH

type sums struct {
	tag, commit string
	files       map[string]string // asset name -> lowercase hex SHA-256
}

// pinned is packaging/llamacpp.sums, read once.
var pinned = sync.OnceValue(func() sums { return parseSums(packaging.LlamaCppSums) })

func parseSums(text string) sums {
	s := sums{files: map[string]string{}}
	sc := bufio.NewScanner(strings.NewReader(text))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) != 2 || strings.HasPrefix(f[0], "#") {
			continue
		}
		switch {
		case f[0] == "tag":
			s.tag = f[1]
		case f[0] == "commit":
			s.commit = f[1]
		case len(f[0]) == 64 && isHex(f[0]):
			s.files[f[1]] = strings.ToLower(f[0])
		}
	}
	return s
}

func isHex(s string) bool {
	for _, c := range s {
		if !strings.ContainsRune("0123456789abcdefABCDEF", c) {
			return false
		}
	}
	return s != ""
}

// Tag is the pinned llama.cpp build, for example "b12686".
func Tag() string { return pinned().tag }

// Sum is the pinned SHA-256 of a release asset.
func Sum(asset string) (string, bool) {
	s, ok := pinned().files[asset]
	return s, ok
}

// Paths are the two programs.
type Paths struct {
	Worker, Server string
}

// Find returns the programs to use: the Windows CUDA copy when it has been
// installed on Windows (EnsureCUDA, only with an NVIDIA card),
// otherwise the copy shipped beside the executable (../Helpers/llama/ in
// the Mac app, llama/ elsewhere). ok is false when neither is there.
func Find(stateDir string) (Paths, bool) {
	exe, err := os.Executable()
	if err != nil {
		return Paths{}, false
	}
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	return find(filepath.Dir(exe), stateDir, goos)
}

func find(exeDir, stateDir, system string) (Paths, bool) {
	ext := ""
	if system == "windows" {
		ext = ".exe"
	}
	in := func(dir string) (Paths, bool) {
		p := Paths{Worker: filepath.Join(dir, workerName+ext), Server: filepath.Join(dir, serverName+ext)}
		for _, f := range []string{p.Worker, p.Server} {
			if st, err := os.Stat(f); err != nil || st.IsDir() {
				return Paths{}, false
			}
		}
		return p, true
	}
	if system == "windows" && stateDir != "" {
		if _, err := os.Stat(filepath.Join(CUDADir(stateDir), ".complete")); err == nil {
			if p, ok := in(CUDADir(stateDir)); ok {
				return p, true
			}
		}
	}
	bundled := filepath.Join(exeDir, "llama")
	if system == "darwin" {
		bundled = filepath.Join(exeDir, "..", "Helpers", "llama")
	}
	return in(filepath.Clean(bundled))
}

// CUDADir is where EnsureCUDA puts the Windows CUDA copy.
func CUDADir(stateDir string) string {
	return filepath.Join(stateDir, "llamacpp", Tag()+"-cuda")
}

// CacheDir is the worker's cache of model parts it has been sent, in a
// folder the app owns rather than the user's ~/.cache.
func CacheDir(stateDir string) string {
	return filepath.Join(stateDir, "llamacpp", "cache")
}

// WorkerArgs is the RPC worker's command line: loopback only, on port, with
// its cache of model parts on (-c), so the next load sends only what the
// worker does not already have. The worker never binds another address.
// The cache's folder is not a flag at this build: WorkerEnv sets it.
func WorkerArgs(port int) []string {
	return []string{"-H", "127.0.0.1", "-p", strconv.Itoa(port), "-c"}
}

// WorkerEnv puts the worker's cache in cacheDir (it uses cacheDir/rpc).
func WorkerEnv(cacheDir string) []string {
	return []string{"LLAMA_CACHE=" + cacheDir}
}

// ServerOpts is how to run llama-server for a combined model.
type ServerOpts struct {
	Model string   // the model file (an Ollama blob)
	Port  int      // loopback port to answer on
	RPC   []string // each helper's address, as host:port (loopback ends of the tunnels)
	// Split is each part's share, this computer's own first and then one
	// per RPC entry in the same order. Left out when it does not have
	// len(RPC)+1 entries.
	Split []float64
	Ctx   int // context size; models.TargetContext if 0
	// NoLocalDevice is set when this computer has no graphics card for
	// llama.cpp: its own share then runs in a worker of its own, listed in
	// RPC, and Split has one entry per RPC address, in RPC order.
	NoLocalDevice bool
}

// errBadAddress is ServerArgs' error for a helper address that is not one
// of this computer's own loopback ports.
var errBadAddress = errors.New("a helper address is not on this computer")

// ServerArgs is llama-server's command line. llama.cpp lists the helpers'
// devices first, in --rpc order, and this computer's own last, so the split
// is reordered to match. Every RPC entry must be 127.0.0.1:<port> (the
// local end of a tunnel); anything else is refused.
func ServerArgs(o ServerOpts) ([]string, error) {
	for _, a := range o.RPC {
		if !loopbackAddr(a) {
			return nil, errBadAddress
		}
	}
	ctx := o.Ctx
	if ctx <= 0 {
		ctx = models.TargetContext
	}
	args := []string{"--host", "127.0.0.1", "--port", strconv.Itoa(o.Port), "-m", o.Model}
	if len(o.RPC) > 0 {
		args = append(args, "--rpc", strings.Join(o.RPC, ","))
		var order []float64
		switch {
		case o.NoLocalDevice && len(o.Split) == len(o.RPC):
			order = o.Split
		case !o.NoLocalDevice && len(o.Split) == len(o.RPC)+1:
			order = append(append([]float64{}, o.Split[1:]...), o.Split[0])
		}
		if order != nil {
			parts := make([]string, len(order))
			for i, v := range order {
				parts[i] = strconv.FormatFloat(v, 'f', -1, 64)
			}
			args = append(args, "--tensor-split", strings.Join(parts, ","))
		}
	}
	// Only same-origin requests and no built-in chat page, so web pages in
	// the person's browser cannot use it. The API key (LLAMA_API_KEY, in
	// the environment: never on the command line) shuts out everything
	// else on this computer.
	return append(args, "-ngl", "999", "--ctx-size", strconv.Itoa(ctx), "--jinja",
		"--cors-origins", "localhost", "--no-webui"), nil
}

// loopbackAddr is true for exactly "127.0.0.1:<port>", port 1 to 65535.
func loopbackAddr(a string) bool {
	port, ok := strings.CutPrefix(a, "127.0.0.1:")
	if !ok || port == "" || len(port) > 5 {
		return false
	}
	n, err := strconv.Atoi(port)
	return err == nil && n >= 1 && n <= 65535 && strconv.Itoa(n) == port
}

// exits holds a channel per started program, closed when it ends.
var exits sync.Map // *exec.Cmd -> chan struct{}

// Start runs bin with args in the background, with its output appended to
// logPath and env added to this process's environment, without a console
// window on Windows. ctx ending stops it.
func Start(ctx context.Context, bin string, args []string, logPath string, env ...string) (*exec.Cmd, error) {
	CapLog(logPath, MaxLogBytes)
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = append(cleanEnv(os.Environ()), env...) // later entries win
	cmd.Dir = filepath.Dir(bin)
	return StartCmd(cmd, logPath)
}

// StartCmd starts cmd as Start does: output appended to logPath, no console
// window on Windows, and Exited closed when it ends.
func StartCmd(cmd *exec.Cmd, logPath string) (*exec.Cmd, error) {
	if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
		return nil, err
	}
	log, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	cmd.Stdout, cmd.Stderr = log, log
	engine.Hide(cmd)
	if err := cmd.Start(); err != nil {
		log.Close()
		return nil, err
	}
	done := make(chan struct{})
	exits.Store(cmd, done)
	go func() {
		cmd.Wait()
		log.Close()
		exits.Delete(cmd)
		close(done)
	}()
	return cmd, nil
}

// cleanEnv drops llama-server's LLAMA_ARG_* settings, so nothing in this
// process's environment can change what the programs bind or reach.
func cleanEnv(env []string) []string {
	out := env[:0:0]
	for _, e := range env {
		if !strings.HasPrefix(strings.ToUpper(e), "LLAMA_ARG_") {
			out = append(out, e)
		}
	}
	return out
}

// Exited is closed when a program from Start has ended (at once for any
// other command).
func Exited(cmd *exec.Cmd) <-chan struct{} {
	if v, ok := exits.Load(cmd); ok {
		return v.(chan struct{})
	}
	c := make(chan struct{})
	close(c)
	return c
}
