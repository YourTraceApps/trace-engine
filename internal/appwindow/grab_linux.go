package appwindow

import (
	"bytes"
	"errors"
	"net"
	"time"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/damage"
	"github.com/jezek/xgb/shm"
	"github.com/jezek/xgb/xfixes"
	"github.com/jezek/xgb/xproto"
	"golang.org/x/sys/unix"
)

// sharedMem is memory this program and the display both see.
type sharedMem struct {
	mem []byte
	seg shm.Seg
	x   *xgb.Conn
}

func newSharedMem(x *xgb.Conn, size int) (*sharedMem, error) {
	id, err := unix.SysvShmGet(unix.IPC_PRIVATE, size, unix.IPC_CREAT|0o600)
	if err != nil {
		return nil, err
	}
	defer unix.SysvShmCtl(id, unix.IPC_RMID, nil) // goes once both let go
	mem, err := unix.SysvShmAttach(id, 0, 0)
	if err != nil {
		return nil, err
	}
	seg, err := shm.NewSegId(x)
	if err == nil {
		err = shm.AttachChecked(x, seg, uint32(id), false).Check()
	}
	if err != nil {
		_ = unix.SysvShmDetach(mem)
		return nil, err
	}
	return &sharedMem{mem[:size], seg, x}, nil
}

func (m *sharedMem) free() {
	shm.Detach(m.x, m.seg)
	_ = unix.SysvShmDetach(m.mem)
}

// grab gives f the top left w by h of a hidden screen, in yuv420p, at once
// and then each time it changes, at most 60 times a second. f may take its
// time: changes meanwhile make one picture. It ends when f says so or c closes.
func grab(c net.Conn, cookie string, w, h int, f func([]byte) error) error {
	x, err := xgb.NewConnNetWithCookieHex(c, cookie)
	if err != nil {
		return err
	}
	defer x.Close()
	if err := errors.Join(shm.Init(x), xfixes.Init(x), damage.Init(x)); err != nil {
		return err
	}
	if _, err := xfixes.QueryVersion(x, 5, 0).Reply(); err != nil {
		return err
	}
	if _, err := damage.QueryVersion(x, 1, 1).Reply(); err != nil {
		return err
	}
	root := xproto.Drawable(xproto.Setup(x).DefaultScreen(x).Root)
	d, err := damage.NewDamageId(x)
	if err != nil {
		return err
	}
	if err := damage.CreateChecked(x, d, root, damage.ReportLevelNonEmpty).Check(); err != nil {
		return err
	}
	m, err := newSharedMem(x, w*h*4)
	if err != nil {
		return err
	}
	defer m.free()
	last, out := make([]byte, w*h*4), make([]byte, w*h*3/2)
	const gap = time.Second / 60
	for first := true; ; first = false {
		if !first {
			for {
				e, xerr := x.WaitForEvent()
				if e == nil && xerr == nil {
					return nil
				}
				if _, ok := e.(damage.NotifyEvent); ok {
					break
				}
			}
		}
		start := time.Now()
		damage.Subtract(x, d, 0, 0) // before looking, so nothing is missed
		if _, err := shm.GetImage(x, root, 0, 0, uint16(w), uint16(h), 0xffffffff, xproto.ImageFormatZPixmap, m.seg, 0).Reply(); err != nil {
			return err
		}
		if first || !bytes.Equal(m.mem, last) {
			copy(last, m.mem)
			toYUV(last, out, w, h)
			if err := f(out); err != nil {
				return err
			}
		}
		time.Sleep(gap - time.Since(start))
	}
}
