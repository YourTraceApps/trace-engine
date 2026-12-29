package jobs

import (
	"context"
	"encoding/gob"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/experimental"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
)

// A piece runs in a helper: this same program, started again for that piece
// alone. Stopping a piece is then ending a process. Inside one process the
// sandbox can only be stopped by asking, at every turn of every loop,
// whether it should go on, which made programs about ten times slower.

// HelperArg starts the program as a helper.
const HelperArg = "--job-piece"

// Helper is the command that starts a helper. The program's main sets it.
// Without it, as in tests, pieces run in this process with the slow check.
var Helper []string

// UseHelper sets Helper to this program, with before ahead of HelperArg.
func UseHelper(before ...string) {
	if exe, err := os.Executable(); err == nil {
		Helper = append(append([]string{exe}, before...), HelperArg)
	}
}

// helperSpare is how long after a piece's own time limit its helper is
// ended, if it has not stopped the piece itself.
const helperSpare = 10 * time.Second

type helperAsk struct {
	Piece   Piece
	Cache   string // the folder for machine code
	Workers int    // compile with this many; 0 is one
	Ready   bool   // only compile
}

type helperAnswer struct {
	Result  Result
	Failure *Failure
}

var errNoHelper = errors.New("no helper")

// ask runs one helper to its end.
func ask(ctx context.Context, a helperAsk) (Result, error) {
	run, cancel := context.WithTimeout(ctx, a.Piece.Timeout+helperSpare)
	defer cancel()
	cmd := exec.CommandContext(run, Helper[0], Helper[1:]...)
	noWindow(cmd)
	in, err := cmd.StdinPipe()
	if err != nil {
		return Result{}, errNoHelper
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return Result{}, errNoHelper
	}
	if err := cmd.Start(); err != nil {
		return Result{}, errNoHelper
	}
	// Its input stays open until it has answered: a helper whose input
	// closes knows this program is gone, and ends.
	var ans helperAnswer
	err = gob.NewEncoder(in).Encode(a)
	if err == nil {
		err = gob.NewDecoder(out).Decode(&ans)
	}
	cancel()
	_ = in.Close()
	_ = cmd.Wait()
	switch {
	case ctx.Err() != nil:
		return Result{}, ctx.Err()
	case err != nil:
		return Result{}, &Failure{Message: stoppedMessage(a.Piece.MemoryMB)}
	case ans.Failure != nil:
		return Result{}, ans.Failure
	}
	return ans.Result, nil
}

// inHelper runs a piece in a helper, compiling its program first if this is
// the first time it is seen.
func (b *Box) inHelper(ctx context.Context, c *compiled, p Piece) (Result, error) {
	c.first.Lock()
	if !c.warm.Load() {
		if c.dir == "" {
			if b.Dir == "" {
				c.first.Unlock()
				return Result{}, errNoHelper
			}
			c.dir = filepath.Join(b.Dir, c.hash)
			if os.RemoveAll(c.dir) != nil || os.MkdirAll(c.dir, 0o700) != nil {
				c.dir = ""
				c.first.Unlock()
				return Result{}, errNoHelper
			}
		}
		only := Piece{Program: p.Program, MemoryMB: p.MemoryMB, Timeout: p.Timeout}
		if _, err := ask(ctx, helperAsk{Piece: only, Cache: c.dir, Workers: max(1, runtime.NumCPU()/2), Ready: true}); err != nil {
			c.first.Unlock()
			return Result{}, err
		}
		c.warm.Store(true)
	}
	c.first.Unlock()
	return ask(ctx, helperAsk{Piece: p, Cache: c.dir})
}

// RunHelper is a helper's whole life: one piece in, one answer out.
func RunHelper(in io.Reader, out io.Writer) int {
	var a helperAsk
	if gob.NewDecoder(in).Decode(&a) != nil {
		return 1
	}
	go func() {
		_, _ = io.Copy(io.Discard, in)
		os.Exit(1) // the program that asked is gone
	}()
	res, err := a.run()
	ans := helperAnswer{Result: res}
	if err != nil && !errors.As(err, &ans.Failure) {
		return 1
	}
	if gob.NewEncoder(out).Encode(ans) != nil {
		return 1
	}
	return 0
}

func (a helperAsk) run() (Result, error) {
	ctx := context.Background()
	cache, err := wazero.NewCompilationCacheWithDir(a.Cache)
	if err != nil {
		return Result{}, err
	}
	r := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfig().
		WithCompilationCache(cache).
		WithMemoryLimitPages(uint32(a.Piece.MemoryMB)*16))
	if _, err := wasi_snapshot_preview1.Instantiate(ctx, r); err != nil {
		return Result{}, err
	}
	mod, err := r.CompileModule(experimental.WithCompilationWorkers(ctx, max(1, a.Workers)), a.Piece.Program)
	if err != nil {
		return Result{}, &Failure{Message: notAProgram}
	}
	if a.Ready {
		return Result{}, nil
	}
	pr := newProcess(a.Piece)
	type end struct {
		res Result
		err error
	}
	done := make(chan end, 1)
	go func() {
		res, err := pr.run(ctx, r, mod)
		done <- end{res, err}
	}()
	limit := time.NewTimer(a.Piece.Timeout)
	defer limit.Stop()
	select {
	case e := <-done:
		return e.res, e.err
	case <-limit.C: // the piece ends with this process
		return Result{}, &Failure{Message: fmt.Sprintf(timeLimit, a.Piece.Timeout), Stderr: pr.stderr.String()}
	}
}
