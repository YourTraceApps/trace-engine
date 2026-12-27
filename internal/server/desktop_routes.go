package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/tidwall/gjson"

	"aigate/internal/apierr"
	"aigate/internal/engine"
	"aigate/internal/ollama"
	"aigate/internal/pool"
)

// downloads runs one model download at a time inside the gateway, so it
// carries on whatever windows open or close. The desktop apps start it and
// read its progress; nothing is tied to their connection.
//
// It also has a background slot: the pool's model in use, downloaded by the
// fetcher. Only one download runs at all. Any download of the person's own
// (this route, or the setup window's streaming one) cancels a background
// one at once and takes its place; a background one starts only when
// nothing of the person's is running or waiting. The person's progress,
// error and finished fields never show a background download.
type downloads struct {
	mu       sync.Mutex
	model    string
	percent  float64
	status   string
	failure  string
	finished string
	cancel   context.CancelFunc
	// queued waits for the AI engine to finish setting up, then starts.
	queued        string
	queuedDefault bool
	// own counts the setup window's streaming downloads running now.
	own int

	// The background slot. bgGen tells a cancelled background download's
	// goroutine that its slot has moved on, so it changes nothing.
	bgModel   string
	bgPercent float64
	bgCancel  context.CancelFunc
	bgGen     uint64
}

// DownloadState is what GET /admin/downloads returns.
type DownloadState struct {
	Model    string  `json:"model,omitempty"`
	Percent  float64 `json:"percent"`
	Status   string  `json:"status,omitempty"`
	Active   bool    `json:"active"`
	Error    string  `json:"error,omitempty"`
	Finished string  `json:"finished,omitempty"`
	// Queued is a model waiting for the AI engine to be ready.
	Queued string `json:"queued,omitempty"`
}

func (d *downloads) state() DownloadState {
	d.mu.Lock()
	defer d.mu.Unlock()
	return DownloadState{Model: d.model, Percent: d.percent, Status: d.status, Active: d.cancel != nil,
		Error: d.failure, Finished: d.finished, Queued: d.queued}
}

// stopBackgroundLocked cancels a background download; the caller holds mu.
func (d *downloads) stopBackgroundLocked() {
	if d.bgCancel != nil {
		d.bgCancel()
	}
	d.bgCancel, d.bgModel, d.bgPercent = nil, "", 0
	d.bgGen++
}

// stopBackground cancels a background download, if one runs. Ollama keeps
// what was downloaded so far, and a later pull carries on from there.
func (d *downloads) stopBackground() {
	d.mu.Lock()
	d.stopBackgroundLocked()
	d.mu.Unlock()
}

// personBusy reports whether a download of the person's own is running or
// waiting for the AI engine.
func (d *downloads) personBusy() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.cancel != nil || d.own > 0 || d.queued != ""
}

// fetching is the background download in progress, or nil.
func (d *downloads) fetching() *pool.Fetching {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.bgCancel == nil {
		return nil
	}
	return &pool.Fetching{Model: d.bgModel, Percent: d.bgPercent}
}

// ownBegin marks a streaming download of the person's own as running,
// cancelling any background one first; ownEnd marks it done.
func (d *downloads) ownBegin() {
	d.mu.Lock()
	d.own++
	d.stopBackgroundLocked()
	d.mu.Unlock()
}

func (d *downloads) ownEnd() {
	d.mu.Lock()
	d.own--
	d.mu.Unlock()
}

// startBackground starts a background download of model if nothing else is
// downloading, and reports whether it did. done gets how it ended: nil, the
// pull's error, or context.Canceled when it was stopped.
func (d *downloads) startBackground(cfg Config, model string, done func(error)) bool {
	d.mu.Lock()
	if d.cancel != nil || d.own > 0 || d.queued != "" || d.bgCancel != nil {
		d.mu.Unlock()
		return false
	}
	ctx, cancel := context.WithCancel(context.Background())
	d.bgGen++
	gen := d.bgGen
	d.bgModel, d.bgPercent, d.bgCancel = model, 0, cancel
	d.mu.Unlock()

	go func() {
		defer cancel()
		err := cfg.Ollama.Pull(ctx, model, func(p ollama.Progress) {
			d.mu.Lock()
			if d.bgGen == gen && p.Total > 0 {
				d.bgPercent = float64(p.Completed) / float64(p.Total) * 100
			}
			d.mu.Unlock()
		})
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		if err == nil {
			// Only a finished pull registers the model; a cancelled one
			// leaves Ollama's partial layers and nothing else.
			if f, ok := cfg.Models.(forgetter); ok {
				f.Forget()
			}
		}
		d.mu.Lock()
		if d.bgGen == gen {
			d.bgCancel, d.bgModel, d.bgPercent = nil, "", 0
		}
		d.mu.Unlock()
		if done != nil {
			done(err)
		}
	}()
	return true
}

func (d *downloads) start(cfg Config, model string, makeDefault bool) error {
	d.mu.Lock()
	if d.cancel != nil {
		d.mu.Unlock()
		return errors.New("busy")
	}
	d.stopBackgroundLocked() // the person's own download comes first
	ctx, cancel := context.WithCancel(context.Background())
	d.model, d.percent, d.status, d.failure, d.cancel = model, 0, "Starting", "", cancel
	d.mu.Unlock()

	go func() {
		defer cancel()
		err := cfg.Ollama.Pull(ctx, model, func(p ollama.Progress) {
			d.mu.Lock()
			if p.Total > 0 {
				d.percent = float64(p.Completed) / float64(p.Total) * 100
			}
			d.status = friendlyStatus(p.Status)
			d.mu.Unlock()
		})
		if err == nil {
			if f, ok := cfg.Models.(forgetter); ok {
				f.Forget()
			}
			if makeDefault {
				if modelRefusal(cfg.Pool) != nil {
					// The model in use is set elsewhere: only this
					// computer's own choice is kept, for later.
					_ = cfg.Store.SetSetting(defaultModelKey, pool.CanonicalModel(model))
				} else {
					_ = setModelInUse(cfg.Store, model)
				}
			}
			d.mu.Lock()
			d.status = "Getting it ready"
			d.mu.Unlock()
			rctx, rcancel := context.WithTimeout(context.Background(), 5*time.Minute)
			_, _ = cfg.Models.Resolve(rctx, model)
			rcancel()
		}
		d.mu.Lock()
		defer d.mu.Unlock()
		d.cancel = nil
		switch {
		case ctx.Err() != nil:
			d.model, d.status = "", ""
		case err != nil:
			d.failure = "The download of " + model + " stopped. Check the connection and try again."
			var se *ollama.StatusError
			if errors.As(err, &se) {
				d.failure = "The AI engine could not download " + model + ": " + se.Body
			}
		default:
			d.finished, d.percent, d.model, d.status = model, 100, "", ""
		}
	}()
	return nil
}

// queue holds a model until the AI engine is ready.
func (d *downloads) queue(model string, makeDefault bool) {
	d.mu.Lock()
	d.stopBackgroundLocked()
	d.queued, d.queuedDefault, d.failure = model, makeDefault, ""
	d.mu.Unlock()
}

// startQueued starts the queued model, once the engine is running.
func (d *downloads) startQueued(cfg Config) {
	d.mu.Lock()
	model, def := d.queued, d.queuedDefault
	d.queued = ""
	d.mu.Unlock()
	if model != "" {
		_ = d.start(cfg, model, def)
	}
}

func (d *downloads) stop() {
	d.mu.Lock()
	c := d.cancel
	d.queued = ""
	d.mu.Unlock()
	if c != nil {
		c()
	}
}

func friendlyStatus(s string) string {
	switch {
	case s == "success":
		return "Done"
	case len(s) >= 7 && s[:7] == "pulling" && s != "pulling manifest":
		return "Downloading"
	case s == "verifying sha256 digest":
		return "Checking the download"
	case s == "writing manifest":
		return "Saving"
	default:
		return "Starting"
	}
}

// tryTimeout bounds a Try it question; a cold model can take a while.
var tryTimeout = 5 * time.Minute

// tryIt asks the model in use one question, for the Try it window. The
// question and answer are passed through and never stored or logged.
func tryIt(cfg Config, rt *router, w http.ResponseWriter, r *http.Request) {
	var in struct {
		Prompt string `json:"prompt"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Prompt == "" {
		apierr.Write(w, http.StatusBadRequest, "invalid_request_error", "missing_prompt", "Type a question first.")
		return
	}
	model, err := smallestModel(cfg, r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	ask := func(name string) []byte {
		b, _ := json.Marshal(map[string]any{
			"model":    name,
			"stream":   false,
			"messages": []map[string]string{{"role": "user", "content": in.Prompt}},
		})
		return b
	}
	ctx, cancel := context.WithTimeout(r.Context(), tryTimeout)
	defer cancel()
	// The best computer answers, as it would for an app.
	if rt != nil {
		asked := pool.CanonicalModel(model)
		got := &kept{header: http.Header{}, status: http.StatusOK}
		if _, handled := rt.route(cfg, got, r.WithContext(ctx), ask(asked), asked); handled && got.status/100 == 2 {
			if reply := gjson.GetBytes(got.body.Bytes(), "choices.0.message.content"); reply.Exists() {
				by := ""
				if last := rt.last.Load(); last != nil {
					by = last.by
				}
				writeJSON(w, http.StatusOK, map[string]string{"model": model, "reply": reply.String(), "by": by})
				return
			}
		}
	}
	name, err := cfg.Models.Resolve(ctx, model)
	if err != nil {
		writeErr(w, err)
		return
	}
	body := ask(name)
	done, err := cfg.big.takeLocal(ctx)
	if err != nil {
		return // the window was closed
	}
	defer done()
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, cfg.Upstream.JoinPath("/v1/chat/completions").String(), bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		writeErr(w, cfg.Models.Check(r.Context()))
		return
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode/100 != 2 {
		apierr.Write(w, http.StatusBadGateway, "upstream_error", "ollama_error", "The model could not answer. Try again.")
		return
	}
	reply := gjson.GetBytes(raw, "choices.0.message.content").String()
	writeJSON(w, http.StatusOK, map[string]string{"model": model, "reply": reply})
}

// kept holds an answer in memory instead of sending it on.
type kept struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (k *kept) Header() http.Header         { return k.header }
func (k *kept) WriteHeader(status int)      { k.status = status }
func (k *kept) Write(b []byte) (int, error) { return k.body.Write(b) }

// smallestModel is the installed chat model that is smallest on disk, so
// Try It answers quickly whichever model apps use.
func smallestModel(cfg Config, ctx context.Context) (string, error) {
	list, err := cfg.Models.Models(ctx)
	if err != nil {
		return "", err
	}
	if len(list) == 0 {
		return defaultModel(cfg, ctx) // says no model is installed
	}
	best := list[0]
	for _, m := range list[1:] {
		if m.Size > 0 && (best.Size == 0 || m.Size < best.Size) {
			best = m
		}
	}
	return best.Name, nil
}

// engineReady waits for the newly started engine to answer, then starts any
// model queued while it was setting up.
func engineReady(cfg Config, d *downloads) {
	for i := 0; i < 60; i++ {
		cfg.Models.Recheck()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err := cfg.Models.Check(ctx)
		cancel()
		if err == nil {
			d.startQueued(cfg)
			return
		}
		time.Sleep(time.Second)
	}
}

// desktopRoutes adds the routes the Windows and Linux app uses.
func desktopRoutes(cfg Config, rt *router, mux *http.ServeMux) {
	d := cfg.dl
	mux.HandleFunc("GET /admin/downloads", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, d.state())
	})
	mux.HandleFunc("POST /admin/downloads", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Model       string `json:"model"`
			MakeDefault bool   `json:"make_default"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil || !modelName.MatchString(in.Model) {
			apierr.Write(w, http.StatusBadRequest, "invalid_request_error", "bad_model", "Give a model name.")
			return
		}
		if err := cfg.Models.Check(r.Context()); err != nil {
			// The AI engine is still being set up: queue the model, so
			// nobody has to wait for one before choosing the other.
			if e := cfg.Engine; e != nil && (e.State().Active || e.State().Installed) {
				d.queue(in.Model, in.MakeDefault)
				writeJSON(w, http.StatusOK, d.state())
				return
			}
			writeErr(w, err)
			return
		}
		if err := d.start(cfg, in.Model, in.MakeDefault); err != nil {
			apierr.Write(w, http.StatusConflict, "conflict", "download_running", "Another model is already downloading.")
			return
		}
		writeJSON(w, http.StatusOK, d.state())
	})
	mux.HandleFunc("POST /admin/downloads/cancel", func(w http.ResponseWriter, r *http.Request) {
		d.stop()
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /admin/try", func(w http.ResponseWriter, r *http.Request) { tryIt(cfg, rt, w, r) })

	// Trace Engine's own copy of Ollama, so nobody leaves the app to get it.
	mux.HandleFunc("GET /admin/engine", func(w http.ResponseWriter, r *http.Request) {
		if cfg.Engine == nil {
			writeJSON(w, http.StatusOK, engine.State{})
			return
		}
		writeJSON(w, http.StatusOK, cfg.Engine.State())
	})
	mux.HandleFunc("POST /admin/engine/install", func(w http.ResponseWriter, r *http.Request) {
		if cfg.Engine == nil {
			apierr.Write(w, http.StatusNotFound, "not_found", "no_engine", "This gateway cannot set up the AI engine.")
			return
		}
		cfg.Engine.InstallInBackground(func() { engineReady(cfg, d) })
		writeJSON(w, http.StatusOK, cfg.Engine.State())
	})
	mux.HandleFunc("POST /admin/engine/cancel", func(w http.ResponseWriter, r *http.Request) {
		if cfg.Engine != nil {
			cfg.Engine.Cancel()
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	})
}
