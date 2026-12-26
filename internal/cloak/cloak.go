// Package cloak swaps personal details and secrets in text for placeholders
// such as [EMAIL_1], and puts them back afterwards. It runs before a question
// is sent to an online model.
//
// Scrubbing reduces what leaves the computer. It is not a guarantee: the
// person approves every question after seeing exactly what will be sent.
package cloak

import (
	"fmt"
	"math/big"
	"regexp"
	"sort"
	"strings"
	"unicode"
)

// Kinds of detail. They name the placeholders.
const (
	Secret  = "SECRET"
	Email   = "EMAIL"
	IBAN    = "IBAN"
	Card    = "CARD"
	IDNum   = "ID"
	Phone   = "PHONE"
	IP      = "IP"
	Person  = "PERSON"
	Org     = "ORG"
	Address = "ADDRESS"
	Detail  = "DETAIL"
)

// Item is a detail found by something other than the built-in patterns,
// such as the local model.
type Item struct {
	Text string `json:"text"`
	Kind string `json:"kind"`
}

// Swap is one detail that was replaced.
type Swap struct {
	Placeholder string `json:"placeholder"`
	Kind        string `json:"kind"`
	Original    string `json:"original"`
}

// Redactor holds one request's placeholders. The same value always gets the
// same placeholder. It is not safe for concurrent use.
type Redactor struct {
	existing string // all original text, so placeholders never clash with it
	byValue  map[string]string
	swaps    []Swap
	next     map[string]int
	items    []Item // extra details, longest first
}

// New returns a Redactor for a request whose text is all of texts.
func New(texts ...string) *Redactor {
	return &Redactor{
		existing: strings.Join(texts, "\n"),
		byValue:  map[string]string{},
		next:     map[string]int{},
	}
}

// AddItems adds details found elsewhere. Only items that appear word for
// word in the request's text, are at least three characters long and look
// like a name or number (a capital letter or a digit) are kept.
func (r *Redactor) AddItems(items []Item) {
	for _, it := range items {
		t := strings.TrimSpace(it.Text)
		if len([]rune(t)) < 3 || !strings.Contains(r.existing, t) || !distinctive(t) {
			continue
		}
		kind := strings.ToUpper(strings.TrimSpace(it.Kind))
		switch kind {
		case Person, Org, Address, Detail:
		default:
			kind = Detail
		}
		r.items = append(r.items, Item{Text: t, Kind: kind})
	}
	sort.SliceStable(r.items, func(i, j int) bool { return len(r.items[i].Text) > len(r.items[j].Text) })
}

func distinctive(s string) bool {
	for _, c := range s {
		if unicode.IsUpper(c) || unicode.IsDigit(c) {
			return true
		}
	}
	return false
}

// placeholder returns the placeholder for value, making one if needed.
func (r *Redactor) placeholder(kind, value string) string {
	if p, ok := r.byValue[value]; ok {
		return p
	}
	var p string
	for {
		r.next[kind]++
		p = fmt.Sprintf("[%s_%d]", kind, r.next[kind])
		if !strings.Contains(r.existing, p) {
			break
		}
	}
	r.byValue[value] = p
	r.swaps = append(r.swaps, Swap{Placeholder: p, Kind: kind, Original: value})
	return p
}

// Scrub returns s with every detail it recognises replaced.
func (r *Redactor) Scrub(s string) string {
	for _, d := range detectors {
		s = d.apply(r, s)
	}
	for _, it := range r.items {
		if strings.Contains(s, it.Text) {
			s = strings.ReplaceAll(s, it.Text, r.placeholder(it.Kind, it.Text))
		}
	}
	return s
}

// Restore puts the originals back in place of the placeholders.
func (r *Redactor) Restore(s string) string {
	if len(r.swaps) == 0 || !strings.Contains(s, "[") {
		return s
	}
	pairs := make([]string, 0, 2*len(r.swaps))
	for _, sw := range r.swaps {
		pairs = append(pairs, sw.Placeholder, sw.Original)
	}
	return strings.NewReplacer(pairs...).Replace(s)
}

// Swaps lists what was replaced, in the order first seen.
func (r *Redactor) Swaps() []Swap { return append([]Swap(nil), r.swaps...) }

// Counts says how many details of each kind were replaced.
func (r *Redactor) Counts() map[string]int {
	out := map[string]int{}
	for _, sw := range r.swaps {
		out[sw.Kind]++
	}
	return out
}

// detector finds one kind of detail. If group > 0 only that submatch is
// replaced (for "password: hunter2", just the value). valid, if set, must
// accept the text before it is replaced.
type detector struct {
	kind  string
	re    *regexp.Regexp
	group int
	valid func(string) bool
}

func (d detector) apply(r *Redactor, s string) string {
	idx := d.re.FindAllStringSubmatchIndex(s, -1)
	if idx == nil {
		return s
	}
	var b strings.Builder
	last := 0
	for _, m := range idx {
		start, end := m[2*d.group], m[2*d.group+1]
		if start < 0 {
			continue
		}
		v := s[start:end]
		if isPlaceholder(v) || (d.valid != nil && !d.valid(v)) {
			continue
		}
		b.WriteString(s[last:start])
		b.WriteString(r.placeholder(d.kind, v))
		last = end
	}
	b.WriteString(s[last:])
	return b.String()
}

var placeholderRe = regexp.MustCompile(`^\[[A-Z]+_\d+\]$`)

func isPlaceholder(s string) bool { return placeholderRe.MatchString(s) }

// The order matters: long, specific shapes first, so a key is not half
// taken by the phone pattern.
var detectors = []detector{
	{kind: Secret, re: regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z ]*PRIVATE KEY-----`)},
	{kind: Secret, re: regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}`)},
	{kind: Secret, re: regexp.MustCompile(`\b(?:sk-[A-Za-z0-9_-]{20,}|sk_(?:live|test)_[A-Za-z0-9]{16,}|AKIA[0-9A-Z]{16}|gh[pousr]_[A-Za-z0-9]{36,}|github_pat_[A-Za-z0-9_]{40,}|xox[abprs]-[A-Za-z0-9-]{10,}|AIza[0-9A-Za-z_-]{35})`)},
	{kind: Secret, group: 1, re: regexp.MustCompile(`(?i)\b(?:password|passwd|pwd|passcode|secret|token|api[_-]?key|access[_-]?key|client[_-]?secret)\b\s*[:=]\s*["']?([^\s"',;]{4,})`)},
	{kind: Email, re: regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)*\.[A-Za-z]{2,}`)},
	{kind: IBAN, re: regexp.MustCompile(`\b[A-Z]{2}\d{2}(?: ?[A-Z0-9]{4}){2,7}(?: ?[A-Z0-9]{1,3})?\b`), valid: validIBAN},
	{kind: Card, re: regexp.MustCompile(`\b(?:\d[ -]?){12,18}\d\b`), valid: validCard},
	{kind: IDNum, re: regexp.MustCompile(`\b\d{3}-\d{2}-\d{4}\b`)},
	{kind: IDNum, re: regexp.MustCompile(`\b[A-CEGHJ-PR-TW-Z][A-CEGHJ-NPR-TW-Z] ?\d{2} ?\d{2} ?\d{2} ?[A-D]\b`)},
	{kind: Phone, re: regexp.MustCompile(`(?:\+|\b)\(?\d[\d ().-]{7,18}\d\b`), valid: validPhone},
	{kind: IP, re: regexp.MustCompile(`\b(?:25[0-5]|2[0-4]\d|1?\d?\d)(?:\.(?:25[0-5]|2[0-4]\d|1?\d?\d)){3}\b`)},
}

func digits(s string) string {
	var b strings.Builder
	for _, c := range s {
		if c >= '0' && c <= '9' {
			b.WriteRune(c)
		}
	}
	return b.String()
}

func validCard(s string) bool {
	d := digits(s)
	if len(d) < 13 || len(d) > 19 {
		return false
	}
	sum, double := 0, false
	for i := len(d) - 1; i >= 0; i-- {
		n := int(d[i] - '0')
		if double {
			n *= 2
			if n > 9 {
				n -= 9
			}
		}
		sum += n
		double = !double
	}
	return sum%10 == 0
}

func validIBAN(s string) bool {
	s = strings.ReplaceAll(s, " ", "")
	if len(s) < 15 || len(s) > 34 {
		return false
	}
	s = s[4:] + s[:4]
	var b strings.Builder
	for _, c := range s {
		switch {
		case c >= '0' && c <= '9':
			b.WriteRune(c)
		case c >= 'A' && c <= 'Z':
			fmt.Fprintf(&b, "%d", c-'A'+10)
		default:
			return false
		}
	}
	n, ok := new(big.Int).SetString(b.String(), 10)
	return ok && new(big.Int).Mod(n, big.NewInt(97)).Int64() == 1
}

var usPhone = regexp.MustCompile(`^\(?\d{3}\)?[ .-]?\d{3}[ .-]\d{4}$`)

// validPhone accepts 9 to 15 digits written like a phone number: with a
// leading + or 0, or in the US 3-3-4 shape. Dates and plain counts are left.
func validPhone(s string) bool {
	d := digits(s)
	if len(d) < 9 || len(d) > 15 {
		return false
	}
	t := strings.TrimLeft(s, "(")
	return strings.HasPrefix(s, "+") || strings.HasPrefix(t, "0") || usPhone.MatchString(s)
}
