//go:build cgo

package appwindow

// #cgo LDFLAGS: -lole32
// #include "decode_windows.h"
import "C"

import (
	"errors"
	"unsafe"
)

// decoder turns pictures into pixels. It is used from one thread.
type decoder struct {
	d    *C.te_dec
	w, h int
	nv12 []byte
}

func newDecoder(w, h int) (*decoder, error) {
	d := C.te_dec_new(C.int(w), C.int(h))
	if d == nil {
		return nil, errors.New("This Windows has no video decoder. In Settings › Apps › Optional features, add Media Feature Pack, then try again.")
	}
	return &decoder{d: d, w: w, h: h, nv12: make([]byte, w*h*3/2)}, nil
}

// feed gives it a picture and puts the newest one in px, w by h BGRX. ok is
// false until there is one.
func (d *decoder) feed(b, px []byte) (ok bool, err error) {
	if len(b) == 0 {
		return false, nil
	}
	switch C.te_dec_feed(d.d, (*C.uchar)(unsafe.Pointer(&b[0])), C.int(len(b)), (*C.uchar)(unsafe.Pointer(&d.nv12[0]))) {
	case 1:
		fromNV12(d.nv12, px, d.w, d.h)
		return true, nil
	case 0:
		return false, nil
	}
	return false, errors.New("the decoder stopped")
}

func (d *decoder) stop() {
	if d != nil {
		C.te_dec_free(d.d)
	}
}
