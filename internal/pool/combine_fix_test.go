package pool

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"aigate/internal/store"
)

// A member that already holds the model file is the first host, before one
// with more free memory that would have to download it first.
func TestPlanPrefersHostWithModelFile(t *testing.T) {
	size := int64(30 * 1e9) // 39.6 GB with room to run
	self := selfStatus("a", 30, 30)
	b := cm("b", 24, 24)
	b.Status.Models = []ModelInfo{{Name: "big:30b", SizeBytes: size}}
	live := []MemberStatus{b, cm("c", 24, 24)}
	p, ok := PlanCombine("big:30b", size, self, live)
	if !ok || p.Host != "b" {
		t.Fatalf("plan %v %v: want b, which has the file, as host", planIDs(p), ok)
	}
	// Every member works it out the same way.
	q, _ := PlanCombine("big:30b", size, live[0].Status, []MemberStatus{cm("a", 30, 30), live[1]})
	if q.Host != "b" {
		t.Fatalf("seen from b: host %s", q.Host)
	}
	// The incumbent still comes first.
	c := live[1]
	c.Status.Hosting = &Hosting{Model: "big:30b"}
	p, _ = PlanCombine("big:30b", size, self, []MemberStatus{b, c})
	if p.Host != "c" {
		t.Fatalf("incumbent lost the host: %v", planIDs(p))
	}
}

func TestCanonicalModel(t *testing.T) {
	for in, want := range map[string]string{
		"llama3":               "llama3:latest",
		"llama3:8b":            "llama3:8b",
		"library/llama3":       "library/llama3:latest",
		"hf.co/org/repo":       "hf.co/org/repo:latest",
		"hf.co/org/repo:q4":    "hf.co/org/repo:q4",
		"localhost:5000/llama": "localhost:5000/llama:latest",
		"":                     "",
	} {
		if got := CanonicalModel(in); got != want {
			t.Errorf("CanonicalModel(%q) = %q, want %q", in, got, want)
		}
	}
}

// A member on an older build may name a model without its tag: what it
// says is taken in under the full name.
func TestStatusModelNamesTakenInFull(t *testing.T) {
	a, b := newTestNode(t, "A"), newTestNode(t, "B")
	pair(t, a, b)
	b.SetStatusSource(func(context.Context) Status {
		return Status{Models: []ModelInfo{{Name: "llama3", SizeBytes: 1}, {Name: "qwen:7b", SizeBytes: 1}},
			Loaded: []string{"llama3"}, Hosting: &Hosting{Model: "big"}}
	})
	b.beat(ctx)
	l, ok := liveOf(a, b)
	need(t, ok, "A has not heard from B")
	need(t, len(l.Status.Models) == 2 && l.Status.Models[0].Name == "llama3:latest" && l.Status.Models[1].Name == "qwen:7b", l.Status.Models)
	need(t, len(l.Status.Loaded) == 1 && l.Status.Loaded[0] == "llama3:latest", l.Status.Loaded)
	need(t, l.Status.Hosting != nil && l.Status.Hosting.Model == "big:latest", l.Status.Hosting)
}

// The model in use is kept under its full name.
func TestModelInUseFullName(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	require(t, err == nil, err)
	defer st.Close()
	err = SetModelInUse(st, "llama3", time.Now())
	require(t, err == nil, err)
	v, _, _ := st.PoolSetting(ModelInUseKey)
	l, _ := st.Setting(LocalModelKey)
	need(t, v == "llama3:latest" && l == "llama3:latest", v, l)
}
