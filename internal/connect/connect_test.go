package connect_test

import (
	"context"
	"errors"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"aigate/internal/connect"
	"aigate/internal/store"
)

func flows(t *testing.T) (*connect.Flows, *store.Store) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return connect.New(st), st
}

func TestApproveThenCollectOnce(t *testing.T) {
	f, st := flows(t)
	dc, uc, err := f.Start("Ledger")
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^[A-Z]+-[1-9][0-9]$`).MatchString(uc) || len(dc) < 40 {
		t.Fatalf("codes %q %q", dc, uc)
	}
	if p := f.Pending(); len(p) != 1 || p[0].AppName != "Ledger" || p[0].UserCode != uc {
		t.Fatalf("pending %+v", p)
	}
	if _, _, err := f.Poll(context.Background(), dc, 0); !errors.Is(err, connect.ErrPending) {
		t.Fatalf("before approval: %v", err)
	}
	if err := f.Approve(uc); err != nil {
		t.Fatal(err)
	}
	key, gid, err := f.Poll(context.Background(), dc, 0)
	if err != nil || !strings.HasPrefix(key, store.KeyPrefix) {
		t.Fatalf("got %q %v", key, err)
	}
	if g, err := st.Lookup(key); err != nil || g.ID != gid || g.AppName != "Ledger" {
		t.Fatalf("grant %+v %v", g, err)
	}
	if _, _, err := f.Poll(context.Background(), dc, 0); !errors.Is(err, connect.ErrInvalid) {
		t.Fatalf("second collect: %v", err)
	}
	if len(f.Pending()) != 0 {
		t.Fatal("still pending")
	}
	if err := f.Approve(uc); err == nil {
		t.Fatal("approved twice")
	}
}

func TestDenyGivesNoKey(t *testing.T) {
	f, st := flows(t)
	dc, uc, _ := f.Start("Script")
	if err := f.Deny(uc); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.Poll(context.Background(), dc, 0); !errors.Is(err, connect.ErrDenied) {
		t.Fatalf("got %v", err)
	}
	if gs, _ := st.List(); len(gs) != 0 {
		t.Fatalf("a denied request made a grant: %+v", gs)
	}
}

func TestExpiry(t *testing.T) {
	f, _ := flows(t)
	now := time.Now()
	f.SetClock(func() time.Time { return now })
	dc, uc, _ := f.Start("Late")
	now = now.Add(connect.Lifetime + time.Second)
	if _, _, err := f.Poll(context.Background(), dc, 0); !errors.Is(err, connect.ErrExpired) {
		t.Fatalf("got %v", err)
	}
	if err := f.Approve(uc); !errors.Is(err, connect.ErrNoSuch) {
		t.Fatalf("approve after expiry: %v", err)
	}
	if len(f.Pending()) != 0 {
		t.Fatal("expired request listed")
	}
}

func TestPollWaitsForDecision(t *testing.T) {
	f, _ := flows(t)
	dc, uc, _ := f.Start("Ledger")
	go func() { time.Sleep(50 * time.Millisecond); f.Approve(uc) }()
	start := time.Now()
	if _, _, err := f.Poll(context.Background(), dc, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("poll did not return when approved")
	}
}

func TestUnknownDeviceCode(t *testing.T) {
	f, _ := flows(t)
	if _, _, err := f.Poll(context.Background(), "made-up", 0); !errors.Is(err, connect.ErrInvalid) {
		t.Fatalf("got %v", err)
	}
}

func TestLimitsAndNames(t *testing.T) {
	f, _ := flows(t)
	for i := 0; i < connect.MaxPending; i++ {
		if _, _, err := f.Start("App"); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := f.Start("App"); !errors.Is(err, connect.ErrTooMany) {
		t.Fatalf("got %v", err)
	}
	for _, n := range []string{"", strings.Repeat("x", 65), "bad\nname", "bad\x00"} {
		if connect.ValidName(n) {
			t.Errorf("%q accepted", n)
		}
	}
	if !connect.ValidName("Ledger — beta") {
		t.Error("a normal name refused")
	}
}

func TestReconnectReplacesEarlierGrant(t *testing.T) {
	f, st := flows(t)
	oldKey, _, _ := st.CreateGrant("Ledger")
	dc, uc, _ := f.Start("Ledger")
	if p := f.Pending(); len(p) != 1 || !p[0].Replaces {
		t.Fatalf("pending %+v", p)
	}
	f.Approve(uc)
	newKey, _, err := f.Poll(context.Background(), dc, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Delivered(dc, true); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Lookup(oldKey); !errors.Is(err, store.ErrRevoked) {
		t.Fatalf("old key: %v", err)
	}
	if _, err := st.Lookup(newKey); err != nil {
		t.Fatalf("new key: %v", err)
	}
	if _, uc2, _ := f.Start("Fresh"); uc2 != "" {
		if p := f.Pending(); p[len(p)-1].Replaces {
			t.Fatal("a new app should not say it replaces anything")
		}
	}
}

// The app's old key works until the new one has reached it, and one that got
// lost on the way can be collected again.
func TestReconnectKeepsOldKeyUntilDelivered(t *testing.T) {
	f, st := flows(t)
	oldKey, _, _ := st.CreateGrant("Ledger")
	works := func(key string) bool { _, err := st.Lookup(key); return err == nil }
	dc, uc, _ := f.Start("Ledger")
	if err := f.Approve(uc); err != nil {
		t.Fatal(err)
	}
	if !works(oldKey) {
		t.Fatal("the old key stopped at approval")
	}
	// The app went away while it waited: nothing is handed out.
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	if key, _, err := f.Poll(gone, dc, time.Second); err == nil || key != "" {
		t.Fatalf("gave a key to an app that had gone: %v", err)
	}
	// The answer was lost on its way.
	lost, _, err := f.Poll(context.Background(), dc, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Delivered(dc, false); err != nil {
		t.Fatal(err)
	}
	if works(lost) || !works(oldKey) {
		t.Fatalf("after a lost answer: new %v, old %v", works(lost), works(oldKey))
	}
	key, _, err := f.Poll(context.Background(), dc, 0)
	if err != nil {
		t.Fatalf("second try: %v", err)
	}
	if err := f.Delivered(dc, true); err != nil {
		t.Fatal(err)
	}
	if !works(key) || works(oldKey) {
		t.Fatalf("after delivery: new %v, old %v", works(key), works(oldKey))
	}
	if n, _ := st.CountLive("Ledger"); n != 1 {
		t.Fatalf("%d connections", n)
	}
	if _, _, err := f.Poll(context.Background(), dc, 0); !errors.Is(err, connect.ErrInvalid) {
		t.Fatalf("collected twice: %v", err)
	}
}
