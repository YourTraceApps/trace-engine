//go:build (windows || linux) && cgo

package desktopapp

import (
	"runtime"

	webview "github.com/webview/webview_go"

	"aigate/internal/adminclient"
	"aigate/internal/desktopui"
)

// runWindow shows one of the app's windows in the system web view and
// returns when it closes.
func runWindow(dir, view, tab string) {
	runtime.LockOSThread()
	extra, isExtra := desktopui.Extra(view)
	size, title := desktopui.Sizes[view], desktopui.Titles[view]
	switch {
	case isExtra:
		size, title = extra.Size, extra.Title
	case size == [2]int{}:
		view, size, title = "settings", desktopui.Sizes["settings"], desktopui.Titles["settings"]
	}
	w := webview.New(false)
	defer w.Destroy()
	w.SetTitle(title)
	w.SetSize(size[0], size[1], webview.HintNone)
	if isExtra {
		// A window an edition added: it fills and runs the web view.
		setWindowIcon(w.Window())
		extra.Show(extraView{w}, dir, runtime.GOOS, tab)
		return
	}

	start := func(args ...string) error {
		exe, err := osExecutable()
		if err != nil {
			return err
		}
		return execCommand(exe, args...).Start()
	}
	b := &desktopui.Bridge{
		Start:  start,
		Client: adminclient.New(dir), Dir: dir, OS: runtime.GOOS,
		OpenURL: openURL,
		Close:   func() { w.Dispatch(w.Terminate) },
		OpenWindow: func(v, tab string) {
			if exe, err := osExecutable(); err == nil {
				args := []string{"--window", v}
				if tab != "" {
					args = append(args, tab)
				}
				// Not hidden: the new window must show.
				_ = execCommand(exe, args...).Start()
			}
		},
	}
	binds := map[string]any{
		"te_state":             b.State,
		"te_installEngine":     b.InstallEngine,
		"te_setDefault":        b.SetDefault,
		"te_startDownload":     b.StartDownload,
		"te_cancelDownload":    b.CancelDownload,
		"te_deleteModel":       b.DeleteModel,
		"te_setRoom":           b.SetRoom,
		"te_checkBigger":       b.CheckBigger,
		"te_cancelBigger":      b.CancelBigger,
		"te_downloadBigger":    b.DownloadBigger,
		"te_deleteBigger":      b.DeleteBigger,
		"te_revoke":            b.Revoke,
		"te_addApp":            b.AddApp,
		"te_approve":           b.Approve,
		"te_deny":              b.Deny,
		"te_try":               b.Try,
		"te_pool":              b.Pool,
		"te_openJoin":          b.OpenJoin,
		"te_closeJoin":         b.CloseJoin,
		"te_confirmJoin":       b.ConfirmJoin,
		"te_rejectJoin":        b.RejectJoin,
		"te_openPhonePairing":  b.OpenPhonePairing,
		"te_closePhonePairing": b.ClosePhonePairing,
		"te_allowPhone":        b.AllowPhone,
		"te_rejectPhone":       b.RejectPhone,
		"te_removePhone":       b.RemovePhone,
		"te_phoneQR":           b.PhoneQR,
		"te_startAround":       b.StartAround,
		"te_stopAround":        b.StopAround,
		"te_around":            b.Around,
		"te_setFindable":       b.SetFindable,
		"te_stopJob":           b.StopJob,
		"te_hello":             b.Hello,
		"te_cancelHello":       b.CancelHello,
		"te_approvePool":       b.ApprovePool,
		"te_cancelApprove":     b.CancelApprove,
		"te_removeComputer":    b.RemoveComputer,
		"te_wakeComputer":      b.WakeComputer,
		"te_setRules":          b.SetRules,
		"te_setJobs":           b.SetJobs,
		"te_showActivity":      b.ShowActivity,
		"te_clearActivity":     b.ClearActivity,
		"te_setAppJobs":        b.SetAppJobs,
		"te_pauseSharing":      b.PauseSharing,
		"te_resumeSharing":     b.ResumeSharing,
		"te_search":            b.Search,
		"te_linkName":          b.LinkName,
		"te_setOpenAtLogin":    b.SetOpenAtLogin,
		"te_finishSetup":       b.FinishSetup,
		"te_open":              b.Open,
		"te_openWindow":        b.OpenWindowNamed,
		"te_closeWindow":       b.CloseWindow,
		"te_farApps":           b.FarApps,
		"te_lookForApps":       b.LookForApps,
		"te_chooseApp":         b.ChooseApp,
		"te_findApps":          b.FindApps,
		"te_getApp":            b.GetApp,
		"te_bringLogins":       b.BringLogins,
		"te_shareApps":         b.ShareApps,
		"te_openFar":           b.OpenFar,
	}
	for name, f := range desktopui.ExtraBinds(b) {
		binds[name] = f
	}
	for name, f := range binds {
		_ = w.Bind(name, f)
	}
	setWindowIcon(w.Window())
	w.SetHtml(desktopui.Page(view, tab, runtime.GOOS))
	w.Run()
}

// extraView is the web view as a window an edition added sees it.
type extraView struct{ w webview.WebView }

func (v extraView) Bind(name string, f any) { _ = v.w.Bind(name, f) }
func (v extraView) Init(js string)          { v.w.Init(js) }
func (v extraView) SetHTML(html string)     { v.w.SetHtml(html) }
func (v extraView) Run()                    { v.w.Run() }
func (v extraView) Close()                  { v.w.Dispatch(v.w.Terminate) }
func (v extraView) Tell(title, text string) { tell(title, text) }
func (v extraView) SaveDialog(name string) (string, bool) {
	return saveDialog(v.w.Window(), name)
}
