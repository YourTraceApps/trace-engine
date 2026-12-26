package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"sort"
	"strings"

	"github.com/tidwall/gjson"

	"aigate/internal/apierr"
	"aigate/internal/auth"
	"aigate/internal/brand"
	"aigate/internal/pool"
)

// phoneHandler serves the two routes a phone may use, behind the pool
// node's phone key check, waking gate and body cap (pool.SetPhoneAPI). A
// phone's question enters the router exactly as an app's on this computer
// does: this computer counts as local, and each member's sharing rules
// apply as for apps. Usage is counted under "phone:" + the phone's ID.
func phoneHandler(cfg Config, forward http.Handler, rt *router) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/phone/v1/chat/completions":
			phoneChat(cfg, forward, rt, w, r)
		case r.Method == http.MethodGet && r.URL.Path == "/phone/v1/models":
			phoneModels(cfg, rt, w, r)
		default:
			apierr.Write(w, http.StatusNotFound, "invalid_request_error", "not_found",
				brand.Name+" can't do that.")
		}
	})
}

func phoneBadRequest(w http.ResponseWriter) {
	apierr.Write(w, http.StatusBadRequest, "invalid_request_error", "bad_request",
		"Trace Chat sent a request "+brand.Name+" could not read.")
}

// phoneChat checks the body names a model, then hands it to chat as an
// app's request to /v1/chat/completions.
func phoneChat(cfg Config, forward http.Handler, rt *router, w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body) // already read into memory by the node's body cap
	if !gjson.ValidBytes(body) {
		phoneBadRequest(w)
		return
	}
	if m := gjson.GetBytes(body, "model"); m.Type != gjson.String || m.Str == "" {
		phoneBadRequest(w)
		return
	}
	out := r.Clone(r.Context())
	out.URL.Path, out.URL.RawPath, out.URL.RawQuery = "/v1/chat/completions", "", ""
	// Only the pool's member-checked route may mark a request as
	// forwarded, and the phone's key goes no further.
	out.Header.Del(pool.ForwardedHeader)
	out.Header.Del("Authorization")
	out.Body = io.NopCloser(bytes.NewReader(body))
	out.ContentLength = int64(len(body))
	pw := &phoneWriter{ResponseWriter: w, name: computerName(cfg)}
	chat(cfg, forward, rt, pw, out)
	pw.finish()
}

func computerName(cfg Config) string {
	if cfg.Pool != nil {
		if _, name := cfg.Pool.Self(); name != "" {
			return name
		}
	}
	return thisComputer
}

// namesRuntime reports whether text names the model server or its files.
func namesRuntime(s string) bool {
	l := strings.ToLower(s)
	return strings.Contains(l, "ollama") || strings.Contains(l, "llama.cpp") || strings.Contains(l, "gguf") || strings.Contains(l, "llama runner") || strings.Contains(l, "magnitude")
}

// phoneWriter keeps the model server's name off a phone's screen. An error
// reply naming it (or with an ollama_* code) is replaced by phone copy with
// the same code and type; an error event inside a stream becomes the
// "went to sleep" line the pool already uses. Everything else passes on.
type phoneWriter struct {
	http.ResponseWriter
	name   string
	status int
	held   bytes.Buffer // an error reply, held until it is complete
	hold   bool
}

// Unwrap leaves other controls (deadlines) to the real writer. Flushing is
// answered here, so a held error status is never committed by a flush.
func (p *phoneWriter) Unwrap() http.ResponseWriter { return p.ResponseWriter }

// FlushError does nothing while an error reply is held, and flushes
// straight through otherwise so streams are not buffered.
func (p *phoneWriter) FlushError() error {
	if p.hold {
		return nil
	}
	return http.NewResponseController(p.ResponseWriter).Flush()
}

func (p *phoneWriter) Flush() { _ = p.FlushError() }

func (p *phoneWriter) WriteHeader(code int) {
	if p.status != 0 {
		return
	}
	p.status = code
	if code >= 400 && strings.HasPrefix(p.Header().Get("Content-Type"), "application/json") {
		p.hold = true
		return
	}
	p.ResponseWriter.WriteHeader(code)
}

func (p *phoneWriter) Write(b []byte) (int, error) {
	if p.status == 0 {
		p.WriteHeader(http.StatusOK)
	}
	if p.hold {
		return p.held.Write(b)
	}
	if bytes.Contains(b, []byte(`"error"`)) && bytes.HasPrefix(b, []byte("data:")) {
		// Events may arrive together; fix each one.
		evs := bytes.Split(b, []byte("\n\n"))
		for i, ev := range evs {
			if bytes.HasPrefix(ev, []byte("data:")) && namesRuntime(gjson.GetBytes(bytes.TrimSpace(ev[5:]), "error.message").Str) {
				msg, _ := json.Marshal(map[string]any{"error": map[string]string{"message": p.name + " went to sleep. Ask again."}})
				evs[i] = []byte("data: " + string(msg))
			}
		}
		_, err := p.ResponseWriter.Write(bytes.Join(evs, []byte("\n\n")))
		return len(b), err
	}
	return p.ResponseWriter.Write(b)
}

func (p *phoneWriter) finish() {
	if !p.hold {
		return
	}
	p.hold = false
	b := p.held.Bytes()
	code, msg := gjson.GetBytes(b, "error.code").Str, gjson.GetBytes(b, "error.message").Str
	typ := gjson.GetBytes(b, "error.type").Str
	if e := gjson.GetBytes(b, "error"); e.Type == gjson.String { // {"error":"..."}
		msg = e.Str
		if code == "" {
			code = "ollama_error"
		}
	}
	copy := ""
	switch {
	case code == "model_not_found":
		copy = "That isn't on your computers yet. Ask again in a moment."
	case strings.HasPrefix(code, "ollama_") || namesRuntime(msg):
		copy = "Trace Engine isn't ready on " + p.name + ". Open it there and try again."
	}
	if copy != "" {
		if typ == "" {
			typ = "upstream_error"
		}
		p.ResponseWriter.Header().Del("Content-Length")
		p.ResponseWriter.WriteHeader(p.status)
		apierrBody(p.ResponseWriter, typ, code, copy)
		return
	}
	p.ResponseWriter.WriteHeader(p.status)
	_, _ = p.ResponseWriter.Write(b)
}

func apierrBody(w http.ResponseWriter, typ, code, msg string) {
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"message": msg, "type": typ, "code": code}})
}

type phoneModel struct {
	ID     string `json:"id"`
	Object string `json:"object"`
	// OwnedBy is "cloud" for an online model on this computer.
	OwnedBy string `json:"owned_by,omitempty"`
	// Name is a label to show for an online model, such as "Claude plan".
	Name string `json:"name,omitempty"`
}

// phoneModels lists the model in use first, then this computer's models,
// then every model an awake, sharing member has that fits the memory its
// owner allows: what the router could answer with.
func phoneModels(cfg Config, rt *router, w http.ResponseWriter, r *http.Request) {
	local, lerr := cfg.Models.Models(r.Context())
	var members []string
	for _, ms := range rt.node.Live() {
		if !awake(ms) {
			continue
		}
		for _, m := range ms.Status.Models {
			if validModel(m.Name) && fits(ms.Status, m.Name) {
				members = append(members, m.Name)
			}
		}
	}
	if lerr != nil && len(members) == 0 {
		writeErr(w, lerr)
		return
	}
	sort.Strings(members)
	for i := range local {
		local[i].Name = pool.CanonicalModel(local[i].Name)
	}
	have := map[string]bool{}
	for _, m := range local {
		have[m.Name] = true
	}
	for _, m := range members {
		have[m] = true
	}
	inUse := ModelInUse(cfg.Store, cfg.Pool)
	if inUse != "" && rt.cmb != nil && rt.cmb.needsCombining(inUse) {
		have[inUse] = true // the computers run it together
	}
	for _, ms := range rt.node.Live() {
		if h := ms.Status.Hosting; !ms.Away && h != nil && h.Model == inUse && inUse != "" {
			have[inUse] = true // a member runs it with others
		}
	}

	out := struct {
		Object string       `json:"object"`
		Data   []phoneModel `json:"data"`
	}{Object: "list", Data: []phoneModel{}}
	seen := map[string]bool{}
	add := func(name string) {
		if name == "" || seen[name] || !have[name] {
			return
		}
		seen[name] = true
		out.Data = append(out.Data, phoneModel{ID: name, Object: "model"})
	}
	add(inUse)
	for _, m := range local {
		add(m.Name)
	}
	for _, m := range members {
		add(m)
	}
	// This computer's bigger models: a member's are never offered, as only
	// the computer that has one can answer with it.
	for _, m := range biggerModels(cfg) {
		out.Data = append(out.Data, phoneModel{ID: m.ID, Object: "model", OwnedBy: m.OwnedBy, Name: m.Name})
	}
	// This computer's online model, last. Only this computer's: a member's
	// is never offered, as a personal plan must not serve other people.
	online := cloudModels(cfg)
	if ok, _ := phoneMayGoOnline(cfg, r.Context()); !ok {
		online = nil
	}
	for _, c := range online {
		out.Data = append(out.Data, phoneModel{ID: c.ID, Object: "model", OwnedBy: "cloud", Name: c.Name})
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

// phoneMayGoOnline reports whether ctx's question may go to an online
// model, and what to say when not. Apps on this computer always may (their
// owner decides). A phone may too, unless the extension says otherwise.
func phoneMayGoOnline(cfg Config, ctx context.Context) (bool, string) {
	if _, phone := pool.PhoneFrom(ctx); !phone || cfg.Pool == nil || extension.PhoneOnline == nil {
		return true, ""
	}
	return extension.PhoneOnline(cfg.Pool)
}

// usageID is who a request's tokens are counted against: the app's grant,
// or "phone:" + the phone's ID.
func usageID(ctx context.Context) (string, bool) {
	if g, ok := auth.GrantFrom(ctx); ok {
		return g.ID, true
	}
	if p, ok := pool.PhoneFrom(ctx); ok {
		return "phone:" + p.ID, true
	}
	return "", false
}
