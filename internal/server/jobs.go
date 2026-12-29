package server

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"time"

	"aigate/internal/apierr"
	"aigate/internal/auth"
	"aigate/internal/jobs"
	"aigate/internal/store"
)

const (
	// jobsKey is this computer's own switch: run jobs for the others.
	// Connecting two computers turns it on, unless its owner has chosen.
	jobsKey = "jobs.run"
	// maxJobSlots bounds how many pieces one computer runs at once.
	maxJobSlots = 16
	// jobWatchEvery is how often a running piece checks that this computer
	// still shares, and that the computer running one is still there.
	jobWatchEvery = time.Second
	// maxJobRequest caps the description of a job.
	maxJobRequest = 256 << 10
)

func appMayRunJobs(cfg Config, grantID string) bool {
	v, _ := cfg.Store.Setting("jobs_policy:" + grantID)
	return v == policyAllow
}

func setAppMayRunJobs(cfg Config, grantID string, may bool) error {
	v := policyBlock
	if may {
		v = policyAllow
	}
	return cfg.Store.SetSetting("jobs_policy:"+grantID, v)
}

// jobHost is this computer's side of jobs: it runs pieces, for its own jobs
// and the other members', and keeps the jobs given to it.
type jobHost struct {
	cfg    Config
	rt     *router
	box    jobs.Box
	keeper *jobs.Keeper
	sent   jobs.Programs // programs given here for jobs
	got    jobs.Programs // programs other members sent

	mu     sync.Mutex
	pieces int // running here now
	memory int // MB they may use together
}

// newJobHost returns nil when the gateway has no state folder or does not
// run in the background, as in tests of other things.
func newJobHost(cfg Config, rt *router) *jobHost {
	if cfg.StateDir == "" || cfg.Background == nil {
		return nil
	}
	dir := filepath.Join(cfg.StateDir, "jobs")
	h := &jobHost{cfg: cfg, rt: rt}
	h.box.Dir = filepath.Join(cfg.StateDir, "job-code")
	_ = os.RemoveAll(h.box.Dir) // left by the run before
	k, err := jobs.NewKeeper(cfg.Background, dir, h.workers)
	if err != nil {
		rt.log("jobs are off: the folder for them cannot be made", "err", err)
		return nil
	}
	k.Kept = h.keepJob
	h.keeper = k
	h.sent.Dir, h.got.Dir = filepath.Join(dir, "programs"), filepath.Join(dir, "received")
	return h
}

// on is the owner's switch.
func (h *jobHost) on() bool {
	v, err := h.cfg.Store.Setting(jobsKey)
	return err == nil && v == "true"
}

func (h *jobHost) turn(on bool) error {
	return h.cfg.Store.SetSetting(jobsKey, strconv.FormatBool(on))
}

// turnOnFirst turns the switch on when computers connect, unless the owner
// has already chosen. Both people have just agreed to share work, and the
// window they agreed in says so.
func (h *jobHost) turnOnFirst() {
	if h == nil || extension.RefuseRules != nil {
		return
	}
	if v, err := h.cfg.Store.Setting(jobsKey); err == nil && v == "" {
		_ = h.turn(true)
	}
}

// slots is how many pieces this computer runs at once: half its processors,
// so its owner keeps the other half, and no more than the memory allowed
// holds at the usual limit per piece.
func (h *jobHost) slots(allowedGB float64) int {
	return max(1, min(runtime.NumCPU()/2, int(allowedGB*1024)/jobs.DefaultMemoryMB, maxJobSlots))
}

// reserve takes a place for a piece, or returns nil: questions come first,
// so none while one is being answered here.
func (h *jobHost) reserve(ctx context.Context, memoryMB int) func() {
	if memoryMB <= 0 {
		memoryMB = jobs.DefaultMemoryMB
	}
	if h.rt.busy.Load() > 0 {
		return nil
	}
	allowed := h.rt.status(ctx).AllowedGB
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.pieces >= h.slots(allowed) || h.memory+memoryMB > int(allowed*1024) {
		return nil
	}
	h.pieces++
	h.memory += memoryMB
	return func() {
		h.mu.Lock()
		h.pieces--
		h.memory -= memoryMB
		h.mu.Unlock()
	}
}

func piece(t jobs.Task) jobs.Piece {
	return jobs.Piece{Program: t.Program, Args: t.Args, Input: t.Input, MemoryMB: t.MemoryMB, Timeout: t.Timeout}
}

// workers lists the computers that may run pieces now: this one, for its
// own jobs whatever the switch says, and the awake members whose owners
// turned jobs on.
func (h *jobHost) workers() []jobs.Worker {
	self := h.rt.status(context.Background())
	_, name := h.cfg.Pool.Self()
	out := []jobs.Worker{{ID: "", Name: name, Slots: h.slots(self.AllowedGB),
		Run: func(ctx context.Context, t jobs.Task) (jobs.Result, error) {
			free := h.reserve(ctx, t.MemoryMB)
			if free == nil {
				return jobs.Result{}, jobs.ErrBusy
			}
			defer free()
			return h.box.Run(ctx, piece(t))
		}}}
	if h.cfg.Pool.Paused() {
		return out
	}
	for _, ms := range h.cfg.Pool.Live() {
		if awake(ms) && ms.Status.Jobs {
			out = append(out, jobs.Worker{ID: ms.Member.ID, Name: ms.Member.Name,
				Slots: max(1, min(ms.Status.JobSlots, maxJobSlots)),
				Run: func(ctx context.Context, t jobs.Task) (jobs.Result, error) {
					return h.sendTo(ctx, ms.Member, t)
				}})
		}
	}
	return out
}

var errMemberGone = errors.New("the computer went away")

// sendTo runs a piece on member m: first without the program, which it may
// have from the piece before, then with it.
func (h *jobHost) sendTo(ctx context.Context, m store.Member, t jobs.Task) (jobs.Result, error) {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	// A computer that sleeps leaves the connection open but silent. Its
	// heartbeats stop, and that ends the wait.
	go h.watch(ctx, func() bool {
		for _, ms := range h.cfg.Pool.Live() {
			if ms.Member.ID == m.ID {
				return !ms.Away
			}
		}
		return false
	}, func() { cancel(errMemberGone) })

	program := t.Program
	t.Program = nil
	for {
		var body bytes.Buffer
		if err := jobs.WriteTask(&body, t); err != nil {
			return jobs.Result{}, err
		}
		resp, err := h.cfg.Pool.SendJob(ctx, m, body.Bytes())
		if err != nil {
			return jobs.Result{}, err
		}
		if resp.StatusCode == http.StatusConflict && t.Program == nil {
			resp.Body.Close()
			t.Program = program
			continue
		}
		defer resp.Body.Close()
		switch resp.StatusCode {
		case http.StatusOK:
			return jobs.ReadResult(resp.Body)
		case http.StatusUnprocessableEntity:
			var f jobs.Failure
			if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&f); err != nil {
				return jobs.Result{}, err
			}
			return jobs.Result{}, &f
		case http.StatusServiceUnavailable:
			return jobs.Result{}, jobs.ErrBusy
		}
		return jobs.Result{}, fmt.Errorf("job piece: status %d", resp.StatusCode)
	}
}

// watch calls stop, once, when ok turns false before ctx ends.
func (h *jobHost) watch(ctx context.Context, ok func() bool, stop func()) {
	t := time.NewTicker(jobWatchEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if !ok() {
				stop()
				return
			}
		}
	}
}

// shares is whether this computer still takes jobs from the others.
func (h *jobHost) shares() bool {
	if !h.on() || h.cfg.Pool.Paused() {
		return false
	}
	if h.cfg.Rules == nil {
		return true
	}
	ok, _ := h.cfg.Rules.Now()
	return ok
}

// ServeHTTP runs one piece for another member. The pool node has checked
// the member and this computer's rules.
func (h *jobHost) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	busy := func() { writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "not_sharing"}) }
	if !h.shares() {
		busy()
		return
	}
	// A place is taken before the body is read, so members cannot fill
	// this computer's memory with pieces waiting for one.
	free := h.reserve(r.Context(), 0)
	if free == nil {
		busy()
		return
	}
	defer func() { free() }()
	t, err := jobs.ReadTask(io.LimitReader(r.Body, jobs.MaxTask))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_task"})
		return
	}
	// The listener's read deadline would otherwise end a long piece.
	_ = http.NewResponseController(w).SetReadDeadline(time.Time{})
	if t.MemoryMB > jobs.DefaultMemoryMB {
		free()
		if free = h.reserve(r.Context(), t.MemoryMB); free == nil {
			free = func() {}
			busy()
			return
		}
	}
	if t.Program == nil {
		if t.Program, err = h.got.Get(t.Hash); err != nil {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "need_program"})
			return
		}
	} else if _, err := h.got.Put(t.Program); err != nil {
		h.rt.log("jobs: a program could not be kept", "err", err)
	}

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	go h.watch(ctx, h.shares, cancel)
	res, err := h.box.Run(ctx, piece(t))
	var f *jobs.Failure
	switch {
	case err == nil:
		w.Header().Set("Content-Type", "application/octet-stream")
		_ = jobs.WriteResult(w, res)
	case errors.As(err, &f):
		writeJSON(w, http.StatusUnprocessableEntity, f)
	default:
		busy() // stopped by the owner's rules, or the asker left
	}
}

// app answers an approved app's job requests, if its owner lets it run
// jobs.
func (h *jobHost) app(w http.ResponseWriter, r *http.Request) {
	g, ok := auth.GrantFrom(r.Context())
	if !ok || !appMayRunJobs(h.cfg, g.ID) {
		apierr.Write(w, http.StatusForbidden, "permission_error", "jobs_not_allowed",
			"This app isn't allowed to run jobs. Change that in Trace Engine › Settings › Apps.")
		return
	}
	h.routes(jobs.Who{Owner: g.ID}).ServeHTTP(w, r)
}

func jobError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, jobs.ErrNoJob):
		apierr.Write(w, http.StatusNotFound, "not_found", "no_such_job", "There is no such job.")
	case errors.Is(err, jobs.ErrNotReady):
		apierr.Write(w, http.StatusNotFound, "not_found", "no_result", "This piece has no result yet.")
	case errors.Is(err, jobs.ErrClosed):
		apierr.Write(w, http.StatusConflict, "invalid_request_error", "job_closed", "This job takes no more pieces.")
	case errors.Is(err, jobs.ErrTooMany):
		apierr.Write(w, http.StatusConflict, "invalid_request_error", "too_many_pieces",
			fmt.Sprintf("A job can have at most %d pieces.", jobs.MaxPieces))
	default:
		apierr.Write(w, http.StatusInternalServerError, "server_error", "job_failed", "Trace Engine couldn't do that. Try again.")
	}
}

// routes are the job routes as who sees them. Their shapes are described in
// docs/jobs.md.
func (h *jobHost) routes(who jobs.Who) http.Handler {
	mux := http.NewServeMux()
	bad := func(w http.ResponseWriter, msg string) {
		apierr.Write(w, http.StatusBadRequest, "invalid_request_error", "bad_request", msg)
	}
	// An app is not told which computers did its work.
	shown := func(v jobs.View) jobs.View {
		if !who.All {
			v.Owner, v.Computers, v.Where = "", nil, nil
		}
		return v
	}
	mux.HandleFunc("POST /v1/jobs/programs", func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		if err != nil || len(b) == 0 {
			bad(w, "Send the program as the request body.")
			return
		}
		id, err := h.sent.Put(b)
		if err != nil {
			jobError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"id": id})
	})
	mux.HandleFunc("POST /v1/jobs", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Program        string   `json:"program"`
			Name           string   `json:"name"`
			Args           []string `json:"args"`
			MemoryMB       int      `json:"memory_mb"`
			TimeoutSeconds int      `json:"timeout_seconds"`
		}
		if json.NewDecoder(io.LimitReader(r.Body, maxJobRequest)).Decode(&in) != nil {
			bad(w, "Describe the job as JSON.")
			return
		}
		maxSeconds := int(jobs.MaxTimeout / time.Second)
		if in.MemoryMB < 0 || in.MemoryMB > jobs.MaxMemoryMB || in.TimeoutSeconds < 0 || in.TimeoutSeconds > maxSeconds || len(in.Name) > 200 {
			bad(w, fmt.Sprintf("A piece can use up to %d MB of memory and %d seconds.", jobs.MaxMemoryMB, maxSeconds))
			return
		}
		prog, args, ready := jobs.Ready(in.Program)
		in.Args = append(args, in.Args...)
		var err error
		if !ready {
			prog, err = h.sent.Get(in.Program)
		}
		if err != nil {
			apierr.Write(w, http.StatusNotFound, "not_found", "no_such_program", "Send the program first, then use the id it is given.")
			return
		}
		id, err := h.keeper.Create(jobs.Spec{Name: in.Name, Owner: who.Owner, Program: prog, Args: in.Args,
			MemoryMB: in.MemoryMB, Timeout: time.Duration(in.TimeoutSeconds) * time.Second})
		if err != nil {
			jobError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"id": id})
	})
	mux.HandleFunc("GET /v1/jobs", func(w http.ResponseWriter, r *http.Request) {
		list := h.keeper.List(who)
		for i := range list {
			list[i] = shown(list[i])
		}
		writeJSON(w, http.StatusOK, list)
	})
	mux.HandleFunc("GET /v1/jobs/{id}", func(w http.ResponseWriter, r *http.Request) {
		v, err := h.keeper.Get(r.PathValue("id"), who)
		if err != nil {
			jobError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, shown(v))
	})
	mux.HandleFunc("POST /v1/jobs/{id}/pieces", func(w http.ResponseWriter, r *http.Request) {
		name := r.URL.Query().Get("name")
		if name != "" && !jobs.SafeName(name) {
			bad(w, "That input name can't be used. Use a plain file name.")
			return
		}
		b, err := io.ReadAll(r.Body)
		if err != nil {
			bad(w, "The input didn't arrive whole.")
			return
		}
		n, err := h.keeper.Add(r.PathValue("id"), who, name, b)
		if err != nil {
			jobError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]int{"piece": n})
	})
	act := func(do func(string, jobs.Who) error) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if err := do(r.PathValue("id"), who); err != nil {
				jobError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		}
	}
	mux.HandleFunc("POST /v1/jobs/{id}/close", act(h.keeper.Close))
	mux.HandleFunc("DELETE /v1/jobs/{id}", act(h.keeper.Stop))
	mux.HandleFunc("GET /v1/jobs/{id}/pieces/{n}", func(w http.ResponseWriter, r *http.Request) {
		n, err := strconv.Atoi(r.PathValue("n"))
		if err != nil {
			bad(w, "Name the piece by its number.")
			return
		}
		res, err := h.keeper.Result(r.PathValue("id"), who, n)
		if err != nil {
			jobError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"stdout": res.Stdout, "stderr": res.Stderr,
			"took_ms": res.Took.Milliseconds(), "files": fileNames(res.Output)})
	})
	mux.HandleFunc("GET /v1/jobs/{id}/pieces/{n}/files", func(w http.ResponseWriter, r *http.Request) {
		n, err := strconv.Atoi(r.PathValue("n"))
		if err != nil {
			bad(w, "Name the piece by its number.")
			return
		}
		res, err := h.keeper.Result(r.PathValue("id"), who, n)
		if err != nil {
			jobError(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/x-tar")
		tw := tar.NewWriter(w)
		for _, f := range res.Output {
			if tw.WriteHeader(&tar.Header{Name: f.Name, Mode: 0o644, Size: int64(len(f.Data)), ModTime: time.Now()}) != nil {
				return
			}
			if _, err := tw.Write(f.Data); err != nil {
				return
			}
		}
		_ = tw.Close()
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { notFound(w) })
	return mux
}

func fileNames(files []jobs.File) []string {
	out := []string{}
	for _, f := range files {
		out = append(out, f.Name)
	}
	return out
}
