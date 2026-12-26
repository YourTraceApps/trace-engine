package pool

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// bodyTrap fails the test if anything reads it.
type bodyTrap struct{ t *testing.T }

func (b bodyTrap) Read([]byte) (int, error) {
	b.t.Error("the question was read by a computer that is not sharing")
	return 0, io.EOF
}

func (b bodyTrap) Close() error { return nil }

func TestNotSharingRefusedBeforeBody(t *testing.T) {
	a, b := newTestNode(t, "Mac mini"), newTestNode(t, "Back office PC")
	pair(t, a, b)
	spy := &localChatSpy{}
	b.SetLocalChat(spy.wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("local chat reached while not sharing")
	})))
	b.SetAccept(func() bool { return false })

	req := httptest.NewRequest(http.MethodPost, "/pool/v1/chat", nil)
	req.Body = bodyTrap{t}
	rec := httptest.NewRecorder()
	b.serveChat(rec, req, a.id.Cert.Certificate[0])
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), `"not_sharing"`) {
		t.Fatalf("got %d %s", rec.Code, rec.Body.String())
	}

	// Over the wire, the asking computer sees nothing written and a typed
	// error, so it moves on to the next computer.
	w := newChanWriter()
	wrote, err := a.Forward(ctx, memberNamed(t, a, "Back office PC"), []byte(chatBody), w)
	if wrote || !errors.Is(err, ErrNotSharing) {
		t.Fatalf("wrote=%v err=%v", wrote, err)
	}
	if status, headers, body := w.snapshot(); status != 0 || headers != 0 || body != "" {
		t.Fatalf("w touched: %d %d %q", status, headers, body)
	}
	if calls, _, _ := spy.seen(); calls != 0 {
		t.Fatalf("local chat called %d times", calls)
	}
}

// A stranger is still told it is not a member, whatever the rules say.
func TestNotSharingStrangerStillRefused(t *testing.T) {
	a, b := newTestNode(t, "Mac mini"), newTestNode(t, "Stranger")
	a.SetAccept(func() bool { return false })
	req := httptest.NewRequest(http.MethodPost, "/pool/v1/chat", nil)
	req.Body = bodyTrap{t}
	rec := httptest.NewRecorder()
	a.serveChat(rec, req, b.id.Cert.Certificate[0])
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "not_a_member") {
		t.Fatalf("got %d %s", rec.Code, rec.Body.String())
	}
}

func TestRuleChangeFinishesCurrentAnswer(t *testing.T) {
	a, b := newTestNode(t, "Mac mini"), newTestNode(t, "Laptop")
	pair(t, a, b)
	var sharing atomic.Bool
	sharing.Store(true)
	b.SetAccept(sharing.Load)
	b.SetLocalChat(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		rc := http.NewResponseController(w)
		for i := 1; i <= 5; i++ {
			fmt.Fprintf(w, "data: {\"n\":%d}\n\n", i)
			_ = rc.Flush()
			if i == 2 {
				sharing.Store(false) // the owner sits down, or unplugs
			}
			time.Sleep(50 * time.Millisecond)
		}
		io.WriteString(w, "data: [DONE]\n\n")
	}))

	w := newChanWriter()
	wrote, err := a.Forward(ctx, memberNamed(t, a, "Laptop"), []byte(chatBody), w)
	require(t, wrote && err == nil, err)
	_, _, body := w.snapshot()
	for i := 1; i <= 5; i++ {
		if !strings.Contains(body, fmt.Sprintf(`{"n":%d}`, i)) {
			t.Fatalf("chunk %d missing: %q", i, body)
		}
	}
	if !strings.HasSuffix(body, "data: [DONE]\n\n") {
		t.Fatalf("no [DONE]: %q", body)
	}

	wrote, err = a.Forward(ctx, memberNamed(t, a, "Laptop"), []byte(chatBody), newChanWriter())
	var fe *ForwardError
	if wrote || !errors.As(err, &fe) || fe.Status != http.StatusServiceUnavailable || !errors.Is(err, ErrNotSharing) {
		t.Fatalf("second request: wrote=%v err=%v", wrote, err)
	}
}

func TestNudgeSendsAtOnce(t *testing.T) {
	a, b := newTestNode(t, "Mac mini"), newTestNode(t, "Laptop")
	pair(t, a, b)
	var why atomic.Value
	why.Store("")
	a.SetStatusSource(func(context.Context) Status {
		w := why.Load().(string)
		return Status{Sharing: w == "", Why: w}
	})
	if HeartbeatEvery != 5*time.Second {
		t.Fatalf("HeartbeatEvery is %v; this test needs the real 5 s", HeartbeatEvery)
	}
	startAll(a, b)
	eventually(t, 2*time.Second, func() bool { _, ok := liveOf(b, a); return ok && !mustLive(b, a).Away }, "b never heard from a")

	why.Store("in_use")
	a.Nudge()
	eventually(t, 500*time.Millisecond, func() bool { return mustLive(b, a).Status.Why == "in_use" },
		"b did not learn a's new verdict within 500 ms of the nudge")
	if mustLive(b, a).Status.Sharing {
		t.Fatal("b still sees a as sharing")
	}
}

// Nudge without heartbeats running does nothing and never blocks.
func TestNudgeWithoutHeartbeats(t *testing.T) {
	a := newTestNode(t, "Mac mini")
	done := make(chan struct{})
	go func() {
		a.Nudge()
		a.Nudge()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Nudge blocked")
	}
}

func mustLive(n, other *Node) MemberStatus {
	ms, _ := liveOf(n, other)
	return ms
}
