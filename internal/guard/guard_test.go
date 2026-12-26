package guard_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"aigate/internal/guard"
)

func TestCheckLoopback(t *testing.T) {
	if err := guard.CheckLoopback("127.0.0.1:47631"); err != nil {
		t.Fatalf("loopback refused: %v", err)
	}
	for _, addr := range []string{
		"0.0.0.0:47631", ":47631", "192.168.1.5:47631", "localhost:47631",
		"[::]:47631", "[::1]:47631", "127.0.0.1:11434", "127.0.0.1:0",
		"127.0.0.1:70000", "127.0.0.1", "nonsense", "",
	} {
		if err := guard.CheckLoopback(addr); err == nil {
			t.Errorf("%q should be refused", addr)
		}
	}
}

type probe struct {
	called bool
	body   []byte
}

func (p *probe) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.called = true
	p.body, _ = io.ReadAll(r.Body)
	w.WriteHeader(200)
}

func do(port int, max int64, r *http.Request) (*httptest.ResponseRecorder, *probe) {
	p := &probe{}
	rec := httptest.NewRecorder()
	guard.Middleware(port, max, p).ServeHTTP(rec, r)
	return rec, p
}

func errCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var v struct {
		Error struct{ Type, Code, Message string }
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("not an error body: %q", rec.Body.String())
	}
	if v.Error.Message == "" {
		t.Fatal("error has no message")
	}
	return v.Error.Type + "/" + v.Error.Code
}

func TestHostCheck(t *testing.T) {
	for _, host := range []string{"127.0.0.1:47631", "localhost:47631"} {
		r := httptest.NewRequest("GET", "/v1/models", nil)
		r.Host = host
		if rec, p := do(47631, 1024, r); rec.Code != 200 || !p.called {
			t.Errorf("Host %q should pass, got %d", host, rec.Code)
		}
	}
	for _, host := range []string{
		"evil.example", "127.0.0.1:9999", "127.0.0.1", "",
		"127.0.0.1:47631.evil.example", "LOCALHOST.evil.example:47631", "[::1]:47631",
	} {
		r := httptest.NewRequest("GET", "/v1/models", nil)
		r.Host = host
		rec, p := do(47631, 1024, r)
		if rec.Code != 403 || p.called {
			t.Errorf("Host %q: got %d, called=%v", host, rec.Code, p.called)
			continue
		}
		if got := errCode(t, rec); got != "forbidden/bad_host" {
			t.Errorf("Host %q: %s", host, got)
		}
	}
}

func TestAnyOriginRefused(t *testing.T) {
	for _, origin := range []string{"https://example.com", "null", "http://127.0.0.1:47631", "http://localhost:47631"} {
		r := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader("{}"))
		r.Host = "127.0.0.1:47631"
		r.Header.Set("Origin", origin)
		rec, p := do(47631, 1024, r)
		if rec.Code != 403 || p.called {
			t.Errorf("Origin %q: got %d, called=%v", origin, rec.Code, p.called)
			continue
		}
		if got := errCode(t, rec); got != "forbidden/browser_not_allowed" {
			t.Errorf("Origin %q: %s", origin, got)
		}
	}
	// A browser-like User-Agent alone is not a browser request.
	r := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader("{}"))
	r.Host = "127.0.0.1:47631"
	r.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15")
	if rec, p := do(47631, 1024, r); rec.Code != 200 || !p.called {
		t.Fatalf("no Origin should pass, got %d", rec.Code)
	}
}

func TestBodyCap(t *testing.T) {
	// Declared too large: refused without reading.
	r := httptest.NewRequest("POST", "/v1/chat/completions", bytes.NewReader(make([]byte, 2048)))
	r.Host = "127.0.0.1:47631"
	rec, p := do(47631, 1024, r)
	if rec.Code != 413 || p.called {
		t.Fatalf("declared oversize: %d called=%v", rec.Code, p.called)
	}
	if got := errCode(t, rec); got != "invalid_request_error/body_too_large" {
		t.Fatal(got)
	}

	// Undeclared (chunked) and too large: still a clean 413.
	r = httptest.NewRequest("POST", "/v1/chat/completions", io.NopCloser(bytes.NewReader(make([]byte, 2048))))
	r.Host = "127.0.0.1:47631"
	r.ContentLength = -1
	rec, p = do(47631, 1024, r)
	if rec.Code != 413 || p.called {
		t.Fatalf("chunked oversize: %d called=%v", rec.Code, p.called)
	}

	// Exactly at the cap: passes, and next reads every byte.
	exact := bytes.Repeat([]byte("x"), 1024)
	r = httptest.NewRequest("POST", "/v1/chat/completions", bytes.NewReader(exact))
	r.Host = "127.0.0.1:47631"
	rec, p = do(47631, 1024, r)
	if rec.Code != 200 || !bytes.Equal(p.body, exact) {
		t.Fatalf("at cap: %d, next read %d bytes", rec.Code, len(p.body))
	}
}

func TestMaxBodyValue(t *testing.T) {
	if guard.MaxBody != 64<<20 {
		t.Fatal(guard.MaxBody)
	}
}

func TestSecFetchSiteRefused(t *testing.T) {
	r := httptest.NewRequest("GET", "/v1/models", nil)
	r.Host = "127.0.0.1:47631"
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	if rec, p := do(47631, 1024, r); rec.Code != 403 || p.called {
		t.Fatalf("got %d, called=%v", rec.Code, p.called)
	}
}
