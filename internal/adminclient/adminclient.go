// Package adminclient talks to a running gateway's /admin routes, as the
// desktop apps do. It finds the gateway through gateway.json and uses the
// admin secret written for this run.
package adminclient

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"aigate/internal/runfile"
)

// ErrNotRunning means no gateway answered.
var ErrNotRunning = errors.New("the gateway is not running")

// Client is a handle on the gateway that owns one state folder.
type Client struct {
	Dir  string
	HTTP *http.Client
}

// New returns a client for the gateway using state folder dir.
func New(dir string) *Client {
	return &Client{Dir: dir, HTTP: &http.Client{Timeout: 10 * time.Second}}
}

// Running reports whether gateway.json names a live process.
func (c *Client) Running() bool { return runfile.Running(c.Dir) }

func (c *Client) request(ctx context.Context, method, path string, body any) (*http.Request, error) {
	port, err := runfile.ReadPort(c.Dir)
	if err != nil {
		return nil, ErrNotRunning
	}
	secret, err := runfile.ReadSecret(c.Dir)
	if err != nil {
		return nil, ErrNotRunning
	}
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://127.0.0.1:"+strconv.Itoa(port)+path, r)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Admin-Secret", secret)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return req, nil
}

// Error is a refusal from the gateway, with its message.
type Error struct {
	Status  int
	Message string
}

func (e *Error) Error() string { return e.Message }

func readError(resp *http.Response) error {
	// Most routes answer {"error":{"message"}}; the pool routes answer the
	// flat {"code","message"}. Either way the gateway's words are kept.
	var v struct {
		Error   struct{ Message string } `json:"error"`
		Message string                   `json:"message"`
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	if json.Unmarshal(b, &v) == nil {
		if v.Error.Message != "" {
			return &Error{Status: resp.StatusCode, Message: v.Error.Message}
		}
		if v.Message != "" {
			return &Error{Status: resp.StatusCode, Message: v.Message}
		}
	}
	return &Error{Status: resp.StatusCode, Message: fmt.Sprintf("the gateway answered %d", resp.StatusCode)}
}

func (c *Client) call(ctx context.Context, method, path string, in, out any) error {
	req, err := c.request(ctx, method, path, in)
	if err != nil {
		return err
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return ErrNotRunning
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return readError(resp)
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// Status is Ollama's state and the chat models.
type Status struct {
	// ChosenModel is the model in use, wherever it is; "" while none is chosen.
	ChosenModel string `json:"chosen_model"`
	Ollama      struct {
		OK      bool   `json:"ok"`
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"ollama"`
	Models       []string `json:"models"`
	DefaultModel string   `json:"default_model"`
}

// Pending is an app waiting for approval.
type Pending struct {
	UserCode string    `json:"user_code"`
	AppName  string    `json:"app_name"`
	Expires  time.Time `json:"expires_at"`
	Replaces bool      `json:"replaces"`
}

// App is a connected app.
type App struct {
	ID         string     `json:"id"`
	AppName    string     `json:"app_name"`
	LastUsedAt *time.Time `json:"last_used_at"`
	Revoked    bool       `json:"revoked"`
	Jobs       bool       `json:"jobs"` // it may run jobs
}

// Model is an installed model.
type Model struct {
	Name      string `json:"name"`
	SizeBytes int64  `json:"size_bytes"`
	Default   bool   `json:"default"`
	Room      *Room  `json:"room,omitempty"`
}

// Room is how much a model can take in at once, in tokens, and the choices.
// There are none while it runs on several computers together.
type Room struct {
	Tokens    int `json:"tokens"`
	Automatic int `json:"automatic"`
	Chosen    int `json:"chosen"` // 0 for Automatic
	Options   []struct {
		Tokens int  `json:"tokens"`
		Fits   bool `json:"fits"`
	} `json:"options"`
}

// Choice is a recommended model.
type Choice struct {
	Name        string  `json:"name"`
	Tier        string  `json:"tier"`
	SizeGB      float64 `json:"size_gb"`
	MinMemoryGB int     `json:"min_memory_gb"`
	Note        string  `json:"note"`
}

// System is this computer and the recommended models.
type System struct {
	System struct {
		Chip     string `json:"chip"`
		MemoryGB int    `json:"memory_gb"`
	} `json:"system"`
	Choices     []Choice `json:"choices"`
	Recommended *Choice  `json:"recommended"`
}

func (c *Client) Status(ctx context.Context) (Status, error) {
	var s Status
	return s, c.call(ctx, http.MethodGet, "/admin/status", nil, &s)
}

func (c *Client) Pending(ctx context.Context) ([]Pending, error) {
	var p []Pending
	return p, c.call(ctx, http.MethodGet, "/admin/pending", nil, &p)
}

func (c *Client) Apps(ctx context.Context) ([]App, error) {
	var a []App
	return a, c.call(ctx, http.MethodGet, "/admin/apps", nil, &a)
}

func (c *Client) Models(ctx context.Context) ([]Model, error) {
	var m []Model
	return m, c.call(ctx, http.MethodGet, "/admin/models", nil, &m)
}

func (c *Client) System(ctx context.Context) (System, error) {
	var s System
	return s, c.call(ctx, http.MethodGet, "/admin/system", nil, &s)
}

func (c *Client) Approve(ctx context.Context, code string) error {
	return c.call(ctx, http.MethodPost, "/admin/pending/"+code+"/approve", nil, nil)
}

func (c *Client) Deny(ctx context.Context, code string) error {
	return c.call(ctx, http.MethodPost, "/admin/pending/"+code+"/deny", nil, nil)
}

// NewApp is an app connected by hand. Key is given once and cannot be read
// again.
type NewApp struct {
	ID      string `json:"id"`
	AppName string `json:"app_name"`
	Address string `json:"address"`
	Key     string `json:"key"`
}

// AddApp makes a key for an app that has no Connect Trace button.
func (c *Client) AddApp(ctx context.Context, name string) (NewApp, error) {
	var a NewApp
	return a, c.call(ctx, http.MethodPost, "/admin/apps", map[string]string{"name": name}, &a)
}

func (c *Client) Revoke(ctx context.Context, id string) error {
	return c.call(ctx, http.MethodPost, "/admin/apps/"+id+"/revoke", nil, nil)
}

func (c *Client) SetDefault(ctx context.Context, model string) error {
	return c.call(ctx, http.MethodPost, "/admin/default-model", map[string]string{"model": model}, nil)
}

// Progress is one line of a download's progress.
type Progress struct {
	Status  string  `json:"status"`
	Percent float64 `json:"percent"`
	Done    bool    `json:"done"`
	Error   string  `json:"error"`
}

// Pull downloads a model, calling progress for each step. It returns when
// the download ends, fails or ctx is done.
func (c *Client) Pull(ctx context.Context, model string, progress func(Progress)) error {
	req, err := c.request(ctx, http.MethodPost, "/admin/models/pull", map[string]string{"model": model})
	if err != nil {
		return err
	}
	resp, err := (&http.Client{}).Do(req) // no timeout: downloads take a while
	if err != nil {
		return ErrNotRunning
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return readError(resp)
	}
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		var p Progress
		if json.Unmarshal(sc.Bytes(), &p) != nil {
			continue
		}
		if p.Error != "" {
			return &Error{Message: p.Error}
		}
		if progress != nil {
			progress(p)
		}
		if p.Done {
			return nil
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	return errors.New("the download stopped")
}

// Download is the gateway's background download.
type Download struct {
	Model    string  `json:"model"`
	Percent  float64 `json:"percent"`
	Status   string  `json:"status"`
	Active   bool    `json:"active"`
	Error    string  `json:"error"`
	Finished string  `json:"finished"`
	Queued   string  `json:"queued"`
}

// Downloads returns the background download's state.
func (c *Client) Downloads(ctx context.Context) (Download, error) {
	var d Download
	return d, c.call(ctx, http.MethodGet, "/admin/downloads", nil, &d)
}

// StartDownload starts model downloading in the gateway's background.
func (c *Client) StartDownload(ctx context.Context, model string, makeDefault bool) error {
	return c.call(ctx, http.MethodPost, "/admin/downloads", map[string]any{"model": model, "make_default": makeDefault}, nil)
}

// CancelDownload stops the background download.
func (c *Client) CancelDownload(ctx context.Context) error {
	return c.call(ctx, http.MethodPost, "/admin/downloads/cancel", map[string]any{}, nil)
}

// SetRoom chooses a model's room in tokens, 0 for Automatic.
func (c *Client) SetRoom(ctx context.Context, model string, tokens int) error {
	return c.call(ctx, http.MethodPost, "/admin/models/room", map[string]any{"model": model, "tokens": tokens}, nil)
}

// DeleteModel removes an installed model.
func (c *Client) DeleteModel(ctx context.Context, model string) error {
	return c.call(ctx, http.MethodPost, "/admin/models/delete", map[string]string{"model": model}, nil)
}

// Try asks the model in use one question and returns its answer.
func (c *Client) Try(ctx context.Context, prompt string) (model, reply string, err error) {
	var v struct{ Model, Reply string }
	err = c.call(ctx, http.MethodPost, "/admin/try", map[string]string{"prompt": prompt}, &v)
	return v.Model, v.Reply, err
}

// Engine is the state of Trace Engine's own copy of Ollama.
type Engine struct {
	Installed  bool    `json:"installed"`
	Running    bool    `json:"running"`
	Active     bool    `json:"active"`
	Stage      string  `json:"stage"`
	Percent    float64 `json:"percent"`
	Error      string  `json:"error"`
	DownloadMB int     `json:"download_mb"`
}

func (c *Client) Engine(ctx context.Context) (Engine, error) {
	var e Engine
	return e, c.call(ctx, http.MethodGet, "/admin/engine", nil, &e)
}

// InstallEngine starts installing Trace Engine's own copy of Ollama.
func (c *Client) InstallEngine(ctx context.Context) error {
	return c.call(ctx, http.MethodPost, "/admin/engine/install", map[string]any{}, nil)
}

// Request, Call and ReadError are for an edition's own calls to the
// gateway (see server.Extension), made the way this client makes its own.

// Request builds a request to the gateway's admin API, with the secret.
func (c *Client) Request(ctx context.Context, method, path string, body any) (*http.Request, error) {
	return c.request(ctx, method, path, body)
}

// Call sends in to path as JSON and reads the answer into out.
func (c *Client) Call(ctx context.Context, method, path string, in, out any) error {
	return c.call(ctx, method, path, in, out)
}

// ReadError is the gateway's refusal in resp, as an *Error.
func ReadError(resp *http.Response) error { return readError(resp) }
