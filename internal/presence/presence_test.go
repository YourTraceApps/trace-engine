package presence

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestFakeReader(t *testing.T) {
	f := &Fake{}
	if got := f.Read(); got != (Reading{}) {
		t.Fatalf("zero Fake read %+v", got)
	}
	want := Reading{Idle: 4 * time.Minute, IdleKnown: true, FullScreen: true, OnBattery: true, HasBattery: true}
	f.Set(want)
	if got := f.Read(); got != want {
		t.Fatalf("Read = %+v, want %+v", got, want)
	}
	var _ Reader = f
}

func TestSystemReadDoesNotFail(t *testing.T) {
	r := System()
	start := time.Now()
	a := r.Read()
	b := r.Read()
	between := time.Since(start)
	if a.Idle < 0 || b.Idle < 0 {
		t.Fatalf("negative idle: %v, %v", a.Idle, b.Idle)
	}
	if b.Idle > a.Idle+between+2*time.Second {
		t.Fatalf("second idle %v jumped past first %v + %v", b.Idle, a.Idle, between)
	}
	if !a.IdleKnown && a.Idle != 0 {
		t.Fatalf("unknown idle should be zero, got %v", a.Idle)
	}
	if a.OnBattery && !a.HasBattery {
		t.Fatalf("on battery without a battery: %+v", a)
	}
}

func writeSupply(t *testing.T, root, name string, files map[string]string) {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for k, v := range files {
		if err := os.WriteFile(filepath.Join(dir, k), []byte(v+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestLinuxPowerSupply(t *testing.T) {
	root := t.TempDir()
	writeSupply(t, root, "BAT0", map[string]string{"type": "Battery", "status": "Discharging"})
	writeSupply(t, root, "AC", map[string]string{"type": "Mains", "online": "0"})

	old := powerSupplyDir
	powerSupplyDir = root
	defer func() { powerSupplyDir = old }()

	onBat, hasBat := readPowerSupply(root)
	if !onBat || !hasBat {
		t.Fatalf("unplugged laptop: onBattery=%v hasBattery=%v", onBat, hasBat)
	}
	writeSupply(t, root, "AC", map[string]string{"online": "1"})
	onBat, hasBat = readPowerSupply(root)
	if onBat || !hasBat {
		t.Fatalf("plugged-in laptop: onBattery=%v hasBattery=%v", onBat, hasBat)
	}
}

func TestLinuxPowerSupplyCases(t *testing.T) {
	cases := []struct {
		name           string
		supplies       map[string]map[string]string
		onBat, haveBat bool
	}{
		{"nothing: desktop", nil, false, false},
		{"desktop with mains", map[string]map[string]string{
			"ACAD": {"type": "Mains", "online": "1"}}, false, false},
		{"battery only, discharging", map[string]map[string]string{
			"BAT1": {"type": "Battery", "status": "Discharging"}}, true, true},
		{"battery only, charging", map[string]map[string]string{
			"BAT1": {"type": "Battery", "status": "Charging"}}, false, true},
		{"usb-c power online", map[string]map[string]string{
			"BAT0":      {"type": "Battery", "status": "Discharging"},
			"ucsi-src":  {"type": "USB", "online": "1"},
			"AC":        {"type": "Mains", "online": "0"},
			"hidpp_bat": {"type": "Battery", "scope": "Device", "status": "Discharging"}}, false, true},
		{"mouse battery is not this computer's", map[string]map[string]string{
			"hidpp_battery_0": {"type": "Battery", "scope": "Device", "status": "Discharging"}}, false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			for n, f := range c.supplies {
				writeSupply(t, root, n, f)
			}
			onBat, hasBat := readPowerSupply(root)
			if onBat != c.onBat || hasBat != c.haveBat {
				t.Fatalf("got onBattery=%v hasBattery=%v, want %v %v", onBat, hasBat, c.onBat, c.haveBat)
			}
		})
	}
	if onBat, hasBat := readPowerSupply(filepath.Join(t.TempDir(), "missing")); onBat || hasBat {
		t.Fatalf("missing dir should read as desktop on mains")
	}
}

func TestParseGdbusIdle(t *testing.T) {
	cases := []struct {
		out  string
		unit time.Duration
		want time.Duration
		ok   bool
	}{
		{"(uint64 12345,)\n", time.Millisecond, 12345 * time.Millisecond, true}, // Mutter: ms
		{"(uint32 42,)\n", time.Second, 42 * time.Second, true},                 // ScreenSaver: s
		{"Error: GDBus.Error:org.freedesktop.DBus.Error.ServiceUnknown", time.Second, 0, false},
		{"()", time.Second, 0, false},
		{"", time.Second, 0, false},
	}
	for _, c := range cases {
		got, ok := parseGdbusUint(c.out, c.unit)
		if ok != c.ok || got != c.want {
			t.Errorf("parseGdbusUint(%q) = %v,%v want %v,%v", c.out, got, ok, c.want, c.ok)
		}
	}
}

func TestParseInhibitList(t *testing.T) {
	const sample = `WHO                          UID  USER  PID  COMM            WHAT                                     WHY                                       MODE
ModemManager                 0    root  812  ModemManager    sleep                                    ModemManager needs to reset devices       delay
NetworkManager               0    root  790  NetworkManager  sleep                                    NetworkManager needs to turn off networks delay
GNOME Shell                  1000 tom   1650 gnome-shell     sleep                                    GNOME needs to lock the screen            delay
gsd-power                    1000 tom   1820 gsd-power       handle-lid-switch                        External monitor attached                 block

4 inhibitors listed.
`
	if parseInhibitList(sample) {
		t.Fatalf("no idle inhibitor in sample")
	}
	const withVideo = `WHO                          UID  USER  PID  COMM            WHAT                                     WHY                                       MODE
ModemManager                 0    root  812  ModemManager    sleep:idle                               root holder                               block
Firefox                      1000 tom   2456 firefox         idle                                     audio-playing                             block

2 inhibitors listed.
`
	if !parseInhibitList(withVideo) {
		t.Fatalf("Firefox idle inhibitor should count")
	}
	const rootOnly = `WHO   UID  USER  PID  COMM  WHAT              WHY  MODE
foo   0    root  1    foo   idle:sleep        x    block

1 inhibitors listed.
`
	if parseInhibitList(rootOnly) {
		t.Fatalf("uid 0 holder should be ignored")
	}
	if parseInhibitList("No inhibitors.\n") || parseInhibitList("") {
		t.Fatalf("empty list should not count")
	}
}

func TestParseUptime(t *testing.T) {
	if d, ok := parseUptime("3600.25 7000.10\n"); !ok || d != 3600250*time.Millisecond {
		t.Fatalf("parseUptime = %v,%v", d, ok)
	}
	if _, ok := parseUptime(""); ok {
		t.Fatalf("empty uptime parsed")
	}
	if _, ok := parseUptime("abc 1"); ok {
		t.Fatalf("junk uptime parsed")
	}
}

func TestSaneIdle(t *testing.T) {
	up := 2 * time.Hour
	cases := []struct {
		name     string
		d        time.Duration
		upKnown  bool
		asMillis bool
		want     time.Duration
		ok       bool
	}{
		{"seconds plausible", 300 * time.Second, true, true, 300 * time.Second, true},
		{"milliseconds read as seconds", 300000 * time.Second, true, true, 300 * time.Second, true},
		{"absurd", 1e9 * time.Second, true, true, 0, false},
		{"mutter ms over uptime", 3 * time.Hour, true, false, 0, false},
		{"mutter ms plausible", 90 * time.Second, true, false, 90 * time.Second, true},
		{"uptime unknown", 10 * time.Second, false, true, 0, false},
	}
	for _, c := range cases {
		got, ok := saneIdle(c.d, up, c.upKnown, c.asMillis)
		if got != c.want || ok != c.ok {
			t.Errorf("%s: saneIdle = %v,%v want %v,%v", c.name, got, ok, c.want, c.ok)
		}
	}
}

func TestParseGdbusOverflow(t *testing.T) {
	if d, ok := parseGdbusUint("(uint64 10000000000,)", time.Second); ok {
		t.Fatalf("1e10 s should be unknown, got %v", d)
	}
	if d, ok := parseGdbusUint("(uint64 18446744073709551615,)", time.Millisecond); ok {
		t.Fatalf("max uint64 should be unknown, got %v", d)
	}
	if _, ok := saneIdle(-time.Second, time.Hour, true, true); ok {
		t.Fatalf("negative idle accepted")
	}
}

func TestPickIdle(t *testing.T) {
	reply := func(out string, ok bool) func() (string, bool) {
		return func() (string, bool) { return out, ok }
	}
	asked := false
	never := func() (string, bool) { asked = true; return "", false }
	up := time.Hour

	if d, ok := pickIdle(reply("(uint64 5000,)", true), never, up, true); !ok || d != 5*time.Second || asked {
		t.Fatalf("mutter answer: %v,%v asked=%v", d, ok, asked)
	}
	// Mutter's answer is longer than uptime: fall through to the screensaver.
	if d, ok := pickIdle(reply("(uint64 999999999999,)", true), reply("(uint32 42,)", true), up, true); !ok || d != 42*time.Second {
		t.Fatalf("fall-through after insane mutter: %v,%v", d, ok)
	}
	// Mutter absent, screensaver in milliseconds.
	if d, ok := pickIdle(reply("", false), reply("(uint32 120000,)", true), up, true); !ok || d != 120*time.Second {
		t.Fatalf("screensaver ms: %v,%v", d, ok)
	}
	// Mutter absent, screensaver overflowing.
	if _, ok := pickIdle(reply("", false), reply("(uint64 10000000000,)", true), up, true); ok {
		t.Fatalf("overflowing screensaver accepted")
	}
	if _, ok := pickIdle(reply("", false), reply("", false), up, true); ok {
		t.Fatalf("no answers should be unknown")
	}
}

func TestInhibitedFrom(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("signals; this is read on Linux only")
	}
	exitErr := exec.Command("sh", "-c", "exit 1").Run()
	var ee *exec.ExitError
	if !errors.As(exitErr, &ee) || !ee.Exited() {
		t.Fatalf("expected an exit-status error, got %v", exitErr)
	}
	sigErr := exec.Command("sh", "-c", "kill -9 $$").Run()
	if !errors.As(sigErr, &ee) || ee.Exited() {
		t.Fatalf("expected a killed-by-signal error, got %v", sigErr)
	}
	const idleRow = "WHO UID USER PID COMM WHAT WHY MODE\nmpv 1000 tom 42 mpv idle playing block\n"
	cases := []struct {
		name string
		out  string
		err  error
		want bool
	}{
		{"idle inhibitor", idleRow, nil, true},
		{"no inhibitor", "No inhibitors.\n", nil, false},
		{"not installed", "", fmt.Errorf("exec: %w", exec.ErrNotFound), false},
		{"exit status", "", exitErr, false},
		{"timed out", "", context.DeadlineExceeded, true},
		{"killed by signal", "", sigErr, true},
		{"other error", "", errors.New("pipe broke"), true},
	}
	for _, c := range cases {
		got := inhibitedFrom(func() (string, error) { return c.out, c.err })
		if got != c.want {
			t.Errorf("%s: inhibitedFrom = %v, want %v", c.name, got, c.want)
		}
	}
}
