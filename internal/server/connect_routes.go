package server

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"aigate/internal/apierr"
	"aigate/internal/bigger"
	"aigate/internal/cloud"
	"aigate/internal/connect"
	"aigate/internal/models"
	"aigate/internal/ollama"
	"aigate/internal/pool"
	"aigate/internal/store"
)

// oauthMaxBody caps connect and admin bodies. They are tiny, and these
// routes read the body before any key is checked.
const oauthMaxBody = 4 << 10

// tokenWait is how long /oauth/token holds a request open for a decision.
var tokenWait = 10 * time.Second

// SetTokenWait changes how long /oauth/token waits, for tests.
func SetTokenWait(d time.Duration) { tokenWait = d }

const deviceGrant = "urn:ietf:params:oauth:grant-type:device_code"

func notFound(w http.ResponseWriter) {
	apierr.Write(w, http.StatusNotFound, "not_found", "unknown_route",
		"Trace Engine has nothing at this address. See the kit for the ones it serves.")
}

// readParams reads a JSON object or a form, the two shapes OAuth clients
// send. Anything else is refused.
func readParams(r *http.Request) (map[string]string, bool) {
	ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	out := map[string]string{}
	switch ct {
	case "application/json":
		var raw map[string]any
		if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
			return nil, false
		}
		for k, v := range raw {
			if s, ok := v.(string); ok {
				out[k] = s
			}
		}
	case "application/x-www-form-urlencoded":
		if err := r.ParseForm(); err != nil {
			return nil, false
		}
		for k := range r.PostForm {
			out[k] = r.PostForm.Get(k)
		}
	default:
		return nil, false
	}
	return out, true
}

// oauthError writes the RFC 6749 error shape that device-flow clients read.
func oauthError(w http.ResponseWriter, status int, code, description string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": code, "error_description": description})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func oauthRoutes(cfg Config) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /oauth/device_authorization", func(w http.ResponseWriter, r *http.Request) {
		p, ok := readParams(r)
		if !ok {
			oauthError(w, http.StatusBadRequest, "invalid_request", "Send JSON or a form with client_name.")
			return
		}
		dc, uc, err := cfg.Flows.Start(p["client_name"])
		switch {
		case errors.Is(err, connect.ErrBadName):
			oauthError(w, http.StatusBadRequest, "invalid_client_metadata", err.Error())
			return
		case errors.Is(err, connect.ErrTooMany):
			oauthError(w, http.StatusTooManyRequests, "slow_down", "Too many apps are waiting for approval. Try again shortly.")
			return
		case err != nil:
			oauthError(w, http.StatusInternalServerError, "server_error", "The request could not be started.")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"device_code": dc,
			"user_code":   uc,
			"expires_in":  int(connect.Lifetime / time.Second),
			"interval":    1,
		})
	})
	mux.HandleFunc("POST /oauth/token", func(w http.ResponseWriter, r *http.Request) {
		p, ok := readParams(r)
		if !ok {
			oauthError(w, http.StatusBadRequest, "invalid_request", "Send JSON or a form with grant_type and device_code.")
			return
		}
		if p["grant_type"] != deviceGrant {
			oauthError(w, http.StatusBadRequest, "unsupported_grant_type", "Only the device code grant is supported.")
			return
		}
		key, _, err := cfg.Flows.Poll(r.Context(), p["device_code"], tokenWait)
		switch {
		case err == nil:
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			sent := json.NewEncoder(w).Encode(map[string]any{
				"access_token": key,
				"token_type":   "Bearer",
				"base_url":     "http://127.0.0.1:" + strconv.Itoa(cfg.Port) + "/v1",
			})
			if sent == nil {
				if err := http.NewResponseController(w).Flush(); err != nil && !errors.Is(err, http.ErrNotSupported) {
					sent = err
				}
			}
			if err := cfg.Flows.Delivered(p["device_code"], sent == nil && r.Context().Err() == nil); err != nil && cfg.Log != nil {
				cfg.Log.Warn("could not finish a connection", "err", err)
			}
		case errors.Is(err, connect.ErrPending):
			oauthError(w, http.StatusBadRequest, "authorization_pending", "Waiting for approval in Trace Engine.")
		case errors.Is(err, connect.ErrDenied):
			oauthError(w, http.StatusBadRequest, "access_denied", "The request was denied.")
		case errors.Is(err, connect.ErrExpired):
			oauthError(w, http.StatusBadRequest, "expired_token", "The request expired. Start again.")
		default:
			oauthError(w, http.StatusBadRequest, "invalid_grant", "This code is unknown or was already used.")
		}
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { notFound(w) })
	return mux
}

var modelName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,127}$`)

// forgetter is the part of models.Manager the download route uses.
type forgetter interface{ Forget() }

// pullModel downloads a model for the setup window and streams progress as
// one JSON object per line. Closing the request cancels the download.
func pullModel(cfg Config, w http.ResponseWriter, r *http.Request) {
	var in struct {
		Model string `json:"model"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || !modelName.MatchString(in.Model) {
		apierr.Write(w, http.StatusBadRequest, "invalid_request_error", "bad_model", "Give a model name.")
		return
	}
	if err := cfg.Models.Check(r.Context()); err != nil {
		writeErr(w, err)
		return
	}
	// The person's own download: a background one stops first, and none
	// starts until this one ends.
	cfg.dl.ownBegin()
	defer cfg.dl.ownEnd()
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
	flusher, _ := w.(http.Flusher)
	enc := json.NewEncoder(w)
	send := func(v map[string]any) {
		_ = enc.Encode(v)
		if flusher != nil {
			flusher.Flush()
		}
	}
	last := time.Time{}
	err := cfg.Ollama.Pull(r.Context(), in.Model, func(p ollama.Progress) {
		if time.Since(last) < 200*time.Millisecond && p.Status != "success" {
			return // enough to move a progress bar smoothly
		}
		last = time.Now()
		pct := 0.0
		if p.Total > 0 {
			pct = float64(p.Completed) / float64(p.Total) * 100
		}
		send(map[string]any{"status": p.Status, "completed": p.Completed, "total": p.Total, "percent": pct})
	})
	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		msg := "The download stopped. Check the connection and try again."
		var se *ollama.StatusError
		if errors.As(err, &se) {
			msg = "The AI engine could not download it: " + se.Body
		}
		send(map[string]any{"error": msg})
		return
	}
	if f, ok := cfg.Models.(forgetter); ok {
		f.Forget()
	}
	// Run the context check now, so the first real request is not delayed.
	send(map[string]any{"status": "preparing", "percent": 100})
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	_, _ = cfg.Models.Resolve(ctx, in.Model)
	send(map[string]any{"done": true, "percent": 100})
}

// importModel makes a model from a GGUF file on this Mac, streaming
// progress like pullModel.
func importModel(cfg Config, w http.ResponseWriter, r *http.Request) {
	var in struct {
		Path  string `json:"path"`
		Model string `json:"model"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || !modelName.MatchString(in.Model) {
		apierr.Write(w, http.StatusBadRequest, "invalid_request_error", "bad_model", "Give the new model a name.")
		return
	}
	st, err := os.Stat(in.Path)
	if !filepath.IsAbs(in.Path) || err != nil || !st.Mode().IsRegular() || !strings.EqualFold(filepath.Ext(in.Path), ".gguf") {
		apierr.Write(w, http.StatusBadRequest, "invalid_request_error", "bad_file", "Trace Engine can't use that file. Choose a model file.")
		return
	}
	if err := cfg.Models.Check(r.Context()); err != nil {
		writeErr(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
	flusher, _ := w.(http.Flusher)
	enc := json.NewEncoder(w)
	send := func(v map[string]any) {
		_ = enc.Encode(v)
		if flusher != nil {
			flusher.Flush()
		}
	}
	last := time.Time{}
	err = cfg.Ollama.ImportFile(r.Context(), in.Model, in.Path, func(stage string, done, total int64) {
		if time.Since(last) < 200*time.Millisecond && done != total {
			return
		}
		last = time.Now()
		pct := 0.0
		if total > 0 {
			pct = float64(done) / float64(total) * 100
		}
		send(map[string]any{"status": stage, "percent": pct})
	})
	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		msg := "The file could not be added."
		var se *ollama.StatusError
		if errors.As(err, &se) {
			msg = "The AI engine could not use this file: " + se.Body
		}
		send(map[string]any{"error": msg})
		return
	}
	if f, ok := cfg.Models.(forgetter); ok {
		f.Forget()
	}
	send(map[string]any{"done": true, "percent": 100})
}

// adminGate lets a request through only with the secret made at launch.
// It runs before the body is read.
func adminGate(secret string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if secret == "" {
			notFound(w)
			return
		}
		got := r.Header.Get("X-Admin-Secret")
		if subtle.ConstantTimeCompare([]byte(got), []byte(secret)) != 1 {
			apierr.Write(w, http.StatusUnauthorized, "authentication_error", "admin_only",
				"This route is for Trace Engine itself.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

type appView struct {
	ID         string      `json:"id"`
	AppName    string      `json:"app_name"`
	CreatedAt  time.Time   `json:"created_at"`
	LastUsedAt *time.Time  `json:"last_used_at"`
	Revoked    bool        `json:"revoked"`
	Usage      store.Usage `json:"usage"`
	Jobs       bool        `json:"jobs"` // it may run jobs
}

func adminRoutes(cfg Config, rt *router) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /admin/status", func(w http.ResponseWriter, r *http.Request) {
		out := map[string]any{"ollama": map[string]any{"ok": true}, "models": []string{}}
		if d, err := defaultModel(cfg, r.Context()); err == nil {
			out["default_model"] = d
		}
		if c, err := chosenModel(cfg, r.Context()); err == nil {
			out["chosen_model"] = c
		}
		if err := cfg.Models.Check(r.Context()); err != nil {
			var p *models.Problem
			code, msg := "ollama_error", err.Error()
			if errors.As(err, &p) {
				code, msg = p.Code, p.Message
			}
			out["ollama"] = map[string]any{"ok": false, "code": code, "message": msg}
		} else if list, err := cfg.Models.Models(r.Context()); err == nil {
			def := ModelInUse(cfg.Store, cfg.Pool)
			names := []string{}
			for _, m := range orderDefaultFirst(list, def) {
				names = append(names, m.Name)
			}
			out["models"] = names
		}
		writeJSON(w, http.StatusOK, out)
	})
	mux.HandleFunc("GET /admin/pending", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, cfg.Flows.Pending())
	})
	decide := func(approve bool) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			code := r.PathValue("code")
			decideFn := cfg.Flows.Deny
			if approve {
				decideFn = cfg.Flows.Approve
			}
			err := decideFn(code)
			switch {
			case err == nil:
				writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
			case errors.Is(err, connect.ErrNoSuch):
				apierr.Write(w, http.StatusNotFound, "not_found", "no_such_request", err.Error())
			case errors.Is(err, connect.ErrDecided):
				apierr.Write(w, http.StatusConflict, "conflict", "already_decided", err.Error())
			default:
				apierr.Write(w, http.StatusInternalServerError, "server_error", "decide_failed", "Could not save the decision.")
			}
		}
	}
	mux.HandleFunc("POST /admin/pending/{code}/approve", decide(true))
	mux.HandleFunc("POST /admin/pending/{code}/deny", decide(false))
	mux.HandleFunc("GET /admin/apps", func(w http.ResponseWriter, r *http.Request) {
		grants, err := cfg.Store.List()
		if err != nil {
			apierr.Write(w, http.StatusInternalServerError, "server_error", "state_unavailable", "Could not read connected apps.")
			return
		}
		out := []appView{}
		for _, g := range grants {
			u, _ := cfg.Store.UsageTotal(g.ID)
			out = append(out, appView{g.ID, g.AppName, g.CreatedAt, g.LastUsedAt, g.Revoked, u, appMayRunJobs(cfg, g.ID)})
		}
		writeJSON(w, http.StatusOK, out)
	})
	// A key made by hand, for an app with a box for an address and a key but
	// no Connect Trace button. It is in this answer only.
	mux.HandleFunc("POST /admin/apps", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Name string `json:"name"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			apierr.Write(w, http.StatusBadRequest, "invalid_request_error", "bad_body", "Send JSON with a name.")
			return
		}
		name := strings.TrimSpace(in.Name)
		if !connect.ValidName(name) {
			apierr.Write(w, http.StatusBadRequest, "invalid_request_error", "bad_name", "Give the app a name of up to 64 letters.")
			return
		}
		grants, err := cfg.Store.List()
		if err != nil {
			apierr.Write(w, http.StatusInternalServerError, "server_error", "state_unavailable", "Could not read connected apps.")
			return
		}
		for _, g := range grants {
			if !g.Revoked && strings.EqualFold(g.AppName, name) {
				apierr.Write(w, http.StatusConflict, "conflict", "name_in_use",
					"An app called "+g.AppName+" is already connected. Remove it first, or use another name.")
				return
			}
		}
		key, g, err := cfg.Store.CreateGrant(name)
		if err != nil {
			apierr.Write(w, http.StatusInternalServerError, "server_error", "create_failed", "Could not save the app.")
			return
		}
		writeJSON(w, http.StatusCreated, map[string]string{
			"id": g.ID, "app_name": g.AppName, "key": key,
			"address": "http://127.0.0.1:" + strconv.Itoa(cfg.Port),
		})
	})
	mux.HandleFunc("GET /admin/system", func(w http.ResponseWriter, r *http.Request) {
		sys := thisSystem()
		out := map[string]any{"system": sys, "choices": models.Choices, "recommended": nil}
		if c, ok := models.Recommend(sys.MemoryGB); ok {
			out["recommended"] = c
		}
		writeJSON(w, http.StatusOK, out)
	})
	mux.HandleFunc("GET /admin/models", func(w http.ResponseWriter, r *http.Request) {
		list, err := cfg.Models.Models(r.Context())
		if err != nil {
			writeErr(w, err)
			return
		}
		def, _ := defaultModel(cfg, r.Context())
		out, rooms := []map[string]any{}, roomerOf(cfg)
		for _, m := range orderDefaultFirst(list, def) {
			e := map[string]any{"name": m.Name, "size_bytes": m.Size, "default": m.Name == def,
				"tools": m.Has("tools")}
			if rt.split(pool.CanonicalModel(m.Name)) {
				e["room"] = map[string]any{"tokens": models.TargetContext, "automatic": models.TargetContext, "chosen": 0, "options": []models.Option{}}
			} else if rooms != nil {
				if i, ok := rooms.RoomInfo(r.Context(), m.Name); ok {
					e["room"] = map[string]any{"tokens": i.Tokens, "automatic": i.Automatic, "chosen": i.Chosen, "options": i.Options}
				}
			}
			out = append(out, e)
		}
		writeJSON(w, http.StatusOK, out)
	})
	mux.HandleFunc("POST /admin/default-model", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Model string `json:"model"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil || !modelName.MatchString(in.Model) {
			apierr.Write(w, http.StatusBadRequest, "invalid_request_error", "bad_model", "Give a model name.")
			return
		}
		if online := strings.TrimPrefix(in.Model, cloud.Prefix); online != in.Model {
			st := cloudSettings(cfg)
			if !st.Ready() || !st.Allows(online) {
				apierr.Write(w, http.StatusNotFound, "invalid_request_error", "model_not_found", "Set up that online model in Settings › Online first.")
				return
			}
			_ = cfg.Store.SetSetting(biggerModelKey, "")
			if err := cfg.Store.SetSetting(onlineModelKey, in.Model); err != nil {
				apierr.Write(w, http.StatusInternalServerError, "server_error", "save_failed", "Could not save the choice.")
				return
			}
			writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
			return
		}
		// An extension may keep the model in use out of this computer's
		// hands.
		if ref := modelRefusal(cfg.Pool); ref != nil {
			poolError(w, http.StatusConflict, ref.Code, ref.Message)
			return
		}
		if strings.HasPrefix(in.Model, bigger.Prefix) {
			useBigger(cfg, w, in.Model)
			return
		}
		list, err := cfg.Models.Models(r.Context())
		if err != nil {
			writeErr(w, err)
			return
		}
		found, size := false, int64(0)
		for _, m := range list {
			if m.Name == in.Model {
				found, size = true, m.Size
			}
		}
		elsewhere := !found && rt != nil && memberHas(cfg.Pool, in.Model)
		if !found && !elsewhere {
			apierr.Write(w, http.StatusNotFound, "invalid_request_error", "model_not_found", "That model is not installed.")
			return
		}
		_ = cfg.Store.SetSetting(onlineModelKey, "") // a model on this computer again
		_ = cfg.Store.SetSetting(biggerModelKey, "")
		if err := setModelInUse(cfg.Store, in.Model); err != nil {
			apierr.Write(w, http.StatusInternalServerError, "server_error", "save_failed", "Could not save the choice.")
			return
		}
		// In a pool, a model that does not fit this computer is run by
		// several together or another member: never loaded here.
		if elsewhere {
			writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
			return
		}
		if rt != nil && size > 0 && inPool(cfg.Store) && !pool.Fits(size, rt.status(r.Context()).AllowedGB) {
			writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
			return
		}
		// Load it now, so the next request does not wait for it.
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			defer cancel()
			_, _ = cfg.Models.Resolve(ctx, in.Model)
		}()
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	})
	desktopRoutes(cfg, rt, mux)
	cloudRoutes(cfg, mux)
	biggerRoutes(cfg, mux)
	appRoutes(cfg, mux)
	poolRoutes(cfg, rt, mux)
	if extension.Routes != nil {
		extension.Routes(cfg, Host{cfg: cfg, rt: rt}, mux)
	}
	mux.HandleFunc("POST /admin/models/import", func(w http.ResponseWriter, r *http.Request) { importModel(cfg, w, r) })
	mux.HandleFunc("POST /admin/models/delete", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Model string `json:"model"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil || !modelName.MatchString(in.Model) {
			apierr.Write(w, http.StatusBadRequest, "invalid_request_error", "bad_model", "Give a model name.")
			return
		}
		if err := cfg.Ollama.Delete(r.Context(), in.Model); err != nil {
			var se *ollama.StatusError
			if errors.As(err, &se) && se.Status == http.StatusNotFound {
				apierr.Write(w, http.StatusNotFound, "invalid_request_error", "model_not_found", "That model is not installed.")
				return
			}
			writeErr(w, cfg.Models.Check(r.Context()))
			return
		}
		// Only this computer's own choice is cleared. In a pool the pool's
		// choice stays: other members may still have that model, and here
		// "default" falls back to the first installed one.
		if def, _ := cfg.Store.Setting(defaultModelKey); def == in.Model {
			_ = cfg.Store.SetSetting(defaultModelKey, "")
		}
		_ = cfg.Store.SetSetting(roomKey(in.Model), "")
		// Its copies with more room go too, or its space isn't freed.
		if list, err := cfg.Ollama.Tags(r.Context()); err == nil {
			for _, m := range list {
				if models.IsCopyOf(m.Name, in.Model) {
					_ = cfg.Ollama.Delete(r.Context(), m.Name)
				}
			}
		}
		if f, ok := cfg.Models.(forgetter); ok {
			f.Forget()
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /admin/models/room", func(w http.ResponseWriter, r *http.Request) { setRoom(cfg, w, r) })
	mux.HandleFunc("POST /admin/models/pull", func(w http.ResponseWriter, r *http.Request) { pullModel(cfg, w, r) })
	mux.HandleFunc("POST /admin/apps/{id}/revoke", func(w http.ResponseWriter, r *http.Request) {
		err := cfg.Store.Revoke(r.PathValue("id"))
		switch {
		case err == nil:
			if rt != nil && rt.jobs != nil {
				rt.jobs.keeper.StopOwner(r.PathValue("id"))
			}
			writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		case errors.Is(err, store.ErrNotFound):
			apierr.Write(w, http.StatusNotFound, "not_found", "no_such_app", "No connected app has that ID.")
		default:
			apierr.Write(w, http.StatusInternalServerError, "server_error", "revoke_failed", "Could not remove the app.")
		}
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { notFound(w) })
	return mux
}
