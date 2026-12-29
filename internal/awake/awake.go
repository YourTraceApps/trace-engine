// Package awake keeps this computer from going to sleep by itself while it
// works for the person's other computers. The screen may still turn off, and
// sleep the person asks for (the menu, a closed lid) still happens.
package awake

import (
	"context"
	"time"
)

// Run holds this computer awake whenever want says so, looking every few
// seconds, until ctx ends.
func Run(ctx context.Context, want func() bool) {
	var release func()
	stop := func() {
		if release != nil {
			release()
			release = nil
		}
	}
	defer stop()
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		switch on := want(); {
		case on && release == nil:
			release = hold()
		case !on:
			stop()
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
