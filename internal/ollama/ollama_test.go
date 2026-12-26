package ollama_test

import (
	"context"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"aigate/internal/ollama"
	"aigate/internal/ollama/ollamatest"
)

func client(t *testing.T, f *ollamatest.Fake) *ollama.Client {
	u, _ := url.Parse(f.URL())
	return ollama.New(u)
}

func TestVersionTagsPsLoadCreate(t *testing.T) {
	f := ollamatest.New(t)
	f.Add(ollamatest.Model{Name: "small:3b", Capabilities: []string{"completion", "tools"}, TrainedCtx: 131072, LoadCtx: 4096})
	c := client(t, f)
	ctx := context.Background()

	if v, err := c.Version(ctx); err != nil || v != "0.40.16" {
		t.Fatalf("version %q %v", v, err)
	}
	tags, err := c.Tags(ctx)
	if err != nil || len(tags) != 1 || tags[0].Name != "small:3b" || tags[0].ContextLength != 131072 || !tags[0].Has("tools") {
		t.Fatalf("tags %+v %v", tags, err)
	}
	if err := c.Load(ctx, "small:3b"); err != nil {
		t.Fatal(err)
	}
	ps, err := c.Ps(ctx)
	if err != nil || len(ps) != 1 || ps[0].ContextLength != 4096 {
		t.Fatalf("ps %+v %v", ps, err)
	}
	if err := c.CreateWithContext(ctx, "small:3b-te-ctx16384", "small:3b", 16384); err != nil {
		t.Fatal(err)
	}
	if got := f.Creates(); len(got) != 1 || got[0] != "small:3b-te-ctx16384<-small:3b:16384" {
		t.Fatalf("creates %v", got)
	}
}

func TestStatusError(t *testing.T) {
	f := ollamatest.New(t)
	err := client(t, f).Load(context.Background(), "missing")
	var se *ollama.StatusError
	if !errors.As(err, &se) || se.Status != 404 {
		t.Fatalf("got %v", err)
	}
}

func TestUnreachable(t *testing.T) {
	f := ollamatest.New(t)
	c := client(t, f)
	f.Close()
	if _, err := c.Version(context.Background()); err == nil {
		t.Fatal("want an error from a stopped server")
	}
}

func TestAtLeast(t *testing.T) {
	for _, tc := range []struct {
		v, min string
		want   bool
	}{
		{"0.40.16", "0.40.0", true},
		{"0.40.0", "0.40.0", true},
		{"0.40", "0.40.0", true},
		{"0.20.3", "0.40.0", false},
		{"1.0.0", "0.40.0", true},
		{"0.41.0-rc1", "0.40.0", true},
		{"v0.40.1", "0.40.0", true},
		{"", "0.40.0", false},
		{"garbage", "0.40.0", false},
	} {
		if got := ollama.AtLeast(tc.v, tc.min); got != tc.want {
			t.Errorf("AtLeast(%q,%q)=%v", tc.v, tc.min, got)
		}
	}
}

func TestPullSumsLayers(t *testing.T) {
	f := ollamatest.New(t)
	var last ollama.Progress
	n := 0
	if err := client(t, f).Pull(context.Background(), "new:1b", func(p ollama.Progress) { last = p; n++ }); err != nil {
		t.Fatal(err)
	}
	if last.Status != "success" || last.Completed != 200 || last.Total != 200 || n < 4 {
		t.Fatalf("last %+v after %d", last, n)
	}
	if tags, _ := client(t, f).Tags(context.Background()); len(tags) != 1 {
		t.Fatalf("not installed: %v", tags)
	}
}

func TestImportFileAndDelete(t *testing.T) {
	f := ollamatest.New(t)
	c := client(t, f)
	path := filepath.Join(t.TempDir(), "mine.gguf")
	os.WriteFile(path, []byte("GGUF fake weights"), 0o600)
	var stages []string
	if err := c.ImportFile(context.Background(), "mine:latest", path, func(s string, d, n int64) {
		if len(stages) == 0 || stages[len(stages)-1] != s {
			stages = append(stages, s)
		}
	}); err != nil {
		t.Fatal(err)
	}
	if len(stages) != 2 || stages[0] != "checking" || stages[1] != "copying" {
		t.Fatalf("stages %v", stages)
	}
	tags, _ := c.Tags(context.Background())
	if len(tags) != 1 || tags[0].Name != "mine:latest" {
		t.Fatalf("tags %+v", tags)
	}
	// A second import of the same file skips the copy.
	stages = nil
	c.ImportFile(context.Background(), "mine2:latest", path, func(s string, d, n int64) {
		if len(stages) == 0 || stages[len(stages)-1] != s {
			stages = append(stages, s)
		}
	})
	if len(stages) != 1 {
		t.Fatalf("copied again: %v", stages)
	}
	if err := c.Delete(context.Background(), "mine:latest"); err != nil {
		t.Fatal(err)
	}
	if tags, _ := c.Tags(context.Background()); len(tags) != 1 || tags[0].Name != "mine2:latest" {
		t.Fatalf("after delete %+v", tags)
	}
}
