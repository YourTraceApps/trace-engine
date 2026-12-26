package pool

import "sort"

// MaxCombine is the most computers that run one model together.
const MaxCombine = 4

// Part is one computer's share of a combined model. Share is its allowed
// memory over the sum for the plan.
type Part struct {
	ID, Name string
	Share    float64
}

// Plan says which computers run a model together. Parts[0] is the host.
// Beta is set when the parts differ in system or chip family.
type Plan struct {
	Model string
	Host  string
	Parts []Part
	Beta  bool
}

// NeedsCombining reports whether no single sharing member, this computer
// included, fits a model of size bytes.
func NeedsCombining(size int64, self Status, live []MemberStatus) bool {
	if self.Sharing && Fits(size, EffectiveAllowedGB(self)) {
		return false
	}
	for _, m := range live {
		if m.Away || !m.Status.Sharing {
			continue
		}
		if Fits(size, EffectiveAllowedGB(m.Status)) {
			return false
		}
	}
	return true
}

// hostBefore reports whether a ranks before b as host of model.
func hostBefore(a, b candidate, model string) bool {
	ai, bi := a.st.Hosting != nil && a.st.Hosting.Model == model, b.st.Hosting != nil && b.st.Hosting.Model == model
	if ai != bi {
		return ai
	}
	if ai {
		return a.id < b.id
	}
	if ah, bh := listsModel(a.st, model), listsModel(b.st, model); ah != bh {
		return ah
	}
	if a.st.FreeGB != b.st.FreeGB {
		return a.st.FreeGB > b.st.FreeGB
	}
	return a.id < b.id
}

// listsModel reports whether s lists model as installed.
func listsModel(s Status, model string) bool {
	for _, m := range s.Models {
		if m.Name == model {
			return true
		}
	}
	return false
}

// candidate is an eligible computer: its status with the name it goes by.
type candidate struct {
	id, name string
	st       Status
}

// PlanCombine decides which computers run model together and how to split
// it. It reports false when no plan of at most MaxCombine computers fits.
// The same inputs always give the same plan: candidates are sorted by ID
// first, and ties go to the lower ID.
func PlanCombine(model string, size int64, self Status, live []MemberStatus) (Plan, bool) {
	var cands []candidate
	seen := map[string]bool{}
	// This computer counts only if its own verdict is ok.
	if self.ID != "" && self.Sharing && self.CanCombine {
		cands = append(cands, candidate{self.ID, self.Name, self})
		seen[self.ID] = true
	}
	for _, m := range live {
		id := m.Member.ID
		if id == "" || seen[id] || m.Away || !m.Status.Sharing || !m.Status.CanCombine {
			continue
		}
		name := m.Status.Name
		if name == "" {
			name = m.Member.Name
		}
		cands = append(cands, candidate{id, name, m.Status})
		seen[id] = true
	}
	if len(cands) == 0 {
		return Plan{}, false
	}
	// Most free first, ties to the lower ID.
	sort.Slice(cands, func(i, j int) bool {
		if cands[i].st.FreeGB != cands[j].st.FreeGB {
			return cands[i].st.FreeGB > cands[j].st.FreeGB
		}
		return cands[i].id < cands[j].id
	})
	// The host: the incumbent, then one that holds the model file (no
	// download first), then the most free, then the lower ID. Of those
	// already announcing this model, the lowest ID, so two hosts after a
	// disagreement settle on one.
	host := 0
	for i, c := range cands {
		if hostBefore(c, cands[host], model) {
			host = i
		}
	}
	chosen := []candidate{cands[host]}
	sum := EffectiveAllowedGB(cands[host].st)
	for i, c := range cands {
		if Fits(size, sum) {
			break
		}
		if i == host {
			continue
		}
		if len(chosen) >= MaxCombine {
			return Plan{}, false
		}
		chosen = append(chosen, c)
		sum += EffectiveAllowedGB(c.st)
	}
	if !Fits(size, sum) {
		return Plan{}, false
	}
	plan := Plan{Model: model, Host: chosen[0].id}
	for _, c := range chosen {
		plan.Parts = append(plan.Parts, Part{ID: c.id, Name: c.name, Share: EffectiveAllowedGB(c.st) / sum})
		if c.st.System != chosen[0].st.System {
			plan.Beta = true
		}
	}
	return plan, true
}
