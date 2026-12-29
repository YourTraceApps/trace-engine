// Package jobs runs ordinary programs for the pool. A job is one program
// run once per input. Each run (a piece) happens in a box: a WebAssembly
// sandbox with its input in /in, an empty /out for its results, a memory
// limit and a time limit, and nothing else of the computer it runs on: no
// files, no network, no environment.
package jobs

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/experimental"
	"github.com/tetratelabs/wazero/experimental/sysfs"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
	"github.com/tetratelabs/wazero/sys"
)

const (
	DefaultMemoryMB = 1024
	MaxMemoryMB     = 4096
	DefaultTimeout  = 10 * time.Minute
	MaxTimeout      = time.Hour
	// MaxOutput is the most a piece may write to /out, and MaxFiles how
	// many files and folders it may make there.
	MaxOutput = 256 << 20
	MaxFiles  = 10_000
	// maxText caps what is kept of a program's printed output.
	maxText = 64 << 10
	// keepPrograms is how many compiled programs are kept ready.
	keepPrograms = 4
)

// File is one input or result. Names use forward slashes and never leave
// their folder.
type File struct {
	Name string
	Data []byte
}

// Piece is one run of a program.
type Piece struct {
	Program  []byte
	Args     []string // after the program's own name
	Input    []File   // placed in /in
	MemoryMB int
	Timeout  time.Duration
}

// Result is what a piece left behind.
type Result struct {
	Output []File
	Stdout string
	Stderr string
	Took   time.Duration
}

// Failure is a piece that ran and did not succeed: the program's own doing,
// not the computer's. Message is for people to read.
type Failure struct {
	Message string
	Stderr  string
}

func (f *Failure) Error() string { return f.Message }

// Hash names a program by its contents.
func Hash(program []byte) string {
	h := sha256.Sum256(program)
	return hex.EncodeToString(h[:])
}

const (
	notAProgram = "This isn't a program the pool can run. Build it for WebAssembly (WASI)."
	timeLimit   = "Stopped after reaching its time limit of %s."
)

func stoppedMessage(memoryMB int) string {
	return fmt.Sprintf("The program stopped unexpectedly. It may need more than its %d MB of memory.", memoryMB)
}

// Box runs pieces. The zero value is ready to use.
type Box struct {
	// Dir is where helpers keep machine code. It is this Box's own.
	Dir string

	mu    sync.Mutex
	ready []*compiled // newest last
}

// compiled keeps a program's machine code between pieces.
type compiled struct {
	hash  string
	cache wazero.CompilationCache
	refs  int
	gone  bool // dropped from ready: close when refs reaches 0

	// first is held while the program is compiled for the first time, so
	// pieces that start together wait for one compile instead of each
	// doing their own.
	first sync.Mutex
	dir   string // machine code for helpers
	warm  atomic.Bool
}

func (b *Box) take(hash string) *compiled {
	b.mu.Lock()
	defer b.mu.Unlock()
	for i, c := range b.ready {
		if c.hash == hash {
			b.ready = append(append(b.ready[:i:i], b.ready[i+1:]...), c)
			c.refs++
			return c
		}
	}
	c := &compiled{hash: hash, cache: wazero.NewCompilationCache(), refs: 1}
	b.ready = append(b.ready, c)
	if len(b.ready) > keepPrograms {
		old := b.ready[0]
		b.ready = b.ready[1:]
		if old.gone = true; old.refs == 0 {
			old.close()
		}
	}
	return c
}

func (c *compiled) close() {
	_ = c.cache.Close(context.Background())
	if c.dir != "" {
		_ = os.RemoveAll(c.dir)
	}
}

func (b *Box) give(c *compiled) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if c.refs--; c.refs == 0 && c.gone {
		c.close()
	}
}

// compile gives r the program, using half the processors the first time.
func (c *compiled) compile(ctx context.Context, r wazero.Runtime, program []byte) (wazero.CompiledModule, error) {
	if !c.warm.Load() {
		c.first.Lock()
		defer c.first.Unlock()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		ctx = experimental.WithCompilationWorkers(ctx, max(1, runtime.NumCPU()/2))
	}
	m, err := r.CompileModule(ctx, program)
	if err == nil {
		c.warm.Store(true)
	}
	return m, err
}

// Run runs one piece to its end. A *Failure is the program's own error; ctx
// ending returns ctx's error.
func (b *Box) Run(ctx context.Context, p Piece) (Result, error) {
	if p.MemoryMB <= 0 {
		p.MemoryMB = DefaultMemoryMB
	}
	if p.Timeout <= 0 {
		p.Timeout = DefaultTimeout
	}
	p.MemoryMB, p.Timeout = min(p.MemoryMB, MaxMemoryMB), min(p.Timeout, MaxTimeout)

	c := b.take(Hash(p.Program))
	defer b.give(c)
	if Helper != nil {
		if res, err := b.inHelper(ctx, c, p); err != errNoHelper {
			return res, err
		}
	}
	run, cancel := context.WithTimeout(ctx, p.Timeout)
	defer cancel()

	// A runtime of its own for each piece: nothing is shared between two
	// pieces but the compiled code.
	r := wazero.NewRuntimeWithConfig(run, wazero.NewRuntimeConfig().
		WithCompilationCache(c.cache).
		WithMemoryLimitPages(uint32(p.MemoryMB)*16). // 64 KB pages
		WithCloseOnContextDone(true))
	defer r.Close(context.Background())
	if _, err := wasi_snapshot_preview1.Instantiate(run, r); err != nil {
		return Result{}, err
	}
	mod, err := c.compile(run, r, p.Program)
	if err != nil {
		if run.Err() != nil && ctx.Err() != nil {
			return Result{}, ctx.Err()
		}
		return Result{}, &Failure{Message: notAProgram}
	}

	pr := newProcess(p)
	res, err := pr.run(run, r, mod)
	if ctx.Err() != nil {
		return Result{}, ctx.Err()
	}
	if run.Err() != nil {
		return Result{}, &Failure{Message: fmt.Sprintf(timeLimit, p.Timeout), Stderr: pr.stderr.String()}
	}
	return res, err
}

// process is one piece's run of its program.
type process struct {
	p              Piece
	stdout, stderr *tail
}

func newProcess(p Piece) *process { return &process{p: p, stdout: &tail{}, stderr: &tail{}} }

func (pr *process) run(ctx context.Context, r wazero.Runtime, mod wazero.CompiledModule) (Result, error) {
	p := pr.p
	in, out := newMemFS(0, 0), newMemFS(MaxOutput, MaxFiles)
	in.readOnly = true
	for _, f := range p.Input {
		in.put(f.Name, f.Data)
	}
	files := wazero.NewFSConfig()
	files = files.(sysfs.FSConfig).WithSysFSMount(in, "/in")
	files = files.(sysfs.FSConfig).WithSysFSMount(out, "/out")
	cfg := wazero.NewModuleConfig().
		WithName("").
		WithArgs(append([]string{"program"}, p.Args...)...).
		WithFSConfig(files).
		WithStdout(pr.stdout).WithStderr(pr.stderr).
		WithRandSource(rand.Reader).
		WithSysWalltime().WithSysNanotime().
		// The runtime's own sleep would outlast the time limit.
		WithNanosleep(func(ns int64) {
			t := time.NewTimer(time.Duration(ns))
			defer t.Stop()
			select {
			case <-t.C:
			case <-ctx.Done():
			}
		})

	began := time.Now()
	_, err := r.InstantiateModule(ctx, mod, cfg) // runs the program
	res := Result{Stdout: pr.stdout.String(), Stderr: pr.stderr.String(), Took: time.Since(began)}
	if err != nil {
		var exit *sys.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 0 {
			msg := stoppedMessage(p.MemoryMB)
			if exit != nil {
				msg = fmt.Sprintf("The program ended with error %d.", exit.ExitCode())
			}
			if out.over {
				msg = "The program wrote more than a piece may keep."
			}
			return Result{}, &Failure{Message: msg, Stderr: res.Stderr}
		}
	}
	if out.over {
		return Result{}, &Failure{Message: "The program wrote more than a piece may keep.", Stderr: res.Stderr}
	}
	res.Output = out.all()
	return res, nil
}

// tail keeps the last maxText bytes written to it.
type tail struct {
	mu  sync.Mutex
	buf []byte
}

func (t *tail) Write(b []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := len(b)
	if len(b) > maxText {
		b = b[len(b)-maxText:]
	}
	if cut := len(t.buf) + len(b) - maxText; cut > 0 {
		t.buf = append(t.buf[:0], t.buf[cut:]...)
	}
	t.buf = append(t.buf, b...)
	return n, nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.ToValidUTF8(string(t.buf), "?")
}
