//go:build !windows && !linux

package desktopapp

import (
	"fmt"
	"os"
)

// Main says where the app is: this is the Windows and Linux app. On macOS,
// build the Swift app in app/ instead (scripts/build-app.sh).
func Main() {
	fmt.Fprintln(os.Stderr, "traceengine is the Windows and Linux app. On macOS, use scripts/build-app.sh.")
	os.Exit(2)
}
