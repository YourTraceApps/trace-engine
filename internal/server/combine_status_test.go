package server_test

import (
	"context"
	"testing"

	"aigate/internal/pool"
	"aigate/internal/server"
)

// The status says whether this computer can help run a model with others:
// whether the combining programs were found.
func TestStatusCanCombine(t *testing.T) {
	d := pool.NewFakeDiscovery()
	a := newRouterRigWith(t, d, "Mac mini", func(c *server.Config) { c.CanCombine = func() bool { return true } })
	b := newRouterRig(t, d, "Office PC")
	if s := a.node.Status(context.Background()); !s.CanCombine {
		t.Fatal("CanCombine false with the programs found")
	}
	if s := b.node.Status(context.Background()); s.CanCombine {
		t.Fatal("CanCombine true without a way to find the programs")
	}
}
