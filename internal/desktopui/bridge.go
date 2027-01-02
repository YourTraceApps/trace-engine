// Package desktopui is the Windows and Linux app's windows: one set of web
// pages, shown in the system's web view, and the Bridge they call. The pages
// talk to Trace Engine only through the Bridge's functions, bound inside the
// app; nothing is served over the network.
package desktopui

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"aigate/internal/adminclient"
	"aigate/internal/brand"
	"aigate/internal/desktop"
	"aigate/internal/farapps"

	"rsc.io/qr"
)

// Bridge is what the pages can ask the app to do.
type Bridge struct {
	Client  *adminclient.Client
	Dir     string
	OS      string // "windows" or "linux"
	OpenURL func(string)
	Close   func()
	// OpenWindow opens another of the app's windows ("setup", "settings",
	// "try", "approve", or one an extension added), on tab when it has
	// one ("" for none).
	OpenWindow func(view, tab string)

	// Start runs this program again with other arguments, for a window.
	Start func(args ...string) error

	mu          sync.Mutex
	farApps     *farapps.Apps
	sys         *adminclient.System
	approve     ApproveState
	cancel      context.CancelFunc
	hello       HelloState
	helloCancel context.CancelFunc
	around      AroundView
	aroundGen   int                // which browse may write around
	aroundStop  context.CancelFunc // nil while not browsing
	stretch     string             // what the Activity page looks at
	stretchApp  string
}

// The web view runs bound functions on its UI thread, so anything that
// waits on another computer runs in the background: looking for nearby
// computers, saying hello and approving. The page starts them and reads how
// they are getting on.

// HelloState is a hello that is running or has finished. Seq tells one run
// from the next.
type HelloState struct {
	Seq    int    `json:"seq"`
	ID     string `json:"id"`
	Active bool   `json:"active"`
	Code   string `json:"code"`
	Error  string `json:"error"`
}

// ApproveState is the adding of a computer that is running: approving can
// wait a couple of minutes for the other computer to confirm, so it runs in
// the background and the page reads how it is getting on. Seq tells one run
// from the next.
type ApproveState struct {
	Seq    int    `json:"seq"`
	ID     string `json:"id"`
	Active bool   `json:"active"`
	Error  string `json:"error"`
}

// State is everything a page shows, fetched in one call.
type State struct {
	GatewayUp bool                   `json:"gateway_up"`
	Status    *adminclient.Status    `json:"status"`
	Models    []adminclient.Model    `json:"models"`
	Apps      []adminclient.App      `json:"apps"`
	Pending   []adminclient.Pending  `json:"pending"`
	System    *adminclient.System    `json:"system"`
	Download  *adminclient.Download  `json:"download"`
	Engine    *adminclient.Engine    `json:"engine"`
	Pool      *adminclient.PoolState `json:"pool"`
	// Jobs is the jobs given to this computer, newest first.
	Jobs []adminclient.Job `json:"jobs"`
	// Activity is the history for the stretch and app the page chose.
	Activity *adminclient.Activity `json:"activity"`
	// Requests is what apps asked lately, newest first.
	Requests []adminclient.Request `json:"requests"`
	// Where is where each installed and recommended model would run, for
	// the Models tab. Empty when the gateway cannot say.
	Where []adminclient.ModelWhere `json:"where"`
	// Bigger is the models too big for this computer's memory.
	Bigger      *adminclient.Bigger `json:"bigger"`
	Approving   ApproveState        `json:"approving"`
	Hello       HelloState          `json:"hello"`
	SetupDone   bool                `json:"setup_done"`
	OpenAtLogin bool                `json:"open_at_login"`
	Version     string              `json:"version"`
	OS          string              `json:"os"`
}

func ctx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 10*time.Second)
}

// State returns the current state for the pages.
func (b *Bridge) State() State {
	c, cancel := ctx()
	defer cancel()
	s := State{SetupDone: SetupDone(b.Dir), OpenAtLogin: desktop.OpensAtLogin(), Version: brand.Version, OS: b.OS,
		Models: []adminclient.Model{}, Apps: []adminclient.App{}, Pending: []adminclient.Pending{}}
	st, err := b.Client.Status(c)
	if err != nil {
		return s
	}
	s.GatewayUp, s.Status = true, &st
	if p, err := b.Client.Pending(c); err == nil && p != nil {
		s.Pending = p
	}
	if a, err := b.Client.Apps(c); err == nil {
		for _, x := range a {
			if !x.Revoked {
				s.Apps = append(s.Apps, x)
			}
		}
	}
	if st.Ollama.OK {
		if m, err := b.Client.Models(c); err == nil && m != nil {
			s.Models = m
		}
	}
	if d, err := b.Client.Downloads(c); err == nil {
		s.Download = &d
	}
	if g, err := b.Client.Bigger(c); err == nil {
		s.Bigger = &g
	}
	if e, err := b.Client.Engine(c); err == nil {
		s.Engine = &e
	}
	if p, err := b.Client.Pool(c); err == nil {
		s.Pool = &p
	}
	s.Jobs = []adminclient.Job{}
	if j, err := b.Client.Jobs(c); err == nil && j != nil {
		s.Jobs = j
	}
	b.mu.Lock()
	stretch, app := b.stretch, b.stretchApp
	b.mu.Unlock()
	if stretch == "" {
		stretch = "today"
	}
	if a, err := b.Client.Activity(c, stretch, app); err == nil {
		s.Activity = &a
	}
	s.Requests = []adminclient.Request{}
	if q, err := b.Client.Requests(c); err == nil && q != nil {
		s.Requests = q
	}
	b.mu.Lock()
	s.Approving = b.approve
	s.Hello = b.hello
	sys := b.sys
	b.mu.Unlock()
	if sys == nil {
		if got, err := b.Client.System(c); err == nil {
			sys = &got
			b.mu.Lock()
			b.sys = sys
			b.mu.Unlock()
		}
	}
	s.System = sys
	s.Where = []adminclient.ModelWhere{}
	var names []string
	for _, m := range s.Models {
		names = append(names, m.Name)
	}
	if sys != nil {
		for _, ch := range sys.Choices {
			names = append(names, ch.Name)
		}
	}
	if len(names) > 0 && st.Ollama.OK {
		if w, err := b.Client.Where(c, names); err == nil && w != nil {
			s.Where = w
		}
	}
	return s
}

func (b *Bridge) do(f func(context.Context) error) error {
	c, cancel := ctx()
	defer cancel()
	return f(c)
}

// InstallEngine sets up Trace Engine's own copy of Ollama, in the background.
func (b *Bridge) InstallEngine() error {
	return b.do(func(c context.Context) error { return b.Client.InstallEngine(c) })
}

func (b *Bridge) SetDefault(name string) error {
	return b.do(func(c context.Context) error { return b.Client.SetDefault(c, name) })
}

func (b *Bridge) StartDownload(name string, makeDefault bool) error {
	return b.do(func(c context.Context) error { return b.Client.StartDownload(c, name, makeDefault) })
}

func (b *Bridge) CancelDownload() error {
	return b.do(func(c context.Context) error { return b.Client.CancelDownload(c) })
}

// SetRoom chooses a model's room in tokens, 0 for Automatic.
func (b *Bridge) SetRoom(name string, tokens int) error {
	return b.do(func(c context.Context) error { return b.Client.SetRoom(c, name, tokens) })
}

func (b *Bridge) DeleteModel(name string) error {
	return b.do(func(c context.Context) error { return b.Client.DeleteModel(c, name) })
}

// CheckBigger finds the bigger models that suit this computer, in the
// gateway's background.
func (b *Bridge) CheckBigger() error {
	return words(b.do(func(c context.Context) error { return b.Client.BiggerDo(c, "check", "", false) }))
}

// CancelBigger stops that check, or a bigger model's download.
func (b *Bridge) CancelBigger() error {
	return words(b.do(func(c context.Context) error { return b.Client.BiggerDo(c, "cancel", "", false) }))
}

// DownloadBigger gets a bigger model. The page has shown its licence note.
func (b *Bridge) DownloadBigger(name string) error {
	return words(b.do(func(c context.Context) error { return b.Client.BiggerDo(c, "download", name, true) }))
}

// DeleteBigger removes a bigger model. It can take a while, so it runs in
// the background and the page sees the model go.
func (b *Bridge) DeleteBigger(name string) {
	go func() {
		c, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		_ = b.Client.BiggerDo(c, "delete", name, false)
	}()
}

func (b *Bridge) Revoke(id string) error {
	return b.do(func(c context.Context) error { return b.Client.Revoke(c, id) })
}

// AddApp makes a key for an app that has no Connect Trace button.
func (b *Bridge) AddApp(name string) (adminclient.NewApp, error) {
	c, cancel := ctx()
	defer cancel()
	return b.Client.AddApp(c, name)
}

func (b *Bridge) Approve(code string) error {
	return b.do(func(c context.Context) error { return b.Client.Approve(c, code) })
}

func (b *Bridge) Deny(code string) error {
	return b.do(func(c context.Context) error { return b.Client.Deny(c, code) })
}

// words is what a person is told about a failed call: the gateway's own
// message, as it said it.
func words(err error) error {
	if errors.Is(err, adminclient.ErrNotRunning) {
		return errors.New("Trace Engine isn't running.")
	}
	return err
}

// Pool returns this computer and the computers working with it.
func (b *Bridge) Pool() (adminclient.PoolState, error) {
	c, cancel := ctx()
	defer cancel()
	p, err := b.Client.Pool(c)
	return p, words(err)
}

// SetRules changes what this computer shares: any of share, only_idle,
// not_on_battery, max_memory_pct.
func (b *Bridge) SetRules(ch adminclient.RulesChange) error {
	return words(b.do(func(c context.Context) error { return b.Client.SetRules(c, ch) }))
}

// ShowActivity chooses the stretch of time and the app ("" for all) the
// Activity page looks at.
func (b *Bridge) ShowActivity(stretch, app string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.stretch, b.stretchApp = stretch, app
}

// ClearActivity forgets the history.
func (b *Bridge) ClearActivity() error {
	c, cancel := ctx()
	defer cancel()
	return b.Client.ClearActivity(c)
}

// SetJobs says whether this computer runs jobs for the others.
func (b *Bridge) SetJobs(on bool) error {
	return words(b.do(func(c context.Context) error { return b.Client.SetJobs(c, on) }))
}

// SetAppJobs says whether a connected app may run jobs.
func (b *Bridge) SetAppJobs(id string, allowed bool) error {
	return words(b.do(func(c context.Context) error { return b.Client.SetAppJobs(c, id, allowed) }))
}

// PauseSharing stops this computer taking work for an hour.
func (b *Bridge) PauseSharing() error {
	return words(b.do(func(c context.Context) error { return b.Client.PauseSharing(c) }))
}

// ResumeSharing ends a pause.
func (b *Bridge) ResumeSharing() error {
	return words(b.do(func(c context.Context) error { return b.Client.ResumeSharing(c) }))
}

// OpenJoin starts waiting to be added by another computer.
func (b *Bridge) OpenJoin() error {
	return words(b.do(func(c context.Context) error { return b.Client.OpenJoin(c) }))
}

// CloseJoin stops waiting.
func (b *Bridge) CloseJoin() error {
	return words(b.do(func(c context.Context) error { return b.Client.CloseJoin(c) }))
}

// ConfirmJoin confirms the code the person was looking at.
func (b *Bridge) ConfirmJoin(code string) error {
	return words(b.do(func(c context.Context) error { return b.Client.ConfirmJoin(c, code) }))
}

// RejectJoin says the codes didn't match.
func (b *Bridge) RejectJoin() error {
	return words(b.do(func(c context.Context) error { return b.Client.RejectJoin(c) }))
}

// OpenPhonePairing starts the window for adding a phone or laptop. The link
// for the QR code comes back with the next state read.
func (b *Bridge) OpenPhonePairing() error {
	return words(b.do(func(c context.Context) error {
		_, err := b.Client.OpenPhonePairing(c)
		return err
	}))
}

// ClosePhonePairing closes the window.
func (b *Bridge) ClosePhonePairing() error {
	return words(b.do(func(c context.Context) error { return b.Client.ClosePhonePairing(c) }))
}

// AllowPhone confirms the code the person was looking at.
func (b *Bridge) AllowPhone(code string) error {
	return words(b.do(func(c context.Context) error { return b.Client.AllowPhone(c, code) }))
}

// RejectPhone says the codes didn't match.
func (b *Bridge) RejectPhone() error {
	return words(b.do(func(c context.Context) error { return b.Client.RejectPhone(c) }))
}

// RemovePhone takes a phone or laptop out of the group.
func (b *Bridge) RemovePhone(id string) error {
	return words(b.do(func(c context.Context) error { return b.Client.RemovePhone(c, id) }))
}

// PhoneQR draws the pairing link as a QR code, a PNG data URL: black and
// white only, scaled in whole pixels, with a four-module white border. The
// link is never shown as text.
func (b *Bridge) PhoneQR(link string) (string, error) {
	if link == "" {
		return "", errors.New("There is nothing to draw.")
	}
	code, err := qr.Encode(link, qr.M)
	if err != nil {
		return "", errors.New("Couldn't draw the code. Try again.")
	}
	const scale, quiet = 8, 4
	side := (code.Size + 2*quiet) * scale
	img := image.NewGray(image.Rect(0, 0, side, side))
	for i := range img.Pix {
		img.Pix[i] = 0xff
	}
	for y := 0; y < code.Size; y++ {
		for x := 0; x < code.Size; x++ {
			if !code.Black(x, y) {
				continue
			}
			for dy := 0; dy < scale; dy++ {
				for dx := 0; dx < scale; dx++ {
					img.SetGray((x+quiet)*scale+dx, (y+quiet)*scale+dy, color.Gray{})
				}
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return "", errors.New("Couldn't draw the code. Try again.")
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes()), nil
}

// StartAround starts looking at the computers on this network, in the
// background, until StopAround. Around returns what was found so far.
func (b *Bridge) StartAround() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.aroundStop != nil {
		return
	}
	c, cancel := context.WithCancel(context.Background())
	b.aroundStop = cancel
	b.aroundGen++
	b.around = emptyAround()
	go b.browse(c, b.aroundGen)
}

// StopAround stops looking and forgets what was found.
func (b *Bridge) StopAround() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.aroundStop != nil {
		b.aroundStop()
		b.aroundStop = nil
	}
	b.aroundGen++
	b.around = emptyAround()
}

// AroundView is the computers on this network, for the page. Looked is
// false until the first look is over.
type AroundView struct {
	Looked    bool                         `json:"looked"`
	Computers []adminclient.NearbyComputer `json:"computers"`
	Others    []adminclient.NearbyComputer `json:"others"`
}

func emptyAround() AroundView {
	return AroundView{Computers: []adminclient.NearbyComputer{}, Others: []adminclient.NearbyComputer{}}
}

// aroundEvery is how long browse rests between looks; each look itself
// takes about two seconds in the gateway. A computer stays listed for
// aroundKeep after it was last seen, since an announcement can go missing.
const (
	aroundEvery = time.Second
	aroundKeep  = 20 * time.Second
)

func (b *Bridge) browse(c context.Context, gen int) {
	seen := map[string]time.Time{}
	merge := func(now, old []adminclient.NearbyComputer, gone map[string]bool) []adminclient.NearbyComputer {
		out := append([]adminclient.NearbyComputer{}, now...)
		have := map[string]bool{}
		for _, x := range now {
			have[x.ID], seen[x.ID] = true, time.Now()
		}
		for _, x := range old {
			if !have[x.ID] && !gone[x.Name] && time.Since(seen[x.ID]) < aroundKeep {
				out = append(out, x)
			}
		}
		sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
		return out
	}
	for {
		lc, cancel := context.WithTimeout(c, 10*time.Second)
		found, err := b.Client.Around(lc)
		cancel()
		if c.Err() != nil {
			return
		}
		b.mu.Lock()
		if err == nil && b.aroundGen == gen {
			ready := merge(found.Computers, b.around.Computers, nil)
			names := map[string]bool{}
			for _, x := range ready {
				names[x.Name] = true
			}
			b.around = AroundView{Looked: true, Computers: ready, Others: merge(found.Others, b.around.Others, names)}
		}
		b.mu.Unlock()
		t := time.NewTimer(aroundEvery)
		select {
		case <-c.Done():
			t.Stop()
			return
		case <-t.C:
		}
	}
}

// Around returns the computers found so far, at once.
func (b *Bridge) Around() AroundView {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.around
}

// SetFindable says whether other computers on the network can find this one.
func (b *Bridge) SetFindable(on bool) error {
	return words(b.do(func(c context.Context) error { return b.Client.SetFindable(c, on) }))
}

// StopJob stops a job given to this computer.
func (b *Bridge) StopJob(id string) error {
	return words(b.do(func(c context.Context) error { return b.Client.StopJob(c, id) }))
}

// Hello starts asking a waiting computer to show a code and returns at once
// with a number for this run; State's Hello has the code or the problem.
func (b *Bridge) Hello(id string) int {
	c, cancel := context.WithCancel(context.Background())
	b.mu.Lock()
	if b.helloCancel != nil {
		b.helloCancel()
	}
	b.helloCancel = cancel
	seq := b.hello.Seq + 1
	b.hello = HelloState{Seq: seq, ID: id, Active: true}
	b.mu.Unlock()
	go func() {
		code, err := b.Client.Hello(c, id)
		cancelled := c.Err() != nil
		cancel()
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.hello.Seq != seq {
			return
		}
		b.hello.Active = false
		switch {
		case cancelled:
		case err != nil:
			b.hello.Error = words(err).Error()
		default:
			b.hello.Code = code
		}
	}()
	return seq
}

// CancelHello stops waiting for a hello.
func (b *Bridge) CancelHello() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.helloCancel != nil {
		b.helloCancel()
	}
	b.hello.Active = false
}

// WakeComputer wakes one that is asleep.
func (b *Bridge) WakeComputer(id string) error {
	return words(b.do(func(c context.Context) error { return b.Client.WakeComputer(c, id) }))
}

// RemoveComputer takes a computer out of the group.
func (b *Bridge) RemoveComputer(id string) error {
	return words(b.do(func(c context.Context) error { return b.Client.RemoveComputer(c, id) }))
}

// ApprovePool starts adding the computer that said hello and returns at
// once with a number for this run; State's Approving says how it is going.
func (b *Bridge) ApprovePool(id string) int {
	c, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	b.mu.Lock()
	if b.cancel != nil {
		b.cancel()
	}
	b.cancel = cancel
	seq := b.approve.Seq + 1
	b.approve = ApproveState{Seq: seq, ID: id, Active: true}
	b.mu.Unlock()
	go func() {
		err := b.Client.ApprovePool(c, id)
		ctxErr := c.Err() // before cancel() below makes it always "canceled"
		cancel()
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.approve.Seq != seq {
			return
		}
		b.approve.Active = false
		switch {
		case err == nil, errors.Is(ctxErr, context.Canceled):
		case errors.Is(ctxErr, context.DeadlineExceeded):
			b.approve.Error = "The other computer didn't confirm in time. Try again."
		default:
			b.approve.Error = words(err).Error()
		}
	}()
	return seq
}

// CancelApprove stops waiting for the other computer.
func (b *Bridge) CancelApprove() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.cancel != nil {
		b.cancel()
	}
	b.approve.Active = false
}

// Try asks the model in use a question.
func (b *Bridge) Try(prompt string) (map[string]string, error) {
	c, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()
	model, reply, err := b.Client.Try(c, prompt)
	if err != nil {
		return nil, err
	}
	return map[string]string{"model": model, "reply": reply}, nil
}

// Search looks on Hugging Face. Only the search words leave the computer.
func (b *Bridge) Search(text, use string, everyone bool) ([]desktop.Found, error) {
	if text == "" {
		text = desktop.UseCaseQuery(use)
	}
	mem := 16
	b.mu.Lock()
	if b.sys != nil && b.sys.System.MemoryGB > 0 {
		mem = b.sys.System.MemoryGB
	}
	b.mu.Unlock()
	c, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	found, err := desktop.Search(c, text, mem, everyone)
	if found == nil {
		found = []desktop.Found{}
	}
	if len(found) > 8 {
		found = found[:8]
	}
	return found, err
}

// LinkName turns a pasted link into a model name, or "".
func (b *Bridge) LinkName(text string) string { return desktop.ModelNameFromLink(text) }

func (b *Bridge) SetOpenAtLogin(on bool) error { return desktop.SetOpensAtLogin(on) }

// FinishSetup records that setup is done.
func (b *Bridge) FinishSetup() error { return writeSetupDone(b.Dir) }

// ApplyLoginDefault turns Open at Login on the first time Trace Engine runs
// on this computer. If the person turns it off later, it stays off.
func ApplyLoginDefault(dir string) {
	marker := filepath.Join(dir, "login-default-applied")
	if _, err := os.Stat(marker); err == nil {
		return
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	if desktop.SetOpensAtLogin(true) == nil {
		_ = os.WriteFile(marker, nil, 0o600)
	}
}

func (b *Bridge) Open(url string) {
	if b.OpenURL != nil && (len(url) > 8 && (url[:8] == "https://")) {
		b.OpenURL(url)
	}
}

func (b *Bridge) OpenWindowNamed(view string) {
	_, extra := extension.Windows[view]
	switch {
	case view == "setup", view == "settings", view == "try", view == "approve", extra:
		if b.OpenWindow != nil {
			b.OpenWindow(view, "")
		}
	}
}

func (b *Bridge) CloseWindow() {
	if b.Close != nil {
		b.Close()
	}
}

const setupFile = "desktop.json"

// SetupDone reports whether first-run setup has finished on this computer.
func SetupDone(dir string) bool {
	raw, err := os.ReadFile(filepath.Join(dir, setupFile))
	if err != nil {
		return false
	}
	var v struct {
		SetupDone bool `json:"setup_done"`
	}
	return json.Unmarshal(raw, &v) == nil && v.SetupDone
}

func writeSetupDone(dir string) error {
	if dir == "" {
		return errors.New("no state folder")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, setupFile), []byte(`{"setup_done":true}`), 0o600)
}

// Words is err in the words the pages show: a gateway that is not running
// is said so.
func Words(err error) error { return words(err) }
