// Package ollama is a small client for the parts of Ollama's own API the
// gateway needs: its version, the installed and loaded models, loading a
// model, and creating a copy of a model with a larger context.
package ollama

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Client talks to one Ollama server.
type Client struct {
	base *url.URL
	http *http.Client
}

// New returns a client for the Ollama server at base. Each call is bounded
// by its context; callers set the deadline.
func New(base *url.URL) *Client {
	return &Client{base: base, http: &http.Client{}}
}

// Model is one installed model.
type Model struct {
	Name         string
	Capabilities []string
	// ContextLength is the most the model was trained for, 0 if unknown.
	ContextLength int
	// Size is the model's size on disk in bytes.
	Size int64
}

// Has reports whether the model lists capability c.
func (m Model) Has(c string) bool {
	for _, x := range m.Capabilities {
		if x == c {
			return true
		}
	}
	return false
}

// Loaded is one model in memory.
type Loaded struct {
	Name          string
	ContextLength int
}

// StatusError is an answer from Ollama with a non-2xx status.
type StatusError struct {
	Status int
	Body   string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("the AI engine answered %d: %s", e.Status, e.Body)
}

func (c *Client) call(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base.JoinPath(path).String(), body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		return &StatusError{Status: resp.StatusCode, Body: strings.TrimSpace(string(data))}
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(data, out)
}

// Version returns Ollama's version string.
func (c *Client) Version(ctx context.Context) (string, error) {
	var v struct {
		Version string `json:"version"`
	}
	if err := c.call(ctx, http.MethodGet, "/api/version", nil, &v); err != nil {
		return "", err
	}
	return v.Version, nil
}

// Tags lists installed models.
func (c *Client) Tags(ctx context.Context) ([]Model, error) {
	var v struct {
		Models []struct {
			Name         string   `json:"name"`
			Size         int64    `json:"size"`
			Capabilities []string `json:"capabilities"`
			Details      struct {
				ContextLength int `json:"context_length"`
			} `json:"details"`
		} `json:"models"`
	}
	if err := c.call(ctx, http.MethodGet, "/api/tags", nil, &v); err != nil {
		return nil, err
	}
	out := make([]Model, 0, len(v.Models))
	for _, m := range v.Models {
		out = append(out, Model{Name: m.Name, Capabilities: m.Capabilities, ContextLength: m.Details.ContextLength, Size: m.Size})
	}
	return out, nil
}

// Details is what a model says about its context.
type Details struct {
	// ContextLength is the most the model was trained for, 0 if unknown.
	ContextLength int
	// BytesPerToken is about the memory each token of context takes, on the
	// high side: some models keep less. 0 if unknown.
	BytesPerToken float64
}

// Show reads a model's details.
func (c *Client) Show(ctx context.Context, name string) (Details, error) {
	var v struct {
		Info map[string]any `json:"model_info"`
	}
	if err := c.call(ctx, http.MethodPost, "/api/show", map[string]any{"model": name}, &v); err != nil {
		return Details{}, err
	}
	arch, _ := v.Info["general.architecture"].(string)
	num := func(key string) float64 {
		n, _ := v.Info[arch+"."+key].(float64)
		return n
	}
	d := Details{ContextLength: int(num("context_length"))}
	layers, heads, kv := num("block_count"), num("attention.head_count"), num("attention.head_count_kv")
	key, value := num("attention.key_length"), num("attention.value_length")
	if heads > 0 && key == 0 {
		key = num("embedding_length") / heads
	}
	if value == 0 {
		value = key
	}
	if kv > 0 && key > 0 {
		d.BytesPerToken = layers * kv * (key + value) * 2 // two bytes a number
	} else {
		// Some models don't say. 4 KB a layer is what common ones take;
		// qwen3.5:9b, which doesn't, was measured at 2.9.
		d.BytesPerToken = layers * 4096
	}
	return d, nil
}

// Ps lists the models in memory.
func (c *Client) Ps(ctx context.Context) ([]Loaded, error) {
	var v struct {
		Models []struct {
			Name          string `json:"name"`
			ContextLength int    `json:"context_length"`
		} `json:"models"`
	}
	if err := c.call(ctx, http.MethodGet, "/api/ps", nil, &v); err != nil {
		return nil, err
	}
	out := make([]Loaded, 0, len(v.Models))
	for _, m := range v.Models {
		out = append(out, Loaded{Name: m.Name, ContextLength: m.ContextLength})
	}
	return out, nil
}

// Load puts a model in memory without generating anything.
func (c *Client) Load(ctx context.Context, name string) error {
	return c.call(ctx, http.MethodPost, "/api/generate",
		map[string]any{"model": name, "prompt": "", "stream": false}, nil)
}

// Unload takes a model out of memory.
func (c *Client) Unload(ctx context.Context, name string) error {
	return c.call(ctx, http.MethodPost, "/api/generate",
		map[string]any{"model": name, "prompt": "", "stream": false, "keep_alive": 0}, nil)
}

// CreateWithContext makes model name as a copy of from with num_ctx set.
func (c *Client) CreateWithContext(ctx context.Context, name, from string, numCtx int) error {
	return c.call(ctx, http.MethodPost, "/api/create", map[string]any{
		"model":      name,
		"from":       from,
		"parameters": map[string]any{"num_ctx": numCtx},
		"stream":     false,
	}, nil)
}

// Progress is one step of a download.
type Progress struct {
	Status    string
	Completed int64
	Total     int64
}

// Pull downloads a model, calling progress with running totals summed over
// every layer. It returns when the download ends, fails or ctx is done.
func (c *Client) Pull(ctx context.Context, name string, progress func(Progress)) error {
	data, _ := json.Marshal(map[string]any{"model": name, "stream": true})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base.JoinPath("/api/pull").String(), bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
		return &StatusError{Status: resp.StatusCode, Body: strings.TrimSpace(string(b))}
	}
	layers := map[string][2]int64{}
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		var line struct {
			Status    string `json:"status"`
			Digest    string `json:"digest"`
			Total     int64  `json:"total"`
			Completed int64  `json:"completed"`
			Error     string `json:"error"`
		}
		if json.Unmarshal(sc.Bytes(), &line) != nil {
			continue
		}
		if line.Error != "" {
			return &StatusError{Status: 500, Body: line.Error}
		}
		if line.Digest != "" && line.Total > 0 {
			layers[line.Digest] = [2]int64{line.Completed, line.Total}
		}
		var p Progress
		p.Status = line.Status
		for _, l := range layers {
			p.Completed += l[0]
			p.Total += l[1]
		}
		if progress != nil {
			progress(p)
		}
	}
	return sc.Err()
}

// Delete removes an installed model.
func (c *Client) Delete(ctx context.Context, name string) error {
	return c.call(ctx, http.MethodDelete, "/api/delete", map[string]any{"model": name}, nil)
}

// progressReader reports how much of a body has been read.
type progressReader struct {
	r    io.Reader
	n    int64
	tick func(int64)
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	p.n += int64(n)
	if p.tick != nil {
		p.tick(p.n)
	}
	return n, err
}

// ImportFile makes model name from a GGUF file on this Mac: it hashes the
// file, hands it to Ollama, and creates the model. progress reports the
// stage ("checking" or "copying") with bytes done and total.
func (c *Client) ImportFile(ctx context.Context, name, path string, progress func(stage string, done, total int64)) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	total := st.Size()
	if progress == nil {
		progress = func(string, int64, int64) {}
	}

	h := sha256.New()
	if _, err := io.Copy(h, &progressReader{r: f, tick: func(n int64) { progress("checking", n, total) }}); err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	digest := "sha256:" + hex.EncodeToString(h.Sum(nil))
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}

	blobURL := c.base.JoinPath("/api/blobs/" + digest).String()
	head, _ := http.NewRequestWithContext(ctx, http.MethodHead, blobURL, nil)
	if resp, err := c.http.Do(head); err == nil {
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			body := &progressReader{r: f, tick: func(n int64) { progress("copying", n, total) }}
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, blobURL, body)
			if err != nil {
				return err
			}
			req.ContentLength = total
			resp, err := c.http.Do(req)
			if err != nil {
				return err
			}
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
			resp.Body.Close()
			if resp.StatusCode/100 != 2 {
				return &StatusError{Status: resp.StatusCode, Body: strings.TrimSpace(string(b))}
			}
		}
	} else {
		return err
	}
	return c.call(ctx, http.MethodPost, "/api/create", map[string]any{
		"model":  name,
		"files":  map[string]string{"model.gguf": digest},
		"stream": false,
	}, nil)
}

// AtLeast reports whether version v is at least min. Both are dotted
// numbers; anything after a '-' or '+' is ignored, and a missing part
// counts as 0. An unreadable v counts as too old.
func AtLeast(v, min string) bool {
	a, ok := parts(v)
	if !ok {
		return false
	}
	b, _ := parts(min)
	for i := 0; i < 3; i++ {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return true
}

func parts(v string) ([3]int, bool) {
	var out [3]int
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v = v[:i]
	}
	if v == "" {
		return out, false
	}
	for i, p := range strings.SplitN(v, ".", 3) {
		n, err := strconv.Atoi(p)
		if err != nil {
			return out, false
		}
		out[i] = n
	}
	return out, true
}

// DefaultTimeout bounds a quick call such as a version check or a list.
const DefaultTimeout = 4 * time.Second
