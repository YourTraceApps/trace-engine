package presence

// Parsing for the Linux readings. It has no build constraint so that it is
// tested on every system; only presence_linux.go calls it in production.

import (
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// powerSupplyDir is the sysfs directory of power supplies.
var powerSupplyDir = "/sys/class/power_supply"

// readPowerSupply reads a sysfs power_supply tree. A battery counts only when
// it powers this computer (scope is not "Device", which marks a mouse or a
// headset). The computer is on battery when it has a battery, no Mains or USB
// supply is online, and, if it has no such supply at all, a battery is
// discharging. With no supplies at all it is a desktop on mains.
func readPowerSupply(dir string) (onBattery, hasBattery bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, false
	}
	read := func(name, file string) string {
		b, err := os.ReadFile(filepath.Join(dir, name, file))
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(b))
	}
	var externalSupplies, externalOnline, discharging bool
	for _, e := range entries {
		name := e.Name()
		switch read(name, "type") {
		case "Battery":
			if read(name, "scope") == "Device" {
				continue
			}
			hasBattery = true
			if read(name, "status") == "Discharging" {
				discharging = true
			}
		case "Mains", "USB", "USB_C", "USB_PD", "USB_PD_DRP":
			externalSupplies = true
			if read(name, "online") == "1" {
				externalOnline = true
			}
		}
	}
	if !hasBattery || externalOnline {
		return false, hasBattery
	}
	if externalSupplies {
		return true, true
	}
	return discharging, true
}

// parseGdbusUint reads the single unsigned number in a gdbus reply such as
// "(uint64 12345,)" and scales it by unit.
func parseGdbusUint(out string, unit time.Duration) (time.Duration, bool) {
	out = strings.TrimSpace(out)
	if !strings.HasPrefix(out, "(") {
		return 0, false
	}
	f := strings.FieldsFunc(out, func(r rune) bool {
		return r == '(' || r == ')' || r == ',' || r == ' ' || r == '\n' || r == '\t'
	})
	for i := len(f) - 1; i >= 0; i-- {
		n, err := strconv.ParseUint(f[i], 10, 63)
		if err == nil {
			if unit <= 0 || n > uint64(math.MaxInt64/int64(unit)) {
				return 0, false // would overflow a Duration
			}
			return time.Duration(n) * unit, true
		}
	}
	return 0, false
}

// parseUptime reads the first field of /proc/uptime ("12345.67 54321.00").
func parseUptime(s string) (time.Duration, bool) {
	f := strings.Fields(s)
	if len(f) == 0 {
		return 0, false
	}
	secs, err := strconv.ParseFloat(f[0], 64)
	if err != nil || secs < 0 {
		return 0, false
	}
	return time.Duration(secs * float64(time.Second)), true
}

// saneIdle checks an idle reading against uptime: idle can never be longer
// than the computer has been up. The freedesktop screensaver call is
// documented in seconds but some desktops answer in milliseconds, so a value
// read as seconds that is longer than uptime is retried as milliseconds
// (asMillis). Anything still longer than uptime, or an unknown uptime, is
// unknown: overstating idle is the unsafe direction.
func saneIdle(d, uptime time.Duration, uptimeKnown, asMillis bool) (time.Duration, bool) {
	if !uptimeKnown || d < 0 {
		return 0, false
	}
	if d <= uptime {
		return d, true
	}
	if asMillis {
		if ms := d / 1000; ms <= uptime {
			return ms, true
		}
	}
	return 0, false
}

// pickIdle asks GNOME's idle monitor (milliseconds) and, when that gives no
// sane answer, the freedesktop screensaver service (seconds, or milliseconds
// on some desktops). Each answer is checked against uptime.
func pickIdle(mutter, screensaver func() (string, bool), up time.Duration, upKnown bool) (time.Duration, bool) {
	if out, ok := mutter(); ok {
		if d, ok := parseGdbusUint(out, time.Millisecond); ok {
			if d, ok := saneIdle(d, up, upKnown, false); ok {
				return d, true
			}
		}
	}
	if out, ok := screensaver(); ok {
		if d, ok := parseGdbusUint(out, time.Second); ok {
			return saneIdle(d, up, upKnown, true)
		}
	}
	return 0, false
}

// inhibitedFrom runs the idle-inhibitor listing and turns the outcome into
// "a full-screen app is in front":
//   - it ran: the listing decides;
//   - systemd-inhibit is not installed, or it exited with a status (a lasting
//     failure, such as no logind): the system can't tell, so false and idle
//     alone decides;
//   - anything else (timed out, killed by a signal): unknown, so true, which
//     counts as in use.
func inhibitedFrom(run func() (string, error)) bool {
	out, err := run()
	if err == nil {
		return parseInhibitList(out)
	}
	if errors.Is(err, exec.ErrNotFound) {
		return false
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.Exited() {
		return false
	}
	return true
}

// InhibitWho is the name this app's own request to stay awake goes by
// (package awake); it is no sign of someone using the computer.
const InhibitWho = "Trace Engine"

var inhibitWhats = map[string]bool{
	"shutdown": true, "sleep": true, "idle": true,
	"handle-power-key": true, "handle-suspend-key": true,
	"handle-hibernate-key": true, "handle-lid-switch": true,
	"handle-reboot-key": true,
}

// parseInhibitList reports whether `systemd-inhibit --list` output shows an
// idle inhibitor held by a user other than root, which video players, games
// and presentation apps take while they are in front.
//
// Columns are WHO UID USER PID COMM WHAT WHY MODE, and WHO and WHY may hold
// spaces, so a row is found by its shape: a numeric UID, then USER, a numeric
// PID, COMM, and a WHAT made only of known inhibitor kinds.
func parseInhibitList(out string) bool {
	isNum := func(s string) bool {
		_, err := strconv.ParseUint(s, 10, 32)
		return err == nil
	}
	isWhat := func(s string) bool {
		for _, w := range strings.Split(s, ":") {
			if !inhibitWhats[w] {
				return false
			}
		}
		return true
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), InhibitWho+" ") {
			continue
		}
		f := strings.Fields(line)
		for i := 1; i+4 < len(f); i++ {
			if !isNum(f[i]) || !isNum(f[i+2]) || !isWhat(f[i+4]) {
				continue
			}
			if f[i] != "0" {
				for _, w := range strings.Split(f[i+4], ":") {
					if w == "idle" {
						return true
					}
				}
			}
			break
		}
	}
	return false
}
