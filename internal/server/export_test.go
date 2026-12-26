package server

import (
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
