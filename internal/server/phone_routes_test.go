package server_test

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"aigate/internal/pool"
	"aigate/internal/store"
)

// phoneOn allows a phone on r's store, as a finished pairing would, and
// returns it with its key.
func phoneOn(t *testing.T, r *poolRig, name string) (store.Phone, string) {
	t.Helper()
	key, hash := store.NewPhoneKey()
	now := time.Now().UTC().Truncate(time.Millisecond)
	p := store.Phone{ID: store.NewPhoneID(), Name: name, KeyHash: hash, AddedBy: "test", AddedAt: now, ChangedAt: now}
	if err := r.st.PutPhone(p); err != nil {
		t.Fatal(err)
	}
	return p, key
}

// phoneClient talks to a pool listener as Trace Chat does: TLS 1.3 and no
// client certificate. (The pin is tested in the pool package.)
func phoneClient(t *testing.T) *http.Client {
	tr := &http.Transport{
		TLSClientConfig:   &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS13},
		DisableKeepAlives: true,
	}
	t.Cleanup(tr.CloseIdleConnections)
	return &http.Client{Transport: tr, Timeout: 10 * time.Second}
}

// phoneDo sends a request to r's pool listener.
func phoneDo(t *testing.T, ctx context.Context, r *poolRig, method, path, body string, hdr ...string) *http.Response {
	t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, r.pool+path, rd)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	resp, err := phoneClient(t).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func respCode(t *testing.T, resp *http.Response) (string, string) {
	t.Helper()
	b, _ := io.ReadAll(resp.Body)
	var v struct {
		Error struct {
			Code string `json:"code"`
			Msg  string `json:"message"`
		} `json:"error"`
	}
	_ = json.Unmarshal(b, &v)
	if v.Error.Code == "" {
		// The pool's own refusals use {"error":"code"}.
		var w struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(b, &w)
		return w.Error, string(b)
	}
	return v.Error.Code, string(b)
}

// A has the phone, B has the model and A does not: the phone's question to
// A is answered by B, streamed through unchanged.
func TestPhoneChatRoutesIntoPool(t *testing.T) {
	d := pool.NewFakeDiscovery()
	a := newRouterRig(t, d, "Mac mini")
	b := newRouterRig(t, d, "Office PC", model("m:1b", 1))
	pairVia(t, a.poolRig, b.poolRig)
	refresh(t, a)
	_, key := phoneOn(t, a.poolRig, "Phone")

	stream := "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n" +
		"data: {\"choices\":[],\"usage\":{\"prompt_tokens\":9,\"completion_tokens\":4}}\n\ndata: [DONE]\n\n"
	b.up.ReplySSE([]string{stream})
	resp := phoneDo(t, context.Background(), a.poolRig, "POST", "/phone/v1/chat/completions",
		`{"model":"m:1b","stream":true}`, "Authorization", "Bearer "+key)
	if body := readBody(t, resp); resp.StatusCode != 200 || body != stream {
		t.Fatalf("%d %q", resp.StatusCode, body)
	}
	if b.up.Calls() != 1 || a.up.Calls() != 0 {
		t.Fatalf("calls a=%d b=%d", a.up.Calls(), b.up.Calls())
	}
	if h := b.up.Last().Header.Get("Authorization"); h != "" {
		t.Fatal("the phone key reached the member's model server")
	}
	if strings.Contains(string(b.up.Last().Body), "sk-phone-") {
		t.Fatal("the phone key was passed on")
	}

	// A phone cannot mark its question as already forwarded to keep it here.
	b.up.ReplyJSON(200, []byte(`{"from":"b"}`))
	resp = phoneDo(t, context.Background(), a.poolRig, "POST", "/phone/v1/chat/completions",
		`{"model":"m:1b"}`, "Authorization", "Bearer "+key, pool.ForwardedHeader, "1")
	if body := readBody(t, resp); resp.StatusCode != 200 || body != `{"from":"b"}` || a.up.Calls() != 0 {
		t.Fatalf("forwarded header: %d %q", resp.StatusCode, body)
	}

	// The model list names what the pool has, b's model included.
	resp = phoneDo(t, context.Background(), a.poolRig, "GET", "/phone/v1/models", "", "Authorization", "Bearer "+key)
	var list struct {
		Object string `json:"object"`
		Data   []struct {
			ID     string `json:"id"`
			Object string `json:"object"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil || resp.StatusCode != 200 {
		t.Fatalf("models: %d %v", resp.StatusCode, err)
	}
	if list.Object != "list" || len(list.Data) != 1 || list.Data[0].ID != "m:1b" || list.Data[0].Object != "model" {
		t.Fatalf("models %+v", list)
	}
}

// The model in use is listed first, then this computer's models and every
// awake, sharing member's.
func TestPhoneModelsInUseFirst(t *testing.T) {
	d := pool.NewFakeDiscovery()
	a := newRouterRig(t, d, "Mac mini", model("a:1b", 1), model("z:1b", 1))
	b := newRouterRig(t, d, "Office PC", model("b:1b", 1), model("z:1b", 1))
	pairVia(t, a.poolRig, b.poolRig)
	// The pool's model in use is on b only.
	if err := pool.SetModelInUse(a.st, "b:1b", time.Now()); err != nil {
		t.Fatal(err)
	}
	refresh(t, a)
	_, key := phoneOn(t, a.poolRig, "Phone")
	resp := phoneDo(t, context.Background(), a.poolRig, "GET", "/phone/v1/models", "", "Authorization", "Bearer "+key)
	var list struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	json.NewDecoder(resp.Body).Decode(&list)
	var ids []string
	for _, m := range list.Data {
		ids = append(ids, m.ID)
	}
	if strings.Join(ids, ",") != "b:1b,a:1b,z:1b" {
		t.Fatalf("models %v", ids)
	}
}

// With a phone key, the pool listener serves the two phone routes and
// hello, and nothing else.
func TestPhoneOnlyTwoRoutes(t *testing.T) {
	d := pool.NewFakeDiscovery()
	a := newRouterRig(t, d, "Mac mini", model("m:1b", 1))
	_, key := phoneOn(t, a.poolRig, "Phone")
	for _, r := range [][2]string{
		{"GET", "/admin/status"}, {"GET", "/admin/pool"}, {"POST", "/v1/chat/completions"}, {"GET", "/v1/models"},
		{"GET", "/pool/v1/ping"}, {"POST", "/pool/v1/chat"}, {"POST", "/pool/v1/status"}, {"GET", "/oauth/authorize"},
		{"GET", "/phone/v1/admin/status"}, {"POST", "/phone/v1/v1/chat/completions"}, {"GET", "/phone/v1/chat/completions"},
		{"POST", "/phone/v1/models"}, {"GET", "/phone/v1/../admin/status"},
	} {
		resp := phoneDo(t, context.Background(), a.poolRig, r[0], r[1], `{"model":"m:1b"}`,
			"Authorization", "Bearer "+key, "X-Admin-Secret", secret)
		if resp.StatusCode != 404 && resp.StatusCode != 403 {
			t.Errorf("%s %s: %d", r[0], r[1], resp.StatusCode)
		}
	}
	if a.up.Calls() != 0 {
		t.Fatal("a refused route reached the model server")
	}
	// The two routes do answer.
	if resp := phoneDo(t, context.Background(), a.poolRig, "GET", "/phone/v1/models", "", "Authorization", "Bearer "+key); resp.StatusCode != 200 {
		t.Fatalf("models %d", resp.StatusCode)
	}
	a.up.ReplyJSON(200, []byte(`{"choices":[]}`))
	if resp := phoneDo(t, context.Background(), a.poolRig, "POST", "/phone/v1/chat/completions", `{"model":"m:1b"}`, "Authorization", "Bearer "+key); resp.StatusCode != 200 {
		t.Fatalf("chat %d", resp.StatusCode)
	}
}

func TestAppKeyRefusedOnPhoneRoute(t *testing.T) {
	d := pool.NewFakeDiscovery()
	a := newRouterRig(t, d, "Mac mini", model("m:1b", 1))
	for _, path := range []string{"/phone/v1/chat/completions", "/phone/v1/models", "/phone/v1/hello"} {
		method := "GET"
		if strings.HasSuffix(path, "completions") {
			method = "POST"
		}
		resp := phoneDo(t, context.Background(), a.poolRig, method, path, `{"model":"m:1b"}`, "Authorization", "Bearer "+a.key)
		if code, body := respCode(t, resp); resp.StatusCode != 401 || code != "unknown_phone" {
			t.Fatalf("%s: %d %s", path, resp.StatusCode, body)
		}
	}
	if a.up.Calls() != 0 {
		t.Fatal("an app key reached the model server")
	}
}

func TestPhoneKeyRefusedOnLoopback(t *testing.T) {
	d := pool.NewFakeDiscovery()
	a := newRouterRig(t, d, "Mac mini", model("m:1b", 1))
	_, key := phoneOn(t, a.poolRig, "Phone")
	for _, r := range [][2]string{{"POST", "/v1/chat/completions"}, {"GET", "/v1/models"}, {"POST", "/phone/v1/chat/completions"}} {
		req, _ := http.NewRequest(r[0], a.app.URL+r[1], strings.NewReader(`{"model":"m:1b"}`))
		req.Host = "127.0.0.1:47631"
		req.Header.Set("Authorization", "Bearer "+key)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 401 {
			t.Fatalf("%s %s on loopback: %d", r[0], r[1], resp.StatusCode)
		}
	}
	if a.up.Calls() != 0 {
		t.Fatal("a phone key reached the model server on loopback")
	}
}

// The phone gives up after the first chunk: the answering member's request
// to its model server is cancelled.
func TestPhoneCancelStopsAnswer(t *testing.T) {
	d := pool.NewFakeDiscovery()
	a := newRouterRig(t, d, "Mac mini")
	b := newRouterRig(t, d, "Office PC", model("m:1b", 1))
	pairVia(t, a.poolRig, b.poolRig)
	refresh(t, a)
	_, key := phoneOn(t, a.poolRig, "Phone")

	release := b.up.ReplySSE([]string{"data: {\"n\":1}\n\n", "data: {\"n\":2}\n\n", "data: [DONE]\n\n"})
	defer release()
	ctx, cancel := context.WithCancel(context.Background())
	resp := phoneDo(t, ctx, a.poolRig, "POST", "/phone/v1/chat/completions", `{"model":"m:1b","stream":true}`,
		"Authorization", "Bearer "+key)
	if line, _ := bufio.NewReader(resp.Body).ReadString('\n'); !strings.Contains(line, `"n":1`) {
		t.Fatalf("first chunk %q", line)
	}
	cancel()
	resp.Body.Close()
	select {
	case <-b.up.Canceled():
	case <-time.After(time.Second):
		t.Fatal("the member kept answering after the phone left")
	}
}

// Usage is counted under phone:<id>, whichever computer answers, and never
// under an app's grant.
func TestPhoneUsageLabelled(t *testing.T) {
	d := pool.NewFakeDiscovery()
	a := newRouterRig(t, d, "Mac mini", model("here:1b", 1))
	b := newRouterRig(t, d, "Office PC", model("m:1b", 1))
	pairVia(t, a.poolRig, b.poolRig)
	refresh(t, a)
	phone, key := phoneOn(t, a.poolRig, "Phone")

	// Answered here.
	a.up.ReplySSE([]string{usageSSE})
	resp := phoneDo(t, context.Background(), a.poolRig, "POST", "/phone/v1/chat/completions",
		`{"model":"here:1b","stream":true}`, "Authorization", "Bearer "+key)
	readBody(t, resp)
	// Answered by b.
	b.up.ReplySSE([]string{usageSSE})
	resp = phoneDo(t, context.Background(), a.poolRig, "POST", "/phone/v1/chat/completions",
		`{"model":"m:1b","stream":true}`, "Authorization", "Bearer "+key)
	readBody(t, resp)
	if a.up.Calls() != 1 || b.up.Calls() != 1 {
		t.Fatalf("calls a=%d b=%d", a.up.Calls(), b.up.Calls())
	}

	u, err := a.st.UsageTotal("phone:" + phone.ID)
	if err != nil || u.Requests != 2 || u.PromptTokens != 18 || u.CompletionTokens != 8 {
		t.Fatalf("phone usage %+v %v", u, err)
	}
	if u := usageOf(t, a); u.Requests != 0 {
		t.Fatalf("counted against the app: %+v", u)
	}
	if u, _ := b.st.UsageTotal("phone:" + phone.ID); u.Requests != 0 {
		t.Fatalf("counted on the member too: %+v", u)
	}
}

func TestPhoneBadBody(t *testing.T) {
	d := pool.NewFakeDiscovery()
	a := newRouterRig(t, d, "Mac mini", model("m:1b", 1))
	_, key := phoneOn(t, a.poolRig, "Phone")
	for _, body := range []string{`not json`, `{}`, `{"model":7}`} {
		resp := phoneDo(t, context.Background(), a.poolRig, "POST", "/phone/v1/chat/completions", body, "Authorization", "Bearer "+key)
		if code, raw := respCode(t, resp); resp.StatusCode != 400 || code != "bad_request" {
			t.Fatalf("%s: %d %s", body, resp.StatusCode, raw)
		}
	}
	if a.up.Calls() != 0 {
		t.Fatal("a bad body reached the model server")
	}
}

// A stopped model server gives a phone plain copy naming the computer,
// never the model server's name; the code stays.
func TestPhoneErrorsNameNoRuntime(t *testing.T) {
	d := pool.NewFakeDiscovery()
	a := newRouterRig(t, d, "Mac mini", model("m:1b", 1))
	_, key := phoneOn(t, a.poolRig, "Phone")
	a.up.Close()
	resp := phoneDo(t, context.Background(), a.poolRig, "POST", "/phone/v1/chat/completions",
		`{"model":"m:1b"}`, "Authorization", "Bearer "+key)
	code, raw := respCode(t, resp)
	if resp.StatusCode < 500 || !strings.HasPrefix(code, "ollama_") {
		t.Fatalf("%d %s", resp.StatusCode, raw)
	}
	if strings.Contains(strings.ToLower(strings.ReplaceAll(raw, code, "")), "ollama") || !strings.Contains(raw, "Trace Engine isn't ready on Mac mini. Open it there and try again.") {
		t.Fatalf("copy: %s", raw)
	}
	// A model the computer lacks is answered without the runtime's name too.
	resp = phoneDo(t, context.Background(), a.poolRig, "POST", "/phone/v1/chat/completions",
		`{"model":"nope:1b"}`, "Authorization", "Bearer "+key)
	if _, raw := respCode(t, resp); strings.Contains(strings.ToLower(raw), "ollama") {
		t.Fatalf("model_not_found: %s", raw)
	}
}

// An error event inside a stream carries no runtime name either.
func TestPhoneStreamErrorNamesNoRuntime(t *testing.T) {
	d := pool.NewFakeDiscovery()
	a := newRouterRig(t, d, "Mac mini", model("m:1b", 1))
	_, key := phoneOn(t, a.poolRig, "Phone")
	release := a.up.ReplySSE([]string{"data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n",
		"data: {\"error\":{\"message\":\"Ollama runner crashed\"}}\n\n", "data: [DONE]\n\n"})
	release()
	resp := phoneDo(t, context.Background(), a.poolRig, "POST", "/phone/v1/chat/completions",
		`{"model":"m:1b","stream":true}`, "Authorization", "Bearer "+key)
	body := readBody(t, resp)
	if strings.Contains(strings.ToLower(body), "ollama") || !strings.Contains(body, "Mac mini went to sleep. Ask again.") {
		t.Fatalf("%q", body)
	}
}

// An upstream error status passes through the real proxy with its status,
// as valid JSON in phone copy, whatever shape the runtime wrote it in.
func TestPhoneUpstreamErrorsKeepStatusAndScrub(t *testing.T) {
	cases := []struct {
		name, body string
		status     int
		code, copy string
	}{
		{"object", `{"error":{"message":"Ollama crashed","type":"server_error","code":"boom"}}`, 500, "boom",
			"Trace Engine isn't ready on Mac mini. Open it there and try again."},
		{"object 400", `{"error":{"message":"Ollama said no","type":"invalid_request_error","code":"bad_thing"}}`, 400, "bad_thing",
			"Trace Engine isn't ready on Mac mini. Open it there and try again."},
		{"string", `{"error":"llama runner process has terminated"}`, 500, "ollama_error",
			"Trace Engine isn't ready on Mac mini. Open it there and try again."},
		{"not found", `{"error":{"message":"The model \"x\" is not installed. Download it in Ollama.","type":"invalid_request_error","code":"model_not_found"}}`,
			404, "model_not_found", "That isn't on your computers yet. Ask again in a moment."},
		{"plain", `{"error":{"message":"bad thing","type":"x","code":"y"}}`, 400, "y", "bad thing"},
	}
	for _, c := range cases {
		check := func(t *testing.T, resp *http.Response) {
			t.Helper()
			raw := readBody(t, resp)
			var v struct {
				Error struct{ Message, Type, Code string }
			}
			if resp.StatusCode != c.status || json.Unmarshal([]byte(raw), &v) != nil ||
				v.Error.Message != c.copy || v.Error.Code != c.code {
				t.Fatalf("%s: %d %s", c.name, resp.StatusCode, raw)
			}
		}
		t.Run(c.name+" local", func(t *testing.T) {
			d := pool.NewFakeDiscovery()
			a := newRouterRig(t, d, "Mac mini", model("m:1b", 1))
			_, key := phoneOn(t, a.poolRig, "Phone")
			a.up.ReplyJSON(c.status, []byte(c.body))
			check(t, phoneDo(t, context.Background(), a.poolRig, "POST", "/phone/v1/chat/completions",
				`{"model":"m:1b"}`, "Authorization", "Bearer "+key))
		})
		t.Run(c.name+" forwarded", func(t *testing.T) {
			d := pool.NewFakeDiscovery()
			a := newRouterRig(t, d, "Mac mini")
			b := newRouterRig(t, d, "Mac mini", model("m:1b", 1))
			pairVia(t, a.poolRig, b.poolRig)
			refresh(t, a)
			_, key := phoneOn(t, a.poolRig, "Phone")
			b.up.ReplyJSON(c.status, []byte(c.body))
			if c.status >= 500 {
				t.Skip("the router tries another member on a server error, then answers with its own")
			}
			resp := phoneDo(t, context.Background(), a.poolRig, "POST", "/phone/v1/chat/completions",
				`{"model":"m:1b"}`, "Authorization", "Bearer "+key)
			check(t, resp)
		})
	}
}

// A streamed success on this computer still reaches the phone chunk by
// chunk, not all at the end.
func TestPhoneLocalStreamFlushesEachChunk(t *testing.T) {
	d := pool.NewFakeDiscovery()
	a := newRouterRig(t, d, "Mac mini", model("m:1b", 1))
	_, key := phoneOn(t, a.poolRig, "Phone")
	release := a.up.ReplySSE([]string{"data: {\"n\":1}\n\n", "data: {\"n\":2}\n\n", "data: [DONE]\n\n"})
	defer release()
	resp := phoneDo(t, context.Background(), a.poolRig, "POST", "/phone/v1/chat/completions",
		`{"model":"m:1b","stream":true}`, "Authorization", "Bearer "+key)
	br := bufio.NewReader(resp.Body)
	if line, _ := br.ReadString('\n'); !strings.Contains(line, `"n":1`) {
		t.Fatalf("first chunk %q", line)
	}
	br.ReadString('\n')
	release()
	if line, _ := br.ReadString('\n'); !strings.Contains(line, `"n":2`) {
		t.Fatalf("second chunk %q", line)
	}
}
