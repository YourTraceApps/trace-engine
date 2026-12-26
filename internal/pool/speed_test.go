package pool

import (
	"math"
	"strings"
	"testing"
	"time"
)

func near(a, b float64) bool { return math.Abs(a-b) < 1e-6 }

func TestEstimateSingle(t *testing.T) {
	// 100 GB/s, a 10 GB model: 100 * Efficiency / 10 tokens a second.
	got := EstimateSingle(10e9, Status{BandwidthGBs: 100})
	if want := 100 * Efficiency / 10; !near(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	// A member that sends no bandwidth is treated as the table's unknown.
	got = EstimateSingle(10e9, Status{})
	if want := 40 * Efficiency / 10; !near(got, want) {
		t.Fatalf("unknown: got %v, want %v", got, want)
	}
	if EstimateSingle(0, Status{BandwidthGBs: 100}) != 0 {
		t.Fatal("no size: want 0")
	}
}

func TestEstimateCombinedAddsNetwork(t *testing.T) {
	p := Plan{Model: "big", Host: "a", Parts: []Part{{ID: "a", Share: 0.5}, {ID: "b", Share: 0.5}}}
	st := map[string]Status{"a": {BandwidthGBs: 100}, "b": {BandwidthGBs: 100}}
	size := int64(20e9)
	fast := EstimateCombined(p, size, st, map[string]time.Duration{"b": time.Millisecond})
	slow := EstimateCombined(p, size, st, map[string]time.Duration{"b": 10 * time.Millisecond})
	if !(slow < fast) {
		t.Fatalf("10 ms (%v) should be lower than 1 ms (%v)", slow, fast)
	}
	want := 1 / (20*0.5/(100*Efficiency) + 20*0.5/(100*Efficiency) + 0.001*RoundTripsPerToken)
	if !near(fast, want) {
		t.Fatalf("got %v, want %v", fast, want)
	}
	// The host's own round trip does not count: it is not a helper.
	withHost := EstimateCombined(p, size, st, map[string]time.Duration{"a": time.Second, "b": time.Millisecond})
	if !near(withHost, fast) {
		t.Fatalf("host rtt counted: %v vs %v", withHost, fast)
	}
}

func TestWordsTextFloorsAtOne(t *testing.T) {
	for _, c := range []struct {
		tps  float64
		want string
	}{
		{0, "about 1 word a second"},
		{0.2, "about 1 word a second"},
		{1.5, "about 1 word a second"},
		{8, "about 6 words a second"},
		{20, "about 15 words a second"},
	} {
		if got := WordsText(c.tps); got != c.want {
			t.Errorf("WordsText(%v) = %q, want %q", c.tps, got, c.want)
		}
	}
	for _, bad := range []string{"slow", "token"} {
		if strings.Contains(WordsText(3), bad) {
			t.Fatal(bad)
		}
	}
}

func TestRTTIsMedianOfLastFive(t *testing.T) {
	var h heartbeats
	if h.rtt("x") != 0 {
		t.Fatal("unknown member: want 0")
	}
	for _, ms := range []int{500, 10, 12, 11, 13, 9} { // the first falls out
		h.noteRTT("x", time.Duration(ms)*time.Millisecond)
	}
	if got := h.rtt("x"); got != 11*time.Millisecond {
		t.Fatalf("got %v, want 11ms", got)
	}
}
