package engine_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"aigate/internal/engine"
)

func tgz(t *testing.T, files map[string]string) []byte {
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	tw := tar.NewWriter(gz)
	for name, body := range files {
		tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg})
		tw.Write([]byte(body))
	}
	tw.Close()
	gz.Close()
	return b.Bytes()
}

// release serves a fake release: the archive under its real asset name for
// darwin (the test only runs the darwin path) and a sha256sum.txt.
func release(t *testing.T, archive []byte, sum string) {
	asset := engine.Asset("darwin", "arm64")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/sha256sum.txt"):
			w.Write([]byte(sum + "  ./" + asset + "\n"))
		case strings.HasSuffix(r.URL.Path, "/"+asset):
			w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	old := engine.ReleaseBase
	engine.ReleaseBase = srv.URL
	t.Cleanup(func() { engine.ReleaseBase = old })
}

func sum(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

func TestInstallVerifiesAndUnpacks(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("exercises the macOS archive")
	}
	archive := tgz(t, map[string]string{"ollama": "#!/bin/sh\n", "lib/x.dylib": "x"})
	release(t, archive, sum(archive))
	dir := t.TempDir()
	var stages []string
	if err := engine.Install(context.Background(), dir, func(s string, d, n int64) {
		if len(stages) == 0 || stages[len(stages)-1] != s {
			stages = append(stages, s)
		}
	}); err != nil {
		t.Fatal(err)
	}
	if strings.Join(stages, ",") != "downloading,checking,unpacking" {
		t.Fatalf("stages %v", stages)
	}
	bin, ok := engine.Binary(dir)
	if !ok || filepath.Base(bin) != "ollama" {
		t.Fatalf("binary %q %v", bin, ok)
	}
	if st, _ := os.Stat(bin); st.Mode()&0o100 == 0 {
		t.Fatal("not executable")
	}
}

func TestInstallRefusesWrongChecksum(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("exercises the macOS archive")
	}
	archive := tgz(t, map[string]string{"ollama": "evil"})
	release(t, archive, strings.Repeat("0", 64))
	dir := t.TempDir()
	err := engine.Install(context.Background(), dir, nil)
	if err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("got %v", err)
	}
	if _, ok := engine.Binary(dir); ok {
		t.Fatal("installed despite a bad checksum")
	}
}

func TestInstallRefusesEscapingPaths(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("exercises the macOS archive")
	}
	archive := tgz(t, map[string]string{"../../escape": "x"})
	release(t, archive, sum(archive))
	if err := engine.Install(context.Background(), t.TempDir(), nil); err == nil {
		t.Fatal("unpacked a file outside its folder")
	}
}

func TestAssets(t *testing.T) {
	for in, want := range map[string]string{"darwin/arm64": "ollama-darwin.tgz", "windows/amd64": "ollama-windows-amd64.zip",
		"linux/arm64": "ollama-linux-arm64.tar.zst", "plan9/386": ""} {
		p := strings.Split(in, "/")
		if got := engine.Asset(p[0], p[1]); got != want {
			t.Errorf("%s: %q", in, got)
		}
	}
}

// TestRealRelease downloads, checks and unpacks the real release for this
// system. It is slow and uses the network, so it only runs when asked:
// TE_REAL_RELEASE=1 go test ./internal/engine -run TestRealRelease -v
func TestRealRelease(t *testing.T) {
	if os.Getenv("TE_REAL_RELEASE") == "" {
		t.Skip("set TE_REAL_RELEASE=1 to download the real Ollama release")
	}
	dir := t.TempDir()
	last := ""
	err := engine.Install(context.Background(), dir, func(s string, d, n int64) {
		if s != last {
			t.Logf("stage %s (%d MB of %d MB)", s, d>>20, n>>20)
			last = s
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	bin, ok := engine.Binary(dir)
	if !ok {
		t.Fatal("no binary after install")
	}
	out, err := exec.Command(bin, "--version").CombinedOutput()
	t.Logf("%s: %s", bin, strings.TrimSpace(string(out)))
	if err != nil {
		t.Fatal(err)
	}
}

// TestRealSlimWindows fetches only the needed files from the real Windows
// release. TE_REAL_RELEASE=1 go test ./internal/engine -run TestRealSlimWindows -v
func TestRealSlimWindows(t *testing.T) {
	if os.Getenv("TE_REAL_RELEASE") == "" {
		t.Skip("set TE_REAL_RELEASE=1 to fetch from the real release")
	}
	dir := filepath.Join(t.TempDir(), "ollama")
	var lastTotal, lastDone int64
	start := time.Now()
	if err := engine.InstallSlim(context.Background(), "ollama-windows-amd64.zip", dir, func(s string, d, n int64) {
		lastDone, lastTotal = d, n
	}); err != nil {
		t.Fatal(err)
	}
	t.Logf("fetched %d of %d MB in %s", lastDone>>20, lastTotal>>20, time.Since(start).Round(time.Second))
	for _, want := range []string{"ollama.exe", "lib/ollama/vulkan"} {
		if _, err := os.Stat(filepath.Join(dir, want)); err != nil {
			t.Errorf("missing %s", want)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "lib/ollama/cuda_v12")); err == nil {
		t.Error("CUDA was fetched")
	}
}
