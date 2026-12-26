package pool

import (
	"math"
	"testing"

	"aigate/internal/store"
)

// cm is a member that can combine, sharing, with allowed and free memory.
func cm(id string, allowed, free float64) MemberStatus {
	return MemberStatus{
		Member: store.Member{ID: id, Name: "m" + id},
		Status: Status{ID: id, Name: "m" + id, Sharing: true, CanCombine: true,
			MemoryGB: allowed / 0.75, AllowedGB: allowed, FreeGB: free, System: "darwin/arm64/apple"},
	}
}

func selfStatus(id string, allowed, free float64) Status {
	return cm(id, allowed, free).Status
}

func planIDs(p Plan) []string {
	var ids []string
	for _, x := range p.Parts {
		ids = append(ids, x.ID)
	}
	return ids
}

func eqIDs(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestNeedsCombining(t *testing.T) {
	size := int64(17.7 * 1e9)
	self := selfStatus("a", 12, 12)
	live := []MemberStatus{cm("b", 12, 12), cm("c", 12, 12)}
	if !NeedsCombining(size, self, live) {
		t.Fatal("16 GB members and a 17.7 GB model: want true")
	}
	live = append(live, cm("d", 24, 24))
	if NeedsCombining(size, self, live) {
		t.Fatal("a 32 GB member present: want false")
	}
	// A member that is not sharing does not count as a fit.
	live[2].Status.Sharing = false
	if !NeedsCombining(size, self, live) {
		t.Fatal("the big member is not sharing: want true")
	}
}

func TestPlanHostMostFree(t *testing.T) {
	size := int64(17.7 * 1e9)
	self := selfStatus("a", 12, 4)
	live := []MemberStatus{cm("b", 12, 10), cm("c", 12, 8)}
	p, ok := PlanCombine("big", size, self, live)
	if !ok {
		t.Fatal("no plan")
	}
	if p.Host != "b" || p.Parts[0].ID != "b" {
		t.Fatalf("host = %q parts %v, want b first", p.Host, planIDs(p))
	}
	// Ties go to the lower ID.
	self = selfStatus("z", 12, 10)
	p, _ = PlanCombine("big", size, self, []MemberStatus{cm("b", 12, 10), cm("c", 12, 10)})
	if p.Host != "b" {
		t.Fatalf("tie host = %q, want b", p.Host)
	}
}

func TestPlanSplitProportional(t *testing.T) {
	// 12 + 24 = 36 GB allowed; a 20 GB model needs 25 GB.
	self := selfStatus("a", 12, 12)
	p, ok := PlanCombine("big", 20*gb, self, []MemberStatus{cm("b", 24, 24)})
	if !ok {
		t.Fatal("no plan")
	}
	got := map[string]float64{}
	for _, x := range p.Parts {
		got[x.ID] = x.Share
	}
	if math.Abs(got["a"]-1.0/3) > 1e-9 || math.Abs(got["b"]-2.0/3) > 1e-9 {
		t.Fatalf("shares = %v, want a 1/3, b 2/3", got)
	}
}

func TestPlanUsesFewestMembers(t *testing.T) {
	// The model needs 25 GB; the two biggest give 20 + 16 = 36.
	self := selfStatus("a", 8, 8)
	live := []MemberStatus{cm("b", 20, 20), cm("c", 16, 16), cm("d", 8, 8)}
	p, ok := PlanCombine("big", 20*gb, self, live)
	if !ok {
		t.Fatal("no plan")
	}
	if !eqIDs(planIDs(p), []string{"b", "c"}) {
		t.Fatalf("parts = %v, want [b c]", planIDs(p))
	}
}

func TestPlanSkipsNotSharingAndAway(t *testing.T) {
	self := selfStatus("a", 12, 12)
	ns := cm("b", 24, 24)
	ns.Status.Sharing = false
	away := cm("c", 24, 24)
	away.Away = true
	old := cm("d", 24, 24)
	old.Status.CanCombine = false
	ok1 := cm("e", 12, 12)
	p, ok := PlanCombine("big", 18*gb, self, []MemberStatus{ns, away, old, ok1})
	if !ok {
		t.Fatal("no plan")
	}
	if !eqIDs(planIDs(p), []string{"a", "e"}) {
		t.Fatalf("parts = %v, want [a e]", planIDs(p))
	}
	// This computer is left out when its own verdict is not ok.
	self.Sharing = false
	if _, ok := PlanCombine("big", 18*gb, self, []MemberStatus{ok1}); ok {
		t.Fatal("self not sharing and only 12 GB left: want no plan")
	}
	self.Sharing, self.CanCombine = true, false
	if _, ok := PlanCombine("big", 18*gb, self, []MemberStatus{ok1}); ok {
		t.Fatal("self cannot combine: want no plan")
	}
}

func TestPlanKeepsIncumbent(t *testing.T) {
	self := selfStatus("a", 12, 12)
	inc := cm("b", 12, 3)
	inc.Status.Hosting = &Hosting{Model: "big", State: "ready"}
	newer := cm("c", 12, 12)
	p, ok := PlanCombine("big", 18*gb, self, []MemberStatus{inc, newer})
	if !ok {
		t.Fatal("no plan")
	}
	if p.Host != "b" {
		t.Fatalf("host = %q, want incumbent b", p.Host)
	}
	// An incumbent that is no longer eligible gives way.
	inc.Status.Sharing = false
	p, _ = PlanCombine("big", 18*gb, self, []MemberStatus{inc, newer})
	if p.Host == "b" {
		t.Fatal("ineligible incumbent kept the host")
	}
	// Hosting another model does not make it the incumbent for this one.
	inc.Status.Sharing = true
	inc.Status.Hosting = &Hosting{Model: "other"}
	p, _ = PlanCombine("big", 18*gb, self, []MemberStatus{inc, newer})
	if p.Host == "b" {
		t.Fatal("host of another model treated as incumbent")
	}
}

func TestOneHostAfterDisagreement(t *testing.T) {
	// b and c both announce hosting; c has more free memory, so without the
	// incumbent rule c would host. Each computes its own plan.
	b := cm("b", 12, 12)
	c := cm("c", 12, 20)
	b.Status.Hosting = &Hosting{Model: "big", State: "ready"}
	c.Status.Hosting = &Hosting{Model: "big", State: "starting"}
	pb, ok := PlanCombine("big", 18*gb, b.Status, []MemberStatus{c})
	if !ok || pb.Host != "b" {
		t.Fatalf("lower ID's plan host = %q, want b", pb.Host)
	}
	pc, ok := PlanCombine("big", 18*gb, c.Status, []MemberStatus{b})
	if !ok || pc.Host != "b" {
		t.Fatalf("higher ID's plan host = %q, want b", pc.Host)
	}
}

func TestOnlyHigherIDAnnouncingStaysHost(t *testing.T) {
	b := cm("b", 12, 20)
	c := cm("c", 12, 12)
	c.Status.Hosting = &Hosting{Model: "big", State: "ready"}
	p, ok := PlanCombine("big", 18*gb, b.Status, []MemberStatus{c})
	if !ok || p.Host != "c" {
		t.Fatalf("host = %q, want incumbent c", p.Host)
	}
}

func TestPlanIncumbentWithHelpersShares(t *testing.T) {
	// Incumbent b (allowed 12, little free) is host; helpers are added by
	// free memory: d (24) before c (12). 12 + 24 = 36 fits 20 GB.
	self := selfStatus("a", 8, 1)
	inc := cm("b", 12, 2)
	inc.Status.Hosting = &Hosting{Model: "big", State: "ready"}
	p, ok := PlanCombine("big", 20*gb, self, []MemberStatus{inc, cm("c", 12, 12), cm("d", 24, 24)})
	if !ok {
		t.Fatal("no plan")
	}
	if !eqIDs(planIDs(p), []string{"b", "d"}) {
		t.Fatalf("parts = %v, want [b d]", planIDs(p))
	}
	if math.Abs(p.Parts[0].Share-1.0/3) > 1e-9 || math.Abs(p.Parts[1].Share-2.0/3) > 1e-9 {
		t.Fatalf("shares = %v, want 1/3 and 2/3", p.Parts)
	}
}

func TestPlanMaxCombineBoundary(t *testing.T) {
	// Four 8 GB members give 32 GB: a 24 GB model needs 29.8, fits.
	live := []MemberStatus{cm("b", 8, 8), cm("c", 8, 8), cm("d", 8, 8)}
	p, ok := PlanCombine("big", 24*gb, selfStatus("a", 8, 8), live)
	if !ok || len(p.Parts) != MaxCombine {
		t.Fatalf("exactly %d members: ok=%v parts=%d", MaxCombine, ok, len(p.Parts))
	}
	// A fifth would be needed for 32 GB (39.4 GB).
	live = append(live, cm("e", 8, 8))
	if _, ok := PlanCombine("big", 32*gb, selfStatus("a", 8, 8), live); ok {
		t.Fatal("five members needed: want no plan")
	}
	// ...though five members could hold 36 GB, the plan stops at four.
	if _, ok := PlanCombine("big", 30*gb, selfStatus("a", 8, 8), live); ok {
		t.Fatal("30 GB needs 37 GB, more than four give: want no plan")
	}
}

func TestPlanBetaWhenSystemsDiffer(t *testing.T) {
	self := selfStatus("a", 12, 12)
	other := cm("b", 12, 12)
	p, _ := PlanCombine("big", 18*gb, self, []MemberStatus{other})
	if p.Beta {
		t.Fatal("same system: Beta set")
	}
	other.Status.System = "windows/amd64/nvidia"
	p, _ = PlanCombine("big", 18*gb, self, []MemberStatus{other})
	if !p.Beta {
		t.Fatal("different systems: want Beta")
	}
}

func TestPlanFailsWhenTooBig(t *testing.T) {
	self := selfStatus("a", 12, 12)
	if _, ok := PlanCombine("big", 40*gb, self, []MemberStatus{cm("b", 12, 12)}); ok {
		t.Fatal("40 GB on 24 GB: want no plan")
	}
	// More than MaxCombine members would be needed.
	live := []MemberStatus{cm("b", 4, 4), cm("c", 4, 4), cm("d", 4, 4), cm("e", 4, 4), cm("f", 4, 4)}
	if _, ok := PlanCombine("big", 20*gb, selfStatus("a", 4, 4), live); ok {
		t.Fatal("needs 6 members, max is 4: want no plan")
	}
}

func TestPlanDeterministic(t *testing.T) {
	self := selfStatus("a", 12, 12)
	l1 := []MemberStatus{cm("b", 12, 12), cm("c", 12, 12), cm("d", 12, 12)}
	l2 := []MemberStatus{l1[2], l1[0], l1[1]}
	p1, _ := PlanCombine("big", 25*gb, self, l1)
	p2, _ := PlanCombine("big", 25*gb, self, l2)
	if !eqIDs(planIDs(p1), planIDs(p2)) {
		t.Fatalf("order changed the plan: %v vs %v", planIDs(p1), planIDs(p2))
	}
}
