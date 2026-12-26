// Package engine installs and runs Trace Engine's own copy of Ollama, so
// nobody has to leave the app to set it up. It downloads Ollama's official
// release for this system from GitHub, checks it against the SHA-256 sums
// Ollama publishes with the release, unpacks it into the state folder, and
// runs "ollama serve" in the background. A copy of Ollama the user installed
// themselves is always preferred.
package engine

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/klauspost/compress/zstd"
)

// Version is the Ollama release Trace Engine installs. Pinned, so an Ollama
// release cannot change behaviour under an existing install.
const Version = "v0.40.18"

// ReleaseBase is where releases are downloaded from. Tests point it at a
// local server.
var ReleaseBase = "https://github.com/ollama/ollama/releases/download"

// Asset is the release file for a system, or "" if there is none.
func Asset(goos, goarch string) string {
	switch goos + "/" + goarch {
	case "darwin/arm64", "darwin/amd64":
		return "ollama-darwin.tgz"
	case "linux/amd64":
		return "ollama-linux-amd64.tar.zst"
	case "linux/arm64":
		return "ollama-linux-arm64.tar.zst"
	case "windows/amd64":
		return "ollama-windows-amd64.zip"
	case "windows/arm64":
		return "ollama-windows-arm64.zip"
	}
	return ""
}

// DownloadMB is roughly how big the download is for this system, so
// people can be told before it starts.
func DownloadMB(goos, goarch string) int {
	return map[string]int{
		"darwin/arm64": 190, "darwin/amd64": 190,
		"linux/amd64": 1650, "linux/arm64": 1700,
		"windows/amd64": 40, "windows/arm64": 40, // the slim install
	}[goos+"/"+goarch]
}

// Dir is where the managed copy lives.
func Dir(stateDir string) string { return filepath.Join(stateDir, "ollama", Version) }

func binName() string {
	if runtime.GOOS == "windows" {
		return "ollama.exe"
	}
	return "ollama"
}

// Binary returns the managed ollama program, if it is installed.
func Binary(stateDir string) (string, bool) {
	dir := Dir(stateDir)
	if _, err := os.Stat(filepath.Join(dir, ".complete")); err != nil {
		return "", false
	}
	for _, p := range []string{filepath.Join(dir, binName()), filepath.Join(dir, "bin", binName())} {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p, true
		}
	}
	return "", false
}

// slimSkip lists the parts of the Windows download that are left out: the
// Nvidia CUDA libraries (1.67 GB of the 1.7 GB). Every other GPU, and
// Nvidia ones too, is served by the Vulkan and CPU libraries that remain.
var slimSkip = []string{"lib/ollama/cuda_", "lib/ollama/rocm"}

// Progress reports an install's stage ("downloading", "checking",
// "unpacking") with bytes done and total (total may be 0 if unknown).
type Progress func(stage string, done, total int64)

// Install downloads, verifies and unpacks the managed copy. It is safe to
// call again after a failure; a finished install is left alone.
func Install(ctx context.Context, stateDir string, progress Progress) error {
	if _, ok := Binary(stateDir); ok {
		return nil
	}
	asset := Asset(runtime.GOOS, runtime.GOARCH)
	if asset == "" {
		return fmt.Errorf("there is no AI engine download for %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	if progress == nil {
		progress = func(string, int64, int64) {}
	}
	dir := Dir(stateDir)
	if strings.HasSuffix(asset, ".zip") {
		return installSlim(ctx, asset, dir, progress)
	}
	want, err := expectedSum(ctx, asset)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dir), "download-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()

	got, err := download(ctx, ReleaseBase+"/"+Version+"/"+asset, tmp, progress)
	if err != nil {
		return err
	}
	progress("checking", 0, 0)
	if got != want {
		return errors.New("the AI engine download did not match its published checksum, so it was not used")
	}
	progress("unpacking", 0, 0)
	staging := dir + ".partial"
	os.RemoveAll(staging)
	if err := extract(tmp.Name(), asset, staging); err != nil {
		os.RemoveAll(staging)
		return fmt.Errorf("could not unpack the AI engine: %w", err)
	}
	os.RemoveAll(dir)
	if err := os.Rename(staging, dir); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, ".complete"), []byte(Version+" "+want+"\n"), 0o600)
}

// installSlim fetches only the files Trace Engine needs out of the official
// zip, using HTTP range requests, and unpacks them. Each file is checked
// against the CRC in the zip as it is read. The release's SHA-256 covers the
// whole zip only, so it cannot be checked here; the download comes over
// HTTPS from Ollama's GitHub release, as a browser download would.
func installSlim(ctx context.Context, asset, dir string, progress Progress) error {
	url := ReleaseBase + "/" + Version + "/" + asset
	ra, size, err := newRangeReader(ctx, url)
	if err != nil {
		return err
	}
	zr, err := zip.NewReader(ra, size)
	if err != nil {
		return fmt.Errorf("could not read the AI engine download: %w", err)
	}
	var want []*zip.File
	var total int64
	for _, f := range zr.File {
		skip := false
		for _, p := range slimSkip {
			skip = skip || strings.HasPrefix(f.Name, p)
		}
		if !skip {
			want = append(want, f)
			total += int64(f.CompressedSize64)
		}
	}
	staging := dir + ".partial"
	os.RemoveAll(staging)
	var done int64
	for _, f := range want {
		p, err := safeJoin(staging, f.Name)
		if err != nil {
			os.RemoveAll(staging)
			return err
		}
		if f.FileInfo().IsDir() {
			os.MkdirAll(p, 0o755)
			continue
		}
		rc, err := f.Open()
		if err != nil {
			os.RemoveAll(staging)
			return fmt.Errorf("the download stopped: %w", err)
		}
		err = writeFile(p, rc, 0o755) // archive/zip checks the CRC at the end
		rc.Close()
		if err != nil {
			os.RemoveAll(staging)
			return fmt.Errorf("the download stopped or was damaged: %w", err)
		}
		done += int64(f.CompressedSize64)
		progress("downloading", done, total)
		if ctx.Err() != nil {
			os.RemoveAll(staging)
			return ctx.Err()
		}
	}
	os.RemoveAll(dir)
	if err := os.Rename(staging, dir); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, ".complete"), []byte(Version+" slim\n"), 0o600)
}

// rangeReader reads a remote file by HTTP range requests, with a small
// read-ahead so the zip reader's many small reads are not each a request.
type rangeReader struct {
	ctx  context.Context
	url  string
	size int64
	mu   sync.Mutex
	off  int64
	buf  []byte
}

func newRangeReader(ctx context.Context, url string) (*rangeReader, int64, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	req.Header.Set("Range", "bytes=0-0")
	resp, err := http.DefaultClient.Do(req) // follows GitHub's redirect to its file store
	if err != nil {
		return nil, 0, fmt.Errorf("could not reach GitHub to get the AI engine: %w", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent {
		return nil, 0, fmt.Errorf("GitHub answered %d for the AI engine download", resp.StatusCode)
	}
	var size int64
	if _, err := fmt.Sscanf(resp.Header.Get("Content-Range"), "bytes 0-0/%d", &size); err != nil || size <= 0 {
		return nil, 0, errors.New("GitHub did not say how big the AI engine download is")
	}
	// Keep the final address, so later requests skip the redirect.
	return &rangeReader{ctx: ctx, url: resp.Request.URL.String(), size: size}, size, nil
}

func (r *rangeReader) ReadAt(p []byte, off int64) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if off >= r.size {
		return 0, io.EOF
	}
	if off >= r.off && off+int64(len(p)) <= r.off+int64(len(r.buf)) {
		return copy(p, r.buf[off-r.off:]), nil
	}
	want := int64(len(p))
	if want < 4<<20 {
		want = 4 << 20 // read ahead
	}
	end := off + want - 1
	if end >= r.size {
		end = r.size - 1
	}
	req, _ := http.NewRequestWithContext(r.ctx, http.MethodGet, r.url, nil)
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", off, end))
	resp, err := (&http.Client{Timeout: 2 * time.Minute}).Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent {
		return 0, fmt.Errorf("range request answered %d", resp.StatusCode)
	}
	buf, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, err
	}
	r.off, r.buf = off, buf
	n := copy(p, buf)
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

// expectedSum reads the release's sha256sum.txt and returns the sum for asset.
func expectedSum(ctx context.Context, asset string) (string, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ReleaseBase+"/"+Version+"/sha256sum.txt", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("could not reach GitHub to get the AI engine: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("GitHub answered %d for the AI engine's checksums", resp.StatusCode)
	}
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 2 && strings.TrimPrefix(f[1], "./") == asset {
			return strings.ToLower(f[0]), nil
		}
	}
	return "", errors.New("the AI engine's checksums do not list " + asset)
}

func download(ctx context.Context, url string, to io.Writer, progress Progress) (string, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("the download stopped: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("GitHub answered %d for the AI engine download", resp.StatusCode)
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

func extract(file, asset, dest string) error {
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return err
	}
	switch {
	case strings.HasSuffix(asset, ".zip"):
		return unzip(file, dest)
	case strings.HasSuffix(asset, ".tgz"), strings.HasSuffix(asset, ".tar.gz"):
		f, err := os.Open(file)
		if err != nil {
			return err
		}
		defer f.Close()
		gz, err := gzip.NewReader(f)
		if err != nil {
			return err
		}
		return untar(gz, dest)
	case strings.HasSuffix(asset, ".tar.zst"):
		f, err := os.Open(file)
		if err != nil {
			return err
		}
		defer f.Close()
		zr, err := zstd.NewReader(f)
		if err != nil {
			return err
		}
		defer zr.Close()
		return untar(zr, dest)
	}
	return errors.New("unknown archive " + asset)
}

// safeJoin keeps every unpacked file inside dest.
func safeJoin(dest, name string) (string, error) {
	p := filepath.Join(dest, filepath.FromSlash(name))
	if p != dest && !strings.HasPrefix(p, dest+string(os.PathSeparator)) {
		return "", errors.New("archive entry outside its folder: " + name)
	}
	return p, nil
}

func untar(r io.Reader, dest string) error {
	tr := tar.NewReader(r)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		p, err := safeJoin(dest, h.Name)
		if err != nil {
			return err
		}
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(p, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := writeFile(p, tr, os.FileMode(h.Mode)&0o755|0o600); err != nil {
				return err
			}
		case tar.TypeSymlink:
			// Links must stay inside the folder too (Ollama's libraries use them).
			if filepath.IsAbs(h.Linkname) {
				return errors.New("archive link outside its folder: " + h.Name)
			}
			if _, err := safeJoin(dest, filepath.ToSlash(mustRel(dest, filepath.Join(filepath.Dir(p), h.Linkname)))); err != nil {
				return errors.New("archive link outside its folder: " + h.Name)
			}
			os.MkdirAll(filepath.Dir(p), 0o755)
			if err := os.Symlink(h.Linkname, p); err != nil {
				return err
			}
		}
	}
}

// mustRel is target relative to dest, or a path that safeJoin refuses.
func mustRel(dest, target string) string {
	r, err := filepath.Rel(dest, target)
	if err != nil {
		return "../outside"
	}
	return r
}

// Unzip unpacks a zip file into dest, refusing any entry that would land
// outside it.
func Unzip(file, dest string) error { return unzip(file, dest) }

// Extract unpacks file into dest by the type of archive asset names (.zip,
// .tgz, .tar.gz or .tar.zst), refusing any entry that would land outside it.
func Extract(file, asset, dest string) error { return extract(file, asset, dest) }

// Hide keeps a background program from opening a console window on
// Windows; it does nothing elsewhere.
func Hide(cmd *exec.Cmd) { hide(cmd) }

func unzip(file, dest string) error {
	zr, err := zip.OpenReader(file)
	if err != nil {
		return err
	}
	defer zr.Close()
	for _, f := range zr.File {
		p, err := safeJoin(dest, f.Name)
		if err != nil {
			return err
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(p, 0o755); err != nil {
				return err
			}
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		err = writeFile(p, rc, 0o755)
		rc.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func writeFile(p string, r io.Reader, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, r); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// Start runs the managed copy as "ollama serve" on Ollama's usual address,
// with its log in the state folder. Models go where Ollama always keeps
// them, so they are shared with any Ollama installed later.
func Start(stateDir string) (*exec.Cmd, error) {
	bin, ok := Binary(stateDir)
	if !ok {
		return nil, errors.New("the AI engine is not set up")
	}
	log, err := os.OpenFile(filepath.Join(stateDir, "ollama.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(bin, "serve")
	cmd.Env = append(os.Environ(), "OLLAMA_HOST=127.0.0.1:11434", "OLLAMA_VULKAN=1")
	cmd.Stdout, cmd.Stderr = log, log
	hide(cmd)
	if err := cmd.Start(); err != nil {
		log.Close()
		return nil, err
	}
	go func() { cmd.Wait(); log.Close() }()
	return cmd, nil
}

// Supervisor installs the managed copy on request and keeps it running
// while the gateway runs.
type Supervisor struct {
	StateDir string

	mu      sync.Mutex
	cmd     *exec.Cmd
	active  bool
	stage   string
	done    int64
	total   int64
	failure string
	cancel  context.CancelFunc
}

// State is what the setup windows show.
type State struct {
	Installed bool    `json:"installed"`
	Running   bool    `json:"running"`
	Active    bool    `json:"active"`
	Stage     string  `json:"stage,omitempty"`
	Percent   float64 `json:"percent"`
	Error     string  `json:"error,omitempty"`
	// DownloadMB is the size of the download for this system.
	DownloadMB int `json:"download_mb"`
}

func (s *Supervisor) State() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, installed := Binary(s.StateDir)
	st := State{Installed: installed, Running: s.cmd != nil && s.cmd.ProcessState == nil, Active: s.active,
		Stage: s.stage, Error: s.failure, DownloadMB: DownloadMB(runtime.GOOS, runtime.GOARCH)}
	if s.total > 0 {
		st.Percent = float64(s.done) / float64(s.total) * 100
	}
	return st
}

// StartIfInstalled runs the managed copy if it is installed and not running.
func (s *Supervisor) StartIfInstalled() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := Binary(s.StateDir); !ok || (s.cmd != nil && s.cmd.ProcessState == nil) {
		return nil
	}
	cmd, err := Start(s.StateDir)
	if err == nil {
		s.cmd = cmd
	}
	return err
}

// InstallInBackground downloads, checks and unpacks the managed copy, then
// runs it, calling started when it is running. One install at a time.
func (s *Supervisor) InstallInBackground(started func()) bool {
	s.mu.Lock()
	if s.active {
		s.mu.Unlock()
		return false
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.active, s.stage, s.done, s.total, s.failure, s.cancel = true, "downloading", 0, 0, "", cancel
	s.mu.Unlock()
	go func() {
		defer cancel()
		err := Install(ctx, s.StateDir, func(stage string, done, total int64) {
			s.mu.Lock()
			s.stage, s.done, s.total = stage, done, total
			s.mu.Unlock()
		})
		if err == nil {
			err = s.StartIfInstalled()
		}
		s.mu.Lock()
		s.active, s.cancel = false, nil
		if err != nil && ctx.Err() == nil {
			s.failure = err.Error()
		}
		s.mu.Unlock()
		if err == nil && started != nil {
			started()
		}
	}()
	return true
}

// Cancel stops an install in progress.
func (s *Supervisor) Cancel() {
	s.mu.Lock()
	c := s.cancel
	s.mu.Unlock()
	if c != nil {
		c()
	}
}

// Stop ends the managed copy if this supervisor started it.
func (s *Supervisor) Stop() {
	s.mu.Lock()
	cmd := s.cmd
	s.cmd = nil
	s.mu.Unlock()
	if cmd != nil && cmd.Process != nil {
		stopProcess(cmd.Process)
	}
}
