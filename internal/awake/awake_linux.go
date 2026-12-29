package awake

import (
	"os"

	"aigate/internal/presence"
)

// hold asks both the desktop and the system not to sleep by themselves.
// Whichever is missing is left out; a server doesn't sleep anyway.
func hold() func() {
	who, why := presence.InhibitWho, "Working for your other computers"
	// The held command waits on a pipe from this program, so it ends with it.
	cmds := [][]string{{"systemd-inhibit", "--what=idle", "--who=" + who, "--why=" + why, "--mode=block", "cat"}}
	if os.Getenv("DBUS_SESSION_BUS_ADDRESS") != "" {
		cmds = append(cmds, []string{"gnome-session-inhibit", "--app-id", who, "--reason", why, "--inhibit", "suspend", "cat"})
	}
	return tools(cmds...)
}
