package appwindow

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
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
		"-L", "module-null-sink sink_name=app format=s16le rate=48000 channels=2")
	cmd.Env = append(os.Environ(), "PULSE_RUNTIME_PATH="+s.dir, "PULSE_STATE_PATH="+s.dir)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if cmd.Start() != nil {
		return
	}
	go func() { _ = cmd.Wait() }()
	s.pulse, s.sound = cmd, "unix:"+at
	s.env = append(s.env, "PULSE_SERVER="+s.sound)
	for range 100 { // an app that starts first would find no sound
		if _, err := os.Stat(at); err == nil {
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

// speaker plays what comes from the other computer.
type speaker struct {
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
	p.parts = make(chan []byte, 15)
	bin, err := exec.LookPath("pacat")
	if err != nil {
		return
	}
	cmd := exec.Command(bin, "--playback", "--raw", "--format=s16le", "--rate=48000", "--channels=2", "--latency-msec=50", "--client-name=Trace Engine")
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
