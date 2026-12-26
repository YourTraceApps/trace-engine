//go:build (windows || linux) && !cgo

package desktopapp

// runWindow needs the system web view, which needs a cgo build
// (scripts/build-desktop.sh does one in Docker). Without it, say so.
func runWindow(dir, view, tab string) {
	tell("Trace Engine", "This copy of Trace Engine was built without its windows. Use the tray menu, or install the full download.")
}
