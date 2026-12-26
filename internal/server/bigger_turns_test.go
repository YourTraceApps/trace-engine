package server

import (
	"context"
	"testing"
	"time"
)

func TestTurnsKeepSidesApartAndInOrder(t *testing.T) {
	var g turns
	ctx := context.Background()
	a, _ := g.take(ctx, "")
	b, _ := g.take(ctx, "") // the same side runs together
	got := make(chan string, 4)
	ask := func(key, name string) {
		n := len(g.queueLen())
		go func() {
			done, err := g.take(ctx, key)
			if err != nil {
				t.Error(err)
				return
			}
			got <- name
			done()
		}()
		for len(g.queueLen()) == n {
			time.Sleep(time.Millisecond)
		}
	}
	ask("big", "big1")
	ask("", "local3") // came later, so it waits behind big1
	// One that gives up in the queue holds nobody back.
	gone, cancel := context.WithCancel(ctx)
	left := make(chan error, 1)
	go func() { _, err := g.take(gone, "other"); left <- err }()
	for len(g.queueLen()) != 3 {
		time.Sleep(time.Millisecond)
	}
	cancel()
	if <-left == nil {
		t.Error("a cancelled wait got a turn")
	}
	a()
	a() // twice is once
	select {
	case n := <-got:
		t.Fatalf("%s ran beside a local answer", n)
	case <-time.After(20 * time.Millisecond):
	}
	b()
	if x, y := <-got, <-got; x != "big1" || y != "local3" {
		t.Errorf("order %s, %s", x, y)
	}
}

func (t *turns) queueLen() []*turn {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]*turn(nil), t.queue...)
}
