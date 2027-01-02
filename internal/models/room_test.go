package models_test

import (
	"context"
	"testing"

	"aigate/internal/models"
	"aigate/internal/ollama/ollamatest"
)

func TestRoomAutomaticFitsMemory(t *testing.T) {
	const gb = int64(1e9)
	for _, c := range []struct {
		name    string
		mem     models.Memory
		size    int64
		layers  int
		trained int
		want    int
	}{
		{"small computer stays", models.Memory{GB: 8}, 2 * gb, 28, 131072, 16384},
		{"16 GB, small model", models.Memory{GB: 16}, 2 * gb, 28, 131072, 32768},
		{"32 GB, model that nearly fills it", models.Memory{GB: 32}, 18 * gb, 64, 262144, 16384},
		{"64 GB", models.Memory{GB: 64}, 8 * gb, 32, 131072, 65536},
		{"the model's own most", models.Memory{GB: 64}, 2 * gb, 28, 8192, 8192},
		{"kept on the graphics card", models.Memory{GB: 128, GPUGB: 12}, 5 * gb, 32, 131072, 16384},
		{"model says nothing", models.Memory{GB: 64}, 2 * gb, 0, 0, 16384},
	} {
		f := ollamatest.New(t)
		f.Add(ollamatest.Model{Name: "m:1b", Capabilities: chat, Size: c.size, Layers: c.layers, TrainedCtx: c.trained, LoadCtx: 4096})
		m := manager(t, f)
		m.Memory = func() models.Memory { return c.mem }
		if got := m.Room(context.Background(), "m:1b", false); got != c.want {
			t.Errorf("%s: %d, want %d", c.name, got, c.want)
		}
		if name, err := m.Resolve(context.Background(), "m:1b"); err != nil || name != models.DerivedName("m:1b", c.want) {
			t.Errorf("%s: sent to %q, %v", c.name, name, err)
		}
	}
}

func TestRoomChosen(t *testing.T) {
	ctx := context.Background()
	f := ollamatest.New(t)
	f.Add(ollamatest.Model{Name: "m:1b", Capabilities: chat, Size: 2e9, Layers: 28, TrainedCtx: 131072, LoadCtx: 32768})
	m := manager(t, f)
	m.Memory = func() models.Memory { return models.Memory{GB: 16} }
	chosen := 0
	m.Chosen = func(string) int { return chosen }

	// Automatic takes what Ollama gives when that is enough; a coding tool gets more.
	if name, _ := m.Resolve(ctx, "m:1b"); name != "m:1b" {
		t.Fatalf("automatic: %q", name)
	}
	if name, _ := m.ResolveFor(ctx, "m:1b", models.CodingContext); name != "m:1b-te-ctx65536" || m.Room(ctx, "m:1b", true) != 65536 {
		t.Fatalf("coding: %q", name)
	}
	// A choice is kept to exactly, by every app, and takes effect at once.
	for _, n := range []int{16384, 65536} {
		chosen = n
		want := models.DerivedName("m:1b", n)
		for _, least := range []int{0, models.CodingContext} {
			if name, err := m.ResolveFor(ctx, "m:1b", least); err != nil || name != want {
				t.Fatalf("chose %d, at least %d: %q %v", n, least, name, err)
			}
		}
		if got := m.Room(ctx, "m:1b", false); got != n {
			t.Fatalf("chose %d: room %d", n, got)
		}
	}
	info, ok := m.RoomInfo(ctx, "m:1b")
	want := []models.Option{{Tokens: 16384, Fits: true}, {Tokens: 32768, Fits: true}, {Tokens: 65536, Fits: true}, {Tokens: 131072, Fits: false}}
	if !ok || info.Automatic != 32768 || info.Chosen != 65536 || len(info.Options) != len(want) {
		t.Fatalf("%+v", info)
	}
	for i := range want {
		if info.Options[i] != want[i] {
			t.Fatalf("option %d: %+v", i, info.Options[i])
		}
	}
}

// Forget is called when a model is deleted or downloaded, and the copy
// remembered for it may have gone with it.
func TestForgetDropsCopies(t *testing.T) {
	ctx := context.Background()
	f := ollamatest.New(t)
	add := func() { f.Add(ollamatest.Model{Name: "m:1b", Capabilities: chat, Size: 2e9, LoadCtx: 4096}) }
	add()
	m := manager(t, f)
	if name, err := m.Resolve(ctx, "m:1b"); err != nil || name != "m:1b-te-ctx16384" {
		t.Fatal(name, err)
	}
	for _, n := range []string{"m:1b", "m:1b-te-ctx16384"} {
		if err := m.Client().Delete(ctx, n); err != nil {
			t.Fatal(err)
		}
	}
	add()
	m.Forget()
	name, err := m.Resolve(ctx, "m:1b")
	if err != nil {
		t.Fatal(err)
	}
	list, _ := m.Client().Tags(ctx)
	for _, x := range list {
		if x.Name == name {
			return
		}
	}
	t.Fatalf("sent to %q, which isn't installed: %v", name, list)
}

func TestRoomWhenOllamaCannotSay(t *testing.T) {
	ctx := context.Background()
	f := ollamatest.New(t)
	f.Add(ollamatest.Model{Name: "m:1b", Capabilities: chat, Size: 2e9, Layers: 28, TrainedCtx: 131072, LoadCtx: 4096})
	m := manager(t, f)
	m.Memory = func() models.Memory { return models.Memory{GB: 16} }
	f.FailShow(1)
	if got := m.Room(ctx, "m:1b", false); got != 32768 {
		t.Fatalf("one failure: %d", got)
	}
	m.Forget()
	f.FailShow(100)
	if got := m.Room(ctx, "m:1b", false); got != 32768 {
		t.Fatalf("known before: %d", got)
	}
}

func TestRoomStaysWithinLimit(t *testing.T) {
	f := ollamatest.New(t)
	f.Add(ollamatest.Model{Name: "m:1b", Capabilities: chat, Size: 5e9, Layers: 32, TrainedCtx: 131072, LoadCtx: 4096})
	for limit, want := range map[float64]int{0: 32768, 8: 16384, 24: 32768} {
		m := manager(t, f)
		m.Memory = func() models.Memory { return models.Memory{GB: 32, Limit: func(int64) float64 { return limit }} }
		if got := m.Room(context.Background(), "m:1b", false); got != want {
			t.Errorf("limit %v: %d, want %d", limit, got, want)
		}
	}
}
