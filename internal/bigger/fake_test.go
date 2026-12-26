package bigger

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// The fake program is this test binary, packed as the real one is. It
// answers from captures of the real program's output (testdata).
func TestMain(m *testing.M) {
	if os.Getenv("TE_FAKE_BIGGER") != "" {
		fakeMain(os.Args[1:])
		return
	}
	pollEvery = 20 * time.Millisecond
	os.Exit(m.Run())
}

func fakeMain(args []string) {
	data := filepath.Join(os.Getenv("HOME"), ".magnitude")
	note := func(name, text string) {
		f, err := os.OpenFile(filepath.Join(data, name), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err == nil {
			fmt.Fprintln(f, text)
			f.Close()
		}
	}
	has := func(name string) bool { _, err := os.Stat(filepath.Join(data, name)); return err == nil }
	fail := func(code string) {
		fmt.Printf(`{"error":{"message":"failed","code":%q}}`+"\n", code)
		os.Exit(1)
	}
	note("calls.txt", strings.Join(args, " "))
	if args[0] == "serve" {
		var bad []string
		for _, e := range os.Environ() {
			k, _, _ := strings.Cut(e, "=")
			if strings.HasPrefix(k, "MAGNITUDE_") && k != "MAGNITUDE_PORT" && k != "MAGNITUDE_ENGINE_PORT" {
				bad = append(bad, k)
			}
		}
		note("env.txt", os.Getenv("HOME")+" leaked="+strings.Join(bad, ","))
		http.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, `{"service":"magnitude-acn"}`) })
		fmt.Fprintln(os.Stderr, http.ListenAndServe("127.0.0.1:"+os.Getenv("MAGNITUDE_PORT"), nil))
		os.Exit(1)
	}
	switch strings.Join(args[:2], " ") {
	case "memory set":
		fmt.Println("{}")
	case "models recommend":
		b, _ := os.ReadFile(os.Getenv("TE_FAKE_BIGGER") + "/recommend.json")
		os.Stdout.Write(b)
	case "models list":
		b, _ := os.ReadFile(os.Getenv("TE_FAKE_BIGGER") + "/list-installing.json")
		var d map[string]any
		_ = json.Unmarshal(b, &d)
		d["initializing"] = false
		p := d["preparation"].(map[string]any)
		p["assessment"].(map[string]any)["complete"] = true
		p["measurement"] = map[string]any{"_tag": "Measured"}
		if has("installed") {
			for _, m := range d["models"].([]any) {
				m.(map[string]any)["acquisitionState"] = map[string]any{"_tag": "Installed"}
			}
		} else if !has("pulling") {
			d["models"] = []any{}
		}
		_ = json.NewEncoder(os.Stdout).Encode(d)
	case "models pull":
		note("pulling", args[2])
		if os.Getenv("TE_FAKE_FINISH") != "" {
			note("installed", args[2])
		}
		fmt.Println(`{"_tag":"Model","outcome":"Installing"}`)
	case "models cancel":
		os.Remove(filepath.Join(data, "pulling"))
		fmt.Println("{}")
	case "models load":
		if !has("installed") {
			fail("model_not_found")
		}
		fmt.Println("{}")
	case "models rm":
		os.Remove(filepath.Join(data, "installed"))
		fmt.Println("{}")
	default:
		fmt.Println("{}")
	}
}

// newFake is a Service whose download is the fake program.
func newFake(t *testing.T) *Service {
	t.Helper()
	td, _ := filepath.Abs("testdata")
	t.Setenv("TE_FAKE_BIGGER", td)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	pkg := filepath.Join(t.TempDir(), "pkg.tar.gz")
	f, err := os.Create(pkg)
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.New()
	gz, _ := gzip.NewWriterLevel(io.MultiWriter(f, h), gzip.NoCompression)
	tw := tar.NewWriter(gz)
	in, err := os.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	st, _ := in.Stat()
	_ = tw.WriteHeader(&tar.Header{Name: exeName(), Mode: 0o755, Size: st.Size(), Typeflag: tar.TypeReg})
	if _, err := io.Copy(tw, in); err != nil {
		t.Fatal(err)
	}
	in.Close()
	tw.Close()
	gz.Close()
	f.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, pkg) }))
	t.Cleanup(srv.Close)
	useFullSpeed(t)
	usePinned(t, srv.URL, hex.EncodeToString(h.Sum(nil)))
	s := &Service{StateDir: t.TempDir(), MemoryGB: func() float64 { return 32 }, LimitGB: func() float64 { return 24 },
		Log: func(m string, a ...any) { t.Log(append([]any{m}, a...)...) }}
	t.Cleanup(s.Stop)
	return s
}

// useFullSpeed takes the program's estimates as they are, so the captures
// offer the model they share.
func useFullSpeed(t *testing.T) {
	old := speedShare
	speedShare = 1
	t.Cleanup(func() { speedShare = old })
}

func usePinned(t *testing.T, base, sum string) {
	t.Helper()
	oldP, oldB := pinned, ReleaseBase
	name := asset(runtime.GOOS, runtime.GOARCH)
	pinned = func() release {
		return release{tag: "t@1", version: "0.3.50", sums: map[string]string{name: sum}, sizes: map[string]int64{name: 1e8}}
	}
	ReleaseBase = base
	t.Cleanup(func() { pinned, ReleaseBase = oldP, oldB })
}

func calls(t *testing.T, s *Service) string {
	t.Helper()
	b, _ := os.ReadFile(filepath.Join(dataDir(s.StateDir), "calls.txt"))
	return string(b)
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(60 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal("timed out: " + what)
}
