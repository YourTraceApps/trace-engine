package jobs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func init() { restFor, pumpEvery = 20*time.Millisecond, 10*time.Millisecond }

var me = Who{All: true}

func newKeeper(t *testing.T, ws func() []Worker) *Keeper {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	k, err := NewKeeper(ctx, filepath.Join(t.TempDir(), "jobs"), ws)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); k.tasks.Wait() })
	return k
}

func start(t *testing.T, k *Keeper, pieces int) string {
	t.Helper()
	id, err := k.Create(Spec{Name: "test", Program: []byte("p")})
	if err != nil {
		t.Fatal(err)
	}
	for i := range pieces {
		if _, err := k.Add(id, me, fmt.Sprintf("%d.txt", i), []byte(fmt.Sprint("in", i))); err != nil {
			t.Fatal(err)
		}
	}
	if err := k.Close(id, me); err != nil {
		t.Fatal(err)
	}
	return id
}

func wait(t *testing.T, k *Keeper, id string) View {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		v, err := k.Get(id, me)
		if err != nil {
			t.Fatal(err)
		}
		if v.EndedAt != nil {
			return v
		}
	}
	v, _ := k.Get(id, me)
	t.Fatalf("job did not end: %+v", v)
	return View{}
}

func echo(_ context.Context, t Task) (Result, error) {
	return Result{Output: []File{{"o", t.Input[0].Data}}, Stdout: strings.Join(t.Args, " "), Took: time.Millisecond}, nil
}

func TestKeeperSpreadsPiecesWithinSlots(t *testing.T) {
	var mu sync.Mutex
	now, most, total := map[string]int{}, map[string]int{}, map[string]int{}
	worker := func(id string, slots int) Worker {
		return Worker{ID: id, Name: id, Slots: slots, Run: func(ctx context.Context, tk Task) (Result, error) {
			mu.Lock()
			now[id]++
			total[id]++
			most[id] = max(most[id], now[id])
			mu.Unlock()
			time.Sleep(5 * time.Millisecond)
			mu.Lock()
			now[id]--
			mu.Unlock()
			return echo(ctx, tk)
		}}
	}
	k := newKeeper(t, func() []Worker { return []Worker{worker("a", 1), worker("b", 3)} })
	id := start(t, k, 40)
	v := wait(t, k, id)
	if v.State != StateDone || v.Done != 40 || len(v.Computers) != 2 {
		t.Fatalf("%+v", v)
	}
	if most["a"] > 1 || most["b"] > 3 || total["a"] == 0 || total["a"]+total["b"] != 40 {
		t.Fatalf("most %v total %v", most, total)
	}
	for i := range 40 {
		r, err := k.Result(id, me, i)
		if err != nil || string(r.Output[0].Data) != fmt.Sprint("in", i) || r.Stdout != fmt.Sprintf("/in/%d.txt /out", i) {
			t.Fatalf("piece %d: %+v %v", i, r, err)
		}
	}
}

func TestKeeperMovesPieceFromLostComputer(t *testing.T) {
	lost := Worker{ID: "a", Name: "a", Slots: 8, Run: func(context.Context, Task) (Result, error) { return Result{}, errors.New("gone") }}
	k := newKeeper(t, func() []Worker { return []Worker{lost, {ID: "b", Name: "b", Slots: 1, Run: echo}} })
	if v := wait(t, k, start(t, k, 6)); v.State != StateDone {
		t.Fatalf("%+v", v)
	}
}

func TestKeeperBusyCostsNothing(t *testing.T) {
	n := 0
	k := newKeeper(t, func() []Worker {
		return []Worker{{ID: "a", Name: "a", Slots: 1, Run: func(ctx context.Context, tk Task) (Result, error) {
			if n++; n < 12 {
				return Result{}, ErrBusy
			}
			return echo(ctx, tk)
		}}}
	})
	if v := wait(t, k, start(t, k, 1)); v.State != StateDone {
		t.Fatalf("%+v", v)
	}
}

func TestKeeperFailure(t *testing.T) {
	bad := func(id string) Worker {
		return Worker{ID: id, Name: id, Slots: 2, Run: func(ctx context.Context, tk Task) (Result, error) {
			if string(tk.Input[0].Data) == "in1" {
				return Result{}, &Failure{Message: "no", Stderr: "why"}
			}
			return echo(ctx, tk)
		}}
	}
	for _, ws := range [][]Worker{{bad("a")}, {bad("a"), bad("b"), bad("c")}} {
		k := newKeeper(t, func() []Worker { return ws })
		v := wait(t, k, start(t, k, 4))
		if v.State != StateFailed || v.Done != 3 || v.Failed != 1 || len(v.Errors) != 1 || v.Errors[0].Piece != 1 || v.Errors[0].Stderr != "why" {
			t.Fatalf("%d computers: %+v", len(ws), v)
		}
	}
}

func TestKeeperStopAndOwners(t *testing.T) {
	began := make(chan struct{}, 1)
	k := newKeeper(t, func() []Worker {
		return []Worker{{ID: "a", Name: "a", Slots: 1, Run: func(ctx context.Context, _ Task) (Result, error) {
			began <- struct{}{}
			<-ctx.Done()
			return Result{}, ctx.Err()
		}}}
	})
	id, err := k.Create(Spec{Owner: "app1", Program: []byte("p")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := k.Add(id, Who{Owner: "app1"}, "", nil); err != nil {
		t.Fatal(err)
	}
	<-began
	other := Who{Owner: "app2"}
	if _, err := k.Get(id, other); !errors.Is(err, ErrNoJob) {
		t.Fatal(err)
	}
	if err := k.Stop(id, other); !errors.Is(err, ErrNoJob) {
		t.Fatal(err)
	}
	if len(k.List(other)) != 0 || len(k.List(Who{Owner: "app1"})) != 1 {
		t.Fatal("list crosses apps")
	}
	k.StopOwner("app1")
	if v := wait(t, k, id); v.State != StateStopped {
		t.Fatalf("%+v", v)
	}
	if _, err := k.Add(id, me, "", nil); !errors.Is(err, ErrClosed) {
		t.Fatal(err)
	}
}

func TestWire(t *testing.T) {
	prog := []byte("program")
	in := Task{Hash: Hash(prog), Program: prog, Args: []string{"x"}, Input: []File{{"a/b", []byte("1")}, {"c", nil}}, MemoryMB: 5, Timeout: time.Second}
	var b bytes.Buffer
	if err := WriteTask(&b, in); err != nil {
		t.Fatal(err)
	}
	whole := b.Bytes()
	out, err := ReadTask(bytes.NewReader(whole))
	if err != nil || string(out.Program) != "program" || len(out.Input) != 2 || out.Input[0].Name != "a/b" || out.Timeout != time.Second {
		t.Fatalf("%+v %v", out, err)
	}
	for i := range whole {
		if _, err := ReadTask(bytes.NewReader(whole[:i])); err == nil {
			t.Fatalf("cut at %d was taken", i)
		}
	}
	bad := bytes.Replace(whole, []byte("program1"), []byte("progrXm1"), 1)
	if _, err := ReadTask(bytes.NewReader(bad)); err == nil {
		t.Fatal("a changed program was taken")
	}
	for _, name := range []string{"../x", "/x", "a/../../x", "c:x", `a\b`, "", "."} {
		b.Reset()
		if err := WriteResult(&b, Result{Output: []File{{name, nil}}}); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadResult(&b); err == nil {
			t.Errorf("result name %q was taken", name)
		}
	}
}
