package server_test

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"aigate/internal/pool"
	"aigate/internal/presence"
	"aigate/internal/rules"
)

// Both owners are at their laptops (rules say not sharing). The model in use
// fits this computer and is installed here: its own app is answered here.
func TestOwnModelAnsweredWhenNobodyShares(t *testing.T) {
	combineTiming(t)
	d := pool.NewFakeDiscovery()
	var wa, wb *rules.Watcher
	a := newComb(t, d, "Laptop A", 32, true, ruled(&presence.Fake{R: away}, shareAll, &wa), model("small:8b", 8))
	b := newComb(t, d, "Laptop B", 32, true, ruled(&presence.Fake{R: away}, shareAll, &wb), model("small:8b", 8))
	mesh(t, a, b)
	pool.SetModelInUse(a.st, "small:8b", time.Now())
	setRules(t, a.rrig, wa, rules.Rules{Share: false, MaxMemoryPct: 75})
	setRules(t, b.rrig, wb, rules.Rules{Share: false, MaxMemoryPct: 75})
	time.Sleep(500 * time.Millisecond)
	refresh(t, a.rrig)
	resp := a.ask(t, context.Background(), `{"model":"default"}`)
	body := readBody(t, resp)
	if resp.StatusCode != 200 || a.up.Calls() != 1 {
		t.Fatalf("own model not answered here: %d %s calls=%d", resp.StatusCode, body, a.up.Calls())
	}
	// The Models tab says the same.
	rec, _ := a.req("GET", "/admin/pool/where?models=small:8b", "", "", admin)
	if !strings.Contains(rec.Body.String(), `"where":"here"`) {
		t.Fatalf("where %s", rec.Body.String())
	}
}

// The host's model server stops and a helper no longer answers, though its
// status looks fine. The host plans again at once and stays the host, with
// another helper, even though that helper now has more free memory and the
// model file too.
func TestHostStaysWhenHelperStopsAnswering(t *testing.T) {
	combineTiming(t)
	d := pool.NewFakeDiscovery()
	// Allowed 30, 36 and 30 GB; the model needs 39.6 GB: any two. a and c
	// hold the file; c starts with less free memory, so a hosts, and b, with
	// the most free, helps.
	a := newComb(t, d, "Mac Studio", 40, true, nil, model("big:30b", 30), model("mid:2b", 2))
	b := newComb(t, d, "Office PC", 48, true, nil)
	c := newComb(t, d, "Back room", 40, true, nil, model("big:30b", 30), model("mid:2b", 2))
	c.ps.load("mid:2b")
	mesh(t, a, b, c)
	pool.SetModelInUse(a.st, "big:30b", time.Now())
	hostReady(t, a, "big:30b", b, c)
	if h := a.node.Status(context.Background()).Hosting; !slices.Equal(h.Workers, []string{idOf(b)}) {
		t.Fatalf("helpers %v, want b", h.Workers)
	}

	// Now c has more free memory than a.
	c.ps.load()
	a.ps.load("mid:2b")
	eventually(t, "a and c see the change", func() bool {
		ca, ac := false, false
		for _, m := range a.node.Live() {
			ca = ca || (m.Member.ID == idOf(c) && m.Status.FreeGB == 30)
		}
		for _, m := range c.node.Live() {
			ac = ac || (m.Member.ID == idOf(a) && m.Status.FreeGB < 30)
		}
		return ca && ac
	})

	b.run.StopWorker()
	a.run.StopServer()
	cHosted := false
	eventually(t, "a hosts again with c", func() bool {
		cHosted = cHosted || c.node.Status(context.Background()).Hosting != nil
		h := a.node.Status(context.Background()).Hosting
		return h != nil && h.State == "ready" && slices.Equal(h.Workers, []string{idOf(c)})
	})
	if cHosted {
		t.Fatal("the host moved to c")
	}
}

// The model server stops after it was ready, its helpers all fine: it is
// started again after a wait, and only after three such stops is the model
// left alone for this run.
func TestCrashAfterReadyRetries(t *testing.T) {
	combineTiming(t)
	d := pool.NewFakeDiscovery()
	host := newComb(t, d, "Mac Studio", 32, true, nil, model("big:25b", 25), model("small:1b", 1))
	worker := newComb(t, d, "Office PC", 24, true, nil)
	mesh(t, host, worker)
	pool.SetModelInUse(host.st, "big:25b", time.Now())
	hostReady(t, host, "big:25b", worker)
	for i := 2; i <= 3; i++ {
		host.run.StopServer()
		eventually(t, "the model server runs again", func() bool {
			_, _, _, s, on := host.run.state()
			h := host.node.Status(context.Background()).Hosting
			return on && len(s) == i && h != nil && h.State == "ready"
		})
	}
	host.run.StopServer()
	eventually(t, "the host gives up", func() bool { return host.node.Status(context.Background()).Hosting == nil })
	time.Sleep(time.Second)
	if _, _, _, s, _ := host.run.state(); len(s) != 3 {
		t.Fatalf("started %d times, want 3", len(s))
	}
	readBody(t, host.ask(t, context.Background(), `{"model":"default"}`))
	if !strings.Contains(string(host.up.Last().Body), `"model":"small:1b"`) {
		t.Fatalf("sent %s", host.up.Last().Body)
	}
}

// A phone asking a computer that helps sees the model the computers run
// together.
func TestPhoneSeesCombinedModel(t *testing.T) {
	combineTiming(t)
	d := pool.NewFakeDiscovery()
	host := newComb(t, d, "Mac Studio", 40, true, nil, model("big:30b", 30), model("small:1b", 1))
	worker := newComb(t, d, "Office PC", 32, true, nil, model("small:1b", 1))
	mesh(t, host, worker)
	pool.SetModelInUse(host.st, "big:30b", time.Now())
	hostReady(t, host, "big:30b", worker)
	_, key := phoneOn(t, worker.poolRig, "Phone")
	resp := phoneDo(t, context.Background(), worker.poolRig, "GET", "/phone/v1/models", "", "Authorization", "Bearer "+key)
	var list struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	json.NewDecoder(resp.Body).Decode(&list)
	if len(list.Data) == 0 || list.Data[0].ID != "big:30b" {
		t.Fatalf("models %+v", list.Data)
	}
}

// The model comes to fit one computer during an answer: the answer
// finishes, then the host stops.
func TestFitsOneComputerDrains(t *testing.T) {
	combineTiming(t)
	d := pool.NewFakeDiscovery()
	host := newComb(t, d, "Mac Studio", 32, true, nil, model("big:25b", 25))
	var ww *rules.Watcher
	worker := newComb(t, d, "Office PC", 40, true, ruled(&presence.Fake{R: away}, shareAll, &ww))
	mesh(t, host, worker)
	pool.SetModelInUse(host.st, "big:25b", time.Now())
	hostReady(t, host, "big:25b", worker)

	release := host.run.llama.ReplySSE([]string{"data: {\"n\":1}\n\n", "data: {\"n\":2}\n\n"})
	resp := host.ask(t, context.Background(), `{"model":"default","stream":true}`)
	br := bufio.NewReader(resp.Body)
	first := ""
	for i := 0; i < 2; i++ {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		first += line
	}
	// The helper's owner lets it use 90%: 36 GB, and the model fits it.
	setRules(t, worker.rrig, ww, rules.Rules{Share: true, NotOnBattery: true, MaxMemoryPct: 90})
	eventually(t, "the host drains", func() bool {
		h := host.node.Status(context.Background()).Hosting
		return h != nil && h.Draining
	})
	time.Sleep(300 * time.Millisecond)
	if host.node.Status(context.Background()).Hosting == nil {
		t.Fatal("stopped during the answer")
	}
	release()
	rest, _ := io.ReadAll(br)
	if got := first + string(rest); got != "data: {\"n\":1}\n\ndata: {\"n\":2}\n\n" {
		t.Fatalf("stream %q", got)
	}
	eventually(t, "the host stops", func() bool { return host.node.Status(context.Background()).Hosting == nil })
}

// Names without a tag are the same model as with ":latest", wherever they
// come in: the app's question and Ollama's lists.
func TestUntaggedNamesAreOneModel(t *testing.T) {
	d := pool.NewFakeDiscovery()
	a := newRouterRig(t, d, "Mac mini")
	b := newRouterRig(t, d, "Office PC", model("m", 1))
	c := newRouterRig(t, d, "Back room", model("n:latest", 1))
	b.ps.load("m")
	st := b.node.Status(context.Background())
	if len(st.Models) != 1 || st.Models[0].Name != "m:latest" || len(st.Loaded) != 1 || st.Loaded[0] != "m:latest" {
		t.Fatalf("status models %+v loaded %v", st.Models, st.Loaded)
	}
	pairVia(t, a.poolRig, b.poolRig)
	pairVia(t, a.poolRig, c.poolRig)
	refresh(t, a)
	for _, q := range []struct {
		asked string
		by    *rrig
	}{{"m", b}, {"n", c}, {"n:latest", c}} {
		q.by.up.ReplyJSON(200, []byte(`{"from":"member"}`))
		calls := q.by.up.Calls()
		if body := readBody(t, a.ask(t, context.Background(), `{"model":"`+q.asked+`"}`)); body != `{"from":"member"}` || a.up.Calls() != 0 || q.by.up.Calls() != calls+1 {
			t.Fatalf("%s: %q, a answered %d", q.asked, body, a.up.Calls())
		}
	}
	// The app's own name is what the member is sent.
	if got := string(c.up.Last().Body); !strings.Contains(got, `"model":"n:latest"`) {
		t.Fatalf("body %s", got)
	}
}

// An older build stored the model in use without its tag: it is read in
// full, and the phone sees it first.
func TestModelInUseReadInFull(t *testing.T) {
	d := pool.NewFakeDiscovery()
	a := newRouterRig(t, d, "Mac mini", model("a:1b", 1))
	b := newRouterRig(t, d, "Office PC", model("b", 1))
	pairVia(t, a.poolRig, b.poolRig)
	if err := a.st.SetPoolSetting(pool.ModelInUseKey, "b", time.Now()); err != nil {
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
	if strings.Join(ids, ",") != "b:latest,a:1b" {
		t.Fatalf("models %v", ids)
	}
}

// The Models tab finds a model installed without its tag under either name.
func TestWhereUntaggedName(t *testing.T) {
	combineTiming(t)
	d := pool.NewFakeDiscovery()
	laptop := newComb(t, d, "Laptop", 16, false, nil, model("small", 1))
	rec, _ := laptop.req("GET", "/admin/pool/where?models=small,small:latest", "", "", admin)
	var got []struct {
		Name  string `json:"name"`
		Where string `json:"where"`
	}
	json.Unmarshal(rec.Body.Bytes(), &got)
	if len(got) != 2 || got[0].Name != "small" || got[0].Where != "here" || got[1].Name != "small:latest" || got[1].Where != "here" {
		t.Fatalf("where %+v", got)
	}
}
