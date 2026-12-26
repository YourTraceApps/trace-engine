package auth_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"aigate/internal/auth"
	"aigate/internal/brand"
	"aigate/internal/store"
)

type probe struct {
	called bool
	grant  store.Grant
	ok     bool
}

func (p *probe) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.called = true
	p.grant, p.ok = auth.GrantFrom(r.Context())
	w.WriteHeader(200)
}

func setup(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func call(s *store.Store, authz string) (*httptest.ResponseRecorder, *probe) {
	p := &probe{}
	r := httptest.NewRequest("GET", "/v1/models", nil)
	if authz != "" {
		r.Header.Set("Authorization", authz)
	}
	rec := httptest.NewRecorder()
	auth.Middleware(s, p).ServeHTTP(rec, r)
	return rec, p
}

type errBody struct {
	Error struct{ Message, Type, Code string }
}

func TestValidKeyPasses(t *testing.T) {
	s := setup(t)
	key, g, _ := s.CreateGrant("Ledger")
	rec, p := call(s, "Bearer "+key)
	if rec.Code != 200 || !p.called || !p.ok || p.grant.ID != g.ID {
		t.Fatalf("%d %+v", rec.Code, p)
	}
	list, _ := s.List()
	if list[0].LastUsedAt == nil {
		t.Fatal("use was not recorded")
	}
}

func TestRejects(t *testing.T) {
	s := setup(t)
	revokedKey, g, _ := s.CreateGrant("Old app")
	s.Revoke(g.ID)
	notConnected := "This app is not connected. Connect it in " + brand.Name + "."
	cases := []struct{ authz, code, msg string }{
		{"", "not_connected", notConnected},
		{"Bearer ", "not_connected", notConnected},
		{"Bearer", "not_connected", notConnected},
		{"Basic abc", "not_connected", notConnected},
		{"Bearer sk-local-unknown", "not_connected", notConnected},
		{"Bearer " + revokedKey, "access_revoked", "Access was revoked. Connect this app again."},
	}
	for _, c := range cases {
		rec, p := call(s, c.authz)
		if rec.Code != 401 || p.called {
			t.Errorf("%q: %d called=%v", c.authz, rec.Code, p.called)
			continue
		}
		var b errBody
		json.Unmarshal(rec.Body.Bytes(), &b)
		if b.Error.Type != "authentication_error" || b.Error.Code != c.code || b.Error.Message != c.msg {
			t.Errorf("%q: %+v", c.authz, b.Error)
		}
	}
}

func TestHeaderVariantsAccepted(t *testing.T) {
	s := setup(t)
	key, _, _ := s.CreateGrant("Ledger")
	for _, h := range []string{"bearer " + key, "Bearer   " + key + "  ", "BEARER " + key} {
		if rec, p := call(s, h); rec.Code != 200 || !p.called {
			t.Errorf("%q: %d", h, rec.Code)
		}
	}
}

func TestRevokedOnVeryNextRequest(t *testing.T) {
	s := setup(t)
	key, g, _ := s.CreateGrant("Ledger")
	if rec, _ := call(s, "Bearer "+key); rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	s.Revoke(g.ID)
	if rec, p := call(s, "Bearer "+key); rec.Code != 401 || p.called {
		t.Fatalf("after revoke: %d", rec.Code)
	}
}
