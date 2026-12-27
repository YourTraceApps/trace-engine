package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"

	"aigate/internal/apierr"
	"aigate/internal/bigger"
	"aigate/internal/ollama"
)

// Bigger runs models too big for this computer's memory (bigger.Service).
type Bigger interface {
	State() bigger.State
	Installed() []bigger.Model
	Has(name string) bool
	Check() bool
	Cancel()
	Download(name string, done func()) error
	Delete(ctx context.Context, name string) error
	Open(ctx context.Context, name string) (bigger.Endpoint, error)
	Unload(ctx context.Context) error
}

// biggerModelKey holds a bigger model picked as the model in use. Like an
// online one it is this computer's own choice: the other computers can't
// run it, so it never spreads.
const biggerModelKey = "bigger_model_in_use"

// biggerInUse is the bigger model picked here, if it is still here, else "".
// When the model in use isn't this computer's to change, there is none.
func biggerInUse(cfg Config) string {
	if cfg.Bigger == nil {
		return ""
	}
	if cfg.Pool != nil && extension.ModelRefusal != nil && extension.ModelRefusal(cfg.Pool) != nil {
		return ""
	}
	m, _ := cfg.Store.Setting(biggerModelKey)
	if m == "" || !cfg.Bigger.Has(m) {
		return ""
	}
	return m
}

func biggerModels(cfg Config) []modelEntry {
	if cfg.Bigger == nil {
		return nil
	}
	var out []modelEntry
	for _, m := range cfg.Bigger.Installed() {
		out = append(out, modelEntry{ID: m.Name, Object: "model", OwnedBy: "local", Name: m.Title})
	}
	return out
}

// turns lets questions with the same key run together and makes the others
// wait, in the order they came.
type turns struct {
	mu    sync.Mutex
	key   string
	n     int
	queue []*turn
}

type turn struct {
	key string
	ok  chan struct{}
}

func (t *turns) take(ctx context.Context, key string) (func(), error) {
	t.mu.Lock()
	if t.n == 0 && len(t.queue) == 0 || t.n > 0 && t.key == key && len(t.queue) == 0 {
		t.key = key
		t.n++
		t.mu.Unlock()
		return sync.OnceFunc(t.done), nil
	}
	w := &turn{key: key, ok: make(chan struct{})}
	t.queue = append(t.queue, w)
	t.mu.Unlock()
	select {
	case <-w.ok:
		return sync.OnceFunc(t.done), nil
	case <-ctx.Done():
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if i := slices.Index(t.queue, w); i >= 0 {
		t.queue = slices.Delete(t.queue, i, i+1)
	} else {
		t.n-- // granted as the app left
	}
	t.next()
	return nil, ctx.Err()
}

func (t *turns) done() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.n--
	t.next()
}

func (t *turns) next() {
	for len(t.queue) > 0 && (t.n == 0 || t.queue[0].key == t.key) {
		t.key = t.queue[0].key
		t.n++
		close(t.queue[0].ok)
		t.queue = t.queue[1:]
	}
}

// biggerSide keeps one big model in memory at a time: a bigger one or
// Ollama's. A nil *biggerSide does nothing.
type biggerSide struct {
	big    Bigger
	ollama *ollama.Client
	log    func(string, ...any)
	turns  turns

	mu     sync.Mutex // held while one side makes room for the other
	st     sync.Mutex // the fields below
	loaded string     // the bigger model in memory, or on its way there
	ep     bigger.Endpoint
	used   time.Time
	busy   int
}

func newBiggerSide(cfg Config) *biggerSide {
	b := &biggerSide{big: cfg.Bigger, ollama: cfg.Ollama, log: func(string, ...any) {}}
	if cfg.Log != nil {
		b.log = cfg.Log.Warn
	}
	return b
}

// active reports whether a bigger model is in memory or about to be.
func (b *biggerSide) active() bool {
	if b == nil {
		return false
	}
	b.st.Lock()
	defer b.st.Unlock()
	return b.loaded != "" && (b.busy > 0 || time.Since(b.used) < bigger.IdleAfter)
}

// takeLocal waits for Ollama's turn and makes room for its model. Never
// call it while holding a turn: a waiting question would block both.
func (b *biggerSide) takeLocal(ctx context.Context) (func(), error) {
	if b == nil {
		return func() {}, nil
	}
	done, err := b.turns.take(ctx, "")
	if err != nil {
		return nil, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.st.Lock()
	was := b.loaded
	b.st.Unlock()
	if was != "" {
		c, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		if err := b.big.Unload(c); err != nil {
			b.log("bigger models: could not make room", "err", err)
		}
		b.forget()
	}
	return done, nil
}

func (b *biggerSide) forget() {
	b.st.Lock()
	b.loaded, b.ep = "", bigger.Endpoint{}
	b.st.Unlock()
}

// takeBigger waits for name's turn, makes room for it and loads it. fresh
// asks for it to be opened again even if it was in memory a moment ago.
func (b *biggerSide) takeBigger(ctx context.Context, name string) (bigger.Endpoint, func(), error) {
	done, err := b.turns.take(ctx, name)
	if err != nil {
		return bigger.Endpoint{}, nil, err
	}
	b.st.Lock()
	b.busy++
	b.st.Unlock()
	release := sync.OnceFunc(func() {
		b.st.Lock()
		b.busy--
		b.used = time.Now()
		b.st.Unlock()
		done()
	})
	ep, err := b.open(ctx, name)
	if err != nil {
		release()
		return bigger.Endpoint{}, nil, err
	}
	return ep, release, nil
}

func (b *biggerSide) open(ctx context.Context, name string) (bigger.Endpoint, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.st.Lock()
	if b.loaded == name && b.ep.URL != "" && (b.busy > 1 || time.Since(b.used) < bigger.IdleAfter/2) {
		defer b.st.Unlock()
		return b.ep, nil
	}
	first := b.loaded == ""
	// From here the others see this computer as in use, whatever happens.
	b.loaded, b.ep = name, bigger.Endpoint{}
	b.used = time.Now()
	b.st.Unlock()
	if first {
		b.clearOllama(ctx)
	}
	ep, err := b.big.Open(ctx, name)
	if err != nil {
		return bigger.Endpoint{}, err
	}
	b.st.Lock()
	b.ep = ep
	b.st.Unlock()
	return ep, nil
}

// clearOllama asks Ollama to put its models away. If it isn't running
// there is nothing in its memory.
func (b *biggerSide) clearOllama(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	list, err := b.ollama.Ps(ctx)
	if err != nil {
		return
	}
	for _, m := range list {
		if err := b.ollama.Unload(ctx, m.Name); err != nil {
			b.log("bigger models: could not put a model away", "model", m.Name, "err", err)
		}
	}
}

// localTurn runs next in Ollama's turn.
func (b *biggerSide) localTurn(next http.Handler) http.Handler {
	if b == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		done, err := b.takeLocal(r.Context())
		if err != nil {
			return // the app went away
		}
		defer done()
		next.ServeHTTP(w, r)
	})
}

type modelSource = Models // embedded under another name: Models is also a method

// turnedModels takes Ollama's turn while a model is prepared, as that can
// load it.
type turnedModels struct {
	modelSource
	big *biggerSide
}

func (t turnedModels) Resolve(ctx context.Context, m string) (string, error) {
	done, err := t.big.takeLocal(ctx)
	if err != nil {
		return "", err
	}
	defer done()
	return t.modelSource.Resolve(ctx, m)
}

func (t turnedModels) ResolveFor(ctx context.Context, m string, n int) (string, error) {
	done, err := t.big.takeLocal(ctx)
	if err != nil {
		return "", err
	}
	defer done()
	return t.modelSource.ResolveFor(ctx, m, n)
}

// combining reports whether this computer runs or helps with a model that
// several computers run together.
func (rt *router) combining() bool {
	return rt != nil && rt.cmb != nil && (rt.cmb.hostingNow() != nil || rt.cmb.helping.Load())
}

// biggerClient has no timeout: an answer takes as long as it takes, and ends
// with the app's request.
var biggerClient = &http.Client{Transport: &http.Transport{Proxy: nil, DisableCompression: true}}

// biggerChat answers a chat question with a model too big for memory.
func biggerChat(cfg Config, rt *router, w http.ResponseWriter, r *http.Request, body []byte, name string) {
	if cfg.Bigger == nil || !cfg.Bigger.Has(name) {
		apierr.Write(w, http.StatusNotFound, "invalid_request_error", "model_not_found",
			"That model is not on this computer. Download it in Trace Engine first.")
		return
	}
	defer rt.running()()
	stream := gjson.GetBytes(body, "stream").Bool()
	if stream && !gjson.GetBytes(body, "stream_options.include_usage").Exists() {
		if b, err := sjson.SetBytes(body, "stream_options.include_usage", true); err == nil {
			body = b
		}
	}
	notReady := func() {
		if r.Context().Err() == nil {
			apierr.Write(w, http.StatusServiceUnavailable, "server_error", "not_ready", gettingReady)
		}
	}
	if rt.combining() {
		notReady()
		return
	}
	var resp *http.Response
	for try := 0; ; try++ {
		ep, release, err := cfg.big.takeBigger(r.Context(), name)
		if err != nil {
			if r.Context().Err() == nil {
				cfg.big.log("bigger models: could not open", "model", name, "err", err)
			}
			notReady()
			return
		}
		defer release()
		b, err := sjson.SetBytes(body, "model", ep.ID)
		if err != nil {
			apierr.Write(w, http.StatusInternalServerError, "server_error", "rewrite_failed", "The request could not be prepared.")
			return
		}
		req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, ep.URL, bytes.NewReader(b))
		if err != nil {
			notReady()
			return
		}
		req.Header.Set("Content-Type", "application/json")
		if resp, err = biggerClient.Do(req); err == nil {
			defer resp.Body.Close()
			// Its replies name the file; apps see the name they asked for.
			relayBigger(cfg, rt, w, r, resp, ep.ID, name, stream)
			return
		}
		cfg.big.forgetEndpoint()
		if r.Context().Err() != nil || try > 0 {
			notReady()
			return
		}
		release() // it stopped since the last question: open it once more
	}
}

// forgetEndpoint makes the next question open the model again. The model
// still counts as in memory.
func (b *biggerSide) forgetEndpoint() {
	b.st.Lock()
	b.ep = bigger.Endpoint{}
	b.st.Unlock()
}

// removed notes that name was deleted, so it is no longer in memory.
func (b *biggerSide) removed(name string) {
	b.st.Lock()
	if b.loaded == name {
		b.loaded, b.ep = "", bigger.Endpoint{}
	}
	b.st.Unlock()
}

func relayBigger(cfg Config, rt *router, w http.ResponseWriter, r *http.Request, resp *http.Response, id, name string, stream bool) {
	if resp.StatusCode != http.StatusOK {
		// Its own words may name the runtime: logged, never passed on.
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		cfg.big.log("bigger models: a question was refused", "status", resp.StatusCode,
			"code", gjson.GetBytes(b, "error.code").String(), "type", gjson.GetBytes(b, "error.type").String())
		apierr.Write(w, resp.StatusCode, "server_error", "bigger_error", couldNotAnswer)
		return
	}
	aw := &appWriter{ResponseWriter: w, r: r, cfg: cfg, onAnswer: func() {
		if rt != nil {
			rt.answeredBy(r.Context(), thisComputer)
		}
	}}
	defer aw.done()
	from, to := []byte(`"`+id+`"`), []byte(`"`+name+`"`)
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		aw.Header().Set("Content-Type", ct)
	}
	if !stream {
		b, err := io.ReadAll(resp.Body)
		if err != nil {
			if r.Context().Err() == nil {
				apierr.Write(w, http.StatusBadGateway, "server_error", "bigger_error", couldNotAnswer)
			}
			return
		}
		_, _ = aw.Write(bytes.ReplaceAll(b, from, to))
		return
	}
	aw.WriteHeader(http.StatusOK)
	rc := http.NewResponseController(w)
	_ = rc.Flush()
	failed := func() {
		chunk, _ := json.Marshal(map[string]any{"error": map[string]string{"message": couldNotAnswer}})
		_, _ = aw.Write([]byte("data: " + string(chunk) + "\n\ndata: [DONE]\n\n"))
		_ = rc.Flush()
	}
	in, ended := bufio.NewReaderSize(resp.Body, 32<<10), false
	for {
		line, err := in.ReadBytes('\n')
		if data, ok := bytes.CutPrefix(line, []byte("data:")); ok {
			data = bytes.TrimSpace(data)
			ended = ended || string(data) == "[DONE]"
			if e := gjson.GetBytes(data, "error"); e.Exists() && e.Type != gjson.Null {
				cfg.big.log("bigger models: an answer broke off", "code", e.Get("code").String())
				failed()
				return
			}
		}
		if len(line) > 0 {
			if _, werr := aw.Write(bytes.ReplaceAll(line, from, to)); werr != nil {
				return // the app went away
			}
			if len(bytes.TrimSpace(line)) == 0 {
				_ = rc.Flush()
			}
		}
		if err != nil {
			_ = rc.Flush()
			if !ended && r.Context().Err() == nil {
				failed()
			}
			return
		}
	}
}

// useBigger makes a bigger model the one apps get on this computer.
func useBigger(cfg Config, w http.ResponseWriter, name string) {
	if cfg.Bigger == nil || !cfg.Bigger.Has(name) {
		apierr.Write(w, http.StatusNotFound, "invalid_request_error", "model_not_found", "That model is not on this computer.")
		return
	}
	if err := cfg.Store.SetSetting(biggerModelKey, name); err != nil {
		apierr.Write(w, http.StatusInternalServerError, "server_error", "save_failed", "Could not save the choice.")
		return
	}
	_ = cfg.Store.SetSetting(onlineModelKey, "")
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

type biggerView struct {
	bigger.State
	InUse string `json:"in_use"`
}

// biggerRoutes are the Models page's: what suits this computer, getting one
// and removing it. Only GET is safe to ask at any time; the rest act.
func biggerRoutes(cfg Config, mux *http.ServeMux) {
	view := func(w http.ResponseWriter) {
		v := biggerView{InUse: biggerInUse(cfg)}
		if cfg.Bigger != nil {
			v.State = cfg.Bigger.State()
		}
		list := []bigger.Model{}
		for _, m := range v.Models {
			m.ID = "" // the file's name is for the logs, not for people
			list = append(list, m)
		}
		v.Models = list
		writeJSON(w, http.StatusOK, v)
	}
	mux.HandleFunc("GET /admin/bigger", func(w http.ResponseWriter, _ *http.Request) { view(w) })
	act := func(do func(w http.ResponseWriter, r *http.Request, name string, licence bool) bool) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if cfg.Bigger == nil {
				apierr.Write(w, http.StatusNotFound, "not_found", "bigger_off", "Bigger models are not available on this computer.")
				return
			}
			var in struct {
				Model   string `json:"model"`
				Licence bool   `json:"license_read"`
			}
			if b, _ := io.ReadAll(r.Body); len(bytes.TrimSpace(b)) > 0 && json.Unmarshal(b, &in) != nil {
				apierr.Write(w, http.StatusBadRequest, "invalid_request_error", "bad_request", "The request could not be read.")
				return
			}
			if do(w, r, in.Model, in.Licence) {
				view(w)
			}
		}
	}
	refuse := func(w http.ResponseWriter, err error) {
		status, code := http.StatusConflict, "bigger_busy"
		if errors.Is(err, bigger.ErrNoModel) {
			status, code = http.StatusNotFound, "model_not_found"
		}
		apierr.Write(w, status, "invalid_request_error", code, err.Error())
	}
	mux.HandleFunc("POST /admin/bigger/check", act(func(w http.ResponseWriter, _ *http.Request, _ string, _ bool) bool {
		cfg.Bigger.Check()
		return true
	}))
	mux.HandleFunc("POST /admin/bigger/cancel", act(func(w http.ResponseWriter, _ *http.Request, _ string, _ bool) bool {
		cfg.Bigger.Cancel()
		return true
	}))
	mux.HandleFunc("POST /admin/bigger/download", act(func(w http.ResponseWriter, _ *http.Request, name string, licence bool) bool {
		for _, m := range cfg.Bigger.State().Models {
			if m.Name == name && m.LicenseURL != "" && !licence {
				apierr.Write(w, http.StatusConflict, "invalid_request_error", "license", "Read this model's licence first.")
				return false
			}
		}
		if err := cfg.Bigger.Download(name, nil); err != nil {
			refuse(w, err)
			return false
		}
		return true
	}))
	mux.HandleFunc("POST /admin/bigger/delete", act(func(w http.ResponseWriter, r *http.Request, name string, _ bool) bool {
		if err := cfg.Bigger.Delete(r.Context(), name); err != nil {
			refuse(w, err)
			return false
		}
		if v, _ := cfg.Store.Setting(biggerModelKey); v == name {
			_ = cfg.Store.SetSetting(biggerModelKey, "")
		}
		cfg.big.removed(name)
		return true
	}))
}
