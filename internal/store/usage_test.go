package store_test

import (
	"reflect"
	"testing"
	"time"

	"aigate/internal/store"
)

func dayBefore(n int) string { return time.Now().AddDate(0, 0, -n).Format(time.DateOnly) }

// Every app grant on this computer is one row a day, "computer"; each
// phone is its own; days before the one asked for are left out.
func TestUsageSince(t *testing.T) {
	s, _ := open(t)
	_, g1, _ := s.CreateGrant("Ledger")
	_, g2, _ := s.CreateGrant("Notes")
	today := dayBefore(0)
	for _, u := range []struct {
		key, day   string
		prompt, cp int64
	}{
		{g1.ID, today, 100, 10}, {g1.ID, today, 5, 7}, {g2.ID, today, 1, 3},
		{"phone:0123456789abcdef", today, 9, 40},
		{"phone:0123456789abcdef", dayBefore(2), 9, 4},
		{g1.ID, dayBefore(2), 9, 8},
		{g1.ID, dayBefore(40), 9, 8},
		{"phone:0123456789abcdef", dayBefore(40), 9, 8},
	} {
		if err := s.AddUsageOn(u.key, u.day, u.prompt, u.cp); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.UsageSince(dayBefore(5))
	if err != nil {
		t.Fatal(err)
	}
	want := []store.DayUsage{
		{Day: dayBefore(2), Key: "computer", Requests: 1, CompletionTokens: 8},
		{Day: dayBefore(2), Key: "phone:0123456789abcdef", Requests: 1, CompletionTokens: 4},
		{Day: today, Key: "computer", Requests: 3, CompletionTokens: 20},
		{Day: today, Key: "phone:0123456789abcdef", Requests: 1, CompletionTokens: 40},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
	if got, _ := s.UsageSince(dayBefore(-1)); len(got) != 0 {
		t.Fatalf("future: %+v", got)
	}
}

// A removed phone's counts go with it, and leaving the group takes every
// phone's; the computer's own apps keep theirs.
func TestPhoneUsageGoesWithThePhone(t *testing.T) {
	s, _ := open(t)
	_, g, _ := s.CreateGrant("Ledger")
	p1, _ := phone("Sam’s iPhone")
	p2, _ := phone("Asha’s iPhone")
	for _, p := range []store.Phone{p1, p2} {
		if err := s.PutPhone(p); err != nil {
			t.Fatal(err)
		}
		if err := s.AddUsage("phone:"+p.ID, 1, 2); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.AddUsage(g.ID, 1, 2); err != nil {
		t.Fatal(err)
	}
	keys := func() []string {
		rows, err := s.UsageSince(dayBefore(0))
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, r := range rows {
			out = append(out, r.Key)
		}
		return out
	}
	if err := s.PutPhoneRemoval(store.Removal{ID: p1.ID, Fingerprint: p1.KeyHash, RemovedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if got := keys(); !reflect.DeepEqual(got, []string{"computer", "phone:" + p2.ID}) {
		t.Fatalf("after removal %v", got)
	}
	if err := s.Update(func(tx *store.Tx) error { return tx.ForgetPool() }); err != nil {
		t.Fatal(err)
	}
	if got := keys(); !reflect.DeepEqual(got, []string{"computer"}) {
		t.Fatalf("after leaving %v", got)
	}
}

// Final review M4: rows older than 62 days are deleted. A phone's go;
// an app's are folded into one carried total, so the requests the app's
// Settings show over its life don't drop.
func TestPruneUsage(t *testing.T) {
	s, _ := open(t)
	_, g, _ := s.CreateGrant("Ledger")
	const phone = "phone:0123456789abcdef"
	for _, u := range []struct {
		key, day string
	}{
		{g.ID, dayBefore(0)}, {g.ID, dayBefore(61)}, {g.ID, dayBefore(63)}, {g.ID, dayBefore(200)},
		{phone, dayBefore(0)}, {phone, dayBefore(61)}, {phone, dayBefore(63)}, {phone, dayBefore(400)},
	} {
		if err := s.AddUsageOn(u.key, u.day, 2, 3); err != nil {
			t.Fatal(err)
		}
	}
	before, _ := s.UsageTotal(g.ID)
	if err := s.PruneUsage(time.Now().AddDate(0, 0, -62)); err != nil {
		t.Fatal(err)
	}
	if after, _ := s.UsageTotal(g.ID); after != before {
		t.Fatalf("the app's total changed: %+v, was %+v", after, before)
	}
	if p, _ := s.UsageTotal(phone); p.Requests != 2 {
		t.Fatalf("the phone kept %d days, want 2", p.Requests)
	}
	if n := s.UsageRowsBeforeForTest(dayBefore(62)); n != 0 {
		t.Fatalf("%d rows older than 62 days", n)
	}
	// Twice is the same as once.
	if err := s.PruneUsage(time.Now().AddDate(0, 0, -62)); err != nil {
		t.Fatal(err)
	}
	if after, _ := s.UsageTotal(g.ID); after != before {
		t.Fatalf("a second prune changed the app's total: %+v", after)
	}
	// What the hub reads is untouched.
	got, _ := s.UsageSince(dayBefore(61))
	if len(got) != 4 {
		t.Fatalf("recent days: %+v", got)
	}
}
