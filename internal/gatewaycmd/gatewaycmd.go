// Package gatewaycmd is the gateway's command line: what gatewayd runs, and
// what the Windows and Linux app runs as "traceengine --gateway", so that
// app is a single file.
package gatewaycmd

import (
	"aigate/internal/awake"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"time"

	"aigate/internal/bigger"
	"aigate/internal/brand"
	"aigate/internal/cloud"
	"aigate/internal/engine"
	"aigate/internal/guard"
	"aigate/internal/jobcmd"
	"aigate/internal/jobs"
	"aigate/internal/llamacpp"
	"aigate/internal/models"
	"aigate/internal/pool"
	"aigate/internal/presence"
	"aigate/internal/rules"
	"aigate/internal/runfile"
	"aigate/internal/server"
	"aigate/internal/store"
)

// defaultStateDir is the system's place for app data: Application Support
// on macOS, %AppData% on Windows, ~/.config on Linux.
func defaultStateDir() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, brand.DirName)
}

// testFlagsEnv must be "1" for the testing flags (--memory-gb) to be
// accepted, so a release install never runs with them by accident.
const testFlagsEnv = "TRACE_TEST_FLAGS"

// Run runs the gateway until it is stopped and returns the exit code.
//
// Commands such as "run" and "join" talk to the gateway already running
// (internal/jobcmd).
func Run(args []string, stderr io.Writer) int {
	if len(args) == 1 && args[0] == jobs.HelperArg {
		return jobs.RunHelper(os.Stdin, os.Stdout)
	}
	if len(args) > 0 && jobcmd.Has(args[0]) {
		return jobcmd.Command(args, defaultStateDir(), os.Stdin, os.Stdout, stderr)
	}
	fs := flag.NewFlagSet("gatewayd", flag.ContinueOnError)
	fs.SetOutput(stderr)
	listen := fs.String("listen", "127.0.0.1:47631", "address to listen on (127.0.0.1 only)")
	upstream := fs.String("upstream", "http://127.0.0.1:11434", "the local model server (Ollama)")
	stateDir := fs.String("state-dir", defaultStateDir(), "folder for the gateway's state")
	poolPort := fs.Int("pool-port", 47632, "port for pairing with other computers (opened only while pairing or in a pool)")
	memoryGB := fs.Float64("memory-gb", 0, "for tests, with "+testFlagsEnv+"=1: report at most this much memory, in GB, to the pool")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	fail := func(format string, a ...any) int {
		fmt.Fprintf(stderr, "gatewayd: "+format+"\n", a...)
		return 1
	}

	if err := guard.CheckLoopback(*listen); err != nil {
		return fail("%v", err)
	}
	up, err := url.Parse(*upstream)
	if err != nil || (up.Scheme != "http" && up.Scheme != "https") || up.Host == "" {
		return fail("upstream %q is not a usable http address", *upstream)
	}
	if *memoryGB != 0 && os.Getenv(testFlagsEnv) != "1" {
		return fail("--memory-gb is for tests only; set %s=1 to use it", testFlagsEnv)
	}
	if *memoryGB < 0 || *memoryGB != *memoryGB || *memoryGB > 1<<20 {
		return fail("memory %v GB is not a usable size", *memoryGB)
	}
	if *stateDir == "" {
		return fail("no state folder; pass --state-dir")
	}
	if err := os.MkdirAll(*stateDir, 0o700); err != nil {
		return fail("cannot create state folder: %v", err)
	}
	if err := os.Chmod(*stateDir, 0o700); err != nil {
		return fail("cannot protect state folder: %v", err)
	}

	_, portStr, _ := net.SplitHostPort(*listen)
	port, _ := strconv.Atoi(portStr)
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		// 10048 is Windows' own number for it, which Go does not map.
		if errors.Is(err, syscall.EADDRINUSE) || errors.Is(err, syscall.Errno(10048)) {
			return fail("port %d is already in use; is the gateway already running?", port)
		}
		return fail("cannot listen on %s: %v", *listen, err)
	}
	defer ln.Close()

	st, err := store.Open(filepath.Join(*stateDir, "state.db"))
	if err != nil {
		return fail("%v", err)
	}
	defer st.Close()

	log := slog.New(slog.NewTextHandler(stderr, nil))
	var handler http.Handler // set once this run owns the state folder
	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { handler.ServeHTTP(w, r) }),
		// Only the time to send request headers is limited. Reading the
		// body, waiting for the model and streaming the reply are not: a
		// cold model can take minutes.
		ReadHeaderTimeout: 10 * time.Second,
	}

	if err := runfile.Write(*stateDir, port, brand.Version); err != nil {
		var inUse *runfile.InUseError
		if errors.As(err, &inUse) {
			return fail("%v; stop it first", err)
		}
		return fail("cannot write %s: %v", runfile.FileName, err)
	}
	defer runfile.Remove(*stateDir)

	// The admin secret is written only once this run owns the folder, so a
	// refused second gateway cannot replace the first one's secret.
	secret, err := runfile.WriteSecret(*stateDir)
	if err != nil {
		return fail("cannot write %s: %v", runfile.SecretFile, err)
	}
	defer runfile.RemoveSecret(*stateDir)
	// Trace Engine's own copy of Ollama: start it if it is installed and no
	// other Ollama is answering, and stop it when the gateway stops.
	sup := &engine.Supervisor{StateDir: *stateDir}
	if !answers(up) {
		if err := sup.StartIfInstalled(); err != nil {
			log.Warn("could not start the managed Ollama", "err", err)
		}
	}
	defer sup.Stop()

	// The pool: this computer's identity, and a listener that opens the pool
	// port on the network only while a join window is open or there are
	// members. If any of it fails the gateway runs without pooling.
	var poolNode *pool.Node
	if *poolPort < 1 || *poolPort > 65535 {
		return fail("pool port %d is not a port number", *poolPort)
	}
	if pid, err := pool.LoadOrCreateIdentity(*stateDir); err != nil {
		log.Warn("pooling is off: no computer identity", "err", err)
	} else {
		poolNode = pool.NewNode(pid, st, pool.NewMDNS(pid.ID), *poolPort)
		// Last of the pool's deferred steps: an extension lets go of what
		// it holds.
		defer poolNode.Close()
		pl := pool.NewListener(poolNode, ":"+strconv.Itoa(*poolPort))
		poolNode.OnChange(func() {
			if err := pl.Sync(); err != nil {
				log.Warn("pool port is not open", "port", *poolPort, "err", err)
			}
		})
		defer pl.Close()
		// Runs before pl.Close: stop advertising (mDNS sends its goodbye)
		// while the store and listener are still there.
		defer poolNode.CloseJoin()
		if err := pl.Sync(); err != nil {
			log.Warn("pool port is not open", "port", *poolPort, "err", err)
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()

	// Usage rows older than store.UsageKeep go, at start and once a day.
	go pruneUsage(ctx, st, log)

	// This computer's sharing rules, checked every 2 s against whether
	// someone is using it and whether it runs on battery. The pool node
	// exists on every computer, in a pool or not, so the watcher always
	// runs; while this computer has no members, nothing else can ask it for
	// work, so presence is read every 30 s instead (and once at start).
	var watcher *rules.Watcher
	if poolNode != nil {
		watcher = rules.NewWatcher(st, presence.System(), 2*time.Second)
		watcher.SetQuiet(func() bool {
			ms, err := st.Members()
			return err == nil && len(ms) == 0
		}, 30*time.Second)
		// A computer that sleeps can't help: stay awake while sharing.
		go awake.Run(ctx, func() bool {
			r, ok := watcher.Rules()
			if !ok || !r.Share || !r.StayAwake || watcher.Reading().OnBattery || time.Now().Before(r.PausedUntil) {
				return false
			}
			ms, err := st.Members()
			return err == nil && len(ms) > 0
		})
	}
	// Helpers an earlier run started and left running when it crashed
	// would hold their ports: stop them before any new one starts. Only
	// now, when this run owns the state folder.
	llamacpp.KillStale(*stateDir)
	bigger.KillStale(*stateDir)
	mem := sync.OnceValue(func() float64 {
		gb := float64(models.ThisMac().MemoryGB)
		if *memoryGB > 0 && *memoryGB < gb {
			gb = *memoryGB
		}
		return gb
	})
	big := &bigger.Service{StateDir: *stateDir, MemoryGB: mem, Log: log.Warn,
		FreeDiskGB: func() float64 { return models.FreeDiskGB(*stateDir) },
		LimitGB: func() float64 {
			pct := 75
			if watcher != nil {
				if r, ok := watcher.Rules(); ok {
					pct = r.MaxMemoryPct
				}
			}
			return pool.AllowedOfGB(mem(), pct)
		}}
	defer big.Stop()
	// Running a model that fits no single computer on several together:
	// only with the programs found. They stop when ctx ends.
	var combine *server.CombineOptions
	// They must also run here: checked once, at start, and the reason
	// logged when they do not (never shown to people).
	if p, ok := llamacpp.Find(*stateDir); ok {
		if err := llamacpp.Usable(p); err != nil {
			log.Warn("combining programs found but do not run here", "server", p.Server, "worker", p.Worker, "err", err.Error())
		} else {
			log.Info("combining programs found", "build", llamacpp.Tag(), "server", p.Server, "worker", p.Worker)
			combine = &server.CombineOptions{Runner: server.NewLlamaRunner(ctx, p, *stateDir), StateDir: *stateDir}
		}
	}
	// Background: the pool's model in use is downloaded in the background
	// while ctx lasts, when this computer can fit it and its rules allow.
	handler = server.New(server.Config{Port: port, Upstream: up, Store: st, Log: log, AdminSecret: secret,
		Engine: sup, Pool: poolNode, Rules: watcher, Background: ctx, Combine: combine, MemoryGB: *memoryGB, StateDir: *stateDir, Cloud: cloud.New(*stateDir), Bigger: big,
		CanCombine: func() bool {
			if watcher == nil {
				return false
			}
			if r, ok := watcher.Rules(); !ok || !r.Combine {
				return false
			}
			p, ok := llamacpp.Find(*stateDir)
			return ok && combine != nil && llamacpp.Usable(p) == nil
		}})

	errCh := make(chan error, 1)
	go func() { errCh <- srv.Serve(ln) }()
	if poolNode != nil {
		// Status to the other members every few seconds, with the status
		// source server.New set. They stop when ctx ends or the pool
		// listener closes (deferred above), before the store closes.
		poolNode.StartHeartbeats(ctx)
		// A change in the verdict (the person sat down, unplugged, ...)
		// goes out in a heartbeat at once rather than at the next tick.
		go watcher.Run(ctx, poolNode.Nudge)
	}
	log.Info("gateway started", "listen", *listen, "upstream", up.String(), "version", brand.Version)

	select {
	case err := <-errCh:
		if !errors.Is(err, http.ErrServerClosed) {
			return fail("server stopped: %v", err)
		}
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			srv.Close() // streams still open after the grace period are cut
		}
		log.Info("gateway stopped")
	}
	return 0
}

// answers reports whether something answers Ollama's version route at up.
func answers(up *url.URL) bool {
	c := &http.Client{Timeout: time.Second}
	resp, err := c.Get(up.JoinPath("/api/version").String())
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

// pruneUsage deletes usage rows older than store.UsageKeep now, then once
// a day until ctx ends.
func pruneUsage(ctx context.Context, st *store.Store, log *slog.Logger) {
	prune := func() {
		if err := st.PruneUsage(time.Now().Add(-store.UsageKeep)); err != nil {
			log.Warn("could not prune old usage", "err", err)
		}
	}
	prune()
	t := time.NewTicker(24 * time.Hour)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			prune()
		}
	}
}
