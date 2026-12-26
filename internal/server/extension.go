package server

import (
	"context"
	"net/http"

	"aigate/internal/pool"
	"aigate/internal/rules"
)

// Extension is what an edition built on this gateway adds to it, beside a
// pool.Extension on the node. Every field is optional: a gateway with no
// extension, or with a field left nil, behaves as described on the field.
// Register sets it; this module registers none.
type Extension struct {
	// Setup runs once in New, for a gateway with a pool node, before
	// anything uses the node.
	Setup func(cfg Config)
	// Routes mounts the edition's own admin routes on the admin mux.
	Routes func(cfg Config, h Host, mux *http.ServeMux)
	// RulesSource is what the edition suggests or sets for this
	// computer's sharing rules. Nil: nothing, every rule is the owner's.
	RulesSource func(n *pool.Node) rules.Source
	// RulesKey is a comparable value that changes whenever RulesSource
	// would answer differently, so the rules are read again then. Asked
	// after each change to the pool.
	RulesKey func(n *pool.Node) any
	// RefuseRules answers w and returns true when this computer's rules
	// are not its owner's to change. Nil: they always are.
	RefuseRules func(n *pool.Node, w http.ResponseWriter) bool
	// ModelInUse is the model the edition has chosen for every computer,
	// "" for none. Nil: none.
	ModelInUse func(n *pool.Node) string
	// ModelRefusal is why the model in use is not this computer's to
	// change, nil when it is. Nil: it always is.
	ModelRefusal func(n *pool.Node) *pool.Refusal
	// PhoneOnline reports whether a paired phone's question may go to an
	// online model, and what to tell it when not. Nil: it may.
	PhoneOnline func(n *pool.Node) (ok bool, message string)
	// Status adds to this computer's status before it is sent.
	Status func(cfg Config, s *pool.Status)
	// Names are the names to show for the pool's computers and phones,
	// given the ones this computer knows them by. Nil, or a nil function:
	// as known.
	Names func(n *pool.Node) (computer, phone func(id, name string) string)
	// PoolReply adds to what GET /admin/pool answers.
	PoolReply func(cfg Config, reply map[string]any) error
}

var extension Extension

// Register sets the gateway's extension. An edition calls it once, before
// New.
func Register(e Extension) { extension = e }

// Host is the gateway as an extension's routes see it.
type Host struct {
	cfg Config
	rt  *router
}

// Status is this computer's status now, as it would send it.
func (h Host) Status(ctx context.Context) pool.Status {
	if h.rt == nil {
		return pool.Status{Sharing: true}
	}
	return h.rt.status(ctx)
}

// Where is where a model would run and how fast it would answer. Where is
// "here", "member", "together" or "none"; Member names the member.
type Where struct {
	Where          string
	Member         string
	WordsPerSecond int
	Beta           bool
}

// Where works out where model would run now, given this computer's status
// and what was heard from the members.
func (h Host) Where(model string, self pool.Status, live []pool.MemberStatus) Where {
	plan := func(model string, size int64) (pool.Plan, bool) {
		if h.rt != nil && h.rt.cmb != nil {
			return h.rt.cmb.plan(model, size, self, live)
		}
		return pool.PlanCombine(model, size, self, live)
	}
	v := whereIs(model, self, live, h.cfg.Pool.RTT, plan)
	return Where{Where: v.Where, Member: v.Member, WordsPerSecond: v.WordsPerSecond, Beta: v.Beta}
}

// Fallback is the model answering in place of the model in use, if one is.
func (h Host) Fallback(inUse string) (asked, using, why string, ok bool) {
	if h.rt == nil {
		return "", "", "", false
	}
	f := h.rt.currentFallback(inUse)
	if f == nil {
		return "", "", "", false
	}
	return f.asked, f.using, f.why, true
}

// What follows is shared with an extension's routes so they answer in the
// gateway's own shapes.

// MaxWhereModels bounds one question about where models run.
const MaxWhereModels = maxWhereModels

// DefaultMemoryPct is the memory cap used before the rules are read.
const DefaultMemoryPct = defaultMemoryPct

// WriteJSON writes v as a JSON reply.
func WriteJSON(w http.ResponseWriter, status int, v any) { writeJSON(w, status, v) }

// PoolError writes the flat {"code","message"} shape the Settings window
// reads for pool problems.
func PoolError(w http.ResponseWriter, status int, code, message string) {
	poolError(w, status, code, message)
}

// ValidModel reports whether a model name from another computer is safe
// to show and use.
func ValidModel(name string) bool { return validModel(name) }

// ModelNameOK reports whether s has the shape of a model name.
func ModelNameOK(s string) bool { return modelName.MatchString(s) }

// WhyCode is a member's reason for not sharing, passed on only when it is
// one of the known codes.
func WhyCode(s pool.Status) string { return whyCode(s) }

// refused answers a change the node's extension refused, and reports
// whether err was one.
func refused(w http.ResponseWriter, err error) bool {
	r, ok := pool.AsRefusal(err)
	if ok {
		poolError(w, http.StatusConflict, r.Code, r.Message)
	}
	return ok
}
