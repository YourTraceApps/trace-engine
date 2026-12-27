package jobs

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// MaxPieces is the most pieces one job may have.
	MaxPieces = 10_000
	// failuresToStop is how many computers a piece may fail on before it
	// counts as failed: the second try rules out the computer.
	failuresToStop = 2
	// lossesToStop is how many computers may vanish under a piece.
	lossesToStop = 5
	// keepFinished is how long a finished job's results are kept.
	keepFinished = 24 * time.Hour
	maxErrors    = 20
)

// Variables so tests can shorten them.
var (
	restFor   = 3 * time.Second // after a computer refused or vanished
	pumpEvery = time.Second     // how often computers are looked at again
)

var (
	// ErrBusy means a computer takes no piece now. It costs the piece
	// nothing: it is asked for elsewhere or later.
	ErrBusy = errors.New("jobs: computer not taking work now")
	// ErrNoJob means there is no such job, or it is another app's.
	ErrNoJob = errors.New("jobs: no such job")
	// ErrClosed means a job takes no more pieces.
	ErrClosed = errors.New("jobs: job takes no more pieces")
	// ErrTooMany means a job has MaxPieces already.
	ErrTooMany = errors.New("jobs: too many pieces")
	// ErrNotReady means a piece has no result (yet).
	ErrNotReady = errors.New("jobs: piece has no result")
)

// Worker is a computer that may run pieces now.
type Worker struct {
	ID, Name string
	// Slots is how many pieces it may run at once.
	Slots int
	// Run runs one piece there. A *Failure is the program's own error,
	// ErrBusy a refusal, and anything else means the computer was lost.
	Run func(ctx context.Context, t Task) (Result, error)
}

// Spec is what a job runs.
type Spec struct {
	Name     string
	Owner    string // the app's grant, "" for this computer's own person
	Program  []byte
	Args     []string
	MemoryMB int
	Timeout  time.Duration
}

// State is where a job stands.
type State string

const (
	StateRunning State = "running"
	StateDone    State = "done"
	StateFailed  State = "failed" // finished, with at least one failed piece
	StateStopped State = "stopped"
)

type pieceState int

const (
	queued pieceState = iota
	running
	finished
	failed
)

type piece struct {
	n       int
	name    string
	state   pieceState
	tried   map[string]bool
	lost    int
	message string
	stderr  string
}

type job struct {
	id     string
	spec   Spec
	hash   string
	dir    string
	at     time.Time
	ended  time.Time
	closed bool
	stop   bool
	pieces []*piece
	queue  []*piece
	counts [4]int
	took   time.Duration     // of finished pieces together
	by     map[string]*Place // the computers it has run on, by ID
	ctx    context.Context
	cancel context.CancelFunc
}

// View is a job as people and apps see it.
type View struct {
	ID        string     `json:"id"`
	Owner     string     `json:"owner,omitempty"` // the app's grant, "" for this computer's own person
	Name      string     `json:"name"`
	State     State      `json:"state"`
	Closed    bool       `json:"closed"`
	CreatedAt time.Time  `json:"created_at"`
	EndedAt   *time.Time `json:"ended_at,omitempty"`
	Pieces    int        `json:"pieces"`
	Done      int        `json:"done"`
	Failed    int        `json:"failed"`
	Running   int        `json:"running"`
	// SecondsLeft is an estimate from the pieces finished so far; nil
	// until there is one.
	SecondsLeft *int     `json:"seconds_left,omitempty"`
	Computers   []string `json:"computers,omitempty"`
	// Where is what each of those computers has done and is doing.
	Where  []Place      `json:"where,omitempty"`
	Errors []PieceError `json:"errors,omitempty"`
}

// Place is one computer's part in a job.
type Place struct {
	// ID is the member's, or "" for this computer.
	ID      string `json:"id"`
	Name    string `json:"name"`
	Running int    `json:"running"`
	Done    int    `json:"done"`
}

// PieceError is why a piece failed.
type PieceError struct {
	Piece   int    `json:"piece"`
	Name    string `json:"name,omitempty"`
	Message string `json:"message"`
	Stderr  string `json:"stderr,omitempty"`
}

// Keeper keeps the jobs given to this computer: it hands their pieces out
// to the computers that may run them, and keeps the results until they are
// collected. Jobs do not outlive the gateway.
type Keeper struct {
	dir     string
	workers func() []Worker
	ctx     context.Context
	wake    chan struct{}
	// Kept, when set before the first job, is told of each job as it begins
	// and as it ends.
	Kept func(View)

	mu    sync.Mutex
	jobs  []*job
	busy  map[string]int       // pieces this keeper has on each computer
	rest  map[string]time.Time // computers not to ask until then
	tasks sync.WaitGroup
}

// NewKeeper starts a keeper that works in dir until ctx ends. What an
// earlier run left in dir is removed.
func NewKeeper(ctx context.Context, dir string, workers func() []Worker) (*Keeper, error) {
	if err := os.RemoveAll(dir); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	k := &Keeper{dir: dir, workers: workers, ctx: ctx, wake: make(chan struct{}, 1),
		busy: map[string]int{}, rest: map[string]time.Time{}}
	go k.loop()
	return k, nil
}

func (k *Keeper) loop() {
	t := time.NewTicker(pumpEvery)
	defer t.Stop()
	for {
		select {
		case <-k.ctx.Done():
			return
		case <-k.wake:
		case <-t.C:
			k.clean(time.Now())
		}
		k.pump()
	}
}

func (k *Keeper) nudge() {
	select {
	case k.wake <- struct{}{}:
	default:
	}
}

// Create starts a job with no pieces yet.
func (k *Keeper) Create(s Spec) (string, error) {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	j := &job{id: hex.EncodeToString(b), spec: s, hash: Hash(s.Program), at: time.Now().UTC(), by: map[string]*Place{}}
	j.spec.Program = nil // read from disk for each piece that needs it
	j.dir = filepath.Join(k.dir, j.id)
	if err := os.Mkdir(j.dir, 0o700); err != nil {
		return "", err
	}
	if err := writeWhole(filepath.Join(j.dir, "program"), s.Program); err != nil {
		return "", err
	}
	j.ctx, j.cancel = context.WithCancel(k.ctx)
	k.mu.Lock()
	k.jobs = append(k.jobs, j)
	v := j.view()
	k.mu.Unlock()
	if k.Kept != nil {
		k.Kept(v)
	}
	return j.id, nil
}

// find returns the job, if owner may see it. all sees every job.
func (k *Keeper) find(id, owner string, all bool) (*job, error) {
	for _, j := range k.jobs {
		if j.id == id && (all || j.spec.Owner == owner) {
			return j, nil
		}
	}
	return nil, ErrNoJob
}

// Who is asking about a job: an app by its grant, or the person at this
// computer, who sees every job.
type Who struct {
	Owner string
	All   bool
}

// Add gives a job one more piece and queues it. name is the input's file
// name in /in; "" is a piece with no input.
func (k *Keeper) Add(id string, who Who, name string, input []byte) (int, error) {
	if name != "" && !SafeName(name) {
		return 0, errWire
	}
	k.mu.Lock()
	j, err := k.find(id, who.Owner, who.All)
	switch {
	case err != nil:
	case j.closed || j.stop:
		err = ErrClosed
	case len(j.pieces) >= MaxPieces:
		err = ErrTooMany
	}
	if err != nil {
		k.mu.Unlock()
		return 0, err
	}
	p := &piece{n: len(j.pieces), name: name, tried: map[string]bool{}}
	j.pieces = append(j.pieces, p)
	j.counts[queued]++
	k.mu.Unlock()

	// Written outside the lock, and queued only once it is all there.
	err = writeWhole(j.file(p.n, "in"), input)
	k.mu.Lock()
	defer k.mu.Unlock()
	if err != nil {
		k.set(j, p, failed)
		p.message = "The input could not be saved on this computer."
		return p.n, err
	}
	j.queue = append(j.queue, p)
	k.nudge()
	return p.n, nil
}

func (j *job) file(n int, kind string) string {
	return filepath.Join(j.dir, strconv.Itoa(n)+"."+kind)
}

// Close says no more pieces are coming, so the job can finish.
func (k *Keeper) Close(id string, who Who) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	j, err := k.find(id, who.Owner, who.All)
	if err != nil {
		return err
	}
	j.closed = true
	k.settle(j)
	return nil
}

// Stop ends a job. Pieces running are stopped; results already in stay.
func (k *Keeper) Stop(id string, who Who) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	j, err := k.find(id, who.Owner, who.All)
	if err != nil {
		return err
	}
	if j.ended.IsZero() {
		j.stop, j.closed, j.queue = true, true, nil
		j.ended = time.Now().UTC()
		k.tell(j)
	}
	j.cancel()
	return nil
}

// StopOwner stops every job of an app, for when its access ends.
func (k *Keeper) StopOwner(owner string) {
	k.mu.Lock()
	var ids []string
	for _, j := range k.jobs {
		if j.spec.Owner == owner {
			ids = append(ids, j.id)
		}
	}
	k.mu.Unlock()
	for _, id := range ids {
		_ = k.Stop(id, Who{All: true})
	}
}

// List shows the jobs who may see, newest first.
func (k *Keeper) List(who Who) []View {
	k.mu.Lock()
	defer k.mu.Unlock()
	out := []View{}
	for _, j := range k.jobs {
		if who.All || j.spec.Owner == who.Owner {
			out = append(out, j.view())
		}
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].CreatedAt.After(out[b].CreatedAt) })
	return out
}

// Get shows one job.
func (k *Keeper) Get(id string, who Who) (View, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	j, err := k.find(id, who.Owner, who.All)
	if err != nil {
		return View{}, err
	}
	return j.view(), nil
}

// Result is what piece n left behind.
func (k *Keeper) Result(id string, who Who, n int) (Result, error) {
	k.mu.Lock()
	j, err := k.find(id, who.Owner, who.All)
	if err == nil && (n < 0 || n >= len(j.pieces) || j.pieces[n].state != finished) {
		err = ErrNotReady
	}
	k.mu.Unlock()
	if err != nil {
		return Result{}, err
	}
	f, err := os.Open(j.file(n, "out"))
	if err != nil {
		return Result{}, ErrNotReady
	}
	defer f.Close()
	return ReadResult(f)
}

func (j *job) view() View {
	v := View{ID: j.id, Owner: j.spec.Owner, Name: j.spec.Name, State: StateRunning, Closed: j.closed, CreatedAt: j.at, Pieces: len(j.pieces),
		Done: j.counts[finished], Failed: j.counts[failed], Running: j.counts[running]}
	if !j.ended.IsZero() {
		t := j.ended
		v.EndedAt = &t
		switch {
		case j.stop:
			v.State = StateStopped
		case v.Failed > 0:
			v.State = StateFailed
		default:
			v.State = StateDone
		}
	} else if v.Done > 0 && v.Running > 0 {
		left := v.Pieces - v.Done - v.Failed
		s := int((j.took / time.Duration(v.Done) * time.Duration(left) / time.Duration(v.Running)).Seconds() + 0.5)
		v.SecondsLeft = &s
	}
	for _, p := range j.by {
		v.Where = append(v.Where, *p)
		v.Computers = append(v.Computers, p.Name)
	}
	sort.Strings(v.Computers)
	sort.Slice(v.Where, func(a, b int) bool {
		x, y := v.Where[a], v.Where[b]
		return x.Name < y.Name || x.Name == y.Name && x.ID < y.ID
	})
	for _, p := range j.pieces {
		if p.state == failed && len(v.Errors) < maxErrors {
			v.Errors = append(v.Errors, PieceError{p.n, p.name, p.message, p.stderr})
		}
	}
	return v
}

// set moves p to a state. The caller holds the lock.
func (k *Keeper) set(j *job, p *piece, s pieceState) {
	j.counts[p.state]--
	p.state = s
	j.counts[s]++
	k.settle(j)
}

// settle ends a closed job once every piece has.
func (k *Keeper) settle(j *job) {
	if j.closed && j.ended.IsZero() && j.counts[finished]+j.counts[failed] == len(j.pieces) {
		j.ended = time.Now().UTC()
		j.cancel()
		k.tell(j)
	}
}

// tell passes on a job that has just ended. The caller holds the lock.
func (k *Keeper) tell(j *job) {
	if k.Kept == nil {
		return
	}
	k.tasks.Add(1)
	go func() {
		defer k.tasks.Done()
		k.mu.Lock()
		v := j.view()
		k.mu.Unlock()
		k.Kept(v)
	}()
}

// pump hands queued pieces to computers with room, oldest job first.
func (k *Keeper) pump() {
	k.mu.Lock()
	waiting := false
	for _, j := range k.jobs {
		waiting = waiting || len(j.queue) > 0
	}
	k.mu.Unlock()
	if !waiting {
		return
	}
	ws := k.workers() // may ask around: not under the lock

	k.mu.Lock()
	defer k.mu.Unlock()
	now := time.Now()
	for _, j := range k.jobs {
		if !j.ended.IsZero() {
			continue
		}
		var keep []*piece
		for i, p := range j.queue {
			w, room, hope := k.choose(ws, p, now)
			switch {
			case w != nil:
				k.busy[w.ID]++
				if j.by[w.ID] == nil {
					j.by[w.ID] = &Place{ID: w.ID}
				}
				j.by[w.ID].Name = w.Name
				j.by[w.ID].Running++
				k.set(j, p, running)
				k.tasks.Add(1)
				go k.run(j, p, *w)
			case !hope && len(p.tried) > 0:
				// It failed, and there is no other computer to try.
				k.set(j, p, failed)
			default:
				keep = append(keep, p)
			}
			if w == nil && !room {
				keep = append(keep, j.queue[i+1:]...)
				break
			}
		}
		j.queue = keep
	}
}

// choose picks the least loaded computer for p: of equals the strongest,
// and another computer before the one its owner is sitting at. room is whether any
// computer had a place at all; hope whether one p has not failed on exists.
func (k *Keeper) choose(ws []Worker, p *piece, now time.Time) (best *Worker, room, hope bool) {
	load := 0.0
	for i := range ws {
		w := &ws[i]
		untried := !p.tried[w.ID]
		hope = hope || untried
		if k.busy[w.ID] >= w.Slots || now.Before(k.rest[w.ID]) {
			continue
		}
		room = true
		if l := float64(k.busy[w.ID]) / float64(w.Slots); untried && (best == nil || l < load || l == load && stronger(w, best)) {
			best, load = w, l
		}
	}
	return best, room, hope
}

func stronger(a, b *Worker) bool {
	return a.Slots > b.Slots || a.Slots == b.Slots && b.ID == "" && a.ID != ""
}

// task reads p's task from disk.
func (j *job) task(p *piece) (Task, error) {
	prog, err := os.ReadFile(filepath.Join(j.dir, "program"))
	if err != nil {
		return Task{}, err
	}
	t := Task{Hash: j.hash, Program: prog, MemoryMB: j.spec.MemoryMB, Timeout: j.spec.Timeout}
	args := j.spec.Args
	if p.name != "" {
		b, err := os.ReadFile(j.file(p.n, "in"))
		if err != nil {
			return Task{}, err
		}
		t.Input = []File{{Name: p.name, Data: b}}
		if len(args) == 0 {
			args = []string{"{in}", "{out}"}
		}
	}
	for _, a := range args {
		t.Args = append(t.Args, strings.NewReplacer("{in}", "/in/"+p.name, "{out}", "/out").Replace(a))
	}
	return t, nil
}

func (k *Keeper) run(j *job, p *piece, w Worker) {
	defer k.tasks.Done()
	defer k.nudge()
	var res Result
	t, err := j.task(p)
	if err != nil {
		err = &Failure{Message: "The piece could not be read on this computer."}
	} else if res, err = w.Run(j.ctx, t); err == nil {
		var buf bytes.Buffer
		if err = WriteResult(&buf, res); err == nil {
			err = writeWhole(j.file(p.n, "out"), buf.Bytes())
		}
		if err != nil {
			err = &Failure{Message: "The result could not be saved on this computer."}
		}
	}

	k.mu.Lock()
	defer k.mu.Unlock()
	if k.busy[w.ID]--; k.busy[w.ID] <= 0 {
		delete(k.busy, w.ID)
	}
	j.by[w.ID].Running--
	var f *Failure
	switch {
	case err == nil:
		j.by[w.ID].Done++
		j.took += res.Took
		_ = os.Remove(j.file(p.n, "in"))
		k.set(j, p, finished)
	case j.ctx.Err() != nil:
		// Stopped: the piece simply did not happen.
		k.set(j, p, queued)
	case errors.As(err, &f):
		p.tried[w.ID] = true
		p.message, p.stderr = f.Message, f.Stderr
		if len(p.tried) >= failuresToStop {
			k.set(j, p, failed)
			return
		}
		k.set(j, p, queued)
		j.queue = append([]*piece{p}, j.queue...)
	default:
		k.rest[w.ID] = time.Now().Add(restFor)
		if b := j.by[w.ID]; b.Running == 0 && b.Done == 0 {
			delete(j.by, w.ID) // it took no part after all
		}
		if !errors.Is(err, ErrBusy) {
			if p.lost++; p.lost >= lossesToStop {
				p.message = "The computers running this piece kept going away."
				k.set(j, p, failed)
				return
			}
		}
		k.set(j, p, queued)
		j.queue = append([]*piece{p}, j.queue...)
	}
}

// clean forgets jobs that ended long ago, with their files.
func (k *Keeper) clean(now time.Time) {
	k.mu.Lock()
	var old []*job
	keep := k.jobs[:0:0]
	for _, j := range k.jobs {
		if !j.ended.IsZero() && now.Sub(j.ended) > keepFinished {
			old = append(old, j)
		} else {
			keep = append(keep, j)
		}
	}
	k.jobs = keep
	k.mu.Unlock()
	for _, j := range old {
		_ = os.RemoveAll(j.dir)
	}
}
