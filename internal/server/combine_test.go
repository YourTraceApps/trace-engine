package server_test

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"aigate/internal/llamacpp"
	"aigate/internal/models"
	"aigate/internal/ollama"
	"aigate/internal/pool"
	"aigate/internal/presence"
	"aigate/internal/rules"
	"aigate/internal/server"
	"aigate/internal/store"
	"aigate/internal/testupstream"
)

// fakeRunner stands in for llama.cpp: the worker is a loopback listener
// that holds whatever connects, and the model server is a testupstream.
type fakeRunner struct {
	llama        *testupstream.Upstream
	neverHealthy bool

	mu           sync.Mutex
	workerPort   int
	workerLn     net.Listener
	workerConns  []net.Conn
	workerStarts int
	workerStops  int
	servers      []llamacpp.ServerOpts
	serverOn     bool
}

const fakeKey = "k-0123456789abcdef"

func newFakeRunner(t *testing.T) *fakeRunner {
	return &fakeRunner{llama: testupstream.New(t)}
}

func (f *fakeRunner) StartWorker(port int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.workerLn != nil {
		return nil
	}
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return err
	}
	f.workerPort, f.workerLn = port, ln
	f.workerStarts++
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			f.mu.Lock()
			f.workerConns = append(f.workerConns, c)
			f.mu.Unlock()
			go io.Copy(io.Discard, c)
		}
	}()
	return nil
}

func (f *fakeRunner) StopWorker() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.workerLn == nil {
		return
	}
	f.workerLn.Close()
	for _, c := range f.workerConns {
		c.Close()
	}
	f.workerLn, f.workerConns = nil, nil
	f.workerStops++
}

func (f *fakeRunner) StartServer(o llamacpp.ServerOpts) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.servers = append(f.servers, o)
	f.serverOn = true
	return f.llama.Port(), nil
}

func (f *fakeRunner) StopServer() {
	f.mu.Lock()
	on := f.serverOn
	f.serverOn = false
	f.mu.Unlock()
	if on {
		f.llama.Drop() // answers in progress break, as when the real one stops
	}
}

func (f *fakeRunner) Healthy() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.serverOn && !f.neverHealthy
}

func (f *fakeRunner) Exited() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return !f.serverOn
}

func (f *fakeRunner) Key() string { return fakeKey }

func (f *fakeRunner) state() (workerOn bool, workerStarts, workerStops int, servers []llamacpp.ServerOpts, serverOn bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.workerLn != nil, f.workerStarts, f.workerStops, append([]llamacpp.ServerOpts(nil), f.servers...), f.serverOn
}

// comb is a computer that can run a model together with others.
type comb struct {
	*rrig
	run *fakeRunner
}

// combineTiming makes combining quick for a test: heartbeats every 100 ms,
// the combiner looking every 50 ms.
func combineTiming(t *testing.T) {
	old := pool.HeartbeatEvery
	pool.HeartbeatEvery = 100 * time.Millisecond
	t.Cleanup(func() { pool.HeartbeatEvery = old })
	server.SetCombineTiming(t, 50*time.Millisecond, 10*time.Second)
}

// newComb is a rig of memGB that can combine, with a fake runner. More
// Config changes may follow in with.
func newComb(t *testing.T, d *pool.FakeDiscovery, name string, memGB int, gpu bool, with func(*server.Config), have ...ollama.Model) *comb {
	t.Helper()
	run := newFakeRunner(t)
	ctx, cancel := context.WithCancel(context.Background())
	r := newRouterRigWith(t, d, name, func(c *server.Config) {
		c.System = func() models.System { return models.System{MemoryGB: memGB} }
		c.CanCombine = func() bool { return true }
		c.Background = ctx
		c.Combine = &server.CombineOptions{
			Runner:    run,
			ModelFile: func(string) (string, error) { return "/models/blobs/sha256-abc", nil },
			HasGPU:    func() bool { return gpu },
		}
		if with != nil {
			with(c)
		}
	}, have...)
	t.Cleanup(cancel)
	return &comb{rrig: r, run: run}
}

// mesh pairs the first rig with each other one and waits until every rig
// hears from every other.
func mesh(t *testing.T, rigs ...*comb) {
	t.Helper()
	for _, r := range rigs[1:] {
		pairVia(t, rigs[0].poolRig, r.poolRig)
	}
	for _, r := range rigs {
		r.node.StartHeartbeats(context.Background())
	}
	eventually(t, "every computer hears from every other", func() bool {
		for _, r := range rigs {
			live := r.node.Live()
			if len(live) != len(rigs)-1 {
				return false
			}
			for _, m := range live {
				if m.Away {
					return false
				}
			}
		}
		return true
	})
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("never: %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func idOf(r *comb) string { id, _ := r.node.Self(); return id }

// hostReady waits until r runs the combined model and every member hears
// that it is ready.
func hostReady(t *testing.T, host *comb, model string, others ...*comb) {
	t.Helper()
	eventually(t, "the host is ready", func() bool {
		h := host.node.Status(context.Background()).Hosting
		if h == nil || h.Model != model || h.State != "ready" {
			return false
		}
		for _, o := range others {
			seen := false
			for _, m := range o.node.Live() {
				if m.Member.ID == idOf(host) && m.Status.Hosting != nil && m.Status.Hosting.State == "ready" && !m.Status.Hosting.Draining {
					seen = true
				}
			}
			if !seen {
				return false
			}
		}
		return true
	})
}

func lastAnswerBy(t *testing.T, r *comb) any {
	t.Helper()
	la, _ := r.do(t, "GET", "/admin/pool", "", 200)["last_answer"].(map[string]any)
	if la == nil {
		return nil
	}
	return la["by"]
}

func fallbackOf(t *testing.T, r *comb) map[string]any {
	t.Helper()
	fb, _ := r.do(t, "GET", "/admin/pool", "", 200)["fallback"].(map[string]any)
	return fb
}

// A question asked on a computer that helps is answered by the host's model
// server, with the key, and the Computers tab says the computers answered
// together.
func TestCombinedRequestGoesToHost(t *testing.T) {
	combineTiming(t)
	d := pool.NewFakeDiscovery()
	// 24 GB allowed each; the model needs 39.6 GB: two computers.
	host := newComb(t, d, "Mac Studio", 40, true, nil, model("big:30b", 30), model("small:1b", 1))
	worker := newComb(t, d, "Office PC", 32, true, nil, model("small:1b", 1))
	asker := newComb(t, d, "Laptop", 8, true, func(c *server.Config) { c.CanCombine = func() bool { return false } }, model("small:1b", 1))
	mesh(t, host, worker, asker)
	if err := pool.SetModelInUse(host.st, "big:30b", time.Now()); err != nil {
		t.Fatal(err)
	}
	hostReady(t, host, "big:30b", worker, asker)

	// Together it has the usual room, and the list says so.
	req, _ := http.NewRequest("GET", host.app.URL+"/v1/models", nil)
	req.Host = "127.0.0.1:47631"
	req.Header.Set("Authorization", "Bearer "+host.key)
	list, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { list.Body.Close() })
	if b := readBody(t, list); !strings.Contains(b, `"default":true,"context_length":16384`) {
		t.Fatalf("room while together: %s", b)
	}

	_, _, _, servers, _ := host.run.state()
	if len(servers) != 1 || len(servers[0].RPC) != 1 || !strings.HasPrefix(servers[0].RPC[0], "127.0.0.1:") ||
		len(servers[0].Split) != 2 || servers[0].NoLocalDevice || servers[0].Model != "/models/blobs/sha256-abc" {
		t.Fatalf("server %+v", servers)
	}

	host.run.llama.ReplySSE([]string{"data: {\"from\":\"together\"}\n\ndata: [DONE]\n\n"})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	resp := worker.ask(t, ctx, `{"model":"default","stream":true}`)
	if body := readBody(t, resp); resp.StatusCode != 200 || !strings.Contains(body, `"from":"together"`) {
		t.Fatalf("%d %q", resp.StatusCode, body)
	}
	if got := host.run.llama.Last().Header.Get("Authorization"); got != "Bearer "+fakeKey {
		t.Fatalf("key sent %q", got)
	}
	if host.up.Calls()+worker.up.Calls()+asker.up.Calls() != 0 {
		t.Fatal("asked an ordinary model server")
	}
	if by := lastAnswerBy(t, worker); by != "Your computers together" {
		t.Fatalf("last answer by %v", by)
	}

	// The third computer, asking with the model's own name, goes there too.
	host.run.llama.ReplyJSON(200, []byte(`{"from":"together"}`))
	if body := readBody(t, asker.ask(t, ctx, `{"model":"big:30b"}`)); body != `{"from":"together"}` {
		t.Fatalf("asker %q", body)
	}
	// And so does the host's own app.
	if body := readBody(t, host.ask(t, ctx, `{"model":"default"}`)); body != `{"from":"together"}` {
		t.Fatalf("host %q", body)
	}
	if by := lastAnswerBy(t, host); by != "Your computers together" {
		t.Fatalf("host last answer by %v", by)
	}
	if host.run.llama.Calls() != 3 {
		t.Fatalf("model server calls %d", host.run.llama.Calls())
	}
}

// Only the computer the host names starts helping, and it stops when no
// host names it any more.
func TestWorkerStartsOnlyWhenNamed(t *testing.T) {
	combineTiming(t)
	d := pool.NewFakeDiscovery()
	host := newComb(t, d, "Mac Studio", 40, true, nil, model("big:30b", 30), model("small:1b", 1))
	worker := newComb(t, d, "Office PC", 32, true, nil, model("small:1b", 1))
	spare := newComb(t, d, "Back room", 24, true, nil, model("small:1b", 1))
	mesh(t, host, worker, spare)

	// Nothing to combine yet: nobody helps.
	time.Sleep(300 * time.Millisecond)
	for _, r := range []*comb{host, worker, spare} {
		if on, starts, _, servers, _ := r.run.state(); on || starts != 0 || len(servers) != 0 {
			t.Fatalf("%s started something", r.app.URL)
		}
	}

	if err := pool.SetModelInUse(host.st, "big:30b", time.Now()); err != nil {
		t.Fatal(err)
	}
	hostReady(t, host, "big:30b", worker, spare)
	if h := host.node.Status(context.Background()).Hosting; len(h.Workers) != 1 || h.Workers[0] != idOf(worker) {
		t.Fatalf("workers %v", h.Workers)
	}
	if on, starts, _, _, _ := worker.run.state(); !on || starts != 1 {
		t.Fatal("the named computer is not helping")
	}
	if on, starts, _, _, _ := spare.run.state(); on || starts != 0 {
		t.Fatal("a computer nobody named started helping")
	}
	if on, starts, _, _, _ := host.run.state(); on || starts != 0 {
		t.Fatal("the host (with a graphics card) runs a helper of its own")
	}

	// A model that fits one computer: the host stops, and so does the helper.
	if err := pool.SetModelInUse(host.st, "small:1b", time.Now()); err != nil {
		t.Fatal(err)
	}
	eventually(t, "everything stops", func() bool {
		_, _, _, _, serverOn := host.run.state()
		workerOn, _, stops, _, _ := worker.run.state()
		return !serverOn && !workerOn && stops == 1 && host.node.Status(context.Background()).Hosting == nil
	})
}

// A computer with no graphics card hosts through a helper of its own on
// loopback, so its share of the model is used.
func TestGPULessHostRunsLocalWorker(t *testing.T) {
	combineTiming(t)
	d := pool.NewFakeDiscovery()
	host := newComb(t, d, "Linux box", 40, false, nil, model("big:30b", 30))
	worker := newComb(t, d, "Office PC", 32, true, nil)
	mesh(t, host, worker)
	if err := pool.SetModelInUse(host.st, "big:30b", time.Now()); err != nil {
		t.Fatal(err)
	}
	hostReady(t, host, "big:30b", worker)
	on, _, _, servers, _ := host.run.state()
	host.run.mu.Lock()
	port := host.run.workerPort
	host.run.mu.Unlock()
	if !on || len(servers) != 1 {
		t.Fatalf("local helper on %v, servers %+v", on, servers)
	}
	o := servers[0]
	if !o.NoLocalDevice || len(o.RPC) != 2 || o.RPC[0] != "127.0.0.1:"+strconv.Itoa(port) || len(o.Split) != 2 {
		t.Fatalf("server %+v", o)
	}
	// The host's share is the larger: it has more memory.
	if o.Split[0] <= o.Split[1] {
		t.Fatalf("split %v", o.Split)
	}
	if _, err := llamacpp.ServerArgs(o); err != nil {
		t.Fatal(err)
	}
}

// The helper leaves part way through an answer: the stream ends with the
// error chunk naming it, then [DONE]; with nobody left to help, answers
// fall back.
func TestWorkerLeavesMidAnswer(t *testing.T) {
	combineTiming(t)
	d := pool.NewFakeDiscovery()
	host := newComb(t, d, "Mac Studio", 40, true, nil, model("big:30b", 30), model("small:1b", 1))
	worker := newComb(t, d, "Office PC", 32, true, nil)
	asker := newComb(t, d, "Laptop", 8, true, func(c *server.Config) { c.CanCombine = func() bool { return false } })
	mesh(t, host, worker, asker)
	if err := pool.SetModelInUse(host.st, "big:30b", time.Now()); err != nil {
		t.Fatal(err)
	}
	hostReady(t, host, "big:30b", worker, asker)

	release := host.run.llama.ReplySSE([]string{"data: {\"n\":1}\n\n", "data: {\"n\":2}\n\n", "data: {\"n\":3}\n\n"})
	resp := asker.ask(t, context.Background(), `{"model":"default","stream":true}`)
	br := bufio.NewReader(resp.Body)
	got := ""
	readChunk := func() {
		for i := 0; i < 2; i++ {
			line, err := br.ReadString('\n')
			if err != nil {
				t.Fatalf("read: %v (so far %q)", err, got)
			}
			got += line
		}
	}
	readChunk()
	release()
	readChunk()

	// The helper goes: taken out of the pool.
	if err := host.node.Remove(idOf(worker)); err != nil {
		t.Fatal(err)
	}
	rest, _ := io.ReadAll(br)
	got += string(rest)
	want := "data: {\"n\":1}\n\ndata: {\"n\":2}\n\n" +
		"data: {\"error\":{\"message\":\"Office PC stopped helping with this answer. Ask again.\"}}\n\ndata: [DONE]\n\n"
	if got != want {
		t.Fatalf("stream\n%q\nwant\n%q", got, want)
	}

	// The host alone cannot hold the model: it stops, and answers fall back.
	eventually(t, "the host stops", func() bool { return host.node.Status(context.Background()).Hosting == nil })
	refresh(t, asker.rrig)
	if body := readBody(t, host.ask(t, context.Background(), `{"model":"default"}`)); !strings.Contains(string(host.up.Last().Body), `"model":"small:1b"`) {
		t.Fatalf("fallback answer %q, sent %s", body, host.up.Last().Body)
	}
	fb := fallbackOf(t, host)
	if fb["asked"] != "big:30b" || fb["using"] != "small:1b" || fb["why"] != "combine" {
		t.Fatalf("fallback %v", fb)
	}
}

// A helper's model server breaks without its status saying so yet: the
// host finds which helper stopped answering and names it.
func TestBrokenAnswerNamesUnreachableWorker(t *testing.T) {
	combineTiming(t)
	d := pool.NewFakeDiscovery()
	host := newComb(t, d, "Mac Studio", 40, true, nil, model("big:30b", 30))
	worker := newComb(t, d, "Office PC", 32, true, nil)
	mesh(t, host, worker)
	pool.SetModelInUse(host.st, "big:30b", time.Now())
	hostReady(t, host, "big:30b", worker)

	host.run.llama.ReplySSE([]string{"data: {\"n\":1}\n\n", "data: {\"n\":2}\n\n"})
	host.run.llama.DropMidStream(1)
	worker.run.StopWorker() // its helper is gone; its status still looks fine
	body := readBody(t, host.ask(t, context.Background(), `{"model":"default","stream":true}`))
	want := "data: {\"n\":1}\n\n" +
		"data: {\"error\":{\"message\":\"Office PC stopped helping with this answer. Ask again.\"}}\n\ndata: [DONE]\n\n"
	if body != want {
		t.Fatalf("stream\n%q\nwant\n%q", body, want)
	}
}

// Three computers; one leaves and the model still fits the other two, so
// the server restarts with two parts. Then a second leaves: fallback.
func TestReplanOrFallBack(t *testing.T) {
	combineTiming(t)
	d := pool.NewFakeDiscovery()
	// Allowed 24, 18 and 24 GB; the third has a 10 GB model loaded, so it
	// has the least free memory. The model needs 47.4 GB: all three, and
	// after the second leaves, the first and third still fit it.
	a := newComb(t, d, "Mac Studio", 32, true, nil, model("big:36b", 36), model("small:1b", 1))
	b := newComb(t, d, "Office PC", 24, true, nil)
	c := newComb(t, d, "Back room", 32, true, nil, model("loaded:10b", 10))
	c.ps.load("loaded:10b")
	// A laptop that stays, so a is still in a pool at the end.
	laptop := newComb(t, d, "Laptop", 8, true, func(c *server.Config) { c.CanCombine = func() bool { return false } })
	mesh(t, a, b, c, laptop)
	if err := pool.SetModelInUse(a.st, "big:36b", time.Now()); err != nil {
		t.Fatal(err)
	}
	hostReady(t, a, "big:36b", b, c, laptop)
	_, _, _, servers, _ := a.run.state()
	if len(servers) != 1 || len(servers[0].RPC) != 2 || len(servers[0].Split) != 3 {
		t.Fatalf("first load %+v", servers)
	}

	if err := a.node.Remove(idOf(b)); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the server restarts with two parts", func() bool {
		_, _, _, servers, on := a.run.state()
		h := a.node.Status(context.Background()).Hosting
		return on && len(servers) == 2 && h != nil && h.State == "ready" && len(h.Workers) == 1 && h.Workers[0] == idOf(c)
	})
	_, _, _, servers, _ = a.run.state()
	if len(servers[1].RPC) != 1 || len(servers[1].Split) != 2 {
		t.Fatalf("second load %+v", servers[1])
	}
	a.run.llama.ReplyJSON(200, []byte(`{"from":"together"}`))
	if body := readBody(t, a.ask(t, context.Background(), `{"model":"default"}`)); body != `{"from":"together"}` {
		t.Fatalf("answer after replanning %q", body)
	}

	if err := a.node.Remove(idOf(c)); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the host stops", func() bool { return a.node.Status(context.Background()).Hosting == nil })
	readBody(t, a.ask(t, context.Background(), `{"model":"default"}`))
	if !strings.Contains(string(a.up.Last().Body), `"model":"small:1b"`) {
		t.Fatalf("sent %s", a.up.Last().Body)
	}
	if fb := fallbackOf(t, a); fb["asked"] != "big:36b" || fb["using"] != "small:1b" || fb["why"] != "combine" {
		t.Fatalf("fallback %v", fb)
	}
}

// The model server never becomes healthy (a file only Ollama can read):
// answers fall back within the load timeout, and it is not tried again.
func TestHostLoadFailureFallsBack(t *testing.T) {
	combineTiming(t)
	server.SetCombineTiming(t, 50*time.Millisecond, 400*time.Millisecond)
	d := pool.NewFakeDiscovery()
	host := newComb(t, d, "Mac Studio", 32, true, nil, model("big:25b", 25), model("small:1b", 1))
	host.run.neverHealthy = true
	worker := newComb(t, d, "Office PC", 24, true, nil)
	mesh(t, host, worker)
	if err := pool.SetModelInUse(host.st, "big:25b", time.Now()); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the server starts", func() bool { _, _, _, s, _ := host.run.state(); return len(s) == 1 })
	start := time.Now()
	eventually(t, "the host gives up", func() bool {
		_, _, _, _, on := host.run.state()
		return !on && host.node.Status(context.Background()).Hosting == nil
	})
	if waited := time.Since(start); waited > 2*time.Second {
		t.Fatalf("gave up after %v", waited)
	}
	readBody(t, host.ask(t, context.Background(), `{"model":"default"}`))
	if !strings.Contains(string(host.up.Last().Body), `"model":"small:1b"`) {
		t.Fatalf("sent %s", host.up.Last().Body)
	}
	if fb := fallbackOf(t, host); fb["asked"] != "big:25b" || fb["why"] != "combine" {
		t.Fatalf("fallback %v", fb)
	}
	time.Sleep(time.Second)
	if _, _, _, s, _ := host.run.state(); len(s) != 1 {
		t.Fatalf("started again: %d starts", len(s))
	}
	if on, _, _, _, _ := worker.run.state(); on {
		t.Fatal("the helper is still running")
	}
}

// The helper's owner sits down during a slow answer: no new combined
// questions start, the answer in progress finishes, and the helper stops
// once the host is no longer busy; then the host replans.
func TestWorkerRuleOffDrainsThenReplans(t *testing.T) {
	combineTiming(t)
	d := pool.NewFakeDiscovery()
	host := newComb(t, d, "Mac Studio", 32, true, nil, model("big:25b", 25), model("small:1b", 1))
	var ww *rules.Watcher
	worker := newComb(t, d, "Office PC", 24, true, ruled(&presence.Fake{R: away}, shareAll, &ww))
	mesh(t, host, worker)
	if err := pool.SetModelInUse(host.st, "big:25b", time.Now()); err != nil {
		t.Fatal(err)
	}
	hostReady(t, host, "big:25b", worker)

	release := host.run.llama.ReplySSE([]string{"data: {\"n\":1}\n\n", "data: {\"n\":2}\n\n", "data: [DONE]\n\n"})
	resp := host.ask(t, context.Background(), `{"model":"default","stream":true}`)
	br := bufio.NewReader(resp.Body)
	if line, _ := br.ReadString('\n'); !strings.Contains(line, `"n":1`) {
		t.Fatalf("first chunk %q", line)
	}

	setRules(t, worker.rrig, ww, rules.Rules{Share: false, MaxMemoryPct: 75})
	eventually(t, "the host drains", func() bool {
		h := host.node.Status(context.Background()).Hosting
		return h != nil && h.Draining
	})
	// A new question does not go to the computers together.
	readBody(t, host.ask(t, context.Background(), `{"model":"default"}`))
	if !strings.Contains(string(host.up.Last().Body), `"model":"small:1b"`) || host.run.llama.Calls() != 1 {
		t.Fatalf("new question sent %s; model server calls %d", host.up.Last().Body, host.run.llama.Calls())
	}
	if fb := fallbackOf(t, host); fb["why"] != "combine" {
		t.Fatalf("fallback %v", fb)
	}
	// The helper keeps helping while the answer runs.
	time.Sleep(400 * time.Millisecond)
	if on, _, _, _, _ := worker.run.state(); !on {
		t.Fatal("the helper stopped while the answer was running")
	}

	release()
	release()
	rest, _ := io.ReadAll(br)
	if !strings.HasSuffix(string(rest), "data: {\"n\":2}\n\ndata: [DONE]\n\n") || strings.Contains(string(rest), "error") {
		t.Fatalf("rest of the answer %q", rest)
	}
	eventually(t, "the helper stops and the host replans", func() bool {
		on, _, stops, _, _ := worker.run.state()
		_, _, _, _, serverOn := host.run.state()
		return !on && stops == 1 && !serverOn && host.node.Status(context.Background()).Hosting == nil
	})
}

// A drain lasts at most WorkerGrace: then the helper stops even though the
// answer has not finished, and the answer ends naming it.
func TestDrainEndsAfterWorkerGrace(t *testing.T) {
	combineTiming(t)
	server.SetWorkerGrace(t, 500*time.Millisecond)
	d := pool.NewFakeDiscovery()
	host := newComb(t, d, "Mac Studio", 32, true, nil, model("big:25b", 25), model("small:1b", 1))
	var ww *rules.Watcher
	worker := newComb(t, d, "Office PC", 24, true, ruled(&presence.Fake{R: away}, shareAll, &ww))
	mesh(t, host, worker)
	pool.SetModelInUse(host.st, "big:25b", time.Now())
	hostReady(t, host, "big:25b", worker)

	host.run.llama.ReplySSE([]string{"data: {\"n\":1}\n\n", "data: [DONE]\n\n"})
	resp := host.ask(t, context.Background(), `{"model":"default","stream":true}`)
	setRules(t, worker.rrig, ww, rules.Rules{Share: false, MaxMemoryPct: 75})
	body := readBody(t, resp) // never released: ends when the grace runs out
	if !strings.HasSuffix(body, "data: {\"error\":{\"message\":\"Office PC stopped helping with this answer. Ask again.\"}}\n\ndata: [DONE]\n\n") {
		t.Fatalf("body %q", body)
	}
	eventually(t, "the helper stops", func() bool { on, _, _, _, _ := worker.run.state(); return !on })
}

// A member that fits the model alone answers as usual; nobody hosts.
func TestNoCombiningWhenOneFits(t *testing.T) {
	combineTiming(t)
	d := pool.NewFakeDiscovery()
	a := newComb(t, d, "Mac mini", 32, true, nil)
	b := newComb(t, d, "Mac Studio", 64, true, nil, model("big:30b", 30))
	mesh(t, a, b)
	if err := pool.SetModelInUse(a.st, "big:30b", time.Now()); err != nil {
		t.Fatal(err)
	}
	refresh(t, a.rrig)
	time.Sleep(300 * time.Millisecond)
	resp := a.ask(t, context.Background(), `{"model":"default"}`)
	if readBody(t, resp); resp.StatusCode != 200 || b.up.Calls() != 1 {
		t.Fatalf("%d, b calls %d", resp.StatusCode, b.up.Calls())
	}
	for _, r := range []*comb{a, b} {
		if on, starts, _, servers, _ := r.run.state(); on || starts != 0 || len(servers) != 0 {
			t.Fatal("something started")
		}
		if r.node.Status(context.Background()).Hosting != nil {
			t.Fatal("hosting")
		}
	}
	if by := lastAnswerBy(t, a); by != "Mac Studio" {
		t.Fatalf("last answer by %v", by)
	}
}

// The host downloads the model file even though the model does not fit in
// its memory alone: the memory is shared, the file is not. (The computer
// that has the file cannot run a model together here, so it is not the
// host; one that has the file would be.)
func TestHostFetchesModelThatDoesNotFitAlone(t *testing.T) {
	combineTiming(t)
	d := pool.NewFakeDiscovery()
	run := newFakeRunner(t)
	a, f := fetchRig(t, d, "Mac Studio", 500, func(c *server.Config) {
		c.System = func() models.System { return models.System{MemoryGB: 40} }
		c.CanCombine = func() bool { return true }
		c.Combine = &server.CombineOptions{Runner: run,
			ModelFile: func(string) (string, error) { return "/m", nil }, HasGPU: func() bool { return true }}
	})
	b := newComb(t, d, "Office PC", 32, true, func(c *server.Config) { c.CanCombine = func() bool { return false } }, model("big:30b", 30))
	c := newComb(t, d, "Back room", 32, true, nil)
	pairVia(t, a.poolRig, b.poolRig)
	pairVia(t, a.poolRig, c.poolRig)
	a.node.StartHeartbeats(context.Background())
	b.node.StartHeartbeats(context.Background())
	c.node.StartHeartbeats(context.Background())
	if err := pool.SetModelInUse(b.st, "big:30b", time.Now()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 10*time.Second, "the host pulls the model", func() bool { return slices.Contains(f.Pulls(), "big:30b") })
	if _, _, _, s, _ := run.state(); len(s) != 0 {
		t.Fatal("started before the file was there")
	}
}

// --- Edge cases ---

// The helper's owner sits down and gets up again during an answer: the
// drain is called off, and new questions go to the computers together
// again.
func TestDrainClearsWhenRuleBack(t *testing.T) {
	combineTiming(t)
	d := pool.NewFakeDiscovery()
	host := newComb(t, d, "Mac Studio", 32, true, nil, model("big:25b", 25), model("small:1b", 1))
	var ww *rules.Watcher
	worker := newComb(t, d, "Office PC", 24, true, ruled(&presence.Fake{R: away}, shareAll, &ww))
	mesh(t, host, worker)
	pool.SetModelInUse(host.st, "big:25b", time.Now())
	hostReady(t, host, "big:25b", worker)

	release := host.run.llama.ReplySSE([]string{"data: {\"n\":1}\n\n", "data: [DONE]\n\n"})
	resp := host.ask(t, context.Background(), `{"model":"default","stream":true}`)
	br := bufio.NewReader(resp.Body)
	br.ReadString('\n')
	setRules(t, worker.rrig, ww, rules.Rules{Share: false, MaxMemoryPct: 75})
	eventually(t, "the host drains", func() bool {
		h := host.node.Status(context.Background()).Hosting
		return h != nil && h.Draining
	})
	setRules(t, worker.rrig, ww, shareAll)
	eventually(t, "the drain is called off", func() bool {
		h := host.node.Status(context.Background()).Hosting
		return h != nil && !h.Draining && h.State == "ready"
	})
	release()
	if rest, _ := io.ReadAll(br); !strings.HasSuffix(string(rest), "data: [DONE]\n\n") || strings.Contains(string(rest), "error") {
		t.Fatalf("rest %q", rest)
	}
	host.run.llama.ReplyJSON(200, []byte(`{"from":"together"}`))
	if body := readBody(t, host.ask(t, context.Background(), `{"model":"default"}`)); body != `{"from":"together"}` {
		t.Fatalf("after the drain %q", body)
	}
	if on, _, stops, _, _ := worker.run.state(); !on || stops != 0 {
		t.Fatal("the helper stopped")
	}
}

// With heartbeats seconds apart, the helper's last word from the host may
// say it is idle when an answer has just started. The helper whose owner
// sits down at that moment keeps helping until it has heard from the host
// since.
func TestWorkerDrainWaitsForFreshHostStatus(t *testing.T) {
	combineTiming(t)
	pool.HeartbeatEvery = 3 * time.Second // the window, made explicit
	d := pool.NewFakeDiscovery()
	host := newComb(t, d, "Mac Studio", 32, true, nil, model("big:25b", 25))
	var ww *rules.Watcher
	worker := newComb(t, d, "Office PC", 24, true, ruled(&presence.Fake{R: away}, shareAll, &ww))
	mesh(t, host, worker)
	pool.SetModelInUse(host.st, "big:25b", time.Now())
	refresh(t, worker.rrig)
	hostReady(t, host, "big:25b", worker)

	release := host.run.llama.ReplySSE([]string{"data: {\"n\":1}\n\n", "data: [DONE]\n\n"})
	resp := host.ask(t, context.Background(), `{"model":"default","stream":true}`)
	br := bufio.NewReader(resp.Body)
	br.ReadString('\n')
	setRules(t, worker.rrig, ww, rules.Rules{Share: false, MaxMemoryPct: 75})
	time.Sleep(500 * time.Millisecond)
	if on, _, _, _, _ := worker.run.state(); !on {
		t.Fatal("the helper stopped while an answer it was part of had just started")
	}
	release()
	if rest, _ := io.ReadAll(br); strings.Contains(string(rest), "error") {
		t.Fatalf("rest %q", rest)
	}
}

// The model in use fits no computer, the host could not load it, and no
// smaller model is anywhere: the app is told to ask again, and the model is
// never loaded on one computer.
func TestNoFallbackAnswers503(t *testing.T) {
	combineTiming(t)
	server.SetCombineTiming(t, 50*time.Millisecond, 300*time.Millisecond)
	d := pool.NewFakeDiscovery()
	host := newComb(t, d, "Mac Studio", 32, true, nil, model("big:25b", 25))
	host.run.neverHealthy = true
	worker := newComb(t, d, "Office PC", 24, true, nil)
	mesh(t, host, worker)
	pool.SetModelInUse(host.st, "big:25b", time.Now())
	eventually(t, "the host gives up", func() bool {
		_, _, _, s, on := host.run.state()
		return len(s) == 1 && !on
	})
	resp := host.ask(t, context.Background(), `{"model":"default"}`)
	body := readBody(t, resp)
	if resp.StatusCode != 503 || !strings.Contains(body, "Your computers are getting ready. Ask again in a moment.") {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	if host.up.Calls()+worker.up.Calls() != 0 {
		t.Fatal("an ordinary model server was asked")
	}
}

// The host stops for a reason that is no helper's doing: the answer in
// progress says the plan changed.
func TestChangedPlansEndsAnswer(t *testing.T) {
	combineTiming(t)
	d := pool.NewFakeDiscovery()
	host := newComb(t, d, "Mac Studio", 32, true, nil, model("big:25b", 25), model("small:1b", 1))
	worker := newComb(t, d, "Office PC", 24, true, nil)
	mesh(t, host, worker)
	pool.SetModelInUse(host.st, "big:25b", time.Now())
	hostReady(t, host, "big:25b", worker)
	host.run.llama.ReplySSE([]string{"data: {\"n\":1}\n\n", "data: [DONE]\n\n"})
	resp := host.ask(t, context.Background(), `{"model":"default","stream":true}`)
	br := bufio.NewReader(resp.Body)
	br.ReadString('\n')
	pool.SetModelInUse(host.st, "small:1b", time.Now())
	host.node.Nudge()
	rest, _ := io.ReadAll(br)
	if !strings.HasSuffix(string(rest), "data: {\"error\":{\"message\":\"Your computers changed plans. Ask again.\"}}\n\ndata: [DONE]\n\n") {
		t.Fatalf("rest %q", rest)
	}
}

// A draining host turns away a forwarded combined question, so the asking
// computer goes elsewhere.
func TestDrainingHostRefusesForwarded(t *testing.T) {
	combineTiming(t)
	d := pool.NewFakeDiscovery()
	host := newComb(t, d, "Mac Studio", 32, true, nil, model("big:25b", 25))
	var ww *rules.Watcher
	worker := newComb(t, d, "Office PC", 24, true, ruled(&presence.Fake{R: away}, shareAll, &ww))
	mesh(t, host, worker)
	pool.SetModelInUse(host.st, "big:25b", time.Now())
	hostReady(t, host, "big:25b", worker)
	host.run.llama.ReplySSE([]string{"data: {\"n\":1}\n\n", "data: [DONE]\n\n"})
	resp := host.ask(t, context.Background(), `{"model":"default","stream":true}`)
	bufio.NewReader(resp.Body).ReadString('\n')
	setRules(t, worker.rrig, ww, rules.Rules{Share: false, MaxMemoryPct: 75})
	eventually(t, "the host drains", func() bool {
		h := host.node.Status(context.Background()).Hosting
		return h != nil && h.Draining
	})
	var mh store.Member
	ms, _ := worker.st.Members()
	for _, m := range ms {
		if m.ID == idOf(host) {
			mh = m
		}
	}
	rec := httptest.NewRecorder()
	if wrote, _ := worker.node.Forward(context.Background(), mh, []byte(`{"model":"big:25b"}`), rec); wrote {
		t.Fatalf("a draining host took a new question: %d %s", rec.Code, rec.Body)
	}
	if host.run.llama.Calls() != 1 {
		t.Fatalf("model server calls %d", host.run.llama.Calls())
	}
}

// The model server's own error bodies never reach the app.
func TestModelServerErrorsArePlain(t *testing.T) {
	combineTiming(t)
	d := pool.NewFakeDiscovery()
	host := newComb(t, d, "Mac Studio", 32, true, nil, model("big:25b", 25))
	worker := newComb(t, d, "Office PC", 24, true, nil)
	mesh(t, host, worker)
	pool.SetModelInUse(host.st, "big:25b", time.Now())
	hostReady(t, host, "big:25b", worker)
	host.run.llama.ReplyJSON(400, []byte(`{"error":{"message":"llama_decode failed: ggml rpc"}}`))
	resp := host.ask(t, context.Background(), `{"model":"default"}`)
	body := readBody(t, resp)
	if resp.StatusCode != 400 || strings.Contains(body, "llama") || strings.Contains(body, "ggml") ||
		!strings.Contains(body, "Your computers couldn't answer that. Ask again.") {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
}

// Helpers that do not answer are asked again less and less often.
func TestProbeBacksOff(t *testing.T) {
	if got := server.NextBackoff(0); got != 5*time.Second {
		t.Fatalf("first %v", got)
	}
	if got := server.NextBackoff(5 * time.Second); got != 10*time.Second {
		t.Fatalf("second %v", got)
	}
	if got := server.NextBackoff(90 * time.Second); got != 2*time.Minute {
		t.Fatalf("capped %v", got)
	}
}
