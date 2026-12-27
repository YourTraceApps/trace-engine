package desktopui

import (
	"embed"
	"encoding/base64"
	"encoding/json"
	"strings"

	"aigate/internal/desktop"
)

//go:embed web/style.css web/app.js
var web embed.FS

// Window sizes, by view.
var Sizes = map[string][2]int{
	"setup":    {560, 620},
	"settings": {620, 640},
	"approve":  {500, 470},
	"connect":  {440, 380},
	"try":      {520, 560},
}

// Titles, by view.
var Titles = map[string]string{
	"setup":    "Trace Engine",
	"settings": "Trace Engine Settings",
	"approve":  "Trace Engine",
	"connect":  "Trace Engine",
	"try":      "Try Trace Engine",
}

// Page is the whole window as one HTML document: styles, script and icon
// inlined, so the web view loads nothing from anywhere.
func Page(view, tab, osName string) string {
	css, _ := web.ReadFile("web/style.css")
	js, _ := web.ReadFile("web/app.js")
	icon := "data:image/png;base64," + base64.StdEncoding.EncodeToString(desktop.IconPNG(256))
	cfg, _ := json.Marshal(map[string]string{"TE_VIEW": view, "TE_TAB": tab, "TE_ICON": icon})
	var b strings.Builder
	b.WriteString(`<!doctype html><html><head><meta charset="utf-8">`)
	b.WriteString(`<meta http-equiv="Content-Security-Policy" content="default-src 'none'; img-src data:; style-src 'unsafe-inline'; script-src 'unsafe-inline'">`)
	b.WriteString("<style>")
	b.Write(css)
	b.WriteString("</style></head><body data-os=\"" + osName + "\"><div id=\"app\"></div><script>")
	b.WriteString("Object.assign(window," + string(cfg) + ");\n")
	if extension.Script != "" {
		// Its own script element, first: it sets window.teExt, which
		// the app's script reads as it draws.
		b.WriteString(extension.Script)
		b.WriteString("</script><script>")
	}
	b.Write(js)
	b.WriteString("</script></body></html>")
	return b.String()
}

// Extension is what an edition built on this app adds to its windows.
// Register sets it; this module registers none.
type Extension struct {
	// Script runs in the app's windows before their own script. It sets
	// window.teExt, whose hooks the Computers tab calls (see app.js).
	Script string
	// Binds are more functions for the script to call, by name
	// ("te_..."), given the window's bridge.
	Binds func(b *Bridge) map[string]any
	// Windows are more windows the app can open, by view name.
	Windows map[string]Window
}

// Window is a window an extension adds.
type Window struct {
	Title string
	Size  [2]int
	// Show fills the web view and runs it until the window closes. dir
	// is the app's state folder, start what the window was opened with.
	Show func(w WebView, dir, osName, start string)
}

// WebView is the system web view a Window is shown in.
type WebView interface {
	// Bind makes f callable from the page as name.
	Bind(name string, f any)
	// Init runs js before every page.
	Init(js string)
	SetHTML(html string)
	// Run shows the window and returns when it closes.
	Run()
	// Close closes the window, from any goroutine.
	Close()
	// SaveDialog asks the system where to save a file, suggesting name,
	// and returns the path chosen; false if the person cancelled.
	SaveDialog(name string) (string, bool)
	// Tell shows the person a short message in a system dialog.
	Tell(title, text string)
}

var extension Extension

// Register sets the app's extension. An edition calls it once, first
// thing.
func Register(e Extension) { extension = e }

// Extra is the window an extension added under view, if it did.
func Extra(view string) (Window, bool) {
	w, ok := extension.Windows[view]
	return w, ok
}

// ExtraBinds are the functions an extension adds to the app's windows.
func ExtraBinds(b *Bridge) map[string]any {
	if extension.Binds == nil {
		return nil
	}
	return extension.Binds(b)
}
