package appwindow

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"os/exec"
	"strings"
	"sync"
	"time"
)

var encoderArgs = sync.OnceValue(func() []string {
	out, _ := exec.Command("ffmpeg", "-hide_banner", "-encoders").Output()
	if strings.Contains(string(out), " libx264 ") {
		return []string{"-c:v", "libx264", "-preset", "ultrafast", "-tune", "zerolatency", "-crf", "17", "-maxrate", "60M", "-bufsize", "8M"}
	}
	return []string{"-c:v", "libopenh264", "-b:v", "16M"}
})

// record sends pictures of the top left w by h of a screen until the
// returned function is called. A slow network holds the encoder up, and it
// is then given fewer pictures rather than old ones.
func (s *screen) record(w, h int, send func(Picture) error) (stop func(), err error) {
	args := []string{"-hide_banner", "-loglevel", "error", "-nostdin", "-probesize", "32", "-analyzeduration", "0",
		"-f", "rawvideo", "-pix_fmt", "yuv420p", "-video_size", fmt.Sprintf("%dx%d", w, h), "-framerate", "60",
		"-color_range", "tv", "-colorspace", "bt709", "-color_primaries", "bt709", "-color_trc", "bt709", "-i", "pipe:0", "-fps_mode", "passthrough"}
	args = append(args, encoderArgs()...)
	args = append(args, "-g", "100000", "-bf", "0", "-f", "flv", "-flvflags", "no_duration_filesize+no_metadata", "-flush_packets", "1", "pipe:1")
	c, err := net.Dial("unix", s.socket)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command("ffmpeg", args...)
	in, err := cmd.StdinPipe()
	if err == nil {
		var out io.ReadCloser
		if out, err = cmd.StdoutPipe(); err == nil {
			if err = cmd.Start(); err == nil {
				go func() {
					_ = grab(c, s.cookie, w, h, func(b []byte) error { _, err := in.Write(b); return err })
					c.Close()
					in.Close()
				}()
				go func() {
					readFLV(bufio.NewReaderSize(out, 1<<20), w, h, send)
					c.Close()
					_ = cmd.Process.Kill()
					_ = cmd.Wait()
				}()
				return func() { c.Close(); _ = cmd.Process.Kill() }, nil
			}
		}
	}
	c.Close()
	return nil, err
}

// readFLV takes the pictures out of ffmpeg's stream. FLV says how long each
// picture is before it, so none waits for the next one to begin.
func readFLV(r io.Reader, w, h int, send func(Picture) error) {
	var head [13]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return
	}
	var setup [][]byte
	for {
		var t [11]byte
		if _, err := io.ReadFull(r, t[:]); err != nil {
			return
		}
		n := int(t[1])<<16 | int(t[2])<<8 | int(t[3])
		b := make([]byte, n+4)
		if _, err := io.ReadFull(r, b); err != nil {
			return
		}
		b = b[:n]
		if t[0] != 9 || n < 5 || b[0]&0x0f != 7 {
			continue
		}
		key := b[0]>>4 == 1
		switch b[1] {
		case 0:
			setup = avcSets(b[5:])
		case 1:
			p := Picture{Codec: H264, Time: float64(time.Now().UnixMicro()) / 1e6, Width: w, Height: h, Data: b[5:]}
			if key {
				p.Setup = setup
			}
			if send(p) != nil {
				return
			}
		}
	}
}

// avcSets reads the parameter sets out of an avcC record.
func avcSets(b []byte) (out [][]byte) {
	if len(b) < 6 {
		return nil
	}
	n := int(b[5] & 0x1f)
	b = b[6:]
	for pass := range 2 {
		for range n {
			if len(b) < 2 {
				return out
			}
			l := int(binary.BigEndian.Uint16(b))
			if len(b) < 2+l {
				return out
			}
			out, b = append(out, b[2:2+l]), b[2+l:]
		}
		if pass == 0 {
			if len(b) < 1 {
				return out
			}
			n, b = int(b[0]), b[1:]
		}
	}
	return out
}
