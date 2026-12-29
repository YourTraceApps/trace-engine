package appwindow

import (
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	winmm        = windows.NewLazySystemDLL("winmm.dll")
	pWaveOpen    = winmm.NewProc("waveOutOpen")
	pWavePrepare = winmm.NewProc("waveOutPrepareHeader")
	pWaveFree    = winmm.NewProc("waveOutUnprepareHeader")
	pWaveWrite   = winmm.NewProc("waveOutWrite")
	pWaveReset   = winmm.NewProc("waveOutReset")
	pWaveClose   = winmm.NewProc("waveOutClose")
)

type waveFormat struct {
	tag, channels uint16
	rate, bytes   uint32
	align, bits   uint16
	extra         uint16
}

type waveHeader struct {
	data            uintptr
	length, written uint32
	user            uintptr
	flags, loops    uint32
	next, reserved  uintptr
}

const headerDone = 1

// speaker plays what comes from the other computer.
type speaker struct {
	mu     sync.Mutex
	tried  bool
	device uintptr
	parts  []*soundPart
}

type soundPart struct {
	h waveHeader
	b []byte
}

func (p *speaker) play(b []byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.tried {
		p.tried = true
		f := waveFormat{tag: 1, channels: 2, rate: 48000, bytes: 48000 * 4, align: 4, bits: 16}
		if r, _, _ := pWaveOpen.Call(uintptr(unsafe.Pointer(&p.device)), 0xffffffff, uintptr(unsafe.Pointer(&f)), 0, 0, 0); r != 0 {
			p.device = 0
		}
	}
	if p.device == 0 || len(b) == 0 {
		return
	}
	waiting := p.parts[:0]
	for _, s := range p.parts {
		if s.h.flags&headerDone != 0 {
			pWaveFree.Call(p.device, uintptr(unsafe.Pointer(&s.h)), unsafe.Sizeof(s.h))
		} else {
			waiting = append(waiting, s)
		}
	}
	clear(p.parts[len(waiting):])
	p.parts = waiting
	if len(p.parts) >= 15 {
		return // behind: leaving some out keeps the sound with the picture
	}
	s := &soundPart{b: append([]byte(nil), b...)}
	s.h.data, s.h.length = uintptr(unsafe.Pointer(&s.b[0])), uint32(len(b))
	if r, _, _ := pWavePrepare.Call(p.device, uintptr(unsafe.Pointer(&s.h)), unsafe.Sizeof(s.h)); r != 0 {
		return
	}
	if r, _, _ := pWaveWrite.Call(p.device, uintptr(unsafe.Pointer(&s.h)), unsafe.Sizeof(s.h)); r != 0 {
		pWaveFree.Call(p.device, uintptr(unsafe.Pointer(&s.h)), unsafe.Sizeof(s.h))
		return
	}
	p.parts = append(p.parts, s) // kept until Windows has played it
}

func (p *speaker) stop() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.device == 0 {
		return
	}
	pWaveReset.Call(p.device)
	for _, s := range p.parts {
		pWaveFree.Call(p.device, uintptr(unsafe.Pointer(&s.h)), unsafe.Sizeof(s.h))
	}
	pWaveClose.Call(p.device)
	p.device, p.parts = 0, nil
}
