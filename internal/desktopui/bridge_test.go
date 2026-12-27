package desktopui

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"aigate/internal/adminclient"
	"aigate/internal/runfile"
)

// slowGateway answers around and hello slowly, as a real gateway does while
// it listens for computers or waits for one to answer.
func slowGateway(t *testing.T, wait time.Duration) *Bridge {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(wait)
		switch r.URL.Path {
		case "/admin/pool/around":
			w.Write([]byte(`{"computers":[{"id":"n1","name":"Studio"}],"others":[]}`))
		case "/admin/pool/hello/n1":
			w.Write([]byte(`{"code":"ABC-234"}`))
		default:
			w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	if _, err := runfile.WriteSecret(dir); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]any{"port": port, "pid": os.Getpid(), "version": "test"})
	if err := os.WriteFile(filepath.Join(dir, runfile.FileName), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return &Bridge{Client: adminclient.New(dir), Dir: dir}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("never: %s", what)
}

func TestAroundAnswersAtOnce(t *testing.T) {
	b := slowGateway(t, 300*time.Millisecond)
	b.StartAround()
	t.Cleanup(b.StopAround)
	start := time.Now()
	if found := b.Around(); found.Looked || len(found.Computers) != 0 || time.Since(start) > 100*time.Millisecond {
		t.Fatalf("first read: %v after %v", found, time.Since(start))
	}
	eventually(t, "computers found", func() bool { l := b.Around().Computers; return len(l) == 1 && l[0].Name == "Studio" })
	b.StopAround()
	if l := b.Around().Computers; len(l) != 0 {
		t.Fatalf("after stop: %v", l)
	}
}

func TestHelloRunsInBackground(t *testing.T) {
	b := slowGateway(t, 300*time.Millisecond)
	start := time.Now()
	seq := b.Hello("n1")
	if seq < 1 || time.Since(start) > 100*time.Millisecond {
		t.Fatalf("seq %d after %v", seq, time.Since(start))
	}
	hello := func() HelloState { b.mu.Lock(); defer b.mu.Unlock(); return b.hello }
	if h := hello(); !h.Active || h.Seq != seq {
		t.Fatalf("while running: %+v", h)
	}
	eventually(t, "hello done", func() bool { return !hello().Active })
	if h := hello(); h.Code != "ABC-234" || h.Error != "" || h.Seq != seq {
		t.Fatalf("done: %+v", h)
	}

	// A cancelled hello ends quietly.
	seq = b.Hello("n1")
	b.CancelHello()
	eventually(t, "cancelled", func() bool { return !hello().Active })
	time.Sleep(400 * time.Millisecond)
	if h := hello(); h.Code != "" || h.Error != "" || h.Seq != seq {
		t.Fatalf("cancelled: %+v", h)
	}
}

func TestPhoneQRDecodes(t *testing.T) {
	b := &Bridge{}
	const link = "traceengine://pair?v=1&n=Studio+PC&f=ab12&s=cd34&a=192.168.1.20%3A47632"
	data, err := b.PhoneQR(link)
	if err != nil {
		t.Fatal(err)
	}
	const prefix = "data:image/png;base64,"
	if !strings.HasPrefix(data, prefix) {
		t.Fatalf("not a PNG data URL: %.40s", data)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(data, prefix))
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	r := img.Bounds()
	if r.Dx() != r.Dy() || r.Dx() < 100 {
		t.Fatalf("not square or too small: %v", r)
	}
	// Only black and white (nothing smoothed), with a white quiet zone.
	dark := 0
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			cr, cg, cb, _ := img.At(x, y).RGBA()
			switch {
			case cr == 0 && cg == 0 && cb == 0:
				dark++
				if x < 8 || y < 8 || x >= r.Max.X-8 || y >= r.Max.Y-8 {
					t.Fatalf("dark pixel in the quiet zone at %d,%d", x, y)
				}
			case cr == 0xffff && cg == 0xffff && cb == 0xffff:
			default:
				t.Fatalf("grey pixel at %d,%d", x, y)
			}
		}
	}
	if dark == 0 {
		t.Fatal("blank image")
	}
	// The same link always draws the same picture.
	again, _ := b.PhoneQR(link)
	if again != data {
		t.Fatal("not repeatable")
	}
	if _, err := b.PhoneQR(""); err == nil {
		t.Fatal("empty link drew a code")
	}
}

func TestPhoneCallsReachTheGateway(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got = append(got, r.Method+" "+r.URL.Path+" "+strings.TrimSpace(string(body)))
		if r.URL.Path == "/admin/phones/pair" && r.Method == "POST" {
			w.Write([]byte(`{"url":"traceengine://pair?v=1","until":"2030-01-01T00:00:00Z"}`))
			return
		}
		w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	runfile.WriteSecret(dir)
	raw, _ := json.Marshal(map[string]any{"port": port, "pid": os.Getpid(), "version": "test"})
	os.WriteFile(filepath.Join(dir, runfile.FileName), raw, 0o600)
	b := &Bridge{Client: adminclient.New(dir), Dir: dir}

	if err := b.OpenPhonePairing(); err != nil {
		t.Fatal(err)
	}
	for _, err := range []error{b.AllowPhone("ABC-234"), b.RejectPhone(), b.ClosePhonePairing(), b.RemovePhone("p 1")} {
		if err != nil {
			t.Fatal(err)
		}
	}
	want := []string{"POST /admin/phones/pair", `POST /admin/phones/pair/allow {"code":"ABC-234"}`,
		"POST /admin/phones/pair/reject", "DELETE /admin/phones/pair", "DELETE /admin/phones/p 1"}
	for i, w := range want {
		if i >= len(got) || !strings.HasPrefix(got[i], w) {
			t.Fatalf("call %d: got %q, want prefix %q (all: %v)", i, got, w, got)
		}
	}
}

// recordingGateway answers every call with {"ok":true} and records what
// reached it.
func recordingGateway(t *testing.T) (*Bridge, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = append(got, strings.TrimSpace(r.Method+" "+r.URL.RequestURI()+" "+string(body)))
		mu.Unlock()
		w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	runfile.WriteSecret(dir)
	raw, _ := json.Marshal(map[string]any{"port": port, "pid": os.Getpid(), "version": "test"})
	os.WriteFile(filepath.Join(dir, runfile.FileName), raw, 0o600)
	return &Bridge{Client: adminclient.New(dir), Dir: dir, OS: "linux"}, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string{}, got...)
	}
}
