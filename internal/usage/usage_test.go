package usage_test

import (
	"bytes"
	"io"
	"strings"
	"testing"
	"testing/iotest"

	"aigate/internal/usage"
)

type rec struct {
	calls int
	got   usage.Counts
}

func (r *rec) record(c usage.Counts) { r.calls++; r.got = c }

func readAll(t *testing.T, rc io.ReadCloser) string {
	t.Helper()
	b, err := io.ReadAll(rc)
	if err != nil {
		t.Fatal(err)
	}
	rc.Close()
	return string(b)
}

const stream = "data: {\"choices\":[{\"delta\":{\"content\":\"secret words\"}}]}\n\n" +
	"data: {\"choices\":[],\"usage\":{\"prompt_tokens\":120,\"completion_tokens\":7,\"total_tokens\":127}}\n\n" +
	"data: [DONE]\n\n"

func TestStreamPassesThroughAndCounts(t *testing.T) {
	r := &rec{}
	// One byte at a time, so lines are split across reads.
	out := readAll(t, usage.Tap(io.NopCloser(iotest.OneByteReader(strings.NewReader(stream))), true, r.record))
	if out != stream {
		t.Fatal("stream was changed")
	}
	if r.calls != 1 || r.got.PromptTokens != 120 || r.got.CompletionTokens != 7 {
		t.Fatalf("got %+v after %d calls", r.got, r.calls)
	}
}

func TestStreamWithoutUsageRecordsZero(t *testing.T) {
	r := &rec{}
	readAll(t, usage.Tap(io.NopCloser(strings.NewReader("data: {\"choices\":[]}\n\ndata: [DONE]\n\n")), true, r.record))
	if r.calls != 1 || r.got != (usage.Counts{}) {
		t.Fatalf("got %+v after %d calls", r.got, r.calls)
	}
}

func TestStreamNullUsageIgnored(t *testing.T) {
	r := &rec{}
	s := "data: {\"usage\":{\"prompt_tokens\":5,\"completion_tokens\":1}}\n\ndata: {\"usage\":null}\n\n"
	readAll(t, usage.Tap(io.NopCloser(strings.NewReader(s)), true, r.record))
	if r.got.PromptTokens != 5 {
		t.Fatalf("got %+v", r.got)
	}
}

func TestJSONReply(t *testing.T) {
	r := &rec{}
	body := `{"choices":[{"message":{"content":"hi"}}],"usage":{"prompt_tokens":9,"completion_tokens":2}}`
	if out := readAll(t, usage.Tap(io.NopCloser(strings.NewReader(body)), false, r.record)); out != body {
		t.Fatal("body was changed")
	}
	if r.calls != 1 || r.got.PromptTokens != 9 || r.got.CompletionTokens != 2 {
		t.Fatalf("got %+v", r.got)
	}
}

func TestCloseEarlyRecordsOnce(t *testing.T) {
	r := &rec{}
	tp := usage.Tap(io.NopCloser(strings.NewReader(stream)), true, r.record)
	buf := make([]byte, 10)
	_, _ = tp.Read(buf)
	tp.Close()
	tp.Close()
	if r.calls != 1 {
		t.Fatalf("recorded %d times", r.calls)
	}
}

func TestLongLineSkipped(t *testing.T) {
	r := &rec{}
	long := "data: {\"x\":\"" + strings.Repeat("a", 2<<20) + "\",\"usage\":{\"prompt_tokens\":1}}\n\n"
	s := long + "data: {\"usage\":{\"prompt_tokens\":3,\"completion_tokens\":4}}\n\n"
	out := readAll(t, usage.Tap(io.NopCloser(bytes.NewReader([]byte(s))), true, r.record))
	if len(out) != len(s) || r.got.PromptTokens != 3 {
		t.Fatalf("got %+v", r.got)
	}
}

func TestWriterReadsCountsLikeTap(t *testing.T) {
	r := &rec{}
	w := usage.Writer(true, r.record)
	for i := 0; i < len(stream); i += 7 {
		end := min(i+7, len(stream))
		w.Write([]byte(stream[i:end]))
	}
	w.Close()
	w.Close()
	want := &rec{}
	readAll(t, usage.Tap(io.NopCloser(strings.NewReader(stream)), true, want.record))
	if r.calls != 1 || r.got != want.got || r.got.PromptTokens == 0 {
		t.Fatalf("writer %+v (%d calls), tap %+v", r.got, r.calls, want.got)
	}
}
