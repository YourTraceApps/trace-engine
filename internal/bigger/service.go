package bigger

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"aigate/internal/engine"
	"aigate/internal/llamacpp"
	"aigate/internal/pool"
)

// idleMinutes is how long an unused model stays in memory.
const idleMinutes = 10

// IdleAfter is idleMinutes, for the server's view of what is in memory.
const IdleAfter = idleMinutes * time.Minute

// contextSize is the context a model is given. Its maximum can be a million
// tokens, whose memory would come out of the experts kept in memory.
const contextSize = "64k"

// Timings; tests shorten them.
var (
	pollEvery = time.Second
	// startWithin covers the first start, which downloads the part that
	// runs models.
	startWithin = 30 * time.Minute
	checkWithin = 30 * time.Minute
	callWithin  = 2 * time.Minute
	loadWithin  = 10 * time.Minute
)

// Errors a person may see.
var (
	ErrNotSetUp  = errors.New("Set up bigger models in Trace Engine first.")
	ErrNoModel   = errors.New("That model is not on this computer.")
	ErrBusy      = errors.New("Another bigger model is already downloading.")
	errNotReady  = errors.New("Bigger models could not start. Try again.")
	errNoCheck   = errors.New("This computer could not be checked. Try again.")
	errNoRoom    = errors.New("There is not enough free disk space for this model.")
	errNotLoaded = errors.New("The model could not start. Try again.")
)

// State is what the Models page shows.
type State struct {
	Supported bool `json:"supported"`
	// Ready is true once this computer has been checked.
	Ready   bool    `json:"ready"`
	SetupMB int     `json:"setup_mb"`
	Stage   string  `json:"stage,omitempty"` // "downloading", "checking" while setting up
	Percent float64 `json:"percent"`
	Error   string  `json:"error,omitempty"`
	Models  []Model `json:"models"`
	// Downloading is the model being downloaded, by name.
	Downloading     string  `json:"downloading,omitempty"`
	DownloadPercent float64 `json:"download_percent"`
}

// Service sets up, runs and stops the program for one state folder.
type Service struct {
	StateDir string
	// MemoryGB is this computer's memory; LimitGB is the most of it the
	// owner allows, 0 for no limit.
	MemoryGB func() float64
	LimitGB  func() float64
	// FreeDiskGB is the room where models are kept; nil: not checked.
	FreeDiskGB func() float64
	Log        func(msg string, args ...any)

	startMu sync.Mutex // one start or stop at a time

	mu      sync.Mutex
	st      State
	saved   saved
	loaded  bool // saved has been read
	cmd     *exec.Cmd
	port    int
	engPort int
	home    string  // HOME for the program and its commands
	unlink  func()  // removes home's short name
	limit   float64 // the memory limit last passed on
	job     context.CancelFunc
	closed  bool
}

// saved is kept in bigger/models.json, so the list shows without starting
// anything.
type saved struct {
	Checked bool    `json:"checked"`
	Models  []Model `json:"models"`
}

func (s *Service) logf(msg string, args ...any) {
	if s.Log != nil {
		s.Log(msg, args...)
	}
}

func (s *Service) savedFile() string { return filepath.Join(root(s.StateDir), "models.json") }

func (s *Service) readLocked() {
	if s.loaded {
		return
	}
	s.loaded = true
	if b, err := os.ReadFile(s.savedFile()); err == nil {
		_ = json.Unmarshal(b, &s.saved)
	}
}

func (s *Service) writeLocked() {
	b, _ := json.MarshalIndent(s.saved, "", " ")
	tmp := s.savedFile() + ".tmp"
	if err := os.MkdirAll(root(s.StateDir), 0o700); err == nil {
		if err = os.WriteFile(tmp, b, 0o600); err == nil {
			err = os.Rename(tmp, s.savedFile())
		}
		if err != nil {
			s.logf("bigger models: could not save the list", "err", err)
		}
	}
}

// State never starts anything.
func (s *Service) State() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.readLocked()
	st := s.st
	st.Supported, st.SetupMB = Supported(), setupMB()
	_, have := program(s.StateDir)
	st.Ready = have && s.saved.Checked
	st.Models = append([]Model{}, s.saved.Models...)
	return st
}

// Installed lists the models downloaded here. It never starts anything.
func (s *Service) Installed() []Model {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.readLocked()
	out := []Model{}
	for _, m := range s.saved.Models {
		if m.Installed {
			out = append(out, m)
		}
	}
	return out
}

func (s *Service) find(name string) (Model, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.readLocked()
	for _, m := range s.saved.Models {
		if m.Name == name {
			return m, true
		}
	}
	return Model{}, false
}

// Has reports whether name is downloaded here.
func (s *Service) Has(name string) bool {
	m, ok := s.find(name)
	return ok && m.Installed
}

// begin takes the one job slot (setting up or downloading a model).
func (s *Service) begin(set func(*State)) (context.Context, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.job != nil || s.closed {
		return nil, false
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.job = cancel
	s.st.Error = ""
	set(&s.st)
	return ctx, true
}

func (s *Service) end(ctx context.Context, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.job != nil {
		s.job()
	}
	stopped := ctx.Err() != nil && errors.Is(err, context.Canceled)
	s.job, s.st.Stage, s.st.Percent, s.st.Downloading, s.st.DownloadPercent = nil, "", 0, "", 0
	if err != nil && !stopped {
		s.st.Error = err.Error()
	}
}

// Cancel stops the set-up or download in progress.
func (s *Service) Cancel() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.job != nil {
		s.job()
	}
}

// Check sets this feature up if needed and works out which models suit this
// computer, in the background. It reports false if something is running.
func (s *Service) Check() bool {
	ctx, ok := s.begin(func(st *State) { st.Stage = "downloading" })
	if !ok {
		return false
	}
	go func() { s.end(ctx, s.check(ctx)) }()
	return true
}

func (s *Service) check(ctx context.Context) error {
	err := install(ctx, s.StateDir, func(stage string, done, total int64) {
		s.mu.Lock()
		if total > 0 {
			s.st.Percent = float64(done) / float64(total) * 100
		}
		s.mu.Unlock()
	}, s.logf)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.st.Stage, s.st.Percent = "checking", 0
	s.mu.Unlock()
	if err := s.ensure(ctx); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, checkWithin)
	defer cancel()
	for {
		raw, err := s.call(ctx, "models", "list", "--json")
		if err == nil {
			if l, perr := parseList(raw); perr == nil {
				if l.settled {
					break
				}
				s.mu.Lock()
				s.st.Percent = l.percent
				s.mu.Unlock()
			}
		}
		if err := sleep(ctx, pollEvery); err != nil {
			return plain(err, errNoCheck)
		}
	}
	raw, err := s.call(ctx, "models", "recommend", "--json")
	if err != nil {
		return plain(err, errNoCheck)
	}
	found, err := parseRecommended(raw, s.MemoryGB())
	if err != nil {
		s.logf("bigger models: recommendations", "err", err)
		return errNoCheck
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.readLocked()
	// Downloaded models stay as they are, whatever is suggested now.
	have := map[string]bool{}
	var list []Model
	for _, m := range s.saved.Models {
		if m.Installed {
			list = append(list, m)
			have[m.Name] = true
		}
	}
	for _, m := range found {
		if !have[m.Name] {
			list = append(list, m)
		}
	}
	s.saved = saved{Checked: true, Models: list}
	s.writeLocked()
	return nil
}

// plain is ctx's error when it was cancelled, else words for a person.
func plain(err, words error) error {
	if errors.Is(err, context.Canceled) {
		return err
	}
	return words
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// Download gets a model the check offered, in the background. done runs once
// it is ready to use.
func (s *Service) Download(name string, done func()) error {
	m, ok := s.find(name)
	if !ok {
		return ErrNoModel
	}
	if m.Installed {
		if done != nil {
			done()
		}
		return nil
	}
	if s.FreeDiskGB != nil {
		if free := s.FreeDiskGB(); free > 0 && float64(m.SizeBytes)/1e9*1.05+5 > free {
			return errNoRoom
		}
	}
	ctx, ok := s.begin(func(st *State) { st.Downloading = name })
	if !ok {
		return ErrBusy
	}
	go func() {
		err := s.download(ctx, m)
		if err == nil {
			s.mu.Lock()
			for i := range s.saved.Models {
				if s.saved.Models[i].Name == name {
					s.saved.Models[i].Installed = true
				}
			}
			s.writeLocked()
			s.mu.Unlock()
		}
		s.end(ctx, err)
		if err == nil && done != nil {
			done()
		}
	}()
	return nil
}

func (s *Service) download(ctx context.Context, m Model) error {
	if err := s.ensure(ctx); err != nil {
		return err
	}
	if _, err := s.call(ctx, "models", "pull", m.ID, "--context", contextSize, "--json"); err != nil {
		return plain(err, errStopped)
	}
	missing := 0
	for {
		raw, err := s.call(ctx, "models", "list", "--json")
		if err == nil {
			l, perr := parseList(raw)
			x, there := l.models[m.ID]
			switch {
			case perr != nil:
			case !there:
				// A failed or cancelled download leaves the list.
				if missing++; missing >= 5 {
					return errStopped
				}
			case x.Acquisition.Tag == "Installing":
				missing = 0
				if t := x.Acquisition.Progress.Total; t > 0 {
					s.mu.Lock()
					s.st.DownloadPercent = float64(x.Acquisition.Progress.Completed) / float64(t) * 100
					s.mu.Unlock()
				}
			case x.Acquisition.Tag == "Installed":
				return nil
			case strings.Contains(x.Acquisition.Tag, "Fail"):
				return errStopped
			}
		} else if ctx.Err() == nil && !s.running() {
			return errStopped
		}
		if err := sleep(ctx, pollEvery); err != nil {
			// Cancelled by the person: the partial file goes too.
			c, cancel := context.WithTimeout(context.Background(), callWithin)
			_, _ = s.call(c, "models", "cancel", m.ID, "--json")
			cancel()
			return err
		}
	}
}

// Delete removes a downloaded model from this computer.
func (s *Service) Delete(ctx context.Context, name string) error {
	m, ok := s.find(name)
	if !ok || !m.Installed {
		return ErrNoModel
	}
	if err := s.ensure(ctx); err != nil {
		return err
	}
	_, _ = s.call(ctx, "models", "stop", m.ID, "--json")
	if _, err := s.call(ctx, "models", "rm", m.ID, "--json"); err != nil {
		s.logf("bigger models: could not remove a model", "err", err)
		return errors.New("The model could not be removed. Try again.")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.saved.Models {
		if s.saved.Models[i].Name == name {
			s.saved.Models[i].Installed = false
		}
	}
	s.writeLocked()
	return nil
}

// Endpoint is where a loaded model answers.
type Endpoint struct {
	URL string // chat completions, on loopback
	ID  string // the model's name there
}

// Open makes sure the model is in memory and says where to ask it.
func (s *Service) Open(ctx context.Context, name string) (Endpoint, error) {
	m, ok := s.find(name)
	if !ok || !m.Installed {
		return Endpoint{}, ErrNoModel
	}
	if err := s.ensure(ctx); err != nil {
		return Endpoint{}, err
	}
	s.applyLimit(ctx)
	c, cancel := context.WithTimeout(ctx, loadWithin)
	defer cancel()
	if _, err := s.call(c, "models", "load", m.ID, "--json"); err != nil {
		if ctx.Err() != nil {
			return Endpoint{}, ctx.Err()
		}
		s.logf("bigger models: load", "err", err)
		return Endpoint{}, errNotLoaded
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return Endpoint{URL: "http://127.0.0.1:" + strconv.Itoa(s.port) + "/inference/v1/chat/completions", ID: m.ID}, nil
}

// Unload takes the model out of memory, if the program runs.
func (s *Service) Unload(ctx context.Context) error {
	if !s.running() {
		return nil
	}
	_, err := s.call(ctx, "models", "stop", "--json")
	if err != nil && s.running() {
		// Memory is needed now: stopping the program always frees it.
		s.logf("bigger models: stop", "err", err)
		s.halt()
	}
	return nil
}

func (s *Service) running() bool {
	s.mu.Lock()
	cmd := s.cmd
	s.mu.Unlock()
	if cmd == nil {
		return false
	}
	select {
	case <-llamacpp.Exited(cmd):
		return false
	default:
		return true
	}
}

// ensure starts the program if it is not running and waits until it answers.
func (s *Service) ensure(ctx context.Context) error {
	s.startMu.Lock()
	defer s.startMu.Unlock()
	if s.running() {
		return nil
	}
	bin, ok := program(s.StateDir)
	if !ok {
		return ErrNotSetUp
	}
	// Ours are set at every start; the rest of the file is the program's,
	// with each model's context and exact revision in it.
	confFile := filepath.Join(dataDir(s.StateDir), "config.json")
	conf := map[string]any{}
	if old, err := os.ReadFile(confFile); err == nil && json.Unmarshal(old, &conf) != nil || conf == nil {
		conf = map[string]any{}
	}
	conf["autoDownloadUpdates"] = false
	conf["network"] = map[string]any{"enabled": false}
	conf["modelIdleTimeoutMinutes"] = idleMinutes
	b, _ := json.Marshal(conf)
	if err := os.WriteFile(confFile, b, 0o600); err != nil {
		s.logf("bigger models: settings", "err", err)
		return errNotReady
	}
	s.halt() // clears what a copy that stopped by itself left
	port, eng, err := twoPorts()
	if err != nil {
		return errNotReady
	}
	short, unlink, err := shortHome(s.StateDir)
	if err != nil {
		s.logf("bigger models: short name", "err", err)
		return errNotReady
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		unlink()
		return context.Canceled
	}
	s.home, s.unlink = short, unlink
	s.port, s.engPort, s.limit = port, eng, 0
	s.mu.Unlock()
	// Not tied to ctx: it outlives the question that started it.
	cmd := exec.Command(bin, "serve")
	cmd.Env = s.env()
	cmd.Dir = home(s.StateDir)
	logPath := filepath.Join(root(s.StateDir), "bigger.log")
	llamacpp.CapLog(logPath, llamacpp.MaxLogBytes)
	started, err := llamacpp.StartCmd(cmd, logPath)
	if err != nil {
		s.logf("bigger models: start", "err", err)
		return errNotReady
	}
	_ = os.WriteFile(pidFile(s.StateDir), []byte(strconv.Itoa(started.Process.Pid)), 0o600)
	s.mu.Lock()
	s.cmd = started
	closed := s.closed
	s.mu.Unlock()
	if closed {
		s.halt()
		return context.Canceled
	}
	wait, cancel := context.WithTimeout(ctx, startWithin)
	defer cancel()
	for !s.healthy(wait) {
		if !s.running() {
			s.logf("bigger models: the program stopped as it started")
			return errNotReady
		}
		if err := sleep(wait, pollEvery); err != nil {
			s.halt()
			return plain(err, errNotReady)
		}
	}
	s.applyLimit(ctx)
	return nil
}

// applyLimit passes on the owner's memory limit when it has changed.
func (s *Service) applyLimit(ctx context.Context) {
	if s.LimitGB == nil {
		return
	}
	gb := s.LimitGB()
	s.mu.Lock()
	same := gb == s.limit
	s.mu.Unlock()
	if same || gb <= 0 {
		return
	}
	if _, err := s.call(ctx, "memory", "set", "--ram-max", fmt.Sprintf("%dG", max(1, int(gb))), "--json"); err != nil {
		s.logf("bigger models: memory limit", "err", err)
		return
	}
	s.mu.Lock()
	s.limit = gb
	s.mu.Unlock()
}

func (s *Service) healthy(ctx context.Context) bool {
	s.mu.Lock()
	port := s.port
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1:"+strconv.Itoa(port)+"/health", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

func twoPorts() (int, int, error) {
	a, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, 0, err
	}
	defer a.Close()
	b, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, 0, err
	}
	defer b.Close()
	return a.Addr().(*net.TCPAddr).Port, b.Addr().(*net.TCPAddr).Port, nil
}

// env is this process's environment with the program kept to its own home
// and ports. Nothing that could point it at the person's own copy, an
// account or another server is passed on.
func (s *Service) env() []string {
	var out []string
	for _, e := range os.Environ() {
		k, _, _ := strings.Cut(strings.ToUpper(e), "=")
		if strings.HasPrefix(k, "MAGNITUDE_") || strings.HasPrefix(k, "OTEL_") || strings.HasPrefix(k, "HF_") ||
			strings.HasPrefix(k, "HUGGING") || strings.HasPrefix(k, "XDG_") || k == "HOME" || k == "USERPROFILE" {
			continue
		}
		out = append(out, e)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	h := s.home
	if h == "" {
		h = home(s.StateDir)
	}
	return append(out, "HOME="+h, "USERPROFILE="+h,
		"MAGNITUDE_PORT="+strconv.Itoa(s.port), "MAGNITUDE_ENGINE_PORT="+strconv.Itoa(s.engPort))
}

// call runs one of the program's commands and returns its JSON.
func (s *Service) call(ctx context.Context, args ...string) ([]byte, error) {
	bin, ok := program(s.StateDir)
	if !ok {
		return nil, ErrNotSetUp
	}
	if _, has := ctx.Deadline(); !has {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, callWithin)
		defer cancel()
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = s.env()
	cmd.Dir = home(s.StateDir)
	engine.Hide(cmd)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		var e struct {
			Error struct{ Message, Code string }
		}
		_ = json.Unmarshal(out.Bytes(), &e)
		return nil, fmt.Errorf("%s: %w: %s %s", strings.Join(args[:min(2, len(args))], " "), err, e.Error.Message,
			strings.TrimSpace(errb.String()))
	}
	return out.Bytes(), nil
}

// halt stops the program; its own children stop with it.
func (s *Service) halt() {
	s.mu.Lock()
	cmd, unlink := s.cmd, s.unlink
	s.cmd, s.unlink, s.home = nil, nil, ""
	s.mu.Unlock()
	if unlink != nil {
		defer unlink()
	}
	if cmd == nil {
		return
	}
	_ = cmd.Process.Kill()
	<-llamacpp.Exited(cmd)
	os.Remove(pidFile(s.StateDir))
}

// Stop ends everything, for good.
func (s *Service) Stop() {
	s.mu.Lock()
	s.closed = true
	if s.job != nil {
		s.job()
	}
	s.mu.Unlock()
	s.halt()
}

func pidFile(stateDir string) string { return filepath.Join(root(stateDir), "program.pid") }

// KillStale stops the program an earlier run started and did not stop (it
// crashed), if the process with that number still runs our copy. Call it once
// at start, when this run owns the state folder.
func KillStale(stateDir string) {
	b, err := os.ReadFile(pidFile(stateDir))
	if err != nil {
		return
	}
	defer os.Remove(pidFile(stateDir))
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 0 || pid == os.Getpid() ||
		!llamacpp.RunsAt(pid, []string{filepath.Join(cliDir(stateDir), exeName())}) {
		return
	}
	if p, err := os.FindProcess(pid); err == nil {
		_ = p.Kill()
	}
}

// AllowedGB is the owner's memory cap of pct percent for a computer with
// memoryGB, as for other models.
func AllowedGB(memoryGB float64, pct int) float64 { return pool.AllowedOfGB(memoryGB, pct) }
