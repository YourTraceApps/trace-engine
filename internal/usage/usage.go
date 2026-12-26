// Package usage reads token counts from a model's reply as it passes
// through, without changing it and without keeping its text.
package usage

import (
	"bytes"
	"io"
	"sync"

	"github.com/tidwall/gjson"
)

// Counts is what one request used.
type Counts struct {
	PromptTokens     int64
	CompletionTokens int64
}

const (
	maxLine = 1 << 20  // a stream line longer than this cannot be a usage chunk
	maxJSON = 16 << 20 // a JSON reply is read for usage only up to this size
)

// Tap returns a reader that passes body through unchanged and calls record
// once, when the body ends or is closed, with the counts found (zero if
// none). For a stream (sse) only the current line is held; for JSON at most
// 16 MB.
func Tap(body io.ReadCloser, sse bool, record func(Counts)) io.ReadCloser {
	return &tap{body: body, sse: sse, record: record}
}

// Writer is Tap for bytes that are written rather than read: it reads the
// counts from everything written to it, the same way, and calls record once
// on Close.
func Writer(sse bool, record func(Counts)) io.WriteCloser {
	return &tap{sse: sse, record: record}
}

type tap struct {
	body   io.ReadCloser
	sse    bool
	record func(Counts)
	once   sync.Once

	line     []byte
	skipping bool // the current line is too long to matter
	buf      []byte
	tooBig   bool
	found    Counts
}

func (t *tap) Read(p []byte) (int, error) {
	n, err := t.body.Read(p)
	if n > 0 {
		t.feed(p[:n])
	}
	if err == io.EOF {
		t.finish()
	}
	return n, err
}

func (t *tap) Write(p []byte) (int, error) {
	t.feed(p)
	return len(p), nil
}

func (t *tap) Close() error {
	t.finish()
	if t.body == nil {
		return nil
	}
	return t.body.Close()
}

func (t *tap) feed(b []byte) {
	if !t.sse {
		if t.tooBig {
			return
		}
		if len(t.buf)+len(b) > maxJSON {
			t.tooBig, t.buf = true, nil
			return
		}
		t.buf = append(t.buf, b...)
		return
	}
	for len(b) > 0 {
		i := bytes.IndexByte(b, '\n')
		part := b
		if i >= 0 {
			part = b[:i]
		}
		if !t.skipping {
			if len(t.line)+len(part) > maxLine {
				t.skipping, t.line = true, t.line[:0]
			} else {
				t.line = append(t.line, part...)
			}
		}
		if i < 0 {
			return
		}
		if !t.skipping {
			t.readLine(t.line)
		}
		t.line, t.skipping = t.line[:0], false
		b = b[i+1:]
	}
}

func (t *tap) readLine(line []byte) {
	line = bytes.TrimRight(line, "\r")
	data, ok := bytes.CutPrefix(line, []byte("data:"))
	if !ok || !bytes.Contains(data, []byte(`"usage"`)) {
		return
	}
	t.takeAny(bytes.TrimSpace(data))
}

// takeAny reads usage wherever the three reply shapes keep it: at the top
// (chat completions; Anthropic's message_delta), in "message" (Anthropic's
// message_start) or in "response" (the Responses API).
func (t *tap) takeAny(data []byte) {
	for _, path := range []string{"usage", "message.usage", "response.usage"} {
		t.take(gjson.GetBytes(data, path))
	}
}

// take keeps any count it finds. Anthropic streams send input tokens
// first and output tokens later, so a zero never overwrites a count.
func (t *tap) take(u gjson.Result) {
	if !u.IsObject() {
		return
	}
	in := u.Get("prompt_tokens").Int() + u.Get("input_tokens").Int()
	out := u.Get("completion_tokens").Int() + u.Get("output_tokens").Int()
	if in > 0 {
		t.found.PromptTokens = in
	}
	if out > 0 {
		t.found.CompletionTokens = out
	}
}

func (t *tap) finish() {
	t.once.Do(func() {
		if t.sse && len(t.line) > 0 && !t.skipping {
			t.readLine(t.line) // a last line with no newline
		}
		if !t.sse && !t.tooBig && gjson.ValidBytes(t.buf) {
			t.takeAny(t.buf)
		}
		t.line, t.buf = nil, nil
		t.record(t.found)
	})
}
