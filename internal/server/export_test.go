package server

import (
	"net/http"
	"strconv"
	"time"

	"aigate/internal/pool"
)

// Tests see every status change at once unless they set this.
func init() { statusCacheFor = 0 }

// SetStatusCacheFor sets how long gateways made after it reuse their own
// status. Call it before New, never while gateways are running.
func SetStatusCacheFor(d time.Duration) { statusCacheFor = d }

// PickCandidates is pickCandidates as "name:score" ("local" for this
// computer), best first.
func PickCandidates(model string, self pool.Status, live []pool.MemberStatus) []string {
	var out []string
	for _, c := range pickCandidates(model, self, live, nil) {
		name := c.member.Name
		if c.local {
			name = "local"
		}
		out = append(out, name+":"+strconv.Itoa(c.score))
	}
	return out
}

// ShouldFetch is shouldFetch.
var ShouldFetch = shouldFetch

// SetFetchEvery makes gateways made after it check for a background
// download every d, until the test ends.
func SetFetchEvery(t interface{ Cleanup(func()) }, d time.Duration) {
	old := fetchEvery
	fetchEvery = d
	t.Cleanup(func() { fetchEvery = old })
}

// SetCombineTiming makes combiners made after it look every every (and
// while starting or draining), and give a model server load to become
// healthy, until the test ends.
func SetCombineTiming(t interface{ Cleanup(func()) }, every, load time.Duration) {
	oe, op, ol, ob := combineEvery, combinePoll, loadTimeout, probeBackoff
	combineEvery, combinePoll, loadTimeout, probeBackoff = every, every, load, every
	t.Cleanup(func() { combineEvery, combinePoll, loadTimeout, probeBackoff = oe, op, ol, ob })
}

// SetWorkerGrace sets WorkerGrace until the test ends.
func SetWorkerGrace(t interface{ Cleanup(func()) }, d time.Duration) {
	old := WorkerGrace
	WorkerGrace = d
	t.Cleanup(func() { WorkerGrace = old })
}

// NextBackoff is nextBackoff from the production first wait.
func NextBackoff(d time.Duration) time.Duration { return nextBackoff(d, backoffFirst) }

// WhereIs is whereIs with this computer's status, the members', and a round
// trip for every member: where, member, words a second and beta.
func WhereIs(model string, self pool.Status, live []pool.MemberStatus, rtt func(id string) time.Duration) (string, string, int, bool) {
	v := whereIs(model, self, live, rtt, func(m string, size int64) (pool.Plan, bool) {
		return pool.PlanCombine(m, size, self, live)
	})
	return v.Where, v.Member, v.WordsPerSecond, v.Beta
}

// PickWithRoom is the names of the computers asked for a question that needs
// need tokens, best first.
func PickWithRoom(model string, need int, self pool.Status, live []pool.MemberStatus) []string {
	var out []string
	for _, c := range withRoom(pickCandidates(model, self, live, nil), need, model, self, live) {
		if c.local {
			out = append(out, "local")
		} else {
			out = append(out, c.member.Name)
		}
	}
	return out
}

// TokensNeeded is tokensNeeded.
var TokensNeeded = tokensNeeded

// CodingRoom is codingRoom with m as this computer's models.
func CodingRoom(m Models, r *http.Request, s pool.Status, model string) pool.Status {
	return codingRoom(Config{Models: m}, r, s, model)
}

// SharedLimit is sharedLimit.
func SharedLimit(cfg Config, size int64) float64 { return sharedLimit(cfg)(size) }

// StandIn is standIn.
var StandIn = standIn
