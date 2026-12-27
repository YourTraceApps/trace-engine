package server_test

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"aigate/internal/jobs"
	"aigate/internal/pool"
	"aigate/internal/server"
)

var probe = sync.OnceValues(func() (string, error) {
	dir, err := os.MkdirTemp("", "probe")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	out := filepath.Join(dir, "p.wasm")
	cmd := exec.Command("go", "build", "-o", out, "../jobs/testdata/probe")
	cmd.Env = append(os.Environ(), "GOOS=wasip1", "GOARCH=wasm", "CGO_ENABLED=0", "GOFLAGS=")
	if b, err := cmd.CombinedOutput(); err != nil {
		return "", errors.New(string(b))
	}
	b, err := os.ReadFile(out)
	return string(b), err
})

func newJobRig(t *testing.T, d *pool.FakeDiscovery, name string) *poolRig {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	dir := t.TempDir()
	r := newPoolRig(t, d, name, func(c *server.Config) { c.StateDir, c.Background, c.MemoryGB = dir, ctx, 16 })
	t.Cleanup(func() { cancel(); time.Sleep(50 * time.Millisecond) })
	return r
}

type job struct {
	t    *testing.T
	r    *poolRig
	base string
	hdr  map[string]string
	id   string
}

func (j *job) call(method, path, body string, want int) map[string]any {
	j.t.Helper()
	rec, v := j.r.req(method, j.base+path, "", body, j.hdr)
	if rec.Code != want {
		j.t.Fatalf("%s %s: %d, want %d: %s", method, path, rec.Code, want, rec.Body.String())
	}
	return v
}

func (j *job) start(pieces int, args string) {
	j.t.Helper()
	p, err := probe()
	if err != nil {
		j.t.Fatal(err)
	}
	prog := j.call("POST", "/v1/jobs/programs", p, 200)["id"].(string)
	j.id = j.call("POST", "/v1/jobs", `{"name":"upper","program":"`+prog+`","args":["`+args+`"]}`, 200)["id"].(string)
	for i := range pieces {
		j.call("POST", "/v1/jobs/"+j.id+"/pieces?name="+fmt.Sprint(i)+".txt", fmt.Sprint("piece ", i), 200)
	}
	j.call("POST", "/v1/jobs/"+j.id+"/close", "", 200)
}

func (j *job) wait() jobs.View {
	j.t.Helper()
	var v jobs.View
	for end := time.Now().Add(90 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		rec, _ := j.r.req("GET", j.base+"/v1/jobs/"+j.id, "", "", j.hdr)
		if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
			j.t.Fatal(err)
		}
		if v.EndedAt != nil {
			return v
		}
	}
	j.t.Fatalf("job did not end: %+v", v)
	return v
}

func beat(rigs ...*poolRig) {
	for _, r := range rigs {
		r.node.BeatForTest(context.Background())
	}
}

// One job given to one computer runs on both, and its results come back.
func TestJobRunsAcrossPool(t *testing.T) {
	d := pool.NewFakeDiscovery()
	a, b := newJobRig(t, d, "Mac mini"), newJobRig(t, d, "Back office PC")
	pairVia(t, a, b)
	b.do(t, "PUT", "/admin/pool/jobs", `{"on":true}`, 200)
	beat(a, b)

	j := &job{t: t, r: a, base: "/admin", hdr: admin}
	j.start(24, "upper")
	v := j.wait()
	if v.State != jobs.StateDone || v.Done != 24 {
		t.Fatalf("%+v", v)
	}
	if strings.Join(v.Computers, ",") != "Back office PC,Mac mini" {
		t.Fatalf("ran on %v", v.Computers)
	}
	for i := range 24 {
		rec, _ := a.req("GET", fmt.Sprintf("/admin/v1/jobs/%s/pieces/%d/files", j.id, i), "", "", admin)
		tr := tar.NewReader(bytes.NewReader(rec.Body.Bytes()))
		h, err := tr.Next()
		if err != nil || h.Name != fmt.Sprintf("sub/%d.txt", i) {
			t.Fatalf("piece %d: %v %v", i, h, err)
		}
		if got, _ := io.ReadAll(tr); string(got) != fmt.Sprint("PIECE ", i) {
			t.Fatalf("piece %d: %q", i, got)
		}
	}
}

// Connecting turns jobs on, and the owner can turn them off: then nothing
// goes there.
func TestJobsTurnedOff(t *testing.T) {
	d := pool.NewFakeDiscovery()
	a, b := newJobRig(t, d, "Mac mini"), newJobRig(t, d, "Back office PC")
	pairVia(t, a, b)
	if b.do(t, "GET", "/admin/pool/jobs", "", 200)["on"] != true {
		t.Fatal("off after connecting")
	}
	b.do(t, "PUT", "/admin/pool/jobs", `{"on":false}`, 200)
	a.do(t, "PUT", "/admin/pool/jobs", `{"on":false}`, 200)
	beat(a, b)
	j := &job{t: t, r: a, base: "/admin", hdr: admin}
	j.start(6, "upper")
	if v := j.wait(); v.State != jobs.StateDone || strings.Join(v.Computers, ",") != "Mac mini" {
		t.Fatalf("%+v", v)
	}
	// A member that asks anyway is refused.
	resp, err := a.node.SendJob(context.Background(), memberOf(t, a.st), []byte("x"))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 503 {
		t.Fatalf("asked anyway: %d", resp.StatusCode)
	}
}

// Turning jobs off stops a member's piece within moments, and the piece
// moves elsewhere.
func TestJobStopsWhenOwnerTurnsItOff(t *testing.T) {
	d := pool.NewFakeDiscovery()
	a, b := newJobRig(t, d, "Mac mini"), newJobRig(t, d, "Back office PC")
	pairVia(t, a, b)
	b.do(t, "PUT", "/admin/pool/jobs", `{"on":true}`, 200)
	p, err := probe()
	if err != nil {
		t.Fatal(err)
	}
	var body bytes.Buffer
	if err := jobs.WriteTask(&body, jobs.Task{Hash: jobs.Hash([]byte(p)), Program: []byte(p), Args: []string{"spin"}}); err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(time.Second, func() { b.req("PUT", "/admin/pool/jobs", "", `{"on":false}`, admin) })
	began := time.Now()
	resp, err := a.node.SendJob(context.Background(), memberOf(t, a.st), body.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if took := time.Since(began); resp.StatusCode != 503 || took < time.Second || took > 15*time.Second {
		t.Fatalf("status %d after %s", resp.StatusCode, took)
	}
}

// An app runs jobs only once its owner allows it, sees only its own, is not
// told which computers did the work, and loses them with its access.
func TestAppJobs(t *testing.T) {
	r := newJobRig(t, pool.NewFakeDiscovery(), "Mac mini")
	key, g, err := r.st.CreateGrant("Ledger")
	if err != nil {
		t.Fatal(err)
	}
	key2, g2, err := r.st.CreateGrant("Other")
	if err != nil {
		t.Fatal(err)
	}
	app := &job{t: t, r: r, hdr: map[string]string{"Authorization": "Bearer " + key}}
	other := &job{t: t, r: r, hdr: map[string]string{"Authorization": "Bearer " + key2}}
	app.call("GET", "/v1/jobs", "", 403)
	r.do(t, "POST", "/admin/apps/"+g.ID+"/jobs", `{"allowed":true}`, 200)
	r.do(t, "POST", "/admin/apps/"+g2.ID+"/jobs", `{"allowed":true}`, 200)

	app.start(2, "upper")
	if v := app.wait(); v.State != jobs.StateDone || len(v.Computers) != 0 {
		t.Fatalf("%+v", v)
	}
	other.call("GET", "/v1/jobs/"+app.id, "", 404)
	other.call("DELETE", "/v1/jobs/"+app.id, "", 404)
	other.call("GET", "/v1/jobs/"+app.id+"/pieces/0", "", 404)

	app.start(1, "spin")
	r.do(t, "POST", "/admin/apps/"+g.ID+"/revoke", "", 200)
	own := &job{t: t, r: r, base: "/admin", hdr: admin, id: app.id}
	if v := own.wait(); v.State != jobs.StateStopped {
		t.Fatalf("%+v", v)
	}
	app.call("GET", "/v1/jobs", "", 401)
}

func TestJobsNeedKeyOrSecret(t *testing.T) {
	r := newJobRig(t, pool.NewFakeDiscovery(), "Mac mini")
	for _, p := range []string{"/v1/jobs", "/admin/v1/jobs"} {
		if rec, _ := r.req("GET", p, "", "", nil); rec.Code != 401 {
			t.Fatalf("%s: %d", p, rec.Code)
		}
	}
}
