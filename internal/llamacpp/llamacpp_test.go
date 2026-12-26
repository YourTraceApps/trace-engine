package llamacpp

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"aigate/internal/models"
)

func TestWorkerArgsLoopbackOnly(t *testing.T) {
	for _, port := range []int{1, 50052, 65535} {
		args := WorkerArgs(port)
		joined := strings.Join(args, " ")
		if !strings.Contains(joined, "-H 127.0.0.1") {
			t.Fatalf("WorkerArgs(%d) = %q, want -H 127.0.0.1", port, args)
		}
		hosts := 0
		for i, a := range args {
			if a == "-H" || a == "--host" {
				hosts++
				if i+1 >= len(args) || args[i+1] != "127.0.0.1" {
					t.Fatalf("WorkerArgs(%d) binds %q", port, args)
				}
			}
			if a == "0.0.0.0" || a == "::" || a == "[::]" || a == "localhost" {
				t.Fatalf("WorkerArgs(%d) names another address: %q", port, args)
			}
		}
		if hosts != 1 {
			t.Fatalf("WorkerArgs(%d) has %d host flags: %q", port, hosts, args)
		}
		want := []string{"-H", "127.0.0.1", "-p", itoa(port), "-c"}
		if !reflect.DeepEqual(args, want) {
			t.Fatalf("WorkerArgs(%d) = %q, want %q", port, args, want)
		}
	}
}

func TestWorkerEnvSetsAppOwnedCache(t *testing.T) {
	dir := CacheDir("/state")
	if dir != filepath.Join("/state", "llamacpp", "cache") {
		t.Fatalf("CacheDir = %q", dir)
	}
	env := WorkerEnv(dir)
	if !reflect.DeepEqual(env, []string{"LLAMA_CACHE=" + dir}) {
		t.Fatalf("WorkerEnv = %q", env)
	}
}

func TestServerArgs(t *testing.T) {
	// The host's own share comes first in Split; llama.cpp lists the
	// helpers' devices first and this computer's last, so the flag is
	// reordered.
	got, err := ServerArgs(ServerOpts{
		Model: "/m/blobs/sha256-abc",
		Port:  18080,
		RPC:   []string{"127.0.0.1:50200", "127.0.0.1:50201"},
		Split: []float64{0.6, 0.25, 0.15},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"--host", "127.0.0.1", "--port", "18080",
		"-m", "/m/blobs/sha256-abc",
		"--rpc", "127.0.0.1:50200,127.0.0.1:50201",
		"--tensor-split", "0.25,0.15,0.6",
		"-ngl", "999",
		"--ctx-size", itoa(models.TargetContext),
		"--jinja",
		"--cors-origins", "localhost", "--no-webui",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ServerArgs =\n%q\nwant\n%q", got, want)
	}
}

func TestServerArgsTwoParts(t *testing.T) {
	got, err := ServerArgs(ServerOpts{Model: "/m", Port: 1, RPC: []string{"127.0.0.1:2"}, Split: []float64{0.6, 0.4}, Ctx: 4096})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"--host", "127.0.0.1", "--port", "1", "-m", "/m", "--rpc", "127.0.0.1:2",
		"--tensor-split", "0.4,0.6", "-ngl", "999", "--ctx-size", "4096", "--jinja",
		"--cors-origins", "localhost", "--no-webui"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ServerArgs =\n%q\nwant\n%q", got, want)
	}
}

func TestServerArgsSplitMismatchLeftOut(t *testing.T) {
	args, err := ServerArgs(ServerOpts{Model: "/m", Port: 1, RPC: []string{"127.0.0.1:2", "127.0.0.1:3"}, Split: []float64{0.6, 0.4}})
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(args, " ")
	if strings.Contains(got, "--tensor-split") {
		t.Fatalf("a split that does not match the parts was passed: %s", got)
	}
}

func writeManifest(t *testing.T, dir, rel, digest string) {
	t.Helper()
	p := filepath.Join(dir, "manifests", filepath.FromSlash(rel))
	os.MkdirAll(filepath.Dir(p), 0o755)
	m := `{"schemaVersion":2,"layers":[
	  {"mediaType":"application/vnd.ollama.image.template","digest":"sha256:` + strings.Repeat("1", 64) + `"},
	  {"mediaType":"application/vnd.ollama.image.model","digest":"` + digest + `"},
	  {"mediaType":"application/vnd.ollama.image.params","digest":"sha256:` + strings.Repeat("2", 64) + `"}]}`
	if err := os.WriteFile(p, []byte(m), 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeBlob(t *testing.T, dir, hexsum string) string {
	t.Helper()
	p := filepath.Join(dir, "blobs", "sha256-"+hexsum)
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte("GGUF"), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestOllamaBlob(t *testing.T) {
	dir := t.TempDir()
	a, b, c := strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64)
	writeManifest(t, dir, "registry.ollama.ai/library/qwen3.8/27b", "sha256:"+a)
	writeManifest(t, dir, "registry.ollama.ai/library/gemma4/latest", "sha256:"+c)
	writeManifest(t, dir, "hf.co/someone/Some-Model-GGUF/Q4_K_M", "sha256:"+b)
	pa, pb, pc := writeBlob(t, dir, a), writeBlob(t, dir, b), writeBlob(t, dir, c)

	for name, want := range map[string]string{
		"qwen3.8:27b":                          pa,
		"gemma4":                               pc,
		"gemma4:latest":                        pc,
		"hf.co/someone/Some-Model-GGUF:Q4_K_M": pb,
	} {
		got, err := OllamaBlob(dir, name)
		if err != nil || got != want {
			t.Fatalf("OllamaBlob(%q) = %q, %v; want %q", name, got, err, want)
		}
	}
}

func TestOllamaBlobMissing(t *testing.T) {
	dir := t.TempDir()
	// No manifest at all.
	if _, err := OllamaBlob(dir, "qwen3.8:27b"); !errors.Is(err, ErrNoModelFile) {
		t.Fatalf("no manifest: err = %v, want ErrNoModelFile", err)
	}
	// A manifest whose model file is not on disk.
	writeManifest(t, dir, "registry.ollama.ai/library/qwen3.8/27b", "sha256:"+strings.Repeat("d", 64))
	if _, err := OllamaBlob(dir, "qwen3.8:27b"); !errors.Is(err, ErrNoModelFile) {
		t.Fatalf("no blob: err = %v, want ErrNoModelFile", err)
	}
	// Names that would leave the models folder, and broken digests.
	for _, name := range []string{"../x:1", "a/../../b:c", "qwen3.8:../../x", "", ":tag", "a//b:c", `a\..\b:c`} {
		if _, err := OllamaBlob(dir, name); err == nil {
			t.Fatalf("OllamaBlob(%q) accepted", name)
		}
	}
	writeManifest(t, dir, "registry.ollama.ai/library/bad/1", "sha256:../../../etc/passwd")
	if _, err := OllamaBlob(dir, "bad:1"); err == nil {
		t.Fatal("a manifest with a bad digest was accepted")
	}
}

// makeTree puts the two programs into dir.
func makeTree(t *testing.T, dir, goos string) {
	t.Helper()
	os.MkdirAll(dir, 0o755)
	for _, n := range []string{"llama-server", "ggml-rpc-server"} {
		if goos == "windows" {
			n += ".exe"
		}
		if err := os.WriteFile(filepath.Join(dir, n), []byte("x"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func TestFindPrefersBundled(t *testing.T) {
	root := t.TempDir()
	state := filepath.Join(root, "state")

	// Mac: Contents/MacOS/gatewayd finds Contents/Helpers/llama.
	exeDir := filepath.Join(root, "App.app", "Contents", "MacOS")
	bundled := filepath.Join(root, "App.app", "Contents", "Helpers", "llama")
	if _, ok := find(exeDir, state, "darwin"); ok {
		t.Fatal("found programs that are not there")
	}
	makeTree(t, bundled, "darwin")
	// A CUDA folder is never used on a Mac.
	makeTree(t, CUDADir(state), "darwin")
	os.WriteFile(filepath.Join(CUDADir(state), ".complete"), nil, 0o600)
	p, ok := find(exeDir, state, "darwin")
	if !ok || p.Server != filepath.Join(bundled, "llama-server") || p.Worker != filepath.Join(bundled, "ggml-rpc-server") {
		t.Fatalf("find = %+v, %v", p, ok)
	}

	// Windows and Linux: llama/ beside the program. A CUDA folder that is
	// not complete, or from another build, is ignored.
	exe2 := filepath.Join(root, "win")
	makeTree(t, filepath.Join(exe2, "llama"), "windows")
	state2 := filepath.Join(root, "state2")
	makeTree(t, CUDADir(state2), "windows")
	makeTree(t, filepath.Join(state2, "llamacpp", "b1-cuda"), "windows")
	os.WriteFile(filepath.Join(state2, "llamacpp", "b1-cuda", ".complete"), nil, 0o600)
	p, ok = find(exe2, state2, "windows")
	if !ok || p.Server != filepath.Join(exe2, "llama", "llama-server.exe") || p.Worker != filepath.Join(exe2, "llama", "ggml-rpc-server.exe") {
		t.Fatalf("windows find = %+v, %v", p, ok)
	}

	// Only one of the two programs: not usable.
	exe3 := filepath.Join(root, "half")
	os.MkdirAll(filepath.Join(exe3, "llama"), 0o755)
	os.WriteFile(filepath.Join(exe3, "llama", "llama-server"), []byte("x"), 0o755)
	if _, ok := find(exe3, filepath.Join(root, "state3"), "linux"); ok {
		t.Fatal("found a half copy")
	}
}

func TestFindUsesCompleteCUDACopy(t *testing.T) {
	root := t.TempDir()
	state := filepath.Join(root, "state")
	exe := filepath.Join(root, "win")
	makeTree(t, filepath.Join(exe, "llama"), "windows")
	cuda := CUDADir(state)
	makeTree(t, cuda, "windows")
	os.WriteFile(filepath.Join(cuda, ".complete"), nil, 0o600)
	p, ok := find(exe, state, "windows")
	if !ok || p.Server != filepath.Join(cuda, "llama-server.exe") {
		t.Fatalf("find = %+v, %v; want the CUDA copy", p, ok)
	}
	// With nothing bundled, the CUDA copy alone is enough.
	p, ok = find(filepath.Join(root, "empty"), state, "windows")
	if !ok || p.Worker != filepath.Join(cuda, "ggml-rpc-server.exe") {
		t.Fatalf("find = %+v, %v", p, ok)
	}
}

func TestSumsPinned(t *testing.T) {
	if Tag() == "" || !strings.HasPrefix(Tag(), "b") {
		t.Fatalf("Tag = %q", Tag())
	}
	for _, a := range []string{cudaAsset(), cudartAsset(), "llama-" + Tag() + "-bin-macos-arm64.tar.gz", "llama-" + Tag() + "-bin-win-vulkan-x64.zip"} {
		if s, ok := Sum(a); !ok || len(s) != 64 {
			t.Fatalf("no sum for %s: %q", a, s)
		}
	}
}

func zipBytes(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for n, c := range files {
		w, _ := zw.Create(n)
		w.Write([]byte(c))
	}
	zw.Close()
	return buf.Bytes()
}

func hexSum(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

// cudaServer serves the two CUDA zips and sets the package to download from
// it, as a Windows computer with an NVIDIA card.
func cudaServer(t *testing.T, main, rt []byte, sums map[string]string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/" + Tag() + "/" + cudaAsset():
			w.Write(main)
		case "/" + Tag() + "/" + cudartAsset():
			w.Write(rt)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	oldBase, oldOS, oldArch, oldSys, oldSum := ReleaseBase, goos, goarch, system, sumOf
	ReleaseBase, goos, goarch = srv.URL, "windows", "amd64"
	system = func() models.System { return models.System{GPUMemoryGB: 12} }
	sumOf = func(a string) (string, bool) { s, ok := sums[a]; return s, ok }
	t.Cleanup(func() { ReleaseBase, goos, goarch, system, sumOf = oldBase, oldOS, oldArch, oldSys, oldSum })
}

func TestEnsureCUDA(t *testing.T) {
	main := zipBytes(t, map[string]string{"llama-server.exe": "s", "ggml-rpc-server.exe": "w", "ggml-cuda.dll": "c"})
	rt := zipBytes(t, map[string]string{"cudart64_12.dll": "r"})
	cudaServer(t, main, rt, map[string]string{cudaAsset(): hexSum(main), cudartAsset(): hexSum(rt)})
	state := t.TempDir()
	var stages []string
	if err := EnsureCUDA(context.Background(), state, func(s string, _, _ int64) { stages = append(stages, s) }); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"llama-server.exe", "ggml-rpc-server.exe", "ggml-cuda.dll", "cudart64_12.dll", ".complete"} {
		if _, err := os.Stat(filepath.Join(CUDADir(state), f)); err != nil {
			t.Fatalf("%s not unpacked: %v", f, err)
		}
	}
	if len(stages) == 0 {
		t.Fatal("no progress reported")
	}
	// A second call finds it done and downloads nothing.
	ReleaseBase = "http://127.0.0.1:1"
	if err := EnsureCUDA(context.Background(), state, nil); err != nil {
		t.Fatalf("second call: %v", err)
	}
}

func TestCUDASumMismatch(t *testing.T) {
	main := zipBytes(t, map[string]string{"llama-server.exe": "s", "ggml-rpc-server.exe": "w"})
	rt := zipBytes(t, map[string]string{"cudart64_12.dll": "r"})
	cudaServer(t, main, rt, map[string]string{cudaAsset(): strings.Repeat("0", 64), cudartAsset(): hexSum(rt)})
	state := t.TempDir()
	err := EnsureCUDA(context.Background(), state, nil)
	if err == nil {
		t.Fatal("a download with the wrong checksum was accepted")
	}
	for _, word := range []string{"llama", "CUDA", "cuda", "RPC", "Ollama"} {
		if strings.Contains(err.Error(), word) {
			t.Fatalf("error names %q: %v", word, err)
		}
	}
	// Nothing unpacked, and no download left behind.
	if _, err := os.Stat(CUDADir(state)); !os.IsNotExist(err) {
		t.Fatalf("CUDA folder exists after a refused download: %v", err)
	}
	left, _ := filepath.Glob(filepath.Join(state, "llamacpp", "*"))
	if len(left) != 0 {
		t.Fatalf("left behind: %q", left)
	}
}

func TestEnsureCUDANothingToDo(t *testing.T) {
	cudaServer(t, nil, nil, nil)
	ReleaseBase = "http://127.0.0.1:1" // any download would fail
	state := t.TempDir()
	goos = "darwin"
	if err := EnsureCUDA(context.Background(), state, nil); err != nil {
		t.Fatalf("Mac: %v", err)
	}
	goos = "windows"
	system = func() models.System { return models.System{} } // no NVIDIA card
	if err := EnsureCUDA(context.Background(), state, nil); err != nil {
		t.Fatalf("no NVIDIA: %v", err)
	}
	if _, err := os.Stat(CUDADir(state)); !os.IsNotExist(err) {
		t.Fatal("something was unpacked")
	}
}

func TestStartWritesLogAndEnv(t *testing.T) {
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("no /bin/sh")
	}
	log := filepath.Join(t.TempDir(), "worker.log")
	cmd, err := Start(context.Background(), "/bin/sh", []string{"-c", `echo "cache=$LLAMA_CACHE"`}, log, "LLAMA_CACHE=/x/cache")
	if err != nil {
		t.Fatal(err)
	}
	<-Exited(cmd)
	b, _ := os.ReadFile(log)
	if !strings.Contains(string(b), "cache=/x/cache") {
		t.Fatalf("log = %q", b)
	}
}

// A download with the right checksum but an entry that would land outside
// its folder is refused, and nothing is left installed.
func TestCUDAZipEntryOutsideRefused(t *testing.T) {
	main := zipBytes(t, map[string]string{"../../evil.exe": "x"})
	rt := zipBytes(t, map[string]string{"cudart64_12.dll": "r"})
	cudaServer(t, main, rt, map[string]string{cudaAsset(): hexSum(main), cudartAsset(): hexSum(rt)})
	state := t.TempDir()
	if err := EnsureCUDA(context.Background(), state, nil); err == nil {
		t.Fatal("accepted")
	}
	if _, ok := find(t.TempDir(), state, "windows"); ok {
		t.Fatal("a refused download is used")
	}
	if _, err := os.Stat(filepath.Join(state, "evil.exe")); !os.IsNotExist(err) {
		t.Fatal("an entry landed outside")
	}
}

// The server only ever reaches helpers through this computer's own ends of
// the tunnels: any other address, or one that would add entries, is refused.
func TestServerArgsRefusesNonLoopbackRPC(t *testing.T) {
	for _, a := range []string{"192.168.1.20:50052", "0.0.0.0:50052", "worker:50052", "localhost:50052",
		"127.0.0.1:1,10.0.0.2:50052", "127.0.0.1", "127.0.0.1:0", "127.0.0.1:70000", "127.0.0.1:x", "[::1]:50052", ""} {
		if args, err := ServerArgs(ServerOpts{Model: "/m", Port: 1, RPC: []string{"127.0.0.1:2", a}}); err == nil {
			t.Fatalf("RPC %q accepted: %q", a, args)
		}
	}
}

// Errors a person may see name no runtime, address or folder.
func assertPlain(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("no error")
	}
	msg := strings.ToLower(err.Error())
	for _, w := range []string{"llama", "cuda", "rpc", "ggml", "ollama", "registry", "http", "127.0.0.1", "github", "/", `\`, ".partial", "manifest"} {
		if strings.Contains(msg, w) {
			t.Fatalf("error names %q: %v", w, err)
		}
	}
}

func TestEnsureCUDAErrorsArePlain(t *testing.T) {
	cudaServer(t, nil, nil, map[string]string{cudaAsset(): strings.Repeat("0", 64), cudartAsset(): strings.Repeat("0", 64)})
	// The download cannot be reached.
	ReleaseBase = "http://127.0.0.1:1/llama.cpp/releases"
	assertPlain(t, EnsureCUDA(context.Background(), t.TempDir(), nil))
	// The state folder cannot be written: it is a file.
	f := filepath.Join(t.TempDir(), "llamacpp-state")
	os.WriteFile(f, nil, 0o600)
	assertPlain(t, EnsureCUDA(context.Background(), f, nil))
	// The served file is damaged.
	main := zipBytes(t, map[string]string{"a": "b"})
	cudaServer(t, main, main, map[string]string{cudaAsset(): strings.Repeat("0", 64), cudartAsset(): hexSum(main)})
	assertPlain(t, EnsureCUDA(context.Background(), t.TempDir(), nil))
	// The download unpacks outside its folder.
	bad := zipBytes(t, map[string]string{"../../evil.exe": "x"})
	cudaServer(t, bad, bad, map[string]string{cudaAsset(): hexSum(bad), cudartAsset(): hexSum(bad)})
	assertPlain(t, EnsureCUDA(context.Background(), t.TempDir(), nil))
}

func TestOllamaBlobErrorsArePlain(t *testing.T) {
	dir := t.TempDir()
	// A manifest that is a folder: reading it fails with its path.
	os.MkdirAll(filepath.Join(dir, "manifests", "registry.ollama.ai", "library", "m", "1"), 0o755)
	_, err := OllamaBlob(dir, "m:1")
	assertPlain(t, err)
	// A manifest that cannot be opened.
	writeManifest(t, dir, "registry.ollama.ai/library/n/1", "sha256:"+strings.Repeat("e", 64))
	p := filepath.Join(dir, "manifests", "registry.ollama.ai", "library", "n", "1")
	os.Chmod(p, 0)
	defer os.Chmod(p, 0o644)
	if f, err := os.Open(p); err == nil {
		f.Close()
		t.Log("running as a user who can read anything; skipping the unreadable case")
	} else {
		_, err := OllamaBlob(dir, "n:1")
		assertPlain(t, err)
	}
	// Missing and bad names are plain too.
	_, err = OllamaBlob(dir, "x:1")
	assertPlain(t, err)
	_, err = OllamaBlob(dir, "../x:1")
	assertPlain(t, err)
}

// Settings for llama-server in this process's environment never reach the
// programs Start runs: they could change the address it binds.
func TestStartDropsLlamaArgEnv(t *testing.T) {
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("no /bin/sh")
	}
	t.Setenv("LLAMA_ARG_HOST", "0.0.0.0")
	t.Setenv("LLAMA_ARG_RPC", "10.0.0.2:50052")
	t.Setenv("KEEP_ME", "yes")
	log := filepath.Join(t.TempDir(), "x.log")
	cmd, err := Start(context.Background(), "/bin/sh", []string{"-c", `env`}, log, "LLAMA_CACHE=/c")
	if err != nil {
		t.Fatal(err)
	}
	<-Exited(cmd)
	b, _ := os.ReadFile(log)
	out := string(b)
	if strings.Contains(out, "LLAMA_ARG_") || !strings.Contains(out, "KEEP_ME=yes") || !strings.Contains(out, "LLAMA_CACHE=/c") {
		t.Fatalf("env = %s", out)
	}
}

// Two installs at once do not share the unpacking folder.
func TestEnsureCUDAOneAtATime(t *testing.T) {
	main := zipBytes(t, map[string]string{"llama-server.exe": "s", "ggml-rpc-server.exe": "w"})
	rt := zipBytes(t, map[string]string{"cudart64_12.dll": "r"})
	cudaServer(t, main, rt, map[string]string{cudaAsset(): hexSum(main), cudartAsset(): hexSum(rt)})
	state := t.TempDir()
	errs := make(chan error, 4)
	for i := 0; i < 4; i++ {
		go func() { errs <- EnsureCUDA(context.Background(), state, nil) }()
	}
	for i := 0; i < 4; i++ {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := find(t.TempDir(), state, "windows"); !ok {
		t.Fatal("not installed")
	}
}
