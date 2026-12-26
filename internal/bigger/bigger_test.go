package bigger

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"aigate/internal/llamacpp"
	"aigate/packaging"
)

func TestPinnedReleaseCoversEverySystem(t *testing.T) {
	r := parseRelease(packaging.MagnitudeSums)
	if r.version != "0.3.50" || r.tag == "" {
		t.Fatalf("release = %+v", r)
	}
	for _, os := range []string{"darwin", "linux", "windows"} {
		for _, arch := range []string{"arm64", "amd64"} {
			if a := asset(os, arch); len(r.sums[a]) != 64 || r.sizes[a] <= 0 {
				t.Errorf("%s/%s: %q has no sum or size", os, arch, a)
			}
		}
	}
	if asset("plan9", "amd64") != "" || asset("linux", "riscv64") != "" {
		t.Error("a system without a package has one")
	}
}

// The 95B's estimate is 7.3 tokens a second here, and it measured 2.5 to 5:
// too few to offer.
func TestSpeedsAreWhatWasMeasured(t *testing.T) {
	raw, err := os.ReadFile("testdata/recommend.json")
	if err != nil {
		t.Fatal(err)
	}
	got, err := parseRecommended(raw, 32)
	if err != nil || len(got) != 1 || got[0].Name != "bigger/qwen4-35b-a3b" || got[0].WordsPerSecond != 9 {
		t.Errorf("offered %+v, %v", got, err)
	}
}

func TestRecommendedKeepsOnlyWhatThisAdds(t *testing.T) {
	useFullSpeed(t)
	raw, err := os.ReadFile("testdata/recommend.json")
	if err != nil {
		t.Fatal(err)
	}
	got, err := parseRecommended(raw, 32)
	if err != nil || len(got) == 0 {
		t.Fatalf("got %v, %v", got, err)
	}
	last := 1e9
	flagged := false
	for _, m := range got {
		if !strings.HasPrefix(m.Name, Prefix) || m.ID == "" || m.WordsPerSecond < 4 {
			t.Errorf("bad entry %+v", m)
		}
		if m.TokensPerSec < MinTokensPerSecond || m.TokensPerSec > last {
			t.Errorf("speed order or cut-off: %+v", m)
		}
		last = m.TokensPerSec
		if float64(m.SizeBytes)/1e9 < 25 {
			t.Errorf("%s fits in memory, so it is not for this list", m.Name)
		}
		if (m.License == "apache-2.0") != (m.LicenseURL == "") {
			t.Errorf("licence flag: %+v", m)
		}
		flagged = flagged || m.LicenseURL != ""
	}
	if !flagged {
		t.Error("expected a model with a licence to read")
	}
	if all, _ := parseRecommended(raw, 512); len(all) != 0 {
		t.Errorf("a computer that fits them all is offered %v", all)
	}
	if _, err := parseRecommended([]byte("nonsense"), 32); err == nil {
		t.Error("nonsense accepted")
	}
}

func TestCheckDownloadOpenDelete(t *testing.T) {
	t.Setenv("MAGNITUDE_NETWORK_KEY", "theirs")
	t.Setenv("TE_FAKE_FINISH", "1")
	s := newFake(t)
	if st := s.State(); st.Ready || len(st.Models) != 0 {
		t.Fatalf("before: %+v", st)
	}
	if _, err := os.Stat(root(s.StateDir)); err == nil {
		t.Fatal("looking at the state made files")
	}
	if !s.Check() || s.Check() {
		t.Fatal("one check at a time")
	}
	waitFor(t, "check", func() bool { st := s.State(); return st.Ready || st.Error != "" })
	st := s.State()
	if st.Error != "" || len(st.Models) == 0 {
		t.Fatalf("after check: %+v", st)
	}
	env, _ := os.ReadFile(filepath.Join(dataDir(s.StateDir), "env.txt"))
	if want := s.home + " leaked=\n"; string(env) != want {
		t.Errorf("environment %q, want %q", env, want)
	}
	conf, _ := os.ReadFile(filepath.Join(dataDir(s.StateDir), "config.json"))
	if !strings.Contains(string(conf), `"autoDownloadUpdates":false`) || !strings.Contains(string(conf), `"enabled":false`) {
		t.Errorf("settings %s", conf)
	}
	if !strings.Contains(calls(t, s), "memory set --ram-max 24G") {
		t.Errorf("the memory limit was not passed on:\n%s", calls(t, s))
	}
	list, err := os.ReadFile("testdata/list-installing.json")
	if err != nil {
		t.Fatal(err)
	}
	var name, id string
	for _, m := range st.Models {
		if strings.Contains(string(list), m.ID) {
			name, id = m.Name, m.ID
		}
	}
	if name == "" {
		t.Fatal("the captures share no model")
	}
	if _, err := s.Open(context.Background(), name); err != ErrNoModel {
		t.Errorf("open before download: %v", err)
	}
	done := make(chan struct{})
	if err := s.Download(name, func() { close(done) }); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "download", func() bool { return s.Has(name) || s.State().Error != "" })
	<-done
	if !strings.Contains(calls(t, s), "models pull "+id+" --context 64k") {
		t.Errorf("calls:\n%s", calls(t, s))
	}
	ep, err := s.Open(context.Background(), name)
	if err != nil || ep.ID != id || !strings.HasPrefix(ep.URL, "http://127.0.0.1:") {
		t.Fatalf("open: %+v %v", ep, err)
	}
	// A new run knows the model without starting anything.
	again := &Service{StateDir: s.StateDir}
	if !again.Has(name) || again.running() {
		t.Error("the list is not kept")
	}
	if err := s.Delete(context.Background(), name); err != nil || s.Has(name) {
		t.Errorf("delete: %v", err)
	}
	s.Stop()
	if s.running() || s.Check() {
		t.Error("still working after Stop")
	}
}

func TestDownloadCancelled(t *testing.T) {
	s := newFake(t)
	s.Check()
	waitFor(t, "check", func() bool { return s.State().Ready })
	list, _ := os.ReadFile("testdata/list-installing.json")
	for _, m := range s.State().Models {
		if strings.Contains(string(list), m.ID) {
			if err := s.Download(m.Name, nil); err != nil {
				t.Fatal(err)
			}
			if err := s.Download(m.Name, nil); err != ErrBusy {
				t.Errorf("second download: %v", err)
			}
			waitFor(t, "progress", func() bool { return s.State().DownloadPercent > 0 })
			s.Cancel()
			waitFor(t, "cancel", func() bool { return s.State().Downloading == "" })
			if st := s.State(); st.Error != "" || s.Has(m.Name) || !strings.Contains(calls(t, s), "models cancel "+m.ID) {
				t.Errorf("after cancel: %+v", st)
			}
			return
		}
	}
	t.Fatal("no model to download")
}

func TestNoRoomOnDisk(t *testing.T) {
	s := &Service{StateDir: t.TempDir(), FreeDiskGB: func() float64 { return 20 }}
	s.saved, s.loaded = saved{Models: []Model{{Name: "bigger/x", SizeBytes: 33e9}}}, true
	if err := s.Download("bigger/x", nil); err != errNoRoom {
		t.Errorf("got %v", err)
	}
	if err := s.Download("bigger/y", nil); err != ErrNoModel {
		t.Errorf("got %v", err)
	}
}

func TestDamagedPackageIsNotUsed(t *testing.T) {
	s := newFake(t)
	usePinned(t, ReleaseBase, strings.Repeat("0", 64))
	s.Check()
	waitFor(t, "check", func() bool { return s.State().Error != "" })
	if s.State().Error != errDamaged.Error() {
		t.Errorf("error %q", s.State().Error)
	}
	if _, ok := program(s.StateDir); ok {
		t.Error("a damaged package was installed")
	}
}

func TestKillStaleOnlyStopsOurs(t *testing.T) {
	s := newFake(t)
	if err := install(context.Background(), s.StateDir, func(string, int64, int64) {}, s.logf); err != nil {
		t.Fatal(err)
	}
	bin, _ := program(s.StateDir)
	start := func(path string) *exec.Cmd {
		a, _, _ := twoPorts()
		cmd := exec.Command(path, "serve")
		cmd.Env = append(os.Environ(), "HOME="+home(s.StateDir), "MAGNITUDE_PORT="+strconv.Itoa(a))
		c, err := llamacpp.StartCmd(cmd, filepath.Join(t.TempDir(), "log"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Process.Kill(); <-llamacpp.Exited(c) })
		return c
	}
	pid := func(c *exec.Cmd) {
		if err := os.WriteFile(pidFile(s.StateDir), []byte(strconv.Itoa(c.Process.Pid)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	exe, _ := os.Executable()
	other := start(exe) // the same program somewhere else: the person's own
	pid(other)
	KillStale(s.StateDir)
	select {
	case <-llamacpp.Exited(other):
		t.Fatal("stopped a program that is not ours")
	default:
	}
	ours := start(bin)
	pid(ours)
	KillStale(s.StateDir)
	<-llamacpp.Exited(ours)
}

// The program refuses a home whose socket path is over 103 bytes: found with
// the real one, in a folder like a long user name gives.
func TestLongFoldersGetAShortHome(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no socket path there")
	}
	h, done, err := shortHome("/s")
	if err != nil || h != "/s/bigger/home" {
		t.Errorf("short already: %q %v", h, err)
	}
	done()
	state := filepath.Join(t.TempDir(), strings.Repeat("long", 20))
	if err := os.MkdirAll(home(state), 0o700); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(home(state), "keep")
	if err := os.WriteFile(keep, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	h, done, err = shortHome(state)
	if err != nil || len(h)+len("/.magnitude/state/application.sock") > maxSocket {
		t.Fatalf("home %q (%d) %v", h, len(h), err)
	}
	if _, err := os.Stat(filepath.Join(h, "keep")); err != nil {
		t.Error("the short name leads elsewhere")
	}
	done()
	if _, err := os.Lstat(h); err == nil {
		t.Error("the short name was left")
	}
	if _, err := os.Stat(keep); err != nil {
		t.Error("the folder went with its short name")
	}
}

func TestCheckProgress(t *testing.T) {
	l, err := parseList([]byte(`{"initializing":false,"preparation":{"assessment":{"complete":false,"settledModels":25,"totalModels":50},"measurement":{"_tag":"Measuring","progress":{"completed":60,"total":120}}},"models":[]}`))
	if err != nil || l.settled || l.percent != 50 {
		t.Errorf("%+v %v", l, err)
	}
}

// The program keeps each model's context and exact revision in the same
// file as our settings, so a start must not lose them.
func TestStartKeepsTheModelsSettings(t *testing.T) {
	s := newFake(t)
	if err := install(context.Background(), s.StateDir, func(string, int64, int64) {}, s.logf); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dataDir(s.StateDir), "config.json")
	if err := os.WriteFile(file, []byte(`{"autoDownloadUpdates":true,"network":{"enabled":true,"port":1},"models":{"contexts":{"hf:x":65536}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(file)
	got := string(b)
	for _, want := range []string{`"hf:x":65536`, `"autoDownloadUpdates":false`, `"network":{"enabled":false}`} {
		if !strings.Contains(got, want) {
			t.Errorf("settings lack %s: %s", want, got)
		}
	}
}
