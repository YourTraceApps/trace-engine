package server_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"aigate/internal/pool"
	"aigate/internal/presence"
	"aigate/internal/rules"
	"aigate/internal/server"
)

func TestStandIn(t *testing.T) {
	gb := func(name string, n float64) pool.ModelInfo {
		return pool.ModelInfo{Name: name, SizeBytes: int64(n * 1e9)}
	}
	have := []pool.ModelInfo{gb("vision:2b", 1.7), gb("big:27b", 18.2), gb("mid:9b", 7.6), gb("small:3b", 2)}
	for _, c := range []struct {
		name string
		have []pool.ModelInfo
		size float64
		mem  float64
		want string
	}{
		{"a small one for a small one", have, 3.4, 32, "small:3b"},
		{"a middling one", have, 7.6, 32, "mid:9b"},
		{"the closest, not the largest", append(have[:4:4], gb("twice:20b", 13.8)), 8.1, 32, "mid:9b"},
		{"a big one", have, 20, 32, "big:27b"},
		{"a big one, little memory", have, 20, 16, "mid:9b"},
		{"size not known", have, 0, 32, "mid:9b"},
		{"all are bigger", have[1:3], 2, 32, "mid:9b"},
		{"none", nil, 2, 32, ""},
	} {
		if got := server.StandIn(c.have, int64(c.size*1e9), c.mem); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// The only computer with a model stops sharing, or goes without a word. An
// app that asks for it is answered at once by one like it, not by the largest
// one here and not with an error, whether or not it's the one in use.
func TestModelOnAnUnavailableComputer(t *testing.T) {
	for _, inUse := range []bool{true, false} {
		for _, gone := range []bool{true, false} {
			d := pool.NewFakeDiscovery()
			a := newRouterRig(t, d, "Mac mini", model("huge:27b", 17), model("like:3b", 2))
			var w *rules.Watcher
			b := newRouterRigWith(t, d, "Laptop", ruled(&presence.Fake{R: away}, shareAll, &w), model("its:4b", 3))
			pairVia(t, a.poolRig, b.poolRig)
			if inUse {
				if err := pool.SetModelInUse(a.st, "its:4b", time.Now()); err != nil {
					t.Fatal(err)
				}
			}
			refresh(t, a)
			if gone {
				b.psrv.CloseClientConnections()
				b.psrv.Close()
			} else {
				off := shareAll
				off.Share = false
				setRules(t, b, w, off)
				refresh(t, a)
			}
			start := time.Now()
			resp := a.ask(t, context.Background(), `{"model":"its:4b"}`)
			if body := readBody(t, resp); resp.StatusCode != 200 || !strings.Contains(string(a.up.Last().Body), `"model":"like:3b"`) || b.up.Calls() != 0 {
				t.Fatalf("in use %v, gone %v: %d %s, sent %s", inUse, gone, resp.StatusCode, body, a.up.Last().Body)
			}
			if took := time.Since(start); took > 5*time.Second {
				t.Fatalf("in use %v, gone %v: took %v", inUse, gone, took)
			}
		}
	}
}
