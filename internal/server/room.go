package server

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/tidwall/gjson"

	"aigate/internal/apierr"
	"aigate/internal/bigger"
	"aigate/internal/models"
	"aigate/internal/pool"
)

// roomer is the part of models.Manager that knows how much room a model has.
type roomer interface {
	Room(ctx context.Context, model string, coding bool) int
	RoomInfo(ctx context.Context, model string) (models.RoomInfo, bool)
}

func roomerOf(cfg Config) roomer {
	m := cfg.Models
	if t, ok := m.(turnedModels); ok {
		m = t.modelSource
	}
	r, _ := m.(roomer)
	return r
}

// sharedLimit keeps Automatic within "Use at most" for the models other
// computers may send questions to. One too big for that is only used here.
func sharedLimit(cfg Config) func(int64) float64 {
	if cfg.Rules == nil || cfg.Store == nil {
		return nil
	}
	return func(size int64) float64 {
		r, ok := cfg.Rules.Rules()
		if !ok || !r.Share || !inPool(cfg.Store) {
			return 0
		}
		allowed := pool.AllowedOfGB(memoryGB(cfg, thisSystem), r.MaxMemoryPct)
		if !pool.Fits(size, allowed) {
			return 0
		}
		return allowed
	}
}

// biggerRoom is the room a bigger model is given (bigger.contextSize).
const biggerRoom = models.CodingContext

// roomKey is where the person's choice for a model is kept, on this computer
// only: another has different memory.
func roomKey(model string) string { return "model_room:" + pool.CanonicalModel(model) }

// chosenRoom reads that choice, 0 for Automatic.
func chosenRoom(cfg Config) func(string) int {
	return func(model string) int {
		v, _ := cfg.Store.Setting(roomKey(model))
		n, _ := strconv.Atoi(v)
		return max(n, 0)
	}
}

// memberRoom is the room model has on the computer s describes. A build that
// doesn't say gives models.TargetContext.
func memberRoom(s pool.Status, model string) int {
	for _, m := range s.Models {
		if m.Name == model && m.Context > 0 {
			return m.Context
		}
	}
	return models.TargetContext
}

// split reports whether model runs on several computers together, where it
// has models.TargetContext whatever is chosen here.
func (rt *router) split(model string) bool {
	return rt != nil && rt.cmb != nil && (rt.cmb.serves(model) || rt.cmb.needsCombining(model))
}

// codingRoom is s, this computer's status, with the room a coding tool has
// for model here.
func codingRoom(cfg Config, r *http.Request, s pool.Status, model string) pool.Status {
	rm := roomerOf(cfg)
	if rm == nil || !coding(r) {
		return s
	}
	s.Models = slices.Clone(s.Models)
	for i := range s.Models {
		if s.Models[i].Name == model {
			s.Models[i].Context = rm.Room(r.Context(), model, true)
		}
	}
	return s
}

// tokensNeeded is about how much room a question takes: a token for every
// four bytes of text, a little over, and space for the answer. Pictures and
// sound are left out, as their size says nothing about their tokens.
func tokensNeeded(body []byte) int {
	n := len(gjson.GetBytes(body, "tools").Raw)
	gjson.GetBytes(body, "messages").ForEach(func(_, m gjson.Result) bool {
		n += len(m.Raw)
		if c := m.Get("content"); c.IsArray() {
			c.ForEach(func(_, part gjson.Result) bool {
				if t := part.Get("type").Str; t != "" && t != "text" {
					n -= len(part.Raw)
				}
				return true
			})
		}
		return true
	})
	answer := gjson.GetBytes(body, "max_completion_tokens").Int()
	if answer <= 0 {
		answer = gjson.GetBytes(body, "max_tokens").Int()
	}
	return n/4 + n/32 + int(min(max(answer, 512), 4096))
}

// withRoom puts the computers with room for need tokens first. The others stay
// after them: if those can't answer, the question is answered as well as it can be.
func withRoom(cands []candidate, need int, model string, self pool.Status, live []pool.MemberStatus) []candidate {
	if need <= models.TargetContext {
		return cands // every computer has this much
	}
	var out, small []candidate
	for _, c := range cands {
		s := self
		if !c.local {
			for _, ms := range live {
				if ms.Member.ID == c.member.ID {
					s = ms.Status
				}
			}
		}
		if memberRoom(s, model) >= need {
			out = append(out, c)
		} else {
			small = append(small, c)
		}
	}
	return append(out, small...)
}

// addRoom fills in each entry's room: the most of any computer that could
// answer, since a long question goes to one with room for it. A coding tool is
// told this computer's own when the model is here: /v1/messages and
// /v1/responses are always answered here.
func addRoom(cfg Config, rt *router, r *http.Request, list []modelEntry) {
	here := roomerOf(cfg)
	_, coding := codingApp(r)
	var live []pool.MemberStatus
	if cfg.Pool != nil && !cfg.Pool.Paused() {
		live = cfg.Pool.Live()
	}
	for i := range list {
		e := &list[i]
		switch {
		case e.OwnedBy != "local":
			continue // an online service has its own limits
		case strings.HasPrefix(e.ID, bigger.Prefix):
			e.ContextLength = biggerRoom
			continue
		case rt.split(pool.CanonicalModel(e.ID)):
			e.ContextLength = models.TargetContext
			continue
		}
		if here != nil {
			e.ContextLength = here.Room(r.Context(), e.ID, coding)
		}
		if coding && e.ContextLength > 0 {
			continue
		}
		name := pool.CanonicalModel(e.ID)
		for _, ms := range live {
			if awake(ms) && hasModel(ms.Status, name) && fits(ms.Status, name) {
				e.ContextLength = max(e.ContextLength, memberRoom(ms.Status, name))
			}
		}
	}
}

// setRoom saves the person's choice of room for a model. 0 is Automatic.
func setRoom(cfg Config, w http.ResponseWriter, r *http.Request) {
	var in struct {
		Model  string `json:"model"`
		Tokens int    `json:"tokens"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || !modelName.MatchString(in.Model) {
		apierr.Write(w, http.StatusBadRequest, "invalid_request_error", "bad_model", "Give a model name.")
		return
	}
	rm := roomerOf(cfg)
	if rm == nil {
		notFound(w)
		return
	}
	info, ok := rm.RoomInfo(r.Context(), in.Model)
	if !ok {
		apierr.Write(w, http.StatusNotFound, "invalid_request_error", "model_not_found", "That model is not installed.")
		return
	}
	allowed, value := in.Tokens == 0, ""
	for _, o := range info.Options {
		if o.Tokens == in.Tokens {
			allowed, value = true, strconv.Itoa(in.Tokens)
		}
	}
	if !allowed {
		apierr.Write(w, http.StatusBadRequest, "invalid_request_error", "bad_tokens", "Choose one of the sizes this model offers.")
		return
	}
	if err := cfg.Store.SetSetting(roomKey(in.Model), value); err != nil {
		apierr.Write(w, http.StatusInternalServerError, "server_error", "save_failed", "Could not save the choice.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
