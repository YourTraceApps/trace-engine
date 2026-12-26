package server

import (
	"testing"
	"time"
)

// failed() is what backs off in production: it doubles from the first wait
// up to the cap.
func TestFailedBacksOff(t *testing.T) {
	c := &combiner{backoffBase: backoffFirst}
	want := []time.Duration{5 * time.Second, 10 * time.Second, 20 * time.Second, 40 * time.Second, 80 * time.Second, 2 * time.Minute, 2 * time.Minute}
	for i, w := range want {
		before := time.Now()
		c.failed()
		if c.backoff != w {
			t.Fatalf("try %d: backoff %v, want %v", i+1, c.backoff, w)
		}
		if c.retryAt.Before(before.Add(w)) {
			t.Fatalf("try %d: retry at %v, too soon", i+1, c.retryAt)
		}
	}
}

// A new model in use is tried at once, whatever the last one's backoff.
func TestNewModelResetsBackoff(t *testing.T) {
	c := &combiner{backoffBase: backoffFirst, bad: map[string]bool{"a": true}, left: map[string]time.Time{"x": time.Now().Add(time.Hour)}}
	c.failed()
	c.failed()
	c.crashes = []time.Time{time.Now()}
	c.useModel("b")
	if !c.retryAt.IsZero() || c.backoff != 0 || len(c.bad) != 0 || len(c.left) != 0 || len(c.crashes) != 0 || c.model != "b" {
		t.Fatalf("after a new model: retryAt %v backoff %v bad %v left %v crashes %v", c.retryAt, c.backoff, c.bad, c.left, c.crashes)
	}
}
