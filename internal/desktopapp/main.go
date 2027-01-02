//go:build windows || linux

// Command traceengine is Trace Engine for Windows and Linux: a tray icon
// that starts the gateway, asks the user to approve apps, and lets them
// pick, download and remove models and connected apps. The Mac has its own
// Swift app in app/.
package desktopapp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"fyne.io/systray"

	"aigate/internal/adminclient"
	"aigate/internal/brand"
	"aigate/internal/desktop"
	"aigate/internal/desktopui"
	"aigate/internal/farapps"
	"aigate/internal/gatewaycmd"
	"aigate/internal/jobcmd"
	"aigate/internal/jobs"
)

type app struct {
	dir    string
	client *adminclient.Client

	mu      sync.Mutex
	proc    *exec.Cmd // the gateway, if this app started it
	stopped bool
	asked   map[string]bool // approval windows already opened for these codes
	// connectCode is the last code a window was opened for.
	connectCode string
	offered     bool // setup window already opened on first run
	windows     map[string]*exec.Cmd
	// showOnStart opens Settings once the gateway is up, when setup is
	// already done and the person opened the app themselves.
	showOnStart bool
	sys         *adminclient.System
	lastSig     string
	stopMenu    chan struct{}
}

// Main runs the app. It does not return while the app runs.
func Main() {
	base, err := os.UserConfigDir()
	if err != nil {
		fmt.Fprintln(os.Stderr, "traceengine: no folder for app data:", err)
		os.Exit(1)
	}
	dir := filepath.Join(base, brand.DirName)
	// "traceengine --gateway" is the gateway itself. The app starts its own
	// program this way, so it is one file with nothing to go missing.
	if len(os.Args) >= 2 && os.Args[1] == "--gateway" {
		jobs.UseHelper("--gateway")
		os.Exit(gatewaycmd.Run(os.Args[2:], os.Stderr))
	}
	// "traceengine run program.wasm ..." gives the pool a job; the other
	// commands are for a computer with no screen.
	if len(os.Args) >= 2 && jobcmd.Has(os.Args[1]) {
		os.Exit(jobcmd.Command(os.Args[1:], dir, os.Stdin, os.Stdout, os.Stderr))
	}
	// "traceengine --app key [page]" shows an app that runs on another
	// computer. The app's own menu entry starts it this way.
	if len(os.Args) >= 3 && strings.HasPrefix(os.Args[1], "--app") {
		os.Exit(showApp(dir, os.Args[1:]))
	}
	// "traceengine --window settings [tab]" shows one window and exits when
	// it closes. The tray starts these as separate processes, so a window
	// never blocks the tray.
	if len(os.Args) >= 3 && os.Args[1] == "--window" {
		tab := ""
		if len(os.Args) >= 4 {
			tab = os.Args[3]
		}
		runWindow(dir, os.Args[2], tab)
		return
	}
	// Started at login: stay in the tray. Opened by the person: show a window,
	// so they can see it worked.
	// Opened by a traceengine:// link (an app's Connect Trace button) counts
	// as background too: the approval window is what the person needs.
	background := len(os.Args) >= 2 && (os.Args[1] == "--background" || strings.HasPrefix(os.Args[1], "traceengine:"))
	a := &app{dir: dir, client: adminclient.New(dir), asked: map[string]bool{}, windows: map[string]*exec.Cmd{},
		showOnStart: !background}
	// Already running: open Settings in that copy's place and stop here.
	if alreadyRunning(dir) {
		if !background {
			a.openWindow("settings", "")
		} else if os.Args[1] != "--background" {
			askTurnOn(dir) // a link, from an app's Connect Trace button
		}
		return
	}
	markRunning(dir)
	_ = desktop.RegisterURLScheme()
	systray.Run(a.ready, a.exit)
}

func showApp(dir string, args []string) int {
	ctx, c := context.Background(), adminclient.New(dir)
	var err error
	switch {
	case args[0] == "--app" && len(args) <= 3:
		page := ""
		if len(args) == 3 {
			page = args[2]
		}
		err = farapps.Show(ctx, c, dir, args[1], page)
	case args[0] == "--app-on" && len(args) == 5:
		err = farapps.ShowOn(ctx, c, dir, farapps.Rule{Computer: args[1], ComputerName: args[2], App: args[3], Name: args[4]})
	default:
		return 2
	}
	if err != nil {
		tell(brand.Name, err.Error())
		return 1
	}
	return 0
}

func (a *app) ready() {
	desktopui.ApplyLoginDefault(a.dir)
	systray.SetIcon(trayIcon())
	systray.SetTitle("")
	systray.SetTooltip(brand.Name)
	if !a.client.Running() {
		if err := a.startGateway(); err != nil {
			tell(brand.Name, "Trace Engine could not start ("+err.Error()+"). If you opened it from inside the zip, "+
				"right-click the zip, choose Extract All, and open TraceEngine from the new folder.")
		}
	}
	go a.loop()
}

func (a *app) exit() {
	a.stopGateway()
	_ = os.Remove(filepath.Join(a.dir, trayFile))
}

// MARK: the gateway process

func (a *app) startGateway() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(a.dir, 0o700); err != nil {
		return err
	}
	// A new log once this one is big. The one before is kept.
	if at := filepath.Join(a.dir, "gateway.log"); func() bool { i, err := os.Stat(at); return err == nil && i.Size() > 10<<20 }() {
		_ = os.Rename(at, at+".old")
	}
	log, err := os.OpenFile(filepath.Join(a.dir, "gateway.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, "--gateway")
	cmd.Stdout, cmd.Stderr = log, log
	hideWindow(cmd)
	if err := cmd.Start(); err != nil {
		log.Close()
		return err
	}
	go func() { cmd.Wait(); log.Close() }()
	a.mu.Lock()
	a.proc = cmd
	a.mu.Unlock()
	return nil
}

// stopGateway stops the gateway if this app started it, or the one named in
// gateway.json when the user turns Trace Engine off.
func (a *app) stopGateway() {
	a.mu.Lock()
	p := a.proc
	a.proc = nil
	a.mu.Unlock()
	if p != nil && p.Process != nil {
		stopProcess(a.dir, p.Process)
	}
}

// turnOn starts the gateway again if the person had turned Trace Engine off.
func (a *app) turnOn() {
	a.mu.Lock()
	was := a.stopped
	a.stopped = false
	a.mu.Unlock()
	if was && !a.client.Running() {
		_ = a.startGateway()
	}
}

// MARK: polling and the menu

func (a *app) loop() {
	for {
		if turnOnAsked(a.dir) {
			a.turnOn()
		}
		a.refresh()
		time.Sleep(time.Second)
	}
}

func (a *app) refresh() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	a.mu.Lock()
	s := desktop.State{Stopped: a.stopped, Now: time.Now(), System: a.sys}
	for key, r := range farapps.Rules(a.dir) {
		s.Moved = append(s.Moved, desktop.MovedApp{Key: key, Name: r.Name, Computer: r.ComputerName})
	}
	slices.SortFunc(s.Moved, func(x, y desktop.MovedApp) int { return strings.Compare(x.Key, y.Key) })
	a.mu.Unlock()

	if !s.Stopped {
		if st, err := a.client.Status(ctx); err == nil {
			s.GatewayUp = true
			s.Status = &st
			s.Pending, _ = a.client.Pending(ctx)
			s.Apps, _ = a.client.Apps(ctx)
			if st.Ollama.OK {
				s.Models, _ = a.client.Models(ctx)
			}
			if p, err := a.client.ScreenPool(ctx); err == nil {
				s.Pool = &p
			}
			if d, err := a.client.Downloads(ctx); err == nil && d.Active {
				s.Download = fmt.Sprintf("Downloading %s · %.0f%%", d.Model, d.Percent)
			}
			if s.System == nil {
				if sys, err := a.client.System(ctx); err == nil {
					a.mu.Lock()
					a.sys = &sys
					a.mu.Unlock()
					s.System = &sys
				}
			}
		}
	}

	a.askAboutNewApps(s.Pending)
	a.askAboutConnecting(s.Pool)
	a.firstRun(s)

	items := desktop.Menu(s)
	sig := desktop.Signature(items)
	a.mu.Lock()
	changed := sig != a.lastSig
	a.lastSig = sig
	a.mu.Unlock()
	if changed {
		a.render(items)
	}
	tip := brand.Name
	if s.Download != "" {
		tip += " · " + s.Download
	}
	systray.SetTooltip(tip)
}

// render replaces the tray menu. Listeners for the old menu are stopped.
func (a *app) render(items []desktop.Item) {
	a.mu.Lock()
	if a.stopMenu != nil {
		close(a.stopMenu)
	}
	stop := make(chan struct{})
	a.stopMenu = stop
	a.mu.Unlock()

	systray.ResetMenu()
	var add func(parent *systray.MenuItem, it desktop.Item)
	add = func(parent *systray.MenuItem, it desktop.Item) {
		if it.Separator {
			if parent == nil {
				systray.AddSeparator()
			} else {
				parent.AddSeparator()
			}
			return
		}
		var m *systray.MenuItem
		switch {
		case parent == nil && it.Checkable:
			m = systray.AddMenuItemCheckbox(it.Title, "", it.Checked)
		case parent == nil:
			m = systray.AddMenuItem(it.Title, "")
		case it.Checkable:
			m = parent.AddSubMenuItemCheckbox(it.Title, "", it.Checked)
		default:
			m = parent.AddSubMenuItem(it.Title, "")
		}
		if it.Disabled {
			m.Disable()
		}
		for _, c := range it.Children {
			add(m, c)
		}
		if it.ID != "" && len(it.Children) == 0 {
			id := it.ID
			go func() {
				for {
					select {
					case <-m.ClickedCh:
						go a.handle(id)
					case <-stop:
						return
					}
				}
			}()
		}
	}
	for _, it := range items {
		add(nil, it)
	}
}

// MARK: actions

func (a *app) handle(id string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	kind, arg := id, ""
	for i := 0; i < len(id); i++ {
		if id[i] == ':' {
			kind, arg = id[:i], id[i+1:]
			break
		}
	}
	switch kind {
	case "approve":
		_ = a.client.Approve(ctx, arg)
	case "deny":
		_ = a.client.Deny(ctx, arg)
	case "model":
		_ = a.client.SetDefault(ctx, arg)
	case "pool":
		switch arg {
		case "pause":
			_ = a.client.PauseSharing(ctx)
		case "resume":
			_ = a.client.ResumeSharing(ctx)
		}
	case "app":
		if exe, err := os.Executable(); err == nil {
			cmd := exec.Command(exe, "--app", arg)
			if cmd.Start() == nil {
				go cmd.Wait()
			}
		}
	case "window":
		view, tab, _ := cut(arg)
		a.openWindow(view, tab)
	case "remove":
		if ok, _ := ask(brand.Name, "Remove this app? It will need to ask again to use Trace Engine.", "Remove", "Cancel"); ok {
			_ = a.client.Revoke(ctx, arg)
		}
	case "ollama":
		openURL("https://ollama.com/download")
	case "toggle":
		a.mu.Lock()
		off := !a.stopped
		a.stopped = off
		a.mu.Unlock()
		if off {
			a.stopGateway()
			if pid, err := pidOfRunning(a.dir); err == nil {
				if p, err := os.FindProcess(pid); err == nil {
					stopProcess(a.dir, p)
				}
			}
		} else if !a.client.Running() {
			_ = a.startGateway()
		}
	case "quit":
		systray.Quit()
		return
	}
	a.refresh()
}

func pidOfRunning(dir string) (int, error) {
	c := adminclient.New(dir)
	if !c.Running() {
		return 0, errors.New("not running")
	}
	return readPID(dir)
}

// askAboutNewApps opens the approval window when a new app asks. The
// window shows every waiting request in turn; the tray menu reopens it.
func (a *app) askAboutNewApps(pending []adminclient.Pending) {
	fresh := false
	for _, p := range pending {
		a.mu.Lock()
		if !a.asked[p.UserCode] {
			a.asked[p.UserCode] = true
			fresh = true
		}
		a.mu.Unlock()
	}
	if fresh {
		a.openWindow("approve", "")
	}
}

// askAboutConnecting opens a window when another computer asks to connect
// to this one, showing who is asking and the code both should show.
func (a *app) askAboutConnecting(p *adminclient.PoolState) {
	if p == nil || !p.Join.Asked || !p.Join.Open || p.Join.Code == "" || p.Join.Confirmed {
		return
	}
	a.mu.Lock()
	fresh := a.connectCode != p.Join.Code
	a.connectCode = p.Join.Code
	a.mu.Unlock()
	if fresh {
		a.openWindow("connect", "")
	}
}

// firstRun opens setup once, the first time Trace Engine runs here.
func (a *app) firstRun(s desktop.State) {
	a.mu.Lock()
	if a.offered || !s.GatewayUp {
		a.mu.Unlock()
		return
	}
	a.offered = true
	a.mu.Unlock()
	if !desktopui.SetupDone(a.dir) {
		a.openWindow("setup", "")
	} else if a.showOnStart {
		a.openWindow("settings", "")
	}
}

// The tray's own process ID, so a second launch can tell one is running.
const trayFile = "tray.pid"

func alreadyRunning(dir string) bool {
	raw, err := os.ReadFile(filepath.Join(dir, trayFile))
	if err != nil {
		return false
	}
	var pid int
	if _, err := fmt.Sscan(string(raw), &pid); err != nil || pid == os.Getpid() {
		return false
	}
	return processAlive(pid)
}

func markRunning(dir string) {
	_ = os.MkdirAll(dir, 0o700)
	turnOnAsked(dir) // one left from before means nothing now
	_ = os.WriteFile(filepath.Join(dir, trayFile), []byte(fmt.Sprint(os.Getpid())), 0o600)
}

// turnOnFile is how a second copy, opened by an app's Connect Trace link, asks
// the one in the tray to turn Trace Engine on.
const turnOnFile = "turn-on"

func askTurnOn(dir string) {
	_ = os.WriteFile(filepath.Join(dir, turnOnFile), nil, 0o600)
}

// turnOnAsked reports whether a copy asked, once for each time.
func turnOnAsked(dir string) bool { return os.Remove(filepath.Join(dir, turnOnFile)) == nil }

// openWindow starts "traceengine --window view tab" unless that window is
// already open.
func (a *app) openWindow(view, tab string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if c := a.windows[view]; c != nil && c.ProcessState == nil {
		return // still open
	}
	exe, err := os.Executable()
	if err != nil {
		return
	}
	args := []string{"--window", view}
	if tab != "" {
		args = append(args, tab)
	}
	// Not hideWindow: on Windows that marks the new process "start hidden",
	// and its window would never appear.
	cmd := exec.Command(exe, args...)
	if err := cmd.Start(); err != nil {
		return
	}
	a.windows[view] = cmd
	go cmd.Wait()
}

func cut(s string) (string, string, bool) {
	for i := 0; i < len(s); i++ {
		if s[i] == ':' {
			return s[:i], s[i+1:], true
		}
	}
	return s, "", false
}
