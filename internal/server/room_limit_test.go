package server_test

import (
	"testing"

	"aigate/internal/pool"
	"aigate/internal/presence"
	"aigate/internal/rules"
	"aigate/internal/server"
)

func TestSharedLimit(t *testing.T) {
	half := shareAll
	half.MaxMemoryPct = 50
	alone := half
	alone.Share = false
	for _, c := range []struct {
		name   string
		rules  rules.Rules
		paired bool
		size   int64
		want   float64
	}{
		{"shared", half, true, 5e8, 2},
		{"too big to be sent questions", half, true, 2e9, 0},
		{"not sharing", alone, true, 5e8, 0},
		{"no other computers", half, false, 5e8, 0},
	} {
		var w *rules.Watcher
		var cfg server.Config
		d := pool.NewFakeDiscovery()
		a := newRouterRigWith(t, d, "Mac mini", func(got *server.Config) {
			ruled(&presence.Fake{R: away}, c.rules, &w)(got)
			got.MemoryGB = 4
			cfg = *got
		})
		w.Reload()
		if c.paired {
			pairVia(t, a.poolRig, newRouterRig(t, d, "Office PC").poolRig)
		}
		if got := server.SharedLimit(cfg, c.size); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}
