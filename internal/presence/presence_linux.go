//go:build linux

package presence

import (
	"context"
	"os"
	"os/exec"
	"time"
)

// The idle calls and the full-screen check run side by side, each with its
// own budget. waitDelay lets a command's ending run past its timeout by at
// most that much (a lingering grandchild holding the output pipe). The two
// idle calls run one after the other, so a Read takes at most
// 2*(idleCallMax+waitDelay) = 1.0 s; the full-screen check alongside takes at
// most inhibitCallMax+waitDelay = 0.8 s.
const (
	idleCallMax    = 300 * time.Millisecond // each gdbus call
	inhibitCallMax = 2 * idleCallMax
	waitDelay      = 200 * time.Millisecond
)

type systemReader struct{}

func (systemReader) Read() Reading {
	full := make(chan bool, 1)
	go func() { full <- linuxIdleInhibited() }()
	var r Reading
	r.Idle, r.IdleKnown = linuxIdle()
	r.OnBattery, r.HasBattery = readPowerSupply(powerSupplyDir)
	r.FullScreen = <-full
	return r
}

// run runs a command within limit. When the limit is reached the error is the
// context's, so a timeout is never mistaken for the command's own failure.
func run(limit time.Duration, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = waitDelay
	out, err := cmd.Output()
	if err != nil && ctx.Err() != nil {
		return "", ctx.Err()
	}
	return string(out), err
}

func uptime() (time.Duration, bool) {
	b, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return 0, false
	}
	return parseUptime(string(b))
}

// linuxIdle asks GNOME, then the freedesktop screensaver service, each within
// its own idleCallMax. Without a session bus address, gdbus is not run (it
// would start a stray bus), and idle is unknown.
func linuxIdle() (time.Duration, bool) {
	if os.Getenv("DBUS_SESSION_BUS_ADDRESS") == "" {
		return 0, false
	}
	gdbus := func(dest, path, method string) func() (string, bool) {
		return func() (string, bool) {
			out, err := run(idleCallMax, "gdbus", "call", "--session",
				"--dest", dest, "--object-path", path, "--method", method)
			return out, err == nil
		}
	}
	up, upKnown := uptime()
	return pickIdle(
		gdbus("org.gnome.Mutter.IdleMonitor", "/org/gnome/Mutter/IdleMonitor/Core",
			"org.gnome.Mutter.IdleMonitor.GetIdletime"),
		gdbus("org.freedesktop.ScreenSaver", "/org/freedesktop/ScreenSaver",
			"org.freedesktop.ScreenSaver.GetSessionIdleTime"),
		up, upKnown)
}

// linuxIdleInhibited stands in for "a full-screen app is in front": video
// players, games and presentations take an idle inhibitor while they run.
// inhibitedFrom decides what a failed check means.
func linuxIdleInhibited() bool {
	return inhibitedFrom(func() (string, error) {
		return run(inhibitCallMax, "systemd-inhibit", "--list", "--no-pager", "--what=idle")
	})
}
