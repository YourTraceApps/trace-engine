package proxy_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"aigate/internal/proxy"
	"aigate/internal/testupstream"
)

func serve(t *testing.T, upstream string) *httptest.Server {
	t.Helper()
	u, err := url.Parse(upstream)
	if err != nil {
		t.Fatal(err)
	}
	s := httptest.NewServer(proxy.New(u))
	t.Cleanup(s.Close)
	return s
}

// bigToolRequest builds a chat request of about 22 KB with 33 synthetic tool
// definitions, an unknown field, and awkward characters. It is deliberately
// hand-assembled so the exact bytes are under the test's control.
func bigToolRequest(t *testing.T) []byte {
	t.Helper()
	var tools []string
	for i := 0; i < 33; i++ {
		desc := strings.Repeat(fmt.Sprintf("Does thing %d for the user. ", i), 14)
		tools = append(tools, fmt.Sprintf(
			`{"type":"function","function":{"name":"tool_%02d","description":%q,"parameters":{"type":"object","properties":{"action":{"type":"string","enum":["list","add","delete"]},"path":{"type":"string","description":"Where to look"},"limit":{"type":"integer"}},"required":["action"]}}}`,
			i, desc))
	}
	body := `{"model":"test-model",  "stream":false,"max_tokens":8192,` +
		`"x_unknown":{"a":[1,2]},"tool_choice":"auto","reasoning_effort":"none",` +
		`"messages":[{"role":"system","content":"You are a test."},{"role":"user","content":"héllo   😀"}],` +
		`"tools":[` + strings.Join(tools, ",") + `]}`
	if !json.Valid([]byte(body)) {
		t.Fatal("test request is not valid JSON")
	}
	if len(body) < 20000 {
		t.Fatalf("test request too small: %d bytes", len(body))
	}
	return []byte(body)
}

func post(t *testing.T, target string, body []byte, hdr map[string]string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest("POST", target, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func TestForwardsBodyByteForByte(t *testing.T) {
	up := testupstream.New(t)
	gw := serve(t, up.URL())
	sent := bigToolRequest(t)
	resp := post(t, gw.URL+"/v1/chat/completions?x=1", sent, nil)
	if resp.StatusCode != 200 {
		t.Fatal(resp.StatusCode)
	}
	got := up.Last()
	if !bytes.Equal(got.Body, sent) {
		t.Fatalf("body changed in transit: sent %d bytes, upstream got %d", len(sent), len(got.Body))
	}
	if got.Path != "/v1/chat/completions" {
		t.Fatal(got.Path)
	}
}

func TestReturnsReplyByteForByte(t *testing.T) {
	up := testupstream.New(t)
	reply := []byte("{ \"usage\":{\"total_tokens\":3},\n  \"choices\":[{\"message\":{\"content\":\"hi\",\"role\":\"assistant\"}}] }\n")
	up.ReplyJSON(200, reply)
	gw := serve(t, up.URL())
	resp := post(t, gw.URL+"/v1/chat/completions", []byte(`{}`), nil)
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || !bytes.Equal(body, reply) {
		t.Fatalf("%d %q", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/json" {
		t.Fatal(ct)
	}
}

func TestStripsAuthorizationAndUpstreamCORS(t *testing.T) {
	up := testupstream.New(t)
	up.ReplyHeader("Access-Control-Allow-Origin", "*")
	up.ReplyHeader("Access-Control-Allow-Headers", "Authorization")
	gw := serve(t, up.URL())
	resp := post(t, gw.URL+"/v1/chat/completions", []byte(`{}`), map[string]string{"Authorization": "Bearer secret"})
	if got := up.Last().Header.Get("Authorization"); got != "" {
		t.Fatalf("Authorization reached the upstream: %q", got)
	}
	for k := range resp.Header {
		if strings.HasPrefix(k, "Access-Control-") {
			t.Fatalf("upstream CORS header leaked: %s", k)
		}
	}
}

func TestPassesOtherHeaders(t *testing.T) {
	up := testupstream.New(t)
	gw := serve(t, up.URL())
	post(t, gw.URL+"/v1/chat/completions", []byte(`{}`), map[string]string{"X-Title": "Ledger", "User-Agent": "Mozilla/5.0 Safari"})
	h := up.Last().Header
	if h.Get("X-Title") != "Ledger" || h.Get("User-Agent") != "Mozilla/5.0 Safari" {
		t.Fatalf("%v", h)
	}
}

func TestUpstreamDownGives503(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	dead := "http://" + l.Addr().String()
	l.Close()
	gw := serve(t, dead)
	resp := post(t, gw.URL+"/v1/chat/completions", []byte(`{}`), nil)
	body, _ := io.ReadAll(resp.Body)
	want := `{"error":{"message":"The AI engine is not running. Turn Trace Engine off and on again, or choose Set Up in its settings, then try again.","type":"upstream_unavailable","code":"ollama_not_running"}}`
	if resp.StatusCode != 503 || strings.TrimSpace(string(body)) != want {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
}

func TestUpstreamErrorStatusPassesThrough(t *testing.T) {
	up := testupstream.New(t)
	reply := []byte(`{"error":{"message":"model 'x' not found"}}`)
	up.ReplyJSON(404, reply)
	gw := serve(t, up.URL())
	resp := post(t, gw.URL+"/v1/chat/completions", []byte(`{}`), nil)
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 404 || !bytes.Equal(body, reply) {
		t.Fatalf("%d %q", resp.StatusCode, body)
	}
}
