// Package server assembles the gateway: the outer guard, key checking, the
// short list of allowed routes, and the proxy to the model server.
package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"

	"aigate/internal/apierr"
	"aigate/internal/auth"
	"aigate/internal/bigger"
	"aigate/internal/cloud"
	"aigate/internal/connect"
	"aigate/internal/engine"
	"aigate/internal/guard"
	"aigate/internal/jobs"
	"aigate/internal/models"
	"aigate/internal/ollama"
	"aigate/internal/pool"
	"aigate/internal/proxy"
	"aigate/internal/rules"
	"aigate/internal/store"
	"aigate/internal/usage"
)

// Models is what the gateway asks about Ollama and its models.
// *models.Manager is the real one.
type Models interface {
	Check(ctx context.Context) error
	Recheck()
	Models(ctx context.Context) ([]ollama.Model, error)
	Resolve(ctx context.Context, model string) (string, error)
	ResolveFor(ctx context.Context, model string, target int) (string, error)
}

// Config is what the gateway needs to run.
type Config struct {
	Port     int
	Upstream *url.URL
	Store    *store.Store
	Log      *slog.Logger
	// Models defaults to a manager for Upstream.
	Models Models
	// Flows holds connect requests; one is made if nil.
	Flows *connect.Flows
	// AdminSecret unlocks /admin/*. Empty means the admin routes are off.
	AdminSecret string
	// Ollama downloads models for the setup window; one is made for
	// Upstream if nil.
	Ollama *ollama.Client
	// Engine installs and runs Trace Engine's own copy of Ollama. Optional.
	Engine *engine.Supervisor
	// Pool is this computer's side of the pool. Nil leaves /admin/pool/*
	// off.
	Pool *pool.Node
	// Rules is this computer's sharing rules and their verdict. With a
	// Pool, it decides whether forwarded questions are taken and what the
	// status says. Nil: always sharing, at the default memory cap.
	Rules *rules.Watcher
	// System describes this computer; models.ThisMac if nil. Read once.
	System func() models.System
	// MemoryGB, when above 0 and below this computer's memory, replaces the
	// memory it reports to the pool and its caps are worked out from: it
	// can only lower it. For tests only (gatewayd --memory-gb).
	MemoryGB float64
	// Background, with a Pool, runs this computer's background download of
	// the pool's model in use until it ends, and whatever an extension runs
	// in the background. Nil: neither.
	Background context.Context
	// FreeDisk is the free space, in GB, where Ollama keeps its models;
	// models.FreeDiskGB(models.ModelsDir()) if nil.
	FreeDisk func() float64

	storage *storage // set by New
	// CanCombine, with a Pool, says whether this computer has the programs
	// to run a model together with others and they run here (llamacpp.Find
	// and llamacpp.Usable). Nil: false.
	CanCombine func() bool
	// Combine, with a Pool and Background, runs a model that fits no
	// single computer on several together. Nil: this computer never hosts
	// or helps (it still sends such a model's questions to a host).
	Combine *CombineOptions
	// StateDir is the gateway's state folder, for an extension that keeps
	// files of its own there. Empty: it keeps none.
	StateDir string

	// Cloud sends approved, scrubbed questions to an online model. Nil
	// means online models are unavailable.
	Cloud *cloud.Service

	// Bigger runs models too big for this computer's memory. Nil: off.
	Bigger Bigger

	dl  *downloads  // the one download slot, made by New
	big *biggerSide // nil without Bigger
}

// thisSystem is models.ThisMac, read once: it may ask nvidia-smi.
var thisSystem = sync.OnceValue(models.ThisMac)

// New returns the gateway's handler. Order matters: Host and Origin checks
// first, then the key check, then the body cap, then the route table and
// the proxy.
func New(cfg Config) http.Handler {
	if cfg.Pool != nil {
		cfg.storage = newStorage(cfg)
	}
	if cfg.Ollama == nil {
		cfg.Ollama = ollama.New(cfg.Upstream)
	}
	if cfg.Models == nil {
		m := models.New(cfg.Ollama)
		if sup := cfg.Engine; sup != nil {
			// With a managed copy installed, Ollama is "not running", not "not installed".
			m.Installed = func() bool { return models.OllamaOnDisk() || sup.State().Installed }
		}
		m.Memory = func() models.Memory {
			return models.Memory{GB: memoryGB(cfg, thisSystem), GPUGB: float64(thisSystem().GPUMemoryGB), Limit: sharedLimit(cfg)}
		}
		cfg.Models = m
	}
	if m, ok := cfg.Models.(*models.Manager); ok && m.Chosen == nil && cfg.Store != nil {
		m.Chosen = chosenRoom(cfg)
	}
	if cfg.FreeDisk == nil {
		cfg.FreeDisk = func() float64 { return models.FreeDiskGB(models.ModelsDir()) }
	}
	cfg.dl = &downloads{}
	if cfg.Bigger != nil {
		cfg.big = newBiggerSide(cfg)
		cfg.Models = turnedModels{cfg.Models, cfg.big}
	}
	var rt *router
	var jb *jobHost
	if cfg.Pool != nil {
		if extension.Setup != nil {
			extension.Setup(cfg)
		}
		rt = newRouter(cfg)
		rt.active.keep = func(app, by string, at time.Time) {
			if err := cfg.Store.AddAnswer(app, by, at); err != nil {
				rt.log("an answer could not be added to the history", "err", err)
			}
		}
		if cfg.Combine != nil && cfg.Combine.Runner != nil && cfg.Background != nil {
			rt.cmb = newCombiner(cfg, cfg.Pool, cfg.Combine.Runner)
			rt.cmb.rt = rt
		}
		if jb = newJobHost(cfg, rt); jb != nil {
			rt.jobs = jb
			cfg.Pool.SetJobs(jb)
		}
		cfg.Pool.SetStatusSource(rt.status)
		cfg.Pool.SetLocalChat(localChat(cfg, rt))
		if w := cfg.Rules; w != nil {
			// Checked before a forwarded question's body is read. Answers
			// already running finish; only new ones are refused.
			cfg.Pool.SetAccept(func() bool { ok, _ := w.Now(); return ok && !cfg.big.active() })
			followRules(cfg.Pool, w)
		}
		if cfg.Background != nil {
			f := newFetcher(cfg, rt)
			// A new model in use (or member) is looked at at once.
			cfg.Pool.OnChange(f.nudge)
			// So is a change in this computer's own rules verdict.
			if cfg.Rules != nil {
				cfg.Rules.OnChange(f.nudge)
			}
			if c := rt.cmb; c != nil {
				f.hostWants, c.fetchNow = c.wantsFile, f.nudge // before Run reads it
			}
			go f.Run(cfg.Background)
			if c := rt.cmb; c != nil {
				cfg.Pool.OnChange(c.nudge)
				if cfg.Rules != nil {
					cfg.Rules.OnChange(c.nudge)
				}
				go c.Run(cfg.Background)
			}
		}
	}
	forward := cfg.big.localTurn(proxy.New(cfg.Upstream, proxy.Options{
		OnError: upstreamError(cfg),
		Tap:     func(resp *http.Response) { tapUsage(cfg, resp) },
	}))
	if cfg.Pool != nil {
		// Phones reach these over the pool listener only, after the node's
		// phone key check; never on loopback.
		cfg.Pool.SetPhoneAPI(phoneHandler(cfg, forward, rt))
	}
	routes := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		noteGrant(r)
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/chat/completions":
			// Only the pool's member-checked route may mark a request
			// as forwarded; an app's own copy is dropped.
			r.Header.Del(pool.ForwardedHeader)
			chat(cfg, forward, rt, w, r)
		case r.Method == http.MethodPost && (r.URL.Path == "/v1/messages" || r.URL.Path == "/v1/responses"):
			agentAPI(cfg, forward, rt, w, r)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/messages/count_tokens":
			countTokens(w, r)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/models":
			listModels(cfg, rt, w, r)
		case jb != nil && (r.URL.Path == "/v1/jobs" || strings.HasPrefix(r.URL.Path, "/v1/jobs/")):
			jb.app(w, r)
		default:
			// Everything else, including Ollama's own management routes,
			// is deliberately not exposed.
			apierr.Write(w, http.StatusNotFound, "not_found", "unknown_route",
				"This gateway serves /v1/chat/completions, /v1/messages, /v1/responses and /v1/models.")
		}
	})
	if cfg.Flows == nil {
		cfg.Flows = connect.New(cfg.Store)
	}
	// The body is only read once the caller has shown a valid key.
	apps := auth.Middleware(cfg.Store, guard.BodyCap(guard.MaxBody, routes))
	oauth := guard.BodyCap(oauthMaxBody, oauthRoutes(cfg))
	admin := adminGate(cfg.AdminSecret, guard.BodyCap(oauthMaxBody, adminRoutes(cfg, rt)))
	// Jobs from this computer's own person: programs and inputs are larger
	// than the other admin routes take.
	var ownJobs http.Handler
	if jb != nil {
		ownJobs = adminGate(cfg.AdminSecret, guard.BodyCap(guard.MaxBody, http.StripPrefix("/admin", jb.routes(jobs.Who{All: true}))))
	}
	split := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case ownJobs != nil && (r.URL.Path == "/admin/v1/jobs" || strings.HasPrefix(r.URL.Path, "/admin/v1/jobs/")):
			ownJobs.ServeHTTP(w, r)
		case strings.HasPrefix(r.URL.Path, "/oauth/"):
			oauth.ServeHTTP(w, r)
		case strings.HasPrefix(r.URL.Path, "/admin/"):
			admin.ServeHTTP(w, r)
		default:
			apps.ServeHTTP(w, r)
		}
	})
	logged := accessLog(cfg.Log, guard.Gate(cfg.Port, split))
	if cfg.storage == nil {
		return logged
	}
	// Files on another computer. Their names are nobody's business, so these
	// requests are not logged; and they can be large, so they are not held
	// in memory as the others are.
	drive := guard.Gate(cfg.Port, http.HandlerFunc(cfg.storage.drive))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, drivePath) {
			drive.ServeHTTP(w, r)
			return
		}
		logged.ServeHTTP(w, r)
	})
}

// upstreamError answers when Ollama cannot be reached: the models check's
// problem if it has one, else a 502.
func upstreamError(cfg Config) func(w http.ResponseWriter, r *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		cfg.Models.Recheck()
		if err := cfg.Models.Check(r.Context()); err != nil {
			writeErr(w, err)
			return
		}
		apierr.Write(w, http.StatusBadGateway, "upstream_error", "ollama_unreachable",
			"Could not reach the AI engine. Try again.")
	}
}

// writeErr sends a models.Problem as it is, and anything else as a 502.
func writeErr(w http.ResponseWriter, err error) {
	var p *models.Problem
	if errors.As(err, &p) {
		apierr.Write(w, p.Status, p.Type, p.Code, p.Message)
		return
	}
	apierr.Write(w, http.StatusBadGateway, "upstream_error", "ollama_error", "The AI engine could not answer. Try again.")
}

// chat checks the request names a model, lets the router send it to a
// better-placed pool member, and otherwise maps the model if the context
// guard made a larger copy, asks for usage counts on streams, and forwards
// it to this computer's model server. Nothing else in the body changes.
//
// A request another member forwarded here (X-Trace-Forwarded: 1, set only
// by the pool's member-checked route) always runs here, so a question is
// never passed on twice.
func chat(cfg Config, forward http.Handler, rt *router, w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body) // already read into memory by the body cap
	if !gjson.ValidBytes(body) {
		apierr.Write(w, http.StatusBadRequest, "invalid_request_error", "invalid_json",
			"The request body is not valid JSON.")
		return
	}
	model := gjson.GetBytes(body, "model")
	if model.Type != gjson.String || model.Str == "" {
		apierr.Write(w, http.StatusBadRequest, "invalid_request_error", "missing_model",
			"The request does not name a model.")
		return
	}
	// "x" and "x:latest" are one model; the body keeps the app's name.
	asked := model.Str
	// An online model's name ("cloud/…") is not an Ollama name: left alone.
	if asked != DefaultAlias && !strings.HasPrefix(asked, cloud.Prefix) && !strings.HasPrefix(asked, bigger.Prefix) {
		asked = pool.CanonicalModel(asked)
	}
	forwarded := r.Header.Get(pool.ForwardedHeader) == "1"
	if !forwarded {
		r = withQuestion(r, body, model.Str)
	}
	r.Header.Del(pool.ForwardedHeader) // for the router only, never for Ollama
	// Online models answer only for this computer's own apps and phones,
	// never for a question another computer passed on: a personal plan
	// must not serve other people.
	online := asked
	// A phone gets one only when the extension allows it; its default
	// question is otherwise answered by the pool's own models.
	if ok, _ := phoneMayGoOnline(cfg, r.Context()); online == DefaultAlias && !forwarded && ok {
		if c, err := chosenModel(cfg, r.Context()); err == nil && strings.HasPrefix(c, cloud.Prefix) {
			online = c
		}
	}
	if strings.HasPrefix(online, cloud.Prefix) {
		if forwarded {
			apierr.Write(w, http.StatusForbidden, "permission_error", "cloud_not_shared",
				"Online models answer only on the computer that set them up.")
			return
		}
		cloudChat(cfg, rt, w, r, body, online)
		return
	}
	if asked == DefaultAlias && !forwarded {
		if m := biggerInUse(cfg); m != "" {
			asked = m
		}
	}
	if strings.HasPrefix(asked, bigger.Prefix) {
		if forwarded {
			apierr.Write(w, http.StatusForbidden, "permission_error", "bigger_not_shared",
				"That model answers only on the computer that has it.")
			return
		}
		biggerChat(cfg, rt, w, r, body, asked)
		return
	}
	if rt != nil && !forwarded {
		var handled bool
		if asked, handled = rt.route(cfg, w, r, body, asked); handled {
			return
		}
	}
	if rt != nil && rt.cmb != nil {
		if rt.cmb.serves(asked) {
			// This computer runs the model with others: its model server
			// for that answers.
			defer rt.running()()
			if pool.CanonicalModel(gjson.GetBytes(body, "model").Str) != asked {
				if b, err := sjson.SetBytes(body, "model", asked); err == nil {
					body = b
				}
			}
			rt.cmb.serve(cfg, rt, w, r, body, forwarded)
			return
		}
		if forwarded && rt.cmb.needsCombining(asked) {
			// Never loaded alone here: the asking computer asks another
			// or falls back.
			apierr.Write(w, http.StatusServiceUnavailable, "server_error", "not_ready", gettingReady)
			return
		}
	}
	defer rt.running()()
	if rt != nil && !forwarded {
		rt.answeredBy(r.Context(), thisComputer)
		rt.nameThis(w)
	}
	if asked == DefaultAlias {
		d, err := defaultModel(cfg, r.Context())
		if err != nil {
			writeErr(w, err)
			return
		}
		asked = d
	}
	if pool.CanonicalModel(model.Str) == asked {
		asked = model.Str // the app's own name, for Ollama
	}
	var name string
	var err error
	if coding(r) {
		name, err = cfg.Models.ResolveFor(r.Context(), asked, models.CodingContext)
	} else {
		name, err = cfg.Models.Resolve(r.Context(), asked)
	}
	if err != nil {
		if r.Context().Err() == nil {
			writeErr(w, err)
		}
		return
	}
	if name != model.Str {
		if body, err = sjson.SetBytes(body, "model", name); err != nil {
			apierr.Write(w, http.StatusInternalServerError, "server_error", "rewrite_failed", "The request could not be prepared.")
			return
		}
	}
	if gjson.GetBytes(body, "stream").Bool() && !gjson.GetBytes(body, "stream_options.include_usage").Exists() {
		if body, err = sjson.SetBytes(body, "stream_options.include_usage", true); err != nil {
			apierr.Write(w, http.StatusInternalServerError, "server_error", "rewrite_failed", "The request could not be prepared.")
			return
		}
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	r.ContentLength = int64(len(body))
	forward.ServeHTTP(w, r)
}

// localChat answers a chat request another pool member forwarded here. It
// runs the same preparation and proxy as /v1/chat/completions, but with no
// app key check and no usage tap: the computer the app asked counts usage
// against its own grant. The pool node reaches it only through its
// member-checked /pool/v1/chat route; it is never on the loopback routes.
func localChat(cfg Config, rt *router) http.Handler {
	forward := cfg.big.localTurn(proxy.New(cfg.Upstream, proxy.Options{
		OnError: upstreamError(cfg),
	}))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		out := r.Clone(r.Context())
		out.URL.Path, out.URL.RawPath, out.URL.RawQuery = "/v1/chat/completions", "", ""
		chat(cfg, forward, rt, w, out)
	})
}

// agentAPI forwards Anthropic Messages (Claude Code) and OpenAI Responses
// (Codex) requests, which Ollama answers itself. Only the model changes.
func agentAPI(cfg Config, forward http.Handler, rt *router, w http.ResponseWriter, r *http.Request) {
	body, ok := withModel(cfg, w, r, r.URL.Path == "/v1/messages")
	if !ok {
		return
	}
	if rt != nil {
		r = withQuestion(r, body, gjson.GetBytes(body, "model").Str)
		rt.answeredBy(r.Context(), thisComputer)
	}
	send(forward, w, r, body)
}

func send(forward http.Handler, w http.ResponseWriter, r *http.Request, body []byte) {
	r.Body = io.NopCloser(bytes.NewReader(body))
	r.ContentLength = int64(len(body))
	forward.ServeHTTP(w, r)
}

// withModel reads the body, checks it names a model, and puts in the name
// to send to Ollama: the user's default for "default" (and, when
// claudeNames is set, for Claude model names, which Claude Code asks for
// on its own), then the copy with enough context. It writes the error and
// returns false if the request cannot go on.
func withModel(cfg Config, w http.ResponseWriter, r *http.Request, claudeNames bool) ([]byte, bool) {
	body, _ := io.ReadAll(r.Body) // already read into memory by the body cap
	if !gjson.ValidBytes(body) {
		apierr.Write(w, http.StatusBadRequest, "invalid_request_error", "invalid_json",
			"The request body is not valid JSON.")
		return nil, false
	}
	model := gjson.GetBytes(body, "model")
	if model.Type != gjson.String || model.Str == "" {
		apierr.Write(w, http.StatusBadRequest, "invalid_request_error", "missing_model",
			"The request does not name a model.")
		return nil, false
	}
	asked := model.Str
	if strings.HasPrefix(asked, bigger.Prefix) {
		apierr.Write(w, http.StatusBadRequest, "invalid_request_error", "chat_only",
			"That model answers in chats. Choose another one here.")
		return nil, false
	}
	if asked == DefaultAlias || (claudeNames && strings.HasPrefix(asked, "claude-")) {
		d, err := defaultModel(cfg, r.Context())
		if err != nil {
			writeErr(w, err)
			return nil, false
		}
		asked = d
	}
	var name string
	var err error
	if coding(r) {
		name, err = cfg.Models.ResolveFor(r.Context(), asked, models.CodingContext)
	} else {
		name, err = cfg.Models.Resolve(r.Context(), asked)
	}
	if err != nil {
		if r.Context().Err() == nil {
			writeErr(w, err)
		}
		return nil, false
	}
	if name != model.Str {
		if body, err = sjson.SetBytes(body, "model", name); err != nil {
			apierr.Write(w, http.StatusInternalServerError, "server_error", "rewrite_failed", "The request could not be prepared.")
			return nil, false
		}
	}
	return body, true
}

// CodingTools are app names for coding tools, whose keys a developer makes
// with `gatewayctl key create --name "Claude Code"`. They get the larger
// coding context on every route.
var CodingTools = []string{"Claude Code", "Codex", "opencode"}

// coding reports whether a request needs the coding context: the agent
// routes always do, and so does any request from a coding tool.
func coding(r *http.Request) bool {
	if r.URL.Path != "/v1/chat/completions" {
		return true
	}
	_, ok := codingApp(r)
	return ok
}

// codingApp is the coding tool a request comes from, if it is one.
func codingApp(r *http.Request) (string, bool) {
	if g, ok := auth.GrantFrom(r.Context()); ok {
		for _, t := range CodingTools {
			if strings.EqualFold(g.AppName, t) { // people type these names too
				return t, true
			}
		}
	}
	return "", false
}

// countTokens answers Claude Code's token count with an estimate (about
// four characters a token), as Ollama has no such route.
func countTokens(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	n := 0
	for _, part := range []string{"system", "messages", "tools"} {
		n += len(gjson.GetBytes(body, part).Raw)
	}
	writeJSON(w, http.StatusOK, map[string]int{"input_tokens": (n + 3) / 4})
}

type modelEntry struct {
	ID      string `json:"id"`
	Object  string `json:"object"`
	Created int64  `json:"created"`
	OwnedBy string `json:"owned_by"`
	// Name is a label to show for an online model, such as "Claude plan · sonnet".
	Name string `json:"name,omitempty"`
	// Computers are the ones that have the model, this one first.
	Computers []string `json:"computers,omitempty"`
	// Default marks the one "default" gives.
	Default bool `json:"default,omitempty"`
	// ContextLength is the room the model has, in tokens. Left out when it
	// isn't known, as for an online model.
	ContextLength int `json:"context_length,omitempty"`
}

// listModels answers /v1/models itself, so models the gateway made stay
// hidden and the answer is quick.
func listModels(cfg Config, rt *router, w http.ResponseWriter, r *http.Request) {
	list, err := cfg.Models.Models(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	out := struct {
		Object string       `json:"object"`
		Data   []modelEntry `json:"data"`
		// NotReady are the other computers that can't answer now, and why.
		NotReady []notReady `json:"not_ready,omitempty"`
	}{Object: "list", Data: []modelEntry{}}
	def := ModelInUse(cfg.Store, cfg.Pool)
	others := membersModels(cfg)
	for _, m := range orderDefaultFirst(list, def) {
		on := others[pool.CanonicalModel(m.Name)]
		delete(others, pool.CanonicalModel(m.Name))
		if cfg.Pool != nil {
			_, name := cfg.Pool.Self()
			on = append([]string{name}, on...)
		}
		out.Data = append(out.Data, modelEntry{ID: m.Name, Object: "model", OwnedBy: "local", Computers: on})
	}
	// What only the other computers have, so an app can ask for it by name.
	for _, name := range slices.Sorted(maps.Keys(others)) {
		out.Data = append(out.Data, modelEntry{ID: name, Object: "model", OwnedBy: "local", Computers: others[name]})
	}
	out.NotReady = notReadyNow(cfg)
	out.Data = append(out.Data, biggerModels(cfg)...)
	out.Data = append(out.Data, cloudModels(cfg)...)
	// An online or bigger model picked as the one in use is what "default"
	// gives. A phone that may not go online gets the pool's own model.
	if c, err := chosenModel(cfg, r.Context()); err == nil {
		online, _ := phoneMayGoOnline(cfg, r.Context())
		if strings.HasPrefix(c, cloud.Prefix) && online || strings.HasPrefix(c, bigger.Prefix) {
			def = pool.CanonicalModel(c)
		}
	}
	has := func(e modelEntry) bool { return pool.CanonicalModel(e.ID) == def }
	if def != "" && !slices.ContainsFunc(out.Data, has) {
		// Nothing can answer with it now: mark the one standing in.
		if d, err := defaultModel(cfg, r.Context()); err == nil {
			def = pool.CanonicalModel(d)
		}
	}
	for i := range out.Data {
		out.Data[i].Default = def != "" && has(out.Data[i])
	}
	addRoom(cfg, rt, r, out.Data)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

// notReady is another computer that can't answer now. Why is "away", or why
// it isn't sharing (rules.Why).
type notReady struct {
	Name string `json:"name"`
	Why  string `json:"why"`
}

func notReadyNow(cfg Config) []notReady {
	if cfg.Pool == nil || cfg.Pool.Paused() {
		return nil
	}
	var out []notReady
	for _, ms := range cfg.Pool.Live() {
		switch {
		case awake(ms):
		case ms.Away:
			out = append(out, notReady{ms.Member.Name, "away"})
		default:
			out = append(out, notReady{ms.Member.Name, string(ms.Status.Why)})
		}
	}
	return out
}

// membersModels is every model the other computers could answer with now,
// with the names of those that have it.
func membersModels(cfg Config) map[string][]string {
	out := map[string][]string{}
	if cfg.Pool == nil || cfg.Pool.Paused() {
		return out
	}
	for _, ms := range cfg.Pool.Live() {
		if !awake(ms) {
			continue
		}
		for _, m := range ms.Status.Models {
			if validModel(m.Name) && fits(ms.Status, m.Name) {
				out[m.Name] = append(out[m.Name], ms.Member.Name)
			}
		}
	}
	return out
}

// DefaultAlias is a model name apps may send to get whatever model the user
// chose in Trace Engine.
const DefaultAlias = "default"

const defaultModelKey = pool.LocalModelKey

// ModelInUse is the model in use: the one the extension has chosen for
// every computer, if it has, else the pool's or this computer's own choice
// (modelInUse). n may be nil.
func ModelInUse(st *store.Store, n *pool.Node) string {
	if n != nil && extension.ModelInUse != nil {
		if m := extension.ModelInUse(n); m != "" {
			return pool.CanonicalModel(m)
		}
	}
	return modelInUse(st)
}

// modelRefusal is why the model in use is not this computer's to change,
// nil when it is.
func modelRefusal(n *pool.Node) *pool.Refusal {
	if n == nil || extension.ModelRefusal == nil {
		return nil
	}
	return extension.ModelRefusal(n)
}

// modelInUse is the chosen model: the pool's while this computer is in a
// pool and the pool has one, else this computer's own choice.
func modelInUse(st *store.Store) string {
	if inPool(st) {
		if v, at, err := st.PoolSetting(pool.ModelInUseKey); err == nil && !at.IsZero() {
			return pool.CanonicalModel(v)
		}
	}
	v, _ := st.Setting(defaultModelKey)
	return pool.CanonicalModel(v)
}

// setModelInUse saves the chosen model as this computer's own choice and as
// the pool's, dated now, in a pool or not, so the latest choice is always the
// pool value and spreads to the other members.
func setModelInUse(st *store.Store, model string) error {
	return pool.SetModelInUse(st, model, time.Now())
}

// inPool reports whether this computer has paired with any other.
func inPool(st *store.Store) bool {
	ms, err := st.Members()
	return err == nil && len(ms) > 0
}

// orderDefaultFirst puts the chosen default model first, so apps that take
// the first model get the user's choice.
func orderDefaultFirst(list []ollama.Model, def string) []ollama.Model {
	out := make([]ollama.Model, 0, len(list))
	for _, m := range list {
		if m.Name == def {
			out = append(out, m)
		}
	}
	for _, m := range list {
		if m.Name != def {
			out = append(out, m)
		}
	}
	return out
}

// onlineModelKey holds an online model ("cloud/…") picked as the model in
// use. It is this computer's own choice, apart from the model in use the
// pool shares: a personal online plan must never spread to other computers.
const onlineModelKey = "online_model_in_use"

// chosenModel is the model in use for chat: an online model if the person
// picked one on this computer and Online is ready, else the model in use
// when it is on another computer, asleep or not, else defaultModel.
func chosenModel(cfg Config, ctx context.Context) (string, error) {
	if def, _ := cfg.Store.Setting(onlineModelKey); strings.HasPrefix(def, cloud.Prefix) && cfg.Cloud != nil {
		if st := cfg.Cloud.Settings(); st.Ready() {
			// Always the full name (cloud/<account>/<model>), also for a
			// choice saved under the older short name.
			if acct, model, ok := st.Find(strings.TrimPrefix(def, cloud.Prefix)); ok {
				return cloud.Prefix + acct.ID + "/" + model, nil
			}
		}
	}
	if m := biggerInUse(cfg); m != "" {
		return m, nil
	}
	if m := ModelInUse(cfg.Store, cfg.Pool); m != "" && cfg.Pool != nil {
		list, err := cfg.Models.Models(ctx)
		here := err == nil && slices.ContainsFunc(list, func(l ollama.Model) bool { return pool.CanonicalModel(l.Name) == m })
		if !here && slices.ContainsFunc(cfg.Pool.Live(), func(ms pool.MemberStatus) bool { return hasModel(ms.Status, m) }) {
			return m, nil
		}
	}
	return defaultModel(cfg, ctx)
}

// defaultModel is the user's chosen model on this computer (or the pool's)
// if it is still installed, else the first chat model. It never names an
// online model.
func defaultModel(cfg Config, ctx context.Context) (string, error) {
	list, err := cfg.Models.Models(ctx)
	if err != nil {
		return "", err
	}
	if len(list) == 0 {
		return "", &models.Problem{Status: 404, Type: "invalid_request_error", Code: "model_not_found",
			Message: "No model is installed. Open Trace Engine to download one."}
	}
	def := ModelInUse(cfg.Store, cfg.Pool)
	first := orderDefaultFirst(list, def)[0].Name
	if def == "" || cfg.Pool == nil || pool.CanonicalModel(first) == def {
		return first, nil
	}
	// Chosen and not here: the same stand-in the router uses.
	have := make([]pool.ModelInfo, len(list))
	for i, m := range list {
		have[i] = pool.ModelInfo{Name: m.Name, SizeBytes: m.Size}
	}
	return standIn(have, sizeOf(def, pool.Status{}, cfg.Pool.Live()), memoryGB(cfg, thisSystem)), nil
}

// tapUsage counts tokens on chat replies, per grant or phone. Only counts
// are kept.
func tapUsage(cfg Config, resp *http.Response) {
	if resp.Request == nil {
		return
	}
	switch resp.Request.URL.Path {
	case "/v1/chat/completions", "/v1/messages", "/v1/responses":
	default:
		return
	}
	id, ok := usageID(resp.Request.Context())
	if !ok {
		return
	}
	sse := strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream")
	resp.Body = usage.Tap(resp.Body, sse, func(c usage.Counts) {
		if err := cfg.Store.AddUsage(id, c.PromptTokens, c.CompletionTokens); err != nil && cfg.Log != nil {
			cfg.Log.Warn("could not record usage", "grant", id, "err", err)
		}
	})
}

// reqInfo carries the grant ID from deep in the chain back out to the
// access log.
type reqInfo struct{ grantID string }

type infoKey struct{}

func noteGrant(r *http.Request) {
	if info, ok := r.Context().Value(infoKey{}).(*reqInfo); ok {
		if g, ok := auth.GrantFrom(r.Context()); ok {
			info.grantID = g.ID
		}
	}
}

// statusWriter remembers the status code. Unwrap lets the proxy reach the
// real writer to flush stream chunks.
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (s *statusWriter) WriteHeader(code int) {
	if s.status == 0 {
		s.status = code
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusWriter) Write(b []byte) (int, error) {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	return s.ResponseWriter.Write(b)
}

func (s *statusWriter) Unwrap() http.ResponseWriter { return s.ResponseWriter }

// accessLog records method, path, status, grant and duration. It never
// records the query string, headers or any body.
func accessLog(log *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		info := &reqInfo{}
		sw := &statusWriter{ResponseWriter: w}
		next.ServeHTTP(sw, r.WithContext(context.WithValue(r.Context(), infoKey{}, info)))
		// The app asks for its own pages every few seconds, all day.
		level := slog.LevelInfo
		if sw.status < 400 && strings.HasPrefix(r.URL.Path, "/admin/") || r.URL.Path == "/" {
			level = slog.LevelDebug
		}
		log.Log(r.Context(), level, "request",
			"method", r.Method,
			"path", r.URL.Path,
			"status", sw.status,
			"grant", info.grantID,
			"ms", time.Since(start).Milliseconds(),
		)
	})
}
