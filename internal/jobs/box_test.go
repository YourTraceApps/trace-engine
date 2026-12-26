package jobs

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

var probeOnce = sync.OnceValues(func() ([]byte, error) {
	dir, err := os.MkdirTemp("", "probe")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	out := filepath.Join(dir, "probe.wasm")
	cmd := exec.Command("go", "build", "-o", out, "./testdata/probe")
	cmd.Env = append(os.Environ(), "GOOS=wasip1", "GOARCH=wasm", "CGO_ENABLED=0", "GOFLAGS=")
	if b, err := cmd.CombinedOutput(); err != nil {
		return nil, errors.New(string(b))
	}
	return os.ReadFile(out)
})

func probe(t *testing.T) []byte {
	t.Helper()
	b, err := probeOnce()
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// shared keeps the probe compiled between tests, as the gateway does
// between pieces.
var shared Box

func runProbe(t *testing.T, p Piece) (Result, error) {
	t.Helper()
	p.Program = probe(t)
	return shared.Run(context.Background(), p)
}

func TestBoxReadsInputAndKeepsOutput(t *testing.T) {
	res, err := runProbe(t, Piece{Args: []string{"upper"}, Input: []File{{"a.txt", []byte("hello")}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Output) != 1 || res.Output[0].Name != "sub/a.txt" || string(res.Output[0].Data) != "HELLO" {
		t.Fatalf("output %+v", res.Output)
	}
	if res.Stdout != "done\n" {
		t.Fatalf("stdout %q", res.Stdout)
	}
}

func TestBoxKeepsProgramIn(t *testing.T) {
	dir := t.TempDir()
	secret := filepath.Join(dir, "secret.txt")
	if err := os.WriteFile(secret, []byte("top secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BOX_SECRET", "1")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
	res, err := runProbe(t, Piece{Args: []string{"escape", filepath.ToSlash(secret), "/etc/passwd", "/etc/hosts", port},
		Input: []File{{"x.txt", []byte("x")}}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Stdout != "" {
		t.Fatalf("the program got out:\n%s", res.Stdout)
	}
	if b, _ := os.ReadFile(secret); string(b) != "top secret" {
		t.Fatalf("the file changed: %q", b)
	}
}

func TestBoxLimits(t *testing.T) {
	for _, c := range []struct{ do, want string }{
		{"spin", "time limit"}, {"sleep", "time limit"},
		{"flood", "wrote more"}, {"many", "wrote more"}, {"fail", "error 7"},
	} {
		t.Run(c.do, func(t *testing.T) {
			p := Piece{Args: []string{c.do}, Timeout: 20 * time.Second}
			if c.want == "time limit" {
				p.Timeout = time.Second
			}
			began := time.Now()
			_, err := runProbe(t, p)
			var f *Failure
			if !errors.As(err, &f) || !strings.Contains(f.Message, c.want) {
				t.Fatalf("got %v", err)
			}
			if c.want == "time limit" && time.Since(began) > 15*time.Second {
				t.Fatalf("took %s to stop", time.Since(began))
			}
		})
	}
}

func TestBoxMemoryLimit(t *testing.T) {
	_, err := runProbe(t, Piece{Args: []string{"hog"}, MemoryMB: 64, Timeout: 20 * time.Second})
	var f *Failure
	if !errors.As(err, &f) || strings.Contains(f.Message, "time limit") {
		t.Fatalf("got %v", err)
	}
	// 8 MB at a time inside 64 MB: it cannot have got past 7.
	if strings.Contains(f.Stderr, "7 8 ") {
		t.Fatalf("held more than its limit: %s", f.Stderr[:min(200, len(f.Stderr))])
	}
}

func TestBoxStopsWithContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(500*time.Millisecond, cancel)
	if _, err := shared.Run(ctx, Piece{Program: probe(t), Args: []string{"spin"}}); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
}

func TestBoxRefusesNonProgram(t *testing.T) {
	var b Box
	var f *Failure
	if _, err := b.Run(context.Background(), Piece{Program: []byte("#!/bin/sh")}); !errors.As(err, &f) {
		t.Fatalf("got %v", err)
	}
}
