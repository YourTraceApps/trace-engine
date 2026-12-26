package server_test

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"aigate/internal/pool"
	"aigate/internal/server"
	"aigate/internal/store"
)

// Each model is asked about from the laptop: one runs on it, one on the
// big Mac, one needs two computers, one needs more than there are, and one
// nobody has.
func TestWhereRoute(t *testing.T) {
	combineTiming(t)
	d := pool.NewFakeDiscovery()
	laptop := newComb(t, d, "Laptop", 16, false, nil, model("small:1b", 1))
	studio := newComb(t, d, "Mac Studio", 64, false, nil, model("mid:30b", 30), model("huge:50b", 50), model("enormous:200b", 200))
	mini := newComb(t, d, "Mac mini", 32, false, nil)
	mesh(t, laptop, studio, mini)
	eventually(t, "the laptop hears of the big models", func() bool {
		for _, m := range laptop.node.Live() {
			if m.Member.Name == "Mac Studio" && len(m.Status.Models) == 3 {
				return true
			}
		}
		return false
	})

	rec, _ := laptop.req("GET", "/admin/pool/where?models=small:1b,mid:30b,huge:50b,enormous:200b,ghost:1b", "", "", admin)
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	var got []struct {
		Name           string `json:"name"`
		Where          string `json:"where"`
		Member         string `json:"member"`
		WordsPerSecond int    `json:"words_per_second"`
		Beta           bool   `json:"beta"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || len(got) != 5 {
		t.Fatalf("%v: %s", err, rec.Body.String())
	}
	want := []struct{ name, where, member string }{
		{"small:1b", "here", ""},
		{"mid:30b", "member", "Mac Studio"},
		{"huge:50b", "together", ""},
		{"enormous:200b", "none", ""},
		{"ghost:1b", "none", ""},
	}
	for i, w := range want {
		g := got[i]
		if g.Name != w.name || g.Where != w.where || g.Member != w.member {
			t.Errorf("%d: got %+v, want %+v", i, g, w)
		}
		if w.where == "none" {
			if g.WordsPerSecond != 0 {
				t.Errorf("%s: words %d, want 0", w.name, g.WordsPerSecond)
			}
		} else if g.WordsPerSecond < 1 {
			t.Errorf("%s: words %d, want at least 1", w.name, g.WordsPerSecond)
		}
		if g.Beta {
			t.Errorf("%s: same system, want no beta", w.name)
		}
	}
	// A bad name is left out rather than echoed.
	rec, _ = laptop.req("GET", "/admin/pool/where?models=a%20b%3Cscript%3E", "", "", admin)
	if rec.Code != 200 || strings.Contains(rec.Body.String(), "script") {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
}

// The computer asking is part of the plan: two 16 GB computers run a model
// that fits on neither.
func TestWhereCountsThisComputer(t *testing.T) {
	combineTiming(t)
	d := pool.NewFakeDiscovery()
	a := newComb(t, d, "Mac A", 16, false, nil, model("mid:17b", 17))
	b := newComb(t, d, "Mac B", 16, false, nil)
	mesh(t, a, b)
	eventually(t, "a hears of the model", func() bool { return len(b.node.Live()) == 1 && len(b.node.Live()[0].Status.Models) == 1 })
	for _, r := range []*comb{a, b} {
		rec, _ := r.req("GET", "/admin/pool/where?models=mid:17b", "", "", admin)
		var got []map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || len(got) != 1 || got[0]["where"] != "together" {
			t.Fatalf("%s: %s", idOf(r), rec.Body.String())
		}
	}
}

// This computer's own bandwidth is used for its part.
func TestWhereUsesThisComputersBandwidth(t *testing.T) {
	self := pool.Status{ID: "a", Name: "A", Sharing: true, CanCombine: true, MemoryGB: 16, AllowedGB: 12, FreeGB: 12, System: "darwin/arm64/apple", BandwidthGBs: 100}
	other := pool.MemberStatus{Member: store.Member{ID: "b", Name: "B"}, Status: pool.Status{ID: "b", Name: "B", Sharing: true, CanCombine: true,
		MemoryGB: 16, AllowedGB: 12, FreeGB: 10, System: "darwin/arm64/apple", BandwidthGBs: 100,
		Models: []pool.ModelInfo{{Name: "mid:17b", SizeBytes: 17e9}}}}
	rtt := func(string) time.Duration { return time.Millisecond }
	where, _, slow, _ := server.WhereIs("mid:17b", self, []pool.MemberStatus{other}, rtt)
	if where != "together" {
		t.Fatalf("where %q", where)
	}
	self.BandwidthGBs = 800
	_, _, fast, _ := server.WhereIs("mid:17b", self, []pool.MemberStatus{other}, rtt)
	if fast <= slow {
		t.Fatalf("faster self gave %d, slower %d", fast, slow)
	}
}

func TestWhereBetaWhenSystemsDiffer(t *testing.T) {
	self := pool.Status{ID: "a", Name: "A", Sharing: true, CanCombine: true, MemoryGB: 16, AllowedGB: 12, FreeGB: 12, System: "darwin/arm64/apple"}
	other := pool.MemberStatus{Member: store.Member{ID: "b", Name: "B"}, Status: pool.Status{ID: "b", Name: "B", Sharing: true, CanCombine: true,
		MemoryGB: 16, AllowedGB: 12, FreeGB: 10, System: "windows/amd64/intel", Models: []pool.ModelInfo{{Name: "mid:17b", SizeBytes: 17e9}}}}
	where, _, _, beta := server.WhereIs("mid:17b", self, []pool.MemberStatus{other}, func(string) time.Duration { return 0 })
	if where != "together" || !beta {
		t.Fatalf("%s beta %v", where, beta)
	}
	other.Status.System = self.System
	if _, _, _, beta = server.WhereIs("mid:17b", self, []pool.MemberStatus{other}, func(string) time.Duration { return 0 }); beta {
		t.Fatal("same system: want no beta")
	}
}

func TestWhereLargerRTTLowersWords(t *testing.T) {
	self := pool.Status{ID: "a", Name: "A", Sharing: true, CanCombine: true, MemoryGB: 16, AllowedGB: 12, FreeGB: 12, System: "darwin/arm64/apple", BandwidthGBs: 800}
	other := pool.MemberStatus{Member: store.Member{ID: "b", Name: "B"}, Status: pool.Status{ID: "b", Name: "B", Sharing: true, CanCombine: true,
		MemoryGB: 16, AllowedGB: 12, FreeGB: 10, System: "darwin/arm64/apple", BandwidthGBs: 800, Models: []pool.ModelInfo{{Name: "mid:17b", SizeBytes: 17e9}}}}
	_, _, near, _ := server.WhereIs("mid:17b", self, []pool.MemberStatus{other}, func(string) time.Duration { return time.Millisecond })
	_, _, far, _ := server.WhereIs("mid:17b", self, []pool.MemberStatus{other}, func(string) time.Duration { return 100 * time.Millisecond })
	if far >= near {
		t.Fatalf("100 ms gave %d words, 1 ms gave %d", far, near)
	}
}

func TestWhereCapAndEmptyAndSecret(t *testing.T) {
	p := newPoolRig(t, pool.NewFakeDiscovery(), "A")
	count := func(q string) int {
		rec, _ := p.req("GET", "/admin/pool/where"+q, "", "", admin)
		var got []any
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &got) != nil {
			t.Fatalf("%q: %d %s", q, rec.Code, rec.Body.String())
		}
		return len(got)
	}
	if n := count("?models="); n != 0 {
		t.Fatalf("empty: %d", n)
	}
	if n := count(""); n != 0 {
		t.Fatalf("none given: %d", n)
	}
	var names []string
	for i := 0; i < 80; i++ {
		names = append(names, "m"+strconv.Itoa(i)+":1b")
	}
	if n := count("?models=" + strings.Join(names, ",")); n != 50 {
		t.Fatalf("cap: %d, want 50", n)
	}
	if rec, _ := p.req("GET", "/admin/pool/where?models=a", "", "", nil); rec.Code != 401 {
		t.Fatalf("without secret: %d", rec.Code)
	}
}
