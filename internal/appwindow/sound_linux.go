package appwindow

import (
	"bufio"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

// startSound gives the app a sound output of its own. It plays nothing on
// this computer, and only this app is heard on it. Without the programs it
// takes, the app works as before, in silence.
func (s *screen) startSound() {
	for _, p := range []string{"pulseaudio", "parec"} {
		if _, err := exec.LookPath(p); err != nil {
			return
		}
	}
	at := filepath.Join(s.dir, "sound")
	if len(at) > 100 { // the longest name a socket can have is a little more
		return
	}
	cmd := exec.Command("pulseaudio", "-n", "--daemonize=no", "--use-pid-file=no", "--exit-idle-time=-1", "--log-level=error",
		"-L", "module-native-protocol-unix auth-cookie="+filepath.Join(s.dir, "sound-cookie")+" socket="+at,
		"-L", "module-null-sink sink_name=app format=s16le rate=48000 channels=2",
		// What the person's own microphone hears is played to a second output,
		// and an app recording here hears that one.
		"-L", "module-null-sink sink_name=heard format=s16le rate=48000 channels=2",
		"-L", "module-remap-source master=heard.monitor source_name=microphone source_properties=device.description=Microphone",
		"-L", "module-suspend-on-idle timeout=1")
	cmd.Env = append(os.Environ(), "PULSE_RUNTIME_PATH="+s.dir, "PULSE_STATE_PATH="+s.dir)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if cmd.Start() != nil {
		return
	}
	go func() { _ = cmd.Wait() }()
	s.pulse, s.sound = cmd, "unix:"+at
	s.mic = &speaker{server: s.sound, device: "heard"}
	s.env = append(s.env, "PULSE_SERVER="+s.sound)
	for range 100 { // an app that starts first would find no sound
		if _, err := os.Stat(at); err == nil {
			_ = exec.Command("pactl", "--server="+s.sound, "set-default-sink", "app").Run()
			_ = exec.Command("pactl", "--server="+s.sound, "set-default-source", "microphone").Run()
			go s.recordings()
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// listen sends what the app plays until the returned function is called.
func (s *screen) listen(send func([]byte) error) (stop func()) {
	if s.sound == "" {
		return func() {}
	}
	cmd := exec.Command("parec", "--server="+s.sound, "--device=app.monitor", "--raw", "--format=s16le", "--rate=48000", "--channels=2",
		"--latency-msec=20", "--process-time-msec=10")
	out, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return func() {}
	}
	go func() {
		quiet := soundRest
		b := make([]byte, soundPart)
		for {
			if _, err := io.ReadFull(out, b); err != nil {
				break
			}
			if silent(b) {
				quiet++
			} else {
				quiet = 0
			}
			// Nothing is sent while nothing plays.
			if quiet < soundRest && send(b) != nil {
				break
			}
		}
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()
	return func() { _ = cmd.Process.Kill() }
}

// soundPart is 10 ms, and soundRest how many silent ones end the sending.
const soundPart, soundRest = 48000 * 4 / 100, 50

func silent(b []byte) bool {
	for _, x := range b {
		if x != 0 {
			return false
		}
	}
	return true
}

// recordings says when an app starts and stops recording, so the person's
// microphone is on only while something listens to it.
func (s *screen) recordings() {
	cmd := exec.Command("pactl", "--server="+s.sound, "subscribe")
	out, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return
	}
	go func() { <-s.done; _ = cmd.Process.Kill() }()
	for lines := bufio.NewScanner(out); lines.Scan(); {
		if !strings.Contains(lines.Text(), "source-output") {
			continue
		}
		on := s.recorded()
		s.mu.Lock()
		if on != s.records {
			s.records = on
			if on {
				s.mic.once.Do(s.mic.start) // ready before the first word
			}
			if s.l != nil {
				go s.l.SendValue("microphone", on)
			}
		}
		s.mu.Unlock()
	}
	_ = cmd.Wait()
}

// recorded is whether anything records from the microphone now.
func (s *screen) recorded() bool {
	list := func(what string) [][]string {
		cmd := exec.Command("pactl", "--server="+s.sound, "list", "short", what)
		cmd.Env = append(os.Environ(), "LC_ALL=C")
		b, _ := cmd.Output()
		var rows [][]string
		for l := range strings.Lines(string(b)) {
			rows = append(rows, strings.Fields(l))
		}
		return rows
	}
	id := ""
	for _, r := range list("sources") {
		if len(r) > 1 && r[1] == "microphone" {
			id = r[0]
		}
	}
	for _, r := range list("source-outputs") {
		if id != "" && len(r) > 1 && r[1] == id {
			return true
		}
	}
	return false
}

// speaker plays what comes from the other computer: here, or to an app.
type speaker struct {
	server, device string // "" for this computer's own

	once  sync.Once
	parts chan []byte
}

func (p *speaker) play(b []byte) {
	p.once.Do(p.start)
	select {
	case p.parts <- b:
	default: // behind: leaving some out keeps the sound with the picture
	}
}

func (p *speaker) start() {
	n := 15
	if p.server != "" {
		n = 100 // speech has no picture to keep up with: every word counts
	}
	p.parts = make(chan []byte, n)
	bin, err := exec.LookPath("pacat")
	if err != nil {
		return
	}
	cmd := exec.Command(bin, "--playback", "--raw", "--format=s16le", "--rate=48000", "--channels=2", "--latency-msec=50", "--client-name=Trace Engine")
	if p.server != "" {
		cmd.Args = append(cmd.Args, "--server="+p.server, "--device="+p.device)
	}
	in, err := cmd.StdinPipe()
	if err != nil || cmd.Start() != nil {
		return
	}
	go func() {
		for b := range p.parts {
			if _, err := in.Write(b); err != nil {
				break
			}
		}
		in.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()
}
