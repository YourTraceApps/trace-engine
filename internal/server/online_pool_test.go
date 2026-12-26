package server_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"aigate/internal/cloud"
	"aigate/internal/pool"
	"aigate/internal/server"
)

// onlineService is a fake online service that counts its calls.
func onlineService(t *testing.T) (*httptest.Server, *int32) {
	var calls int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		_, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"x","choices":[{"index":0,"message":{"role":"assistant","content":"from online"}}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`)
	}))
	t.Cleanup(s.Close)
	return s, &calls
}

// withOnline gives a rig Online with the fake service, set to send without
// asking, and picks it as the model in use.
func withOnline(t *testing.T, svc *httptest.Server) (*cloud.Service, func(*server.Config)) {
	cs := cloud.New(t.TempDir())
	on, base, key, models, noAsk := true, svc.URL+"/v1", "k", []string{"big"}, true
	if _, err := cs.Save(cloud.Update{Enabled: &on, BaseURL: &base, APIKey: &key, Models: &models, SendWithoutAsking: &noAsk}); err != nil {
		t.Fatal(err)
	}
	return cs, func(c *server.Config) { c.Cloud = cs }
}

func pickOnline(t *testing.T, r *rrig) {
	t.Helper()
	if rec, _ := r.req("POST", "/admin/default-model", "application/json", `{"model":"cloud/big"}`,
		map[string]string{"X-Admin-Secret": secret}); rec.Code != 200 {
		t.Fatalf("pick online: %d %s", rec.Code, rec.Body.String())
	}
}

// A phone's question waits for the person at the computer even when they
// chose to send without asking: a phone may be anyone's in the pool.
func TestPhoneOnlineAlwaysAsks(t *testing.T) {
	svc, calls := onlineService(t)
	cs, with := withOnline(t, svc)
	d := pool.NewFakeDiscovery()
	a := newRouterRigWith(t, d, "Mac mini", with, model("m:1b", 1))
	pickOnline(t, a)
	_, key := phoneOn(t, a.poolRig, "Anna's iPhone")

	list := readBody(t, phoneDo(t, context.Background(), a.poolRig, "GET", "/phone/v1/models", "", "Authorization", "Bearer "+key))
	if !strings.Contains(list, `"id":"cloud/other/big","object":"model","owned_by":"cloud","name":"Online · big"`) {
		t.Fatalf("phone model list lacks the online model: %s", list)
	}

	done := make(chan *http.Response, 1)
	go func() {
		done <- phoneDo(t, context.Background(), a.poolRig, "POST", "/phone/v1/chat/completions",
			`{"model":"default","messages":[{"role":"user","content":"hi"}]}`, "Authorization", "Bearer "+key)
	}()
	var q []cloud.Send
	for i := 0; i < 400 && len(q) == 0; i++ {
		q = cs.Pending()
		time.Sleep(5 * time.Millisecond)
	}
	if len(q) != 1 || q[0].App != "Trace Chat on Anna's iPhone" {
		t.Fatalf("waiting: %+v", q)
	}
	if atomic.LoadInt32(calls) != 0 {
		t.Fatal("sent before the person approved")
	}
	_ = cs.Decide(q[0].ID, true)
	resp := <-done
	if body := readBody(t, resp); resp.StatusCode != 200 || !strings.Contains(body, "from online") {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
}

// A question another computer passes on is answered on this computer's
// model, never through its online plan.
func TestForwardedNeverGoesOnline(t *testing.T) {
	svc, calls := onlineService(t)
	_, with := withOnline(t, svc)
	d := pool.NewFakeDiscovery()
	a := newRouterRig(t, d, "Mac mini")
	b := newRouterRigWith(t, d, "Office PC", with, model("m:1b", 1))
	pickOnline(t, b)
	pairVia(t, a.poolRig, b.poolRig)
	refresh(t, a)
	_, key := phoneOn(t, a.poolRig, "Phone")

	b.up.ReplyJSON(200, []byte(`{"from":"b"}`))
	resp := phoneDo(t, context.Background(), a.poolRig, "POST", "/phone/v1/chat/completions",
		`{"model":"m:1b","messages":[{"role":"user","content":"hi"}]}`, "Authorization", "Bearer "+key)
	if body := readBody(t, resp); resp.StatusCode != 200 || body != `{"from":"b"}` {
		t.Fatalf("%d %q", resp.StatusCode, body)
	}
	if atomic.LoadInt32(calls) != 0 {
		t.Fatal("a forwarded question went through the other computer's online plan")
	}
}
