package pool

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTXTNameFits(t *testing.T) {
	for _, name := range []string{
		"Mac mini",
		strings.Repeat("a", 300),
		strings.Repeat("é", 200),      // 2 bytes each
		strings.Repeat("😀", 64),       // 4 bytes each: 256 bytes
		"a" + strings.Repeat("😀", 70), // cut lands inside a rune
	} {
		got := txtName(name)
		if len("name="+got) > 255 || !utf8.ValidString(got) || !strings.HasPrefix(name, got) {
			t.Fatalf("txtName(%d bytes) = %d bytes, valid %v", len(name), len(got), utf8.ValidString(got))
		}
		if len(name) <= 250 && got != name {
			t.Fatalf("short name cut: %q", got)
		}
	}
}

func TestWaitingFromTXTCleansName(t *testing.T) {
	w, ok := waitingFromTXT([]string{"id=0123456789abcdef", "name=  Back\x00 office PC\n  "})
	if !ok || w.ID != "0123456789abcdef" || w.Name != "Back office PC" {
		t.Fatalf("%+v %v", w, ok)
	}
	w, ok = waitingFromTXT([]string{"id=0123456789abcdef", "name=" + strings.Repeat("x", 100)})
	if !ok || utf8.RuneCountInString(w.Name) != maxNameLen {
		t.Fatalf("long name: %d runes", utf8.RuneCountInString(w.Name))
	}
	for _, txt := range [][]string{
		{"id=0123456789abcdef"},
		{"id=0123456789abcdef", "name=\x01\x02 "},
		{"name=Back office PC"},
	} {
		if w, ok := waitingFromTXT(txt); ok {
			t.Fatalf("%q accepted as %+v", txt, w)
		}
	}
}
