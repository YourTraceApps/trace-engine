package llamacpp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sync"

	"aigate/internal/engine"
	"aigate/internal/models"
)

// ReleaseBase is where llama.cpp releases are downloaded from. Tests point
// it at a local server.
var ReleaseBase = "https://github.com/ggml-org/llama.cpp/releases/download"

// cudaVersion is the CUDA build used on Windows: 12.4 runs on older NVIDIA
// drivers and cards than 13.x.
const cudaVersion = "12.4"

func cudaAsset() string   { return "llama-" + Tag() + "-bin-win-cuda-" + cudaVersion + "-x64.zip" }
func cudartAsset() string { return "cudart-llama-bin-win-cuda-" + cudaVersion + "-x64.zip" }

// system and sumOf are models.ThisMac (which asks nvidia-smi) and Sum;
// tests change them.
var (
	system = models.ThisMac
	sumOf  = Sum
)

// Logger receives the details behind EnsureCUDA's errors, which may name
// the runtime, addresses and folders. The errors themselves name none.
var Logger = slog.Default()

// What a person may see when the graphics card download fails. None names
// a runtime, an address or a folder.
var (
	errDamaged = errors.New("The graphics card download did not match its published checksum, so it was not used.")
	errStopped = errors.New("The graphics card download stopped. Try again.")
	errSaving  = errors.New("The graphics card download could not be saved on this computer. Try again.")
	errUnknown = errors.New("The graphics card download is not one Trace Engine knows, so it was not used.")
)

// cudaMu keeps installs one at a time, so two never share the unpacking
// folder.
var cudaMu sync.Mutex

// EnsureCUDA installs llama.cpp's CUDA build, with NVIDIA's runtime beside
// it, into CUDADir, on a Windows x64 computer with an NVIDIA card (seen by
// nvidia-smi). Both zips are checked against packaging/llamacpp.sums before
// anything is unpacked, and unpacked with engine's safe unzip. Elsewhere,
// or when it is already installed, it does nothing. Safe to call again
// after a failure, and from several goroutines. Errors are plain sentences
// for a person (or ctx's error); the detail goes to Logger.
func EnsureCUDA(ctx context.Context, stateDir string, progress engine.Progress) error {
	if goos != "windows" || goarch != "amd64" {
		return nil
	}
	if s := system(); s.GPUMemoryGB <= 0 || (s.GPUVendor != "" && s.GPUVendor != models.VendorNVIDIA) {
		return nil
	}
	cudaMu.Lock()
	defer cudaMu.Unlock()
	dir := CUDADir(stateDir)
	if _, err := os.Stat(filepath.Join(dir, ".complete")); err == nil {
		return nil
	}
	if progress == nil {
		progress = func(string, int64, int64) {}
	}
	fail := func(plain error, what string, err error) error {
		Logger.Warn("CUDA llama.cpp install failed", "step", what, "err", err, "dir", dir)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return plain
	}
	parent := filepath.Dir(dir)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return fail(errSaving, "make folder", err)
	}
	var files []string
	defer func() {
		for _, f := range files {
			os.Remove(f)
		}
	}()
	for _, asset := range []string{cudaAsset(), cudartAsset()} {
		want, ok := sumOf(asset)
		if !ok {
			return fail(errUnknown, "no pinned sum", errors.New(asset))
		}
		tmp, err := os.CreateTemp(parent, "download-*")
		if err != nil {
			return fail(errSaving, "temp file", err)
		}
		files = append(files, tmp.Name())
		got, err := fetch(ctx, ReleaseBase+"/"+Tag()+"/"+asset, tmp, progress)
		if cerr := tmp.Close(); err == nil && cerr != nil {
			return fail(errSaving, "write "+asset, cerr)
		}
		if err != nil {
			return fail(errStopped, "download "+asset, err)
		}
		progress("checking", 0, 0)
		if got != want {
			return fail(errDamaged, "checksum "+asset, fmt.Errorf("got %s, want %s", got, want))
		}
	}
	progress("unpacking", 0, 0)
	staging := dir + ".partial"
	os.RemoveAll(staging)
	for _, f := range files {
		if err := engine.Unzip(f, staging); err != nil {
			os.RemoveAll(staging)
			return fail(errDamaged, "unzip", err)
		}
	}
	os.RemoveAll(dir)
	if err := os.Rename(staging, dir); err != nil {
		os.RemoveAll(staging)
		return fail(errSaving, "rename", err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".complete"), []byte(Tag()+" cuda-"+cudaVersion+"\n"), 0o600); err != nil {
		return fail(errSaving, "mark complete", err)
	}
	return nil
}

// fetch downloads url into to and returns its SHA-256.
func fetch(ctx context.Context, url string, to io.Writer, progress engine.Progress) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("the download stopped: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("the download could not start (%d)", resp.StatusCode)
	}
	h := sha256.New()
	var done int64
	buf := make([]byte, 1<<20)
	for {
		n, err := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := to.Write(buf[:n]); werr != nil {
				return "", werr
			}
			h.Write(buf[:n])
			done += int64(n)
			progress("downloading", done, resp.ContentLength)
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", fmt.Errorf("the download stopped: %w", err)
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
