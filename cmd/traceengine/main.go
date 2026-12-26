// Command traceengine is the Windows and Linux app: the tray menu, its
// windows and the gateway in one file. On macOS, build the Swift app in
// app/ instead (scripts/build-app.sh).
package main

import "aigate/internal/desktopapp"

func main() { desktopapp.Main() }
