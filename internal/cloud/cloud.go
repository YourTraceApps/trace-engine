// Package cloud lets apps ask a bigger online model through Trace Engine.
// Every question is scrubbed by package cloak, shown to the person at the
// computer, and sent only when they approve it. Answers come back with the
// real details put back in.
//
// Off by default. The person brings their own key for an OpenAI-compatible
// service.
package cloud

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"aigate/internal/cloak"
)

// Prefix marks a cloud model in the model name apps send.
const Prefix = "cloud/"

// Lifetime is how long a question waits for the person to decide.
const Lifetime = 5 * time.Minute

// MaxPending is how many questions may wait at once.
const MaxPending = 8

// LogKeep is how many sends the log keeps.
const LogKeep = 200

var (
	ErrDenied  = errors.New("the question was not sent")
	ErrTooMany = errors.New("too many questions are waiting")
	ErrNoSuch  = errors.New("no question with that id is waiting")
)

// Account is one online service the person set up: a Claude or ChatGPT
// plan through its tool, or a service with an address and key. Several can
// be set up at once.
type Account struct {
	// ID names it in model names (cloud/<id>/<model>): the provider, such as
	// "claude-code" or "openai"; "other", "other-2" for other services.
	ID       string `json:"id"`
	Provider string `json:"provider"`
	// Name is what the person calls it; empty for the service's own name.
	Name    string `json:"name,omitempty"`
	BaseURL string `json:"base_url,omitempty"`
	APIKey  string `json:"api_key,omitempty"`
	// Models are the ones apps may ask for, in the person's order.
	Models []string `json:"models"`
}

func (a Account) usable() bool {
	return IsSubscription(a.Provider) || (a.BaseURL != "" && a.APIKey != "")
}

// Settings is what the person chose. API keys are never sent back to the app.
type Settings struct {
	Enabled bool `json:"enabled"`
	// SendWithoutAsking skips the approval window: for when an online model
	// is the model in use. Off by default; scrubbing and the log stay on.
	SendWithoutAsking bool      `json:"send_without_asking,omitempty"`
	Accounts          []Account `json:"accounts"`

	// The one-service settings saved before 11 Dec 2026, read once and
	// turned into an account.
	Provider string   `json:"provider,omitempty"`
	BaseURL  string   `json:"base_url,omitempty"`
	Models   []string `json:"models,omitempty"`
	APIKey   string   `json:"api_key,omitempty"`
}

// Ready is true when questions can be sent.
func (s Settings) Ready() bool {
	if !s.Enabled {
		return false
	}
	for _, a := range s.Accounts {
		if a.usable() && len(a.Models) > 0 {
			return true
		}
	}
	return false
}

// Find resolves a model name as apps send it, without the prefix:
// "<account>/<model>", or a bare "<model>" (the older form), which matches
// the first account offering it.
func (s Settings) Find(name string) (Account, string, bool) {
	id, model, scoped := strings.Cut(name, "/")
	for _, a := range s.Accounts {
		if !a.usable() || (scoped && a.ID != id) {
			continue
		}
		want := name
		if scoped {
			want = model
		}
		for _, m := range a.Models {
			if m == want {
				return a, m, true
			}
		}
	}
	return Account{}, "", false
}

// Allows reports whether name (without the prefix) is an online model.
func (s Settings) Allows(name string) bool { _, _, ok := s.Find(name); return ok }

// Names lists every online model as apps ask for it, without the prefix.
func (s Settings) Names() []string {
	var out []string
	for _, a := range s.Accounts {
		if !a.usable() {
			continue
		}
		for _, m := range a.Models {
			out = append(out, a.ID+"/"+m)
		}
	}
	return out
}

// Account returns the account with id.
func (s Settings) Account(id string) (Account, bool) {
	for _, a := range s.Accounts {
		if a.ID == id {
			return a, true
		}
	}
	return Account{}, false
}

// migrate turns the older one-service settings into an account.
func (s *Settings) migrate() {
	if len(s.Accounts) == 0 && (s.Provider != "" || s.BaseURL != "") {
		id := s.Provider
		if id == "" {
			id = "other"
		}
		s.Accounts = []Account{{ID: id, Provider: s.Provider, BaseURL: s.BaseURL, APIKey: s.APIKey, Models: s.Models}}
	}
	s.Provider, s.BaseURL, s.APIKey, s.Models = "", "", "", nil
}

// Send is one question waiting for, or past, a decision.
type Send struct {
	ID       string           `json:"id"`
	App      string           `json:"app_name"`
	Model    string           `json:"model"`
	Messages []PreviewMessage `json:"messages"`
	Swaps    []cloak.Swap     `json:"swaps"`
	// NamesChecked is false when the local model could not look for names.
	NamesChecked bool      `json:"names_checked"`
	Expires      time.Time `json:"expires_at"`

	decided chan bool
}

// PreviewMessage is a message as it will be sent.
type PreviewMessage struct {
	Role string `json:"role"`
	Text string `json:"text"`
}

// LogEntry records one question that went out. Text is what was sent,
// already scrubbed; originals are never written.
type LogEntry struct {
	Time   time.Time      `json:"time"`
	App    string         `json:"app_name"`
	Model  string         `json:"model"`
	Swaps  map[string]int `json:"swaps"`
	Status int            `json:"status"`
	Text   string         `json:"text"`
}

// Service holds the settings, the questions waiting and the log.
type Service struct {
	dir    string
	client *http.Client
	now    func() time.Time

	mu      sync.Mutex
	pending map[string]*Send
}

// New returns a Service keeping its files in dir.
func New(dir string) *Service {
	return &Service{
		dir:     dir,
		client:  &http.Client{Timeout: 10 * time.Minute},
		now:     time.Now,
		pending: map[string]*Send{},
	}
}

func (s *Service) settingsPath() string { return filepath.Join(s.dir, "cloud.json") }
func (s *Service) logPath() string      { return filepath.Join(s.dir, "cloud-log.jsonl") }

// Settings reads the saved settings. A missing file means off.
func (s *Service) Settings() Settings {
	var st Settings
	if b, err := os.ReadFile(s.settingsPath()); err == nil {
		_ = json.Unmarshal(b, &st)
	}
	st.migrate()
	return st
}

// Update changes the settings. Nil fields are left as they are.
//
// Provider, BaseURL, APIKey and Models change one account: the one named
// by Account, else the one for Provider (added if new), else the only one.
// With New set, a service with a key is always added as another account,
// so two keys for one service can sit side by side.
// Remove takes an account out ("*" takes out all). Order lists account ids
// in the order wanted; accounts it leaves out keep their order after those.
type Update struct {
	Enabled           *bool     `json:"enabled"`
	SendWithoutAsking *bool     `json:"send_without_asking"`
	Account           *string   `json:"account"`
	New               bool      `json:"new"`
	Name              *string   `json:"name"`
	Provider          *string   `json:"provider"`
	BaseURL           *string   `json:"base_url"`
	Models            *[]string `json:"models"`
	APIKey            *string   `json:"api_key"`
	Remove            *string   `json:"remove"`
	Order             []string  `json:"order"`
}

// Save applies u and writes the file, readable only by this user.
func (s *Service) Save(u Update) (Settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.Settings()
	if u.Enabled != nil {
		st.Enabled = *u.Enabled
	}
	if u.SendWithoutAsking != nil {
		st.SendWithoutAsking = *u.SendWithoutAsking
	}
	if u.Remove != nil {
		kept := st.Accounts[:0]
		for _, a := range st.Accounts {
			if *u.Remove != "*" && a.ID != *u.Remove {
				kept = append(kept, a)
			}
		}
		st.Accounts = kept
	}
	if u.Provider != nil || u.BaseURL != nil || u.APIKey != nil || u.Models != nil || u.Name != nil {
		if err := st.upsert(u); err != nil {
			return st, err
		}
	}
	if len(u.Order) > 0 {
		place := func(a Account) int {
			if i := slices.Index(u.Order, a.ID); i >= 0 {
				return i
			}
			return len(u.Order)
		}
		sort.SliceStable(st.Accounts, func(i, j int) bool { return place(st.Accounts[i]) < place(st.Accounts[j]) })
	}
	b, _ := json.MarshalIndent(st, "", "  ")
	if err := writePrivate(s.settingsPath(), b); err != nil {
		return st, err
	}
	return st, nil
}

func (st *Settings) upsert(u Update) error {
	var base string
	if u.BaseURL != nil {
		base = strings.TrimRight(strings.TrimSpace(*u.BaseURL), "/")
		if base != "" {
			p, err := url.Parse(base)
			if err != nil || p.Host == "" || (p.Scheme != "https" && !(p.Scheme == "http" && isLoopback(p.Hostname()))) {
				return errors.New("the service address must start with https://")
			}
		}
	}
	provider := ""
	if u.Provider != nil {
		provider = strings.TrimSpace(*u.Provider)
	}
	// Which account: named, else by provider, else the only one.
	id := ""
	switch {
	case u.Account != nil:
		id = *u.Account
		if _, ok := st.Account(id); !ok && provider == "" {
			return errors.New("that online service is no longer set up")
		}
	case u.New && provider != "" && !IsSubscription(provider):
		id = st.freeID(provider)
	case provider != "" && provider != "other":
		id = provider
	case provider == "other":
		id = st.freeID("other")
		for _, a := range st.Accounts {
			if a.Provider == "other" && a.BaseURL == base {
				id = a.ID
			}
		}
	case len(st.Accounts) == 1:
		id = st.Accounts[0].ID
	default:
		id = st.freeID("other")
	}
	i := -1
	for j, a := range st.Accounts {
		if a.ID == id {
			i = j
		}
	}
	if i < 0 {
		p := provider
		if p == "" {
			p = "other"
		}
		st.Accounts = append(st.Accounts, Account{ID: id, Provider: p})
		i = len(st.Accounts) - 1
	}
	a := &st.Accounts[i]
	if provider != "" {
		a.Provider = provider
	}
	if u.Name != nil {
		a.Name = cleanName(*u.Name)
	}
	if u.BaseURL != nil {
		a.BaseURL = base
	}
	if u.APIKey != nil {
		a.APIKey = strings.TrimSpace(*u.APIKey)
	}
	if u.Models != nil {
		a.Models = cleanModels(*u.Models)
	}
	return nil
}

// freeID is base, or base-2, base-3… if taken.
func (st Settings) freeID(base string) string {
	for n := 1; ; n++ {
		id := base
		if n > 1 {
			id = fmt.Sprintf("%s-%d", base, n)
		}
		if _, taken := st.Account(id); !taken {
			return id
		}
	}
}

// cleanName is a name fit for one line of a list.
func cleanName(s string) string {
	s = strings.Join(strings.FieldsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
	if r := []rune(s); len(r) > 40 {
		s = strings.TrimSpace(string(r[:40]))
	}
	return s
}

func isLoopback(h string) bool { return h == "localhost" || h == "127.0.0.1" || h == "::1" }

func cleanModels(in []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, m := range in {
		for _, part := range strings.Split(m, ",") {
			p := strings.TrimPrefix(strings.TrimSpace(part), Prefix)
			if p != "" && !seen[p] {
				seen[p] = true
				out = append(out, p)
			}
		}
	}
	return out
}

func writePrivate(path string, b []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Ask puts a question in front of the person and waits until they decide,
// the wait runs out or ctx ends. It returns nil only for Send.
func (s *Service) Ask(ctx context.Context, q *Send) error {
	s.mu.Lock()
	if len(s.pending) >= MaxPending {
		s.mu.Unlock()
		return ErrTooMany
	}
	var b [8]byte
	_, _ = rand.Read(b[:])
	q.ID = hex.EncodeToString(b[:])
	q.Expires = s.now().Add(Lifetime)
	q.decided = make(chan bool, 1)
	s.pending[q.ID] = q
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		delete(s.pending, q.ID)
		s.mu.Unlock()
	}()
	t := time.NewTimer(Lifetime)
	defer t.Stop()
	select {
	case ok := <-q.decided:
		if ok {
			return nil
		}
		return ErrDenied
	case <-t.C:
		return ErrDenied
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Pending lists the questions waiting, oldest first.
func (s *Service) Pending() []Send {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Send, 0, len(s.pending))
	for _, q := range s.pending {
		out = append(out, *q)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Expires.Before(out[j].Expires) })
	return out
}

// Decide answers a waiting question.
func (s *Service) Decide(id string, send bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	q, ok := s.pending[id]
	if !ok {
		return ErrNoSuch
	}
	delete(s.pending, id)
	q.decided <- send
	return nil
}

// Log appends an entry and trims the file to the last LogKeep.
func (s *Service) Log(e LogEntry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	entries := s.readLog()
	entries = append(entries, e)
	if len(entries) > LogKeep {
		entries = entries[len(entries)-LogKeep:]
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	for _, x := range entries {
		_ = enc.Encode(x)
	}
	return writePrivate(s.logPath(), buf.Bytes())
}

// Recent returns up to n log entries, newest first.
func (s *Service) Recent(n int) []LogEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	entries := s.readLog()
	out := []LogEntry{}
	for i := len(entries) - 1; i >= 0 && len(out) < n; i-- {
		out = append(out, entries[i])
	}
	return out
}

func (s *Service) readLog() []LogEntry {
	f, err := os.Open(s.logPath())
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []LogEntry
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	for sc.Scan() {
		var e LogEntry
		if json.Unmarshal(sc.Bytes(), &e) == nil {
			out = append(out, e)
		}
	}
	return out
}

// UpstreamError is the service's refusal, with its own words if it gave any.
type UpstreamError struct {
	Status  int
	Message string
}

func (e *UpstreamError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return fmt.Sprintf("the online service answered %d", e.Status)
}

// Forward posts body to the service's chat route and returns the reply.
func (s *Service) Forward(ctx context.Context, st Account, body []byte) ([]byte, error) {
	if IsSubscription(st.Provider) {
		return s.askSubscription(ctx, st.Provider, body)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, st.BaseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+st.APIKey)
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, &UpstreamError{Message: "Could not reach the online service."}
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return nil, &UpstreamError{Message: "The online service's answer was cut off."}
	}
	if resp.StatusCode/100 != 2 {
		var e struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		_ = json.Unmarshal(raw, &e)
		return nil, &UpstreamError{Status: resp.StatusCode, Message: e.Error.Message}
	}
	return raw, nil
}

// notChat marks model names that are not for conversation: embeddings,
// speech, pictures, moderation and the like.
var notChat = []string{"embed", "tts", "whisper", "transcribe", "dall-e", "image", "audio", "realtime",
	"moderation", "davinci", "babbage", "search", "computer-use", "aqa", "imagen", "veo", "learnlm"}

// ListModels checks a key by asking the service for its models, and
// returns the ones fit for conversation, sorted. The address must pass the
// same rule as Save.
func (s *Service) ListModels(ctx context.Context, baseURL, key string) ([]string, error) {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	p, err := url.Parse(baseURL)
	if err != nil || p.Host == "" || (p.Scheme != "https" && !(p.Scheme == "http" && isLoopback(p.Hostname()))) {
		return nil, errors.New("the service address must start with https://")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/models", nil)
	if err != nil {
		return nil, err
	}
	key = strings.TrimSpace(key)
	req.Header.Set("Authorization", "Bearer "+key)
	// Anthropic's own model list wants these instead of the bearer token.
	if p.Hostname() == "api.anthropic.com" {
		req.Header.Set("X-Api-Key", key)
		req.Header.Set("Anthropic-Version", "2023-06-01")
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	resp, err := s.client.Do(req.WithContext(ctx))
	if err != nil {
		return nil, &UpstreamError{Message: "Couldn't reach the service. Check this computer is online."}
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, &UpstreamError{Status: resp.StatusCode, Message: "That key didn't work. Check you copied all of it."}
	case resp.StatusCode/100 != 2:
		return nil, &UpstreamError{Status: resp.StatusCode, Message: fmt.Sprintf("The service answered %d. Try again in a moment.", resp.StatusCode)}
	}
	var list struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, &UpstreamError{Message: "The service's list of models wasn't readable."}
	}
	out := []string{}
	for _, m := range list.Data {
		low := strings.ToLower(m.ID)
		keep := m.ID != ""
		for _, w := range notChat {
			if strings.Contains(low, w) {
				keep = false
			}
		}
		if keep {
			out = append(out, m.ID)
		}
	}
	sort.Strings(out)
	return out, nil
}
