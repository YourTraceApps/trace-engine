package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tidwall/gjson"

	"aigate/internal/apierr"
	"aigate/internal/auth"
	"aigate/internal/cloak"
	"aigate/internal/cloud"
	"aigate/internal/pool"
)

// findTimeout bounds the local model's look for names.
const findTimeout = 90 * time.Second

// findChunk is how much text the local model reads at once.
const findChunk = 6000

// cloudChat answers a request for a cloud/ model: scrub, ask the person,
// send, put the details back.
func cloudChat(cfg Config, rt *router, w http.ResponseWriter, r *http.Request, body []byte, asked string) {
	if cfg.Cloud == nil {
		apierr.Write(w, http.StatusForbidden, "permission_error", "cloud_off",
			"Online models are off in Trace Engine.")
		return
	}
	if ok, why := phoneMayGoOnline(cfg, r.Context()); !ok {
		apierr.Write(w, http.StatusForbidden, "permission_error", "cloud_not_allowed", why)
		return
	}
	st := cfg.Cloud.Settings()
	if !st.Ready() {
		apierr.Write(w, http.StatusForbidden, "permission_error", "cloud_off",
			"Online models are off in Trace Engine. Turn them on in Settings › Models.")
		return
	}
	name := strings.TrimPrefix(asked, cloud.Prefix)
	acct, model, ok := st.Find(name)
	if !ok {
		apierr.Write(w, http.StatusNotFound, "invalid_request_error", "model_not_found",
			"That online model is not on Trace Engine's list. Add it in Settings › Models.")
		return
	}
	name = acct.ID + "/" + model
	p, err := cloud.Prepare(r.Context(), body, model, localFinder(cfg))
	if errors.Is(err, cloud.ErrNeedsText) {
		apierr.Write(w, http.StatusBadRequest, "invalid_request_error", "cloud_needs_text",
			"Online models take text only through Trace Engine, so pictures, audio and files stay here.")
		return
	}
	if err != nil {
		apierr.Write(w, http.StatusBadRequest, "invalid_request_error", "invalid_request", err.Error())
		return
	}
	app := ""
	g, hasGrant := auth.GrantFrom(r.Context())
	if hasGrant {
		app = g.AppName
	}
	// A phone may belong to anyone in the pool, so its questions always wait
	// for the person at this computer, whatever the setting: a personal plan
	// must not quietly answer someone else.
	mustAsk := false
	if ph, ok := pool.PhoneFrom(r.Context()); ok {
		app, mustAsk = "Trace Chat on "+ph.Name, true
	}
	q := &cloud.Send{App: app, Model: name, Messages: p.Preview, Swaps: p.Redactor.Swaps(), NamesChecked: p.NamesChecked}
	// The app's own setting, if the person gave it one in Apps.
	if hasGrant && !mustAsk {
		switch appOnlinePolicy(cfg, g.ID) {
		case policyBlock:
			apierr.Write(w, http.StatusForbidden, "permission_error", "cloud_not_allowed",
				g.AppName+" isn't allowed to use online models. Change that in Trace Engine › Settings › Apps.")
			return
		case policyAllow:
			st.SendWithoutAsking = true
		case policyAsk:
			st.SendWithoutAsking = false
		}
	}
	var askErr error
	if !st.SendWithoutAsking || mustAsk {
		askErr = cfg.Cloud.Ask(r.Context(), q)
	}
	switch err := askErr; {
	case errors.Is(err, cloud.ErrTooMany):
		apierr.Write(w, http.StatusTooManyRequests, "rate_limit_error", "cloud_busy",
			"Several questions are already waiting for approval in Trace Engine.")
		return
	case errors.Is(err, cloud.ErrDenied):
		apierr.Write(w, http.StatusForbidden, "permission_error", "cloud_denied",
			"The question was not sent. It needs approval in Trace Engine first.")
		return
	case err != nil:
		return // the app went away
	}

	raw, err := cfg.Cloud.Forward(r.Context(), acct, p.Body)
	entry := cloud.LogEntry{Time: time.Now().UTC(), App: app, Model: name, Swaps: p.Redactor.Counts(), Status: http.StatusOK, Text: previewText(p.Preview)}
	if err != nil {
		var ue *cloud.UpstreamError
		entry.Status = http.StatusBadGateway
		if errors.As(err, &ue) && ue.Status != 0 {
			entry.Status = ue.Status
		}
		_ = cfg.Cloud.Log(entry)
		if r.Context().Err() == nil {
			apierr.Write(w, http.StatusBadGateway, "upstream_error", "cloud_error", "The online service said: "+err.Error())
		}
		return
	}
	if rt != nil {
		rt.active.add(r.Context(), byOnline)
	}
	if err := cfg.Cloud.Log(entry); err != nil && cfg.Log != nil {
		cfg.Log.Warn("could not write the cloud log", "err", err)
	}
	reply, err := p.Finish(raw)
	if err != nil {
		apierr.Write(w, http.StatusBadGateway, "upstream_error", "cloud_error", err.Error())
		return
	}
	if hasGrant {
		u := gjson.GetBytes(reply, "usage")
		_ = cfg.Store.AddUsage(g.ID, u.Get("prompt_tokens").Int(), u.Get("completion_tokens").Int())
	}
	w.Header().Set("Cache-Control", "no-store")
	if p.Stream {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(cloud.AsStream(reply))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(reply)
}

func previewText(msgs []cloud.PreviewMessage) string {
	var b strings.Builder
	for _, m := range msgs {
		b.WriteString(m.Role)
		b.WriteString(": ")
		b.WriteString(m.Text)
		b.WriteString("\n\n")
	}
	return strings.TrimSpace(b.String())
}

// cloudSettings is the saved Online settings, or the zero value (off) when
// online models are unavailable.
func cloudSettings(cfg Config) cloud.Settings {
	if cfg.Cloud == nil {
		return cloud.Settings{}
	}
	return cfg.Cloud.Settings()
}

// cloudModels lists the allowed online models, for /v1/models.
func cloudModels(cfg Config) []modelEntry {
	if cfg.Cloud == nil {
		return nil
	}
	st := cfg.Cloud.Settings()
	if !st.Ready() {
		return nil
	}
	var out []modelEntry
	for _, n := range st.Names() {
		acct, model, _ := st.Find(n)
		out = append(out, modelEntry{ID: cloud.Prefix + n, Object: "model", OwnedBy: "cloud",
			Name: accountLabel(acct) + " · " + model})
	}
	return out
}

// accountLabel names an online service for people to read.
func accountLabel(a cloud.Account) string {
	if a.Name != "" {
		return a.Name
	}
	switch a.Provider {
	case cloud.ClaudeCode:
		return "Claude plan"
	case cloud.Codex:
		return "ChatGPT plan"
	case "openai":
		return "OpenAI"
	case "anthropic":
		return "Anthropic"
	case "google":
		return "Google"
	case "openrouter":
		return "OpenRouter"
	}
	if u, err := url.Parse(a.BaseURL); err == nil && u.Hostname() != "" && net.ParseIP(u.Hostname()) == nil {
		return u.Hostname()
	}
	return "Online"
}

const findPrompt = `List every detail in the text below that could identify a person or organisation: names of people, names of companies and organisations, street addresses, and account, case, policy or reference numbers.
Copy each one exactly as it is written in the text. Leave out ordinary words, job titles, dates and amounts.
Answer with JSON only, in this shape: {"items":[{"text":"...","kind":"PERSON|ORG|ADDRESS|DETAIL"}]}. If there are none, answer {"items":[]}.

Text:
`

// localFinder asks the smallest installed model to list names and other
// details. It returns nil if Ollama is not answering, so the window says
// names were not checked.
func localFinder(cfg Config) cloud.Finder {
	return func(ctx context.Context, text string) ([]cloak.Item, error) {
		if err := cfg.Models.Check(ctx); err != nil {
			return nil, err
		}
		// The smallest model: listing names is easy, and a big model
		// would keep the person waiting before the window even opens.
		model, err := smallestModel(cfg, ctx)
		if err != nil {
			return nil, err
		}
		if model, err = cfg.Models.Resolve(ctx, model); err != nil {
			return nil, err
		}
		ctx, cancel := context.WithTimeout(ctx, findTimeout)
		defer cancel()
		var all []cloak.Item
		for _, chunk := range chunks(text, findChunk) {
			items, err := findIn(ctx, cfg, model, chunk)
			if err != nil {
				return nil, err
			}
			all = append(all, items...)
		}
		return all, nil
	}
}

func chunks(s string, n int) []string {
	var out []string
	for len(s) > n {
		cut := strings.LastIndexAny(s[:n], "\n ")
		if cut <= 0 {
			cut = n
			for cut > 0 && !utf8.RuneStart(s[cut]) {
				cut--
			}
		}
		out = append(out, s[:cut])
		s = s[cut:]
	}
	return append(out, s)
}

func findIn(ctx context.Context, cfg Config, model, text string) ([]cloak.Item, error) {
	// Ollama's own chat route, so reasoning models can be told not to
	// think first; forced-JSON output is not on every runner, so the JSON is
	// read out of the reply instead.
	msg := map[string]any{
		"model":    model,
		"stream":   false,
		"think":    false,
		"options":  map[string]any{"temperature": 0},
		"messages": []map[string]string{{"role": "user", "content": findPrompt + text}},
	}
	raw, status, err := postJSON(ctx, cfg.Upstream.JoinPath("/api/chat").String(), msg)
	if err == nil && status/100 != 2 {
		delete(msg, "think") // older Ollama refuses it for models that never think
		raw, status, err = postJSON(ctx, cfg.Upstream.JoinPath("/api/chat").String(), msg)
	}
	if err != nil {
		return nil, err
	}
	if status/100 != 2 {
		return nil, errors.New("the local model could not answer")
	}
	return parseItems(gjson.GetBytes(raw, "message.content").String())
}

func postJSON(ctx context.Context, url string, v any) ([]byte, int, error) {
	body, _ := json.Marshal(v)
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return raw, resp.StatusCode, nil
}

// parseItems reads {"items":[...]} out of a reply that may wrap it in a
// code fence or a sentence.
func parseItems(content string) ([]cloak.Item, error) {
	start, end := strings.Index(content, "{"), strings.LastIndex(content, "}")
	if start < 0 || end < start {
		return nil, errors.New("the local model's list was not JSON")
	}
	var out struct {
		Items []cloak.Item `json:"items"`
	}
	if err := json.Unmarshal([]byte(content[start:end+1]), &out); err != nil {
		return nil, errors.New("the local model's list was not JSON")
	}
	return out.Items, nil
}

// cloudSettingsView is the settings as the app shows them: never a key.
type cloudSettingsView struct {
	Enabled bool `json:"enabled"`
	// SendWithoutAsking is the person's choice to skip the approval window.
	// Scrubbing and the log stay on.
	SendWithoutAsking bool          `json:"send_without_asking"`
	Accounts          []accountView `json:"accounts"`
}

type accountView struct {
	ID       string   `json:"id"`
	Provider string   `json:"provider"`
	Name     string   `json:"name"`
	BaseURL  string   `json:"base_url"`
	Models   []string `json:"models"`
	HasKey   bool     `json:"has_key"`
}

func viewOf(st cloud.Settings) cloudSettingsView {
	out := cloudSettingsView{Enabled: st.Enabled, SendWithoutAsking: st.SendWithoutAsking, Accounts: []accountView{}}
	for _, a := range st.Accounts {
		m := a.Models
		if m == nil {
			m = []string{}
		}
		out.Accounts = append(out.Accounts, accountView{ID: a.ID, Provider: a.Provider, Name: accountLabel(a),
			BaseURL: a.BaseURL, Models: m, HasKey: a.APIKey != ""})
	}
	return out
}

// cloudRoutes adds the admin routes for online models.
func cloudRoutes(cfg Config, mux *http.ServeMux) {
	off := func(w http.ResponseWriter) bool {
		if cfg.Cloud == nil {
			apierr.Write(w, http.StatusNotFound, "not_found", "cloud_unavailable", "Online models are not available in this build.")
			return true
		}
		return false
	}
	mux.HandleFunc("GET /admin/cloud", func(w http.ResponseWriter, r *http.Request) {
		if off(w) {
			return
		}
		writeJSON(w, http.StatusOK, viewOf(cfg.Cloud.Settings()))
	})
	mux.HandleFunc("POST /admin/cloud", func(w http.ResponseWriter, r *http.Request) {
		if off(w) {
			return
		}
		var u cloud.Update
		if err := json.NewDecoder(r.Body).Decode(&u); err != nil {
			apierr.Write(w, http.StatusBadRequest, "invalid_request_error", "invalid_json", "The request body is not valid JSON.")
			return
		}
		st, err := cfg.Cloud.Save(u)
		if err != nil {
			apierr.Write(w, http.StatusBadRequest, "invalid_request_error", "invalid_settings", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, viewOf(st))
	})
	// Checks a key before it is saved, and lists the models it can use.
	mux.HandleFunc("POST /admin/cloud/check", func(w http.ResponseWriter, r *http.Request) {
		if off(w) {
			return
		}
		var in struct {
			Account  string `json:"account"` // an empty key means this one's
			Provider string `json:"provider"`
			BaseURL  string `json:"base_url"`
			APIKey   string `json:"api_key"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		if cloud.IsSubscription(in.Provider) {
			if err := cfg.Cloud.CheckSubscription(r.Context(), in.Provider); err != nil {
				apierr.Write(w, http.StatusBadRequest, "invalid_request_error", "key_check_failed", err.Error())
				return
			}
			writeJSON(w, http.StatusOK, map[string][]string{"models": cloud.SubscriptionModels(in.Provider)})
			return
		}
		if in.APIKey == "" {
			for _, a := range cfg.Cloud.Settings().Accounts {
				// A saved key only ever goes to the address it was saved with.
				if a.BaseURL == in.BaseURL && a.APIKey != "" && (in.Account == "" || a.ID == in.Account) {
					in.APIKey = a.APIKey // listing again with the saved key
				}
			}
		}
		list, err := cfg.Cloud.ListModels(r.Context(), in.BaseURL, in.APIKey)
		if err != nil {
			apierr.Write(w, http.StatusBadRequest, "invalid_request_error", "key_check_failed", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string][]string{"models": list})
	})
	mux.HandleFunc("GET /admin/cloud/pending", func(w http.ResponseWriter, r *http.Request) {
		if off(w) {
			return
		}
		writeJSON(w, http.StatusOK, cfg.Cloud.Pending())
	})
	decide := func(send bool) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if off(w) {
				return
			}
			if err := cfg.Cloud.Decide(r.PathValue("id"), send); err != nil {
				apierr.Write(w, http.StatusNotFound, "invalid_request_error", "no_such_question", "That question is no longer waiting.")
				return
			}
			w.WriteHeader(http.StatusNoContent)
		}
	}
	mux.HandleFunc("POST /admin/cloud/pending/{id}/send", decide(true))
	mux.HandleFunc("POST /admin/cloud/pending/{id}/deny", decide(false))
	mux.HandleFunc("GET /admin/cloud/log", func(w http.ResponseWriter, r *http.Request) {
		if off(w) {
			return
		}
		writeJSON(w, http.StatusOK, cfg.Cloud.Recent(50))
	})
}

// An app's own online setting, made in Apps. Unset follows the global
// "Ask me before each question".
const (
	policyDefault = ""
	policyAsk     = "ask"
	policyAllow   = "allow"
	policyBlock   = "block"
)

func appOnlinePolicy(cfg Config, grantID string) string {
	v, _ := cfg.Store.Setting("online_policy:" + grantID)
	return v
}

// appRoutes adds an app's details: its use by day, and its online setting.
func appRoutes(cfg Config, mux *http.ServeMux) {
	mux.HandleFunc("GET /admin/apps/{id}/usage", func(w http.ResponseWriter, r *http.Request) {
		days, err := cfg.Store.UsageByDay(r.PathValue("id"), 14, time.Now())
		if err != nil {
			apierr.Write(w, http.StatusInternalServerError, "server_error", "state_unavailable", "Couldn't read this app's use.")
			return
		}
		writeJSON(w, http.StatusOK, days)
	})
	mux.HandleFunc("GET /admin/apps/{id}/jobs", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]bool{"allowed": appMayRunJobs(cfg, r.PathValue("id"))})
	})
	mux.HandleFunc("POST /admin/apps/{id}/jobs", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Allowed *bool `json:"allowed"`
		}
		if json.NewDecoder(r.Body).Decode(&in) != nil || in.Allowed == nil {
			apierr.Write(w, http.StatusBadRequest, "invalid_request_error", "bad_request", "Say whether this app may run jobs.")
			return
		}
		if err := setAppMayRunJobs(cfg, r.PathValue("id"), *in.Allowed); err != nil {
			apierr.Write(w, http.StatusInternalServerError, "server_error", "save_failed", "Couldn't save that.")
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"allowed": *in.Allowed})
	})
	mux.HandleFunc("GET /admin/apps/{id}/online", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"policy": appOnlinePolicy(cfg, r.PathValue("id"))})
	})
	mux.HandleFunc("POST /admin/apps/{id}/online", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Policy string `json:"policy"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		switch in.Policy {
		case policyDefault, policyAsk, policyAllow, policyBlock:
		default:
			apierr.Write(w, http.StatusBadRequest, "invalid_request_error", "bad_policy", "Choose ask, allow or block.")
			return
		}
		if err := cfg.Store.SetSetting("online_policy:"+r.PathValue("id"), in.Policy); err != nil {
			apierr.Write(w, http.StatusInternalServerError, "server_error", "save_failed", "Couldn't save that.")
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"policy": in.Policy})
	})
}
