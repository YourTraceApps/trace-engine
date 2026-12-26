package desktop

import (
	"os"

	"golang.org/x/sys/windows/registry"
)

// RegisterURLScheme makes traceengine:// links open Trace Engine, so an app
// with a Connect Trace button can start it. Per user; no admin rights.
// Run at every start, so the path follows the app if it moves.
func RegisterURLScheme() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	k, _, err := registry.CreateKey(registry.CURRENT_USER, `Software\Classes\traceengine`, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if err := k.SetStringValue("", "URL:Trace Engine"); err != nil {
		return err
	}
	if err := k.SetStringValue("URL Protocol", ""); err != nil {
		return err
	}
	cmd, _, err := registry.CreateKey(registry.CURRENT_USER, `Software\Classes\traceengine\shell\open\command`, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer cmd.Close()
	return cmd.SetStringValue("", `"`+exe+`" "%1"`)
}
