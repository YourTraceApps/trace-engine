// Package models knows the state of Ollama, which models an app may use, and
// makes sure a model has enough context before any request reaches it.
package models

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"aigate/internal/ollama"
)

// MinVersion is the oldest Ollama the gateway works with. Older versions
// cannot pull current models.
const MinVersion = "0.40.0"

// TargetContext is the context a model must have before the gateway sends
// it a request. One app's tool list alone can be about 5,500 tokens.
const TargetContext = 16384

// CodingContext is the context for coding tools such as Claude Code and
// Codex: their instructions and tool list alone run past 20,000 tokens.
const CodingContext = 65536

const (
	stateTTL = 3 * time.Second
	listTTL  = 5 * time.Second
)

// derivedMark is in the tag of every model the gateway makes.
const derivedMark = "-te-ctx"

// Problem is an error an app should see, in the OpenAI error shape.
type Problem struct {
	Status  int
	Type    string
	Code    string
	Message string
}

func (p *Problem) Error() string { return p.Message }

func notRunning() *Problem {
	return &Problem{503, "upstream_unavailable", "ollama_not_running",
		"The AI engine is not running. Turn Trace Engine off and on again, or choose Set Up in its settings, then try again."}
}

func notInstalled() *Problem {
	return &Problem{503, "upstream_unavailable", "ollama_not_installed",
		"The AI engine is not set up yet. Open Trace Engine and choose Set Up, then try again."}
}

func tooOld(v string) *Problem {
	return &Problem{503, "upstream_unavailable", "ollama_too_old",
		fmt.Sprintf("Ollama %s is too old. Update it to %s or later.", v, strings.TrimSuffix(MinVersion, ".0"))}
}

// Manager answers the gateway's questions about Ollama.
type Manager struct {
	c *ollama.Client
	// Installed reports whether Ollama is on this Mac, for the message
	// when it does not answer.
	Installed func() bool
	// Target is the context to ensure; TargetContext unless a test changes it.
	Target int
	// Memory is what models run in here. Nil: Target is all Automatic gives.
	Memory func() Memory
	// Chosen is the room the person chose for a model, 0 for Automatic.
	Chosen func(model string) int
	now    func() time.Time

	mu      sync.Mutex
	stateAt time.Time
	state   error
	listAt  time.Time
	list    []ollama.Model
	checked map[string]string
	got     map[string]int            // the room a checked model really has
	shown   map[string]ollama.Details // by model name
	was     map[string]ollama.Details // shown before the last Forget, for when Ollama can't say
	gen     int                       // counts Forgets
	locks   map[string]*sync.Mutex
}

// New returns a manager for the Ollama behind c.
func New(c *ollama.Client) *Manager {
	return &Manager{
		c: c, Installed: OllamaOnDisk, Target: TargetContext, now: time.Now,
		checked: map[string]string{}, got: map[string]int{}, shown: map[string]ollama.Details{}, was: map[string]ollama.Details{}, locks: map[string]*sync.Mutex{},
	}
}

// OllamaOnDisk looks for the Ollama app or command in the usual places on
// macOS, Windows and Linux.
func OllamaOnDisk() bool {
	home, _ := os.UserHomeDir()
	for _, p := range []string{
		"/Applications/Ollama.app",
		filepath.Join(home, "Applications", "Ollama.app"),
		"/opt/homebrew/bin/ollama",
		"/usr/local/bin/ollama",
		"/usr/bin/ollama",
		filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", "Ollama", "ollama.exe"),
	} {
		if _, err := os.Stat(p); err == nil {
			return true
		}
	}
	_, err := exec.LookPath("ollama")
	return err == nil
}

// Check returns nil if Ollama is running and new enough, or a Problem that
// says what to do. The answer is kept for a few seconds.
func (m *Manager) Check(ctx context.Context) error {
	m.mu.Lock()
	if !m.stateAt.IsZero() && m.now().Sub(m.stateAt) < stateTTL {
		err := m.state
		m.mu.Unlock()
		return err
	}
	m.mu.Unlock()

	err := m.probe(ctx)
	// Every app shares the kept answer. A failure is not kept when the caller
	// went away or ran out of time: that says nothing about Ollama.
	if err == nil || ctx.Err() == nil {
		m.mu.Lock()
		m.state, m.stateAt = err, m.now()
		m.mu.Unlock()
	}
	return err
}

// Client is the Ollama client the manager uses.
func (m *Manager) Client() *ollama.Client { return m.c }

// Forget drops what is remembered about the models, after one is downloaded
// or deleted: a copy it remembers may be gone.
func (m *Manager) Forget() {
	m.mu.Lock()
	m.gen++
	m.listAt = time.Time{}
	m.checked, m.got = map[string]string{}, map[string]int{}
	maps.Copy(m.was, m.shown)
	m.shown = map[string]ollama.Details{}
	m.mu.Unlock()
}

// Recheck forgets the cached state, so the next Check asks Ollama again.
func (m *Manager) Recheck() {
	m.mu.Lock()
	m.stateAt = time.Time{}
	m.mu.Unlock()
}

func (m *Manager) probe(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, ollama.DefaultTimeout)
	defer cancel()
	v, err := m.c.Version(ctx)
	if err != nil {
		if m.Installed != nil && !m.Installed() {
			return notInstalled()
		}
		return notRunning()
	}
	if !ollama.AtLeast(v, MinVersion) {
		return tooOld(v)
	}
	return nil
}

// Models lists the models an app may chat with: installed, able to
// complete text, and not one the gateway made.
func (m *Manager) Models(ctx context.Context) ([]ollama.Model, error) {
	all, err := m.tags(ctx, false)
	if err != nil {
		return nil, err
	}
	var out []ollama.Model
	for _, x := range all {
		if x.Has("completion") && !IsDerived(x.Name) {
			out = append(out, x)
		}
	}
	return out, nil
}

func (m *Manager) tags(ctx context.Context, fresh bool) ([]ollama.Model, error) {
	if err := m.Check(ctx); err != nil {
		return nil, err
	}
	m.mu.Lock()
	if !fresh && !m.listAt.IsZero() && m.now().Sub(m.listAt) < listTTL {
		list := m.list
		m.mu.Unlock()
		return list, nil
	}
	m.mu.Unlock()

	tctx, cancel := context.WithTimeout(ctx, ollama.DefaultTimeout)
	defer cancel()
	list, err := m.c.Tags(tctx)
	if err != nil {
		return nil, m.upstreamProblem(ctx, err)
	}
	m.mu.Lock()
	m.list, m.listAt = list, m.now()
	m.mu.Unlock()
	return list, nil
}

// upstreamProblem turns a failed call into what the app should hear.
func (m *Manager) upstreamProblem(ctx context.Context, err error) error {
	var se *ollama.StatusError
	if errors.As(err, &se) {
		return &Problem{502, "upstream_error", "ollama_error", "The AI engine could not do this: " + se.Body}
	}
	m.Recheck()
	if p := m.Check(ctx); p != nil {
		return p
	}
	return &Problem{502, "upstream_error", "ollama_unreachable", "Could not reach the AI engine. Try again."}
}

// Resolve returns the name to send to Ollama for a request naming model.
// The first time a model is used in this run it is loaded and its context
// checked; if the context is below the target (see target), a copy with a
// larger context is made and used from then on.
func (m *Manager) Resolve(ctx context.Context, model string) (string, error) {
	return m.ResolveFor(ctx, model, 0)
}

func checkKey(model string, target int, exact bool) string {
	return fmt.Sprintf("%s@%d %t", model, target, exact)
}

// ResolveFor is Resolve for an app that needs a context of at least least.
// The person's own choice for the model comes first, and the model's maximum
// caps both.
func (m *Manager) ResolveFor(ctx context.Context, model string, least int) (string, error) {
	if err := m.Check(ctx); err != nil {
		return "", err
	}
	info, found, err := m.find(ctx, model)
	if err != nil {
		return "", err
	}
	if !found {
		return "", &Problem{404, "invalid_request_error", "model_not_found",
			fmt.Sprintf("The model %q is not installed. Download it in Trace Engine, then try again.", model)}
	}
	if IsDerived(info.Name) {
		return info.Name, nil
	}
	target, exact := m.target(ctx, info, least)
	key := checkKey(info.Name, target, exact)
	m.mu.Lock()
	if name, ok := m.checked[key]; ok {
		m.mu.Unlock()
		return name, nil
	}
	lock, ok := m.locks[key]
	if !ok {
		lock = &sync.Mutex{}
		m.locks[key] = lock
	}
	m.mu.Unlock()

	lock.Lock()
	defer lock.Unlock()
	m.mu.Lock()
	name, ok := m.checked[key]
	gen := m.gen
	m.mu.Unlock()
	if ok {
		return name, nil // another request finished the check while this one waited
	}

	name, have, err := m.ensure(ctx, info, target, exact)
	if err != nil {
		return "", err
	}
	m.mu.Lock()
	if m.gen == gen { // else the models changed meanwhile: check again next time
		m.checked[key], m.got[key] = name, have
	}
	m.mu.Unlock()
	return name, nil
}

// ensure returns the name to use for info with target context, and the context
// that has: at least target, or just that when exact.
func (m *Manager) ensure(ctx context.Context, info ollama.Model, target int, exact bool) (string, int, error) {
	if err := m.c.Load(ctx, info.Name); err != nil {
		return "", 0, m.upstreamProblem(ctx, err)
	}
	pctx, cancel := context.WithTimeout(ctx, ollama.DefaultTimeout)
	loaded, err := m.c.Ps(pctx)
	cancel()
	if err != nil {
		return "", 0, m.upstreamProblem(ctx, err)
	}
	have := 0
	for _, l := range loaded {
		if l.Name == info.Name {
			have = l.ContextLength
		}
	}
	if have == 0 || have == target || (have > target && !exact) {
		// 0: Ollama did not report it; nothing better to do than send as named.
		return info.Name, have, nil
	}

	derived := DerivedName(info.Name, target)
	if _, exists, err := m.find(ctx, derived); err != nil {
		return "", 0, err
	} else if !exists {
		if err := m.c.CreateWithContext(ctx, derived, info.Name, target); err != nil {
			return "", 0, m.upstreamProblem(ctx, err)
		}
		m.mu.Lock()
		m.listAt = time.Time{}
		m.mu.Unlock()
	}
	return derived, target, nil
}

// find looks a model up, refreshing the list once if it is not there, so a
// model downloaded a moment ago is seen. "name" alone matches "name:latest".
func (m *Manager) find(ctx context.Context, model string) (ollama.Model, bool, error) {
	for _, fresh := range []bool{false, true} {
		list, err := m.tags(ctx, fresh)
		if err != nil {
			return ollama.Model{}, false, err
		}
		for _, x := range list {
			if x.Name == model || x.Name == model+":latest" {
				return x, true, nil
			}
		}
	}
	return ollama.Model{}, false, nil
}

// IsDerived reports whether name is a model the gateway made.
func IsDerived(name string) bool { return strings.Contains(tagOf(name), derivedMark) }

// IsCopyOf reports whether name is a copy of model that the gateway made.
func IsCopyOf(name, model string) bool {
	n, ok := strings.CutPrefix(name, strings.TrimSuffix(DerivedName(model, 0), "0"))
	if !ok {
		return false
	}
	_, err := strconv.Atoi(n)
	return err == nil
}

// DerivedName is the name of the larger-context copy of name.
func DerivedName(name string, ctx int) string {
	repo, tag := name, "latest"
	slash := strings.LastIndex(name, "/")
	if i := strings.LastIndex(name, ":"); i > slash {
		repo, tag = name[:i], name[i+1:]
	}
	return repo + ":" + tag + derivedMark + strconv.Itoa(ctx)
}

func tagOf(name string) string {
	slash := strings.LastIndex(name, "/")
	if i := strings.LastIndex(name, ":"); i > slash {
		return name[i+1:]
	}
	return ""
}
