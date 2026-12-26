package cloak

import (
	"strings"
	"testing"
)

func TestScrubPatterns(t *testing.T) {
	cases := []struct {
		name, in, kind, gone string
	}{
		{"email", "Write to jane.doe@example.co.uk today", Email, "jane.doe@example.co.uk"},
		{"iban", "Pay GB82 WEST 1234 5698 7654 32 now", IBAN, "GB82 WEST 1234 5698 7654 32"},
		{"card", "Card 4111 1111 1111 1111 exp 12/28", Card, "4111 1111 1111 1111"},
		{"ssn", "SSN 123-45-6789", IDNum, "123-45-6789"},
		{"nino", "NI number AB 12 34 56 C", IDNum, "AB 12 34 56 C"},
		{"uk phone", "Call 07700 900123 please", Phone, "07700 900123"},
		{"intl phone", "Call +44 20 7946 0958", Phone, "+44 20 7946 0958"},
		{"us phone", "Call (555) 123-4567", Phone, "555) 123-4567"},
		{"ip", "Server at 192.168.1.20", IP, "192.168.1.20"},
		{"openai-style key", "key sk-abcdefghijklmnopqrstuvwx123", Secret, "sk-abcdefghijklmnopqrstuvwx123"},
		{"aws key", "AKIAIOSFODNN7EXAMPLE", Secret, "AKIAIOSFODNN7EXAMPLE"},
		{"password value", `password: "hunter22"`, Secret, "hunter22"},
		{"private key", "-----BEGIN RSA PRIVATE KEY-----\nMIIabc\n-----END RSA PRIVATE KEY-----", Secret, "MIIabc"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := New(c.in)
			out := r.Scrub(c.in)
			if strings.Contains(out, c.gone) {
				t.Fatalf("still contains %q: %q", c.gone, out)
			}
			if !strings.Contains(out, "["+c.kind+"_1]") {
				t.Fatalf("no %s placeholder: %q", c.kind, out)
			}
			if got := r.Restore(out); got != c.in {
				t.Fatalf("restore: got %q want %q", got, c.in)
			}
		})
	}
}

func TestLeavesOrdinaryText(t *testing.T) {
	in := "Meeting on 2026-12-04 at 10:30, 3 items cost 1,250.00. Version 2.1 is out. Order 12345678."
	r := New(in)
	if out := r.Scrub(in); out != in {
		t.Fatalf("changed ordinary text: %q", out)
	}
	if !strings.Contains(New("x").Scrub("the password field"), "password field") {
		t.Fatal("touched the word password with no value")
	}
}

func TestInvalidChecksumsLeftAlone(t *testing.T) {
	in := "Number 4111 1111 1111 1112 and GB00 WEST 1234 5698 7654 32"
	r := New(in)
	out := r.Scrub(in)
	if strings.Contains(out, "[CARD_") || strings.Contains(out, "[IBAN_") {
		t.Fatalf("matched a bad checksum: %q", out)
	}
}

func TestSameValueSamePlaceholderAcrossStrings(t *testing.T) {
	a, b := "From bob@firm.example", "Reply to bob@firm.example and amy@firm.example"
	r := New(a, b)
	sa, sb := r.Scrub(a), r.Scrub(b)
	if sa != "From [EMAIL_1]" || sb != "Reply to [EMAIL_1] and [EMAIL_2]" {
		t.Fatalf("got %q / %q", sa, sb)
	}
	if n := r.Counts()[Email]; n != 2 {
		t.Fatalf("counts: %d", n)
	}
}

func TestPlaceholdersSkipExistingText(t *testing.T) {
	in := "Template uses [EMAIL_1]; real one is a@b.io"
	r := New(in)
	out := r.Scrub(in)
	if out != "Template uses [EMAIL_1]; real one is [EMAIL_2]" {
		t.Fatalf("got %q", out)
	}
	if r.Restore(out) != in {
		t.Fatal("restore changed the literal placeholder")
	}
}

func TestItemsFromModel(t *testing.T) {
	in := "Margaret Holt of Holt & Sons Ltd lives at 14 Elm Road. Margaret called."
	r := New(in)
	r.AddItems([]Item{
		{Text: "Margaret Holt", Kind: "person"},
		{Text: "Margaret", Kind: "PERSON"},
		{Text: "Holt & Sons Ltd", Kind: "org"},
		{Text: "14 Elm Road", Kind: "address"},
		{Text: "Somebody Absent", Kind: "PERSON"}, // not in the text
		{Text: "called", Kind: "PERSON"},          // nothing name-like
	})
	out := r.Scrub(in)
	for _, gone := range []string{"Margaret", "Holt", "Elm Road"} {
		if strings.Contains(out, gone) {
			t.Fatalf("still contains %q: %q", gone, out)
		}
	}
	if !strings.Contains(out, "called") {
		t.Fatalf("replaced a plain word: %q", out)
	}
	if r.Restore(out) != in {
		t.Fatalf("restore: %q", r.Restore(out))
	}
	if len(r.Swaps()) != 4 {
		t.Fatalf("swaps: %+v", r.Swaps())
	}
}
