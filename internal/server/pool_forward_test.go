package server_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"aigate/internal/pool"
	"aigate/internal/store"
)

func memberOf(t *testing.T, st *store.Store) store.Member {
	t.Helper()
	ms, err := st.Members()
	if err != nil || len(ms) != 1 {
		t.Fatalf("members %v %v", ms, err)
	}
	return ms[0]
}

// A question forwarded from a to b runs b's chat preparation and reaches
// b's model server at the chat path, with no key and no usage counted on b.
func TestForwardRunsMembersChat(t *testing.T) {
	d := pool.NewFakeDiscovery()
	a, b := newPoolRig(t, d, "Mac mini"), newPoolRig(t, d, "Back office PC")
	pairVia(t, a, b)
	_, g, err := b.st.CreateGrant("Ledger")
	if err != nil {
		t.Fatal(err)
	}
	b.up.ReplySSE([]string{"data: {\"choices\":[],\"usage\":{\"prompt_tokens\":9,\"completion_tokens\":4}}\n\ndata: [DONE]\n\n"})

	rec := httptest.NewRecorder()
	wrote, err := a.node.Forward(context.Background(), memberOf(t, a.st), []byte(`{"model":"m:1b","stream":true}`), rec)
	if !wrote || err != nil || rec.Code != 200 {
		t.Fatalf("wrote=%v err=%v %d %s", wrote, err, rec.Code, rec.Body.String())
	}
	last := b.up.Last()
	if last.Path != "/v1/chat/completions" {
		t.Fatalf("model server path %q", last.Path)
	}
	if got := string(last.Body); got != `{"model":"m:1b","stream":true,"stream_options":{"include_usage":true}}` {
		t.Fatalf("model server body %s", got)
	}
	if last.Header.Get("Authorization") != "" {
		t.Fatal("Authorization reached the model server")
	}
	if u, err := b.st.UsageTotal(g.ID); err != nil || u.PromptTokens != 0 || u.CompletionTokens != 0 {
		t.Fatalf("usage counted on the member: %+v %v", u, err)
	}

	// A missing model is the member's answer, passed on as it is.
	rec = httptest.NewRecorder()
	wrote, err = a.node.Forward(context.Background(), memberOf(t, a.st), []byte(`{"messages":[]}`), rec)
	if !wrote || err != nil || rec.Code != http.StatusBadRequest {
		t.Fatalf("wrote=%v err=%v %d %s", wrote, err, rec.Code, rec.Body.String())
	}
}

// The local chat handler is not on the loopback routes.
func TestPoolChatNotOnLoopback(t *testing.T) {
	d := pool.NewFakeDiscovery()
	b := newPoolRig(t, d, "Back office PC")
	key, _, err := b.st.CreateGrant("Ledger")
	if err != nil {
		t.Fatal(err)
	}
	for _, hdr := range []map[string]string{nil, {"Authorization": "Bearer " + key}} {
		rec, _ := b.req("POST", "/pool/v1/chat", "application/json", `{"model":"m:1b"}`, hdr)
		if rec.Code == 200 {
			t.Fatalf("loopback /pool/v1/chat answered 200 (hdr %v)", hdr)
		}
	}
	if b.up.Calls() != 0 {
		t.Fatal("loopback /pool/v1/chat reached the model server")
	}
}
