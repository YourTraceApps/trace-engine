package server

import (
	"context"
	"net/http"
	"strings"
	"time"

	"aigate/internal/models"
	"aigate/internal/pool"
)

// whereView is where a model would run and how fast it would answer, as the
// Models tab shows it. Where is "here", "member", "together" or "none".
type whereView struct {
	Name           string `json:"name"`
	Where          string `json:"where"`
	Member         string `json:"member"`
	WordsPerSecond int    `json:"words_per_second"`
	Beta           bool   `json:"beta"`
}

// maxWhereModels bounds one question.
const maxWhereModels = 50

// whereSize is the size of model as this computer or a member lists it, else
// the recommended list's download size, else 0.
func whereSize(model string, self pool.Status, live []pool.MemberStatus) int64 {
	if size := modelSize(model, self, live); size > 0 {
		return size
	}
	for _, c := range models.Choices {
		if c.Name == model {
			return int64(c.SizeGB * 1e9)
		}
	}
	return 0
}

// whereIs works out where model runs now. rtt is the round trip to a
// member; plan is the plan the pool would make for it.
func whereIs(model string, self pool.Status, live []pool.MemberStatus,
	rtt func(id string) time.Duration, plan func(string, int64) (pool.Plan, bool)) whereView {
	v := whereView{Name: model, Where: "none"}
	size := whereSize(model, self, live)
	if size <= 0 {
		return v
	}
	if pool.Fits(size, pool.EffectiveAllowedGB(self)) {
		v.Where = "here"
		v.WordsPerSecond = pool.Words(pool.EstimateSingle(size, self))
		return v
	}
	// The member with the most room that has the model, else the most room.
	best, bestHas := -1, false
	for i, ms := range live {
		if !awake(ms) || !pool.Fits(size, pool.EffectiveAllowedGB(ms.Status)) {
			continue
		}
		has := hasModel(ms.Status, model)
		switch {
		case best < 0, has && !bestHas,
			has == bestHas && (ms.Status.FreeGB > live[best].Status.FreeGB ||
				ms.Status.FreeGB == live[best].Status.FreeGB && ms.Member.ID < live[best].Member.ID):
			best, bestHas = i, has
		}
	}
	if best >= 0 {
		m := live[best]
		v.Where, v.Member = "member", m.Status.Name
		if v.Member == "" {
			v.Member = m.Member.Name
		}
		v.WordsPerSecond = pool.Words(pool.EstimateSingle(size, m.Status))
		return v
	}
	if !canAnyCombine(self, live) {
		return v
	}
	p, ok := plan(model, size)
	if !ok {
		return v
	}
	statuses := map[string]pool.Status{self.ID: self}
	for _, ms := range live {
		statuses[ms.Member.ID] = ms.Status
	}
	rtts := map[string]time.Duration{}
	for _, part := range p.Parts {
		rtts[part.ID] = rtt(part.ID)
	}
	v.Where, v.Beta = "together", p.Beta
	v.WordsPerSecond = pool.Words(pool.EstimateCombined(p, size, statuses, rtts))
	return v
}

// whereRoute serves GET /admin/pool/where?models=a,b.
func whereRoute(rt *router, n *pool.Node) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		self := rt.status(ctx)
		self.ID, self.Name = n.Self()
		live := n.Live()
		plan := func(model string, size int64) (pool.Plan, bool) {
			if rt.cmb != nil {
				return rt.cmb.plan(model, size, self, live)
			}
			return pool.PlanCombine(model, size, self, live)
		}
		out := []whereView{}
		for _, name := range strings.Split(r.URL.Query().Get("models"), ",") {
			if len(out) >= maxWhereModels {
				break
			}
			if !modelName.MatchString(name) {
				continue
			}
			// Worked out under the full name, answered under the one asked.
			v := whereIs(pool.CanonicalModel(name), self, live, n.RTT, plan)
			v.Name = name
			out = append(out, v)
		}
		writeJSON(w, http.StatusOK, out)
	}
}
