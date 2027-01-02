package server_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aigate/internal/ollama"
	"aigate/internal/server"
	"aigate/internal/store"
	"aigate/internal/testupstream"
)

const secret = "test-admin-secret"

type crig struct {
	h  http.Handler
	st *store.Store
}

func newConnectRig(t *testing.T) *crig {
	t.Helper()
	up := testupstream.New(t)
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	u, _ := url.Parse(up.URL())
	h := server.New(server.Config{Port: port, Upstream: u, Store: st, AdminSecret: secret,
		Log:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Models: &stubModels{list: []ollama.Model{{Name: "m:1b"}}}})
	return &crig{h: h, st: st}
}

func (c *crig) req(method, path, ctype, body string, hdr map[string]string) (*httptest.ResponseRecorder, map[string]any) {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host = "127.0.0.1:47631"
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	c.h.ServeHTTP(rec, req)
	var v map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &v)
	return rec, v
}

var admin = map[string]string{"X-Admin-Secret": secret}

func (c *crig) start(t *testing.T, name string) (device, user string) {
	t.Helper()
	rec, v := c.req("POST", "/oauth/device_authorization", "application/json", `{"client_name":"`+name+`"}`, nil)
	if rec.Code != 200 {
		t.Fatalf("start: %d %s", rec.Code, rec.Body.String())
	}
	return v["device_code"].(string), v["user_code"].(string)
}

func (c *crig) token(device string) (*httptest.ResponseRecorder, map[string]any) {
	return c.req("POST", "/oauth/token", "application/x-www-form-urlencoded",
		url.Values{"grant_type": {"urn:ietf:params:oauth:grant-type:device_code"}, "device_code": {device}}.Encode(), nil)
}

func TestConnectFlowEndToEnd(t *testing.T) {
	server.SetTokenWait(0)
	c := newConnectRig(t)
	device, user := c.start(t, "Ledger")

	if _, v := c.token(device); v["error"] != "authorization_pending" {
		t.Fatalf("before approval: %v", v)
	}
	rec, _ := c.req("GET", "/admin/pending", "", "", admin)
	if !strings.Contains(rec.Body.String(), `"app_name":"Ledger"`) || !strings.Contains(rec.Body.String(), user) {
		t.Fatalf("pending: %s", rec.Body.String())
	}
	if rec, _ := c.req("POST", "/admin/pending/"+user+"/approve", "", "", admin); rec.Code != 200 {
		t.Fatalf("approve: %d %s", rec.Code, rec.Body.String())
	}
	rec, v := c.token(device)
	key, _ := v["access_token"].(string)
	if rec.Code != 200 || !strings.HasPrefix(key, "sk-local-") || v["base_url"] != "http://127.0.0.1:47631/v1" {
		t.Fatalf("token: %d %v", rec.Code, v)
	}
	// The key works on /v1, and the code cannot be used again.
	if rec, _ := c.req("GET", "/v1/models", "", "", map[string]string{"Authorization": "Bearer " + key}); rec.Code != 200 {
		t.Fatalf("models with new key: %d", rec.Code)
	}
	if _, v := c.token(device); v["error"] != "invalid_grant" {
		t.Fatalf("reuse: %v", v)
	}

	// The app appears in the admin list, and removing it cuts it off.
	rec, _ = c.req("GET", "/admin/apps", "", "", admin)
	var raw []map[string]any
	json.Unmarshal(rec.Body.Bytes(), &raw)
	if len(raw) != 1 || raw[0]["app_name"] != "Ledger" {
		t.Fatalf("apps: %s", rec.Body.String())
	}
	id := raw[0]["id"].(string)
	if rec, _ := c.req("POST", "/admin/apps/"+id+"/revoke", "", "", admin); rec.Code != 200 {
		t.Fatalf("revoke: %d", rec.Code)
	}
	if rec, _ := c.req("GET", "/v1/models", "", "", map[string]string{"Authorization": "Bearer " + key}); rec.Code != 401 {
		t.Fatalf("revoked key: %d", rec.Code)
	}
}

func TestDeniedGetsNoKey(t *testing.T) {
	server.SetTokenWait(0)
	c := newConnectRig(t)
	device, user := c.start(t, "Script")
	c.req("POST", "/admin/pending/"+user+"/deny", "", "", admin)
	if rec, v := c.token(device); rec.Code != 400 || v["error"] != "access_denied" || v["access_token"] != nil {
		t.Fatalf("%d %v", rec.Code, v)
	}
	if gs, _ := c.st.List(); len(gs) != 0 {
		t.Fatal("a grant was made")
	}
}

func TestAdminNeedsSecret(t *testing.T) {
	c := newConnectRig(t)
	device, user := c.start(t, "Sneaky")
	key, _, _ := c.st.CreateGrant("Other")
	for _, h := range []map[string]string{
		nil,
		{"X-Admin-Secret": "wrong"},
		{"Authorization": "Bearer " + key},
	} {
		if rec, _ := c.req("POST", "/admin/pending/"+user+"/approve", "", "", h); rec.Code != 401 {
			t.Fatalf("%v: %d", h, rec.Code)
		}
	}
	server.SetTokenWait(0)
	if _, v := c.token(device); v["error"] != "authorization_pending" {
		t.Fatalf("approved without the secret: %v", v)
	}
	// The admin secret is not an app key.
	if rec, _ := c.req("GET", "/v1/models", "", "", map[string]string{"Authorization": "Bearer " + secret}); rec.Code != 401 {
		t.Fatalf("secret as key: %d", rec.Code)
	}
}

func TestAdminOffWithoutSecret(t *testing.T) {
	up := testupstream.New(t)
	st, _ := store.Open(filepath.Join(t.TempDir(), "state.db"))
	defer st.Close()
	u, _ := url.Parse(up.URL())
	h := server.New(server.Config{Port: port, Upstream: u, Store: st, Models: &stubModels{},
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	req := httptest.NewRequest("GET", "/admin/pending", nil)
	req.Host = "127.0.0.1:47631"
	req.Header.Set("X-Admin-Secret", "")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 404 {
		t.Fatalf("%d", rec.Code)
	}
}

func TestConnectRefusesBrowsersAndBadInput(t *testing.T) {
	c := newConnectRig(t)
	cases := []struct {
		ctype, body string
		hdr         map[string]string
		code        int
	}{
		{"application/json", `{"client_name":"X"}`, map[string]string{"Origin": "https://evil.example"}, 403},
		{"application/json", `{"client_name":"X"}`, map[string]string{"Sec-Fetch-Site": "cross-site"}, 403},
		{"text/plain", `{"client_name":"X"}`, nil, 400},
		{"application/json", `{"client_name":""}`, nil, 400},
		{"application/json", `{"client_name":"` + strings.Repeat("a", 5000) + `"}`, nil, 413},
	}
	for i, tc := range cases {
		if rec, _ := c.req("POST", "/oauth/device_authorization", tc.ctype, tc.body, tc.hdr); rec.Code != tc.code {
			t.Errorf("case %d: %d %s", i, rec.Code, rec.Body.String())
		}
	}
	if rec, _ := c.req("GET", "/oauth/device_authorization", "", "", nil); rec.Code != 404 {
		t.Errorf("GET: %d", rec.Code)
	}
	if rec, v := c.req("POST", "/oauth/token", "application/json", `{"grant_type":"password"}`, nil); rec.Code != 400 || v["error"] != "unsupported_grant_type" {
		t.Errorf("grant type: %d %v", rec.Code, v)
	}
}

// An app with no Connect Trace button gets its key from the person.
func TestAddAppByHand(t *testing.T) {
	c := newConnectRig(t)
	add := func(name string, hdr map[string]string) (*httptest.ResponseRecorder, map[string]any) {
		body, _ := json.Marshal(map[string]string{"name": name})
		return c.req("POST", "/admin/apps", "application/json", string(body), hdr)
	}
	rec, v := add(" DeepChat ", admin)
	key, _ := v["key"].(string)
	if rec.Code != 201 || v["app_name"] != "DeepChat" || v["address"] != "http://127.0.0.1:47631" || !strings.HasPrefix(key, "sk-local-") {
		t.Fatalf("add: %d %v", rec.Code, v)
	}
	withKey := map[string]string{"Authorization": "Bearer " + key}
	if rec, _ := c.req("GET", "/v1/models", "", "", withKey); rec.Code != 200 {
		t.Fatalf("with its key: %d", rec.Code)
	}
	withKey["Authorization"] = "Bearer sk-local-wrong"
	if rec, _ := c.req("GET", "/v1/models", "", "", withKey); rec.Code != 401 {
		t.Fatalf("with a wrong key: %d", rec.Code)
	}
	if rec, _ := c.req("GET", "/admin/apps", "", "", admin); strings.Contains(rec.Body.String(), key) {
		t.Fatal("the list gives the key again")
	}
	if rec, _ := add("deepchat", admin); rec.Code != 409 {
		t.Fatalf("same name: %d", rec.Code)
	}
	for _, name := range []string{"", "  ", "a\nb", strings.Repeat("x", 65)} {
		if rec, _ := add(name, admin); rec.Code != 400 {
			t.Fatalf("name %q: %d", name, rec.Code)
		}
	}
	if rec, _ := add("Other", nil); rec.Code == 201 {
		t.Fatal("made a key without the admin secret")
	}
	// Removed, the name can be used again.
	if rec, _ := c.req("POST", "/admin/apps/"+v["id"].(string)+"/revoke", "", "", admin); rec.Code != 200 {
		t.Fatalf("remove: %d", rec.Code)
	}
	if rec, _ := add("DeepChat", admin); rec.Code != 201 {
		t.Fatalf("add again: %d", rec.Code)
	}
}

// An app that hangs up while it waits keeps its old key, and gets its new one
// when it asks again.
func TestReconnectAfterHangingUp(t *testing.T) {
	server.SetTokenWait(5 * time.Second)
	t.Cleanup(func() { server.SetTokenWait(0) })
	c := newConnectRig(t)
	done := make(chan struct{}, 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.h.ServeHTTP(w, r)
		done <- struct{}{}
	}))
	t.Cleanup(srv.Close)
	oldKey, _, _ := c.st.CreateGrant("Ledger")
	device, user := c.start(t, "Ledger")
	form := url.Values{"grant_type": {"urn:ietf:params:oauth:grant-type:device_code"}, "device_code": {device}}.Encode()
	ask := func(ctx context.Context) (*http.Response, error) {
		req, _ := http.NewRequestWithContext(ctx, "POST", srv.URL+"/oauth/token", strings.NewReader(form))
		req.Host = "127.0.0.1:47631"
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		return http.DefaultClient.Do(req)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := ask(ctx); err == nil {
		t.Fatal("answered before approval")
	}
	<-done // the gateway has seen it go
	if rec, _ := c.req("POST", "/admin/pending/"+user+"/approve", "", "", admin); rec.Code != 200 {
		t.Fatalf("approve: %d", rec.Code)
	}
	if _, err := c.st.Lookup(oldKey); err != nil {
		t.Fatalf("the old key stopped before the new one arrived: %v", err)
	}
	resp, err := ask(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var v map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&v)
	key, _ := v["access_token"].(string)
	<-done
	if _, err := c.st.Lookup(key); err != nil {
		t.Fatalf("new key: %v (%v)", err, v)
	}
	if _, err := c.st.Lookup(oldKey); err == nil {
		t.Fatal("the old key still works")
	}
}
