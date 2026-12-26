package cloud

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"aigate/internal/cloak"
)

// Finder looks for names and other details the patterns cannot see. The
// local model is the real one.
type Finder func(ctx context.Context, text string) ([]cloak.Item, error)

// ErrNeedsText means the request has images, audio or files, which cannot
// be scrubbed.
var ErrNeedsText = errors.New("only text can be sent to an online model")

// structural fields are never scrubbed: they are not free text, and
// changing them would break the request.
var structural = map[string]bool{"role": true, "name": true, "tool_call_id": true, "type": true, "id": true}

// Prepared is a request ready to show and send.
type Prepared struct {
	Redactor     *cloak.Redactor
	Body         []byte // what goes to the service
	Preview      []PreviewMessage
	Model        string // without the prefix
	Stream       bool   // the app asked for a stream
	NamesChecked bool
}

// Prepare scrubs a chat request. model is the name without the prefix.
// find may be nil; then names are not checked.
func Prepare(ctx context.Context, body []byte, model string, find Finder) (*Prepared, error) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var req map[string]any
	if err := dec.Decode(&req); err != nil {
		return nil, fmt.Errorf("the request body is not valid JSON")
	}
	msgs, ok := req["messages"].([]any)
	if !ok || len(msgs) == 0 {
		return nil, fmt.Errorf("the request has no messages")
	}
	var texts []string
	if err := collect(msgs, &texts); err != nil {
		return nil, err
	}
	p := &Prepared{Model: model, Redactor: cloak.New(texts...)}
	if find != nil {
		items, err := find(ctx, strings.Join(texts, "\n\n"))
		if err == nil {
			p.Redactor.AddItems(items)
			p.NamesChecked = true
		}
	}
	for i, m := range msgs {
		msgs[i] = scrub(m, p.Redactor)
	}
	for _, m := range msgs {
		mm, _ := m.(map[string]any)
		role, _ := mm["role"].(string)
		var parts []string
		collect([]any{mm}, &parts) //nolint:errcheck // already checked above
		p.Preview = append(p.Preview, PreviewMessage{Role: role, Text: strings.Join(parts, "\n")})
	}
	p.Stream, _ = req["stream"].(bool)
	req["messages"] = msgs
	req["model"] = model
	req["stream"] = false
	delete(req, "stream_options")
	if p.Body, _ = json.Marshal(req); p.Body == nil {
		return nil, fmt.Errorf("the request could not be prepared")
	}
	return p, nil
}

// collect gathers every free-text string, and refuses parts that are not
// text.
func collect(v any, out *[]string) error {
	switch t := v.(type) {
	case string:
		if t != "" {
			*out = append(*out, t)
		}
	case []any:
		for _, x := range t {
			if err := collect(x, out); err != nil {
				return err
			}
		}
	case map[string]any:
		if typ, _ := t["type"].(string); typ != "" && typ != "text" && typ != "function" {
			if _, isPart := t["text"]; !isPart {
				return ErrNeedsText
			}
		}
		for k, x := range t {
			if structural[k] {
				continue
			}
			if err := collect(x, out); err != nil {
				return err
			}
		}
	}
	return nil
}

func scrub(v any, r *cloak.Redactor) any {
	switch t := v.(type) {
	case string:
		return r.Scrub(t)
	case []any:
		for i := range t {
			t[i] = scrub(t[i], r)
		}
	case map[string]any:
		for k := range t {
			if !structural[k] {
				t[k] = scrub(t[k], r)
			}
		}
	}
	return v
}

// Finish puts the details back into the service's reply and names the
// model as the app asked for it.
func (p *Prepared) Finish(raw []byte) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var resp map[string]any
	if err := dec.Decode(&resp); err != nil {
		return nil, fmt.Errorf("the online service's answer was not JSON")
	}
	if choices, ok := resp["choices"].([]any); ok {
		for _, c := range choices {
			if cm, ok := c.(map[string]any); ok {
				if msg, ok := cm["message"].(map[string]any); ok {
					restore(msg, p.Redactor)
				}
			}
		}
	}
	resp["model"] = Prefix + p.Model
	return json.Marshal(resp)
}

func restore(v any, r *cloak.Redactor) any {
	switch t := v.(type) {
	case string:
		return r.Restore(t)
	case []any:
		for i := range t {
			t[i] = restore(t[i], r)
		}
	case map[string]any:
		for k := range t {
			if !structural[k] {
				t[k] = restore(t[k], r)
			}
		}
	}
	return v
}

// AsStream turns a whole reply into the server-sent events an app expects
// when it asked to stream: one chunk with the full message, a usage chunk,
// then [DONE].
func AsStream(reply []byte) []byte {
	var r struct {
		ID      string          `json:"id"`
		Created json.Number     `json:"created"`
		Model   string          `json:"model"`
		Usage   json.RawMessage `json:"usage"`
		Choices []struct {
			Index        int            `json:"index"`
			Message      map[string]any `json:"message"`
			FinishReason any            `json:"finish_reason"`
		} `json:"choices"`
	}
	_ = json.Unmarshal(reply, &r)
	if r.Created == "" {
		r.Created = "0"
	}
	var b bytes.Buffer
	event := func(v any) {
		j, _ := json.Marshal(v)
		b.WriteString("data: ")
		b.Write(j)
		b.WriteString("\n\n")
	}
	base := func() map[string]any {
		return map[string]any{"id": r.ID, "object": "chat.completion.chunk", "created": r.Created, "model": r.Model}
	}
	for _, c := range r.Choices {
		delta := map[string]any{}
		for k, v := range c.Message {
			delta[k] = v
		}
		if tcs, ok := delta["tool_calls"].([]any); ok {
			for i, tc := range tcs {
				if m, ok := tc.(map[string]any); ok {
					m["index"] = i
				}
			}
		}
		ev := base()
		ev["choices"] = []any{map[string]any{"index": c.Index, "delta": delta, "finish_reason": c.FinishReason}}
		event(ev)
	}
	if len(r.Usage) > 0 && string(r.Usage) != "null" {
		ev := base()
		ev["choices"] = []any{}
		ev["usage"] = r.Usage
		event(ev)
	}
	b.WriteString("data: [DONE]\n\n")
	return b.Bytes()
}
