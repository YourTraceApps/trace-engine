//go:build linux || windows

package appwindow

import (
	"runtime"
	"sync"
)

// Pictures are compressed in yuv420p with BT.709 colours. ffmpeg can turn
// them to and from a screen's own pixels, but keeps each picture until the
// next one arrives, so what a still window shows would be one change old.

// rows does f over bands of an h-high picture at once, each an even number.
func rows(h int, f func(from, to int)) {
	n := min(runtime.NumCPU(), 8)
	band := (h/n + 2) &^ 1
	var wg sync.WaitGroup
	for y := 0; y < h; y += band {
		wg.Go(func() { f(y, min(h, y+band)) })
	}
	wg.Wait()
}

// toYUV turns BGRX pixels, w by h (both even), into yuv420p.
func toYUV(px, out []byte, w, h int) {
	u, v := out[w*h:], out[w*h+w*h/4:]
	rows(h, func(from, to int) {
		for y := from; y < to; y += 2 {
			a, b := px[y*w*4:][:w*4], px[(y+1)*w*4:][:w*4]
			la, lb := out[y*w:][:w], out[(y+1)*w:][:w]
			cu, cv := u[y/2*(w/2):][:w/2], v[y/2*(w/2):][:w/2]
			for x := 0; x+1 < w; x += 2 {
				p, q := a[x*4:][:8], b[x*4:][:8]
				la[x] = luma(p[2], p[1], p[0])
				la[x+1] = luma(p[6], p[5], p[4])
				lb[x] = luma(q[2], q[1], q[0])
				lb[x+1] = luma(q[6], q[5], q[4])
				bl := int32(p[0]) + int32(p[4]) + int32(q[0]) + int32(q[4])
				g := int32(p[1]) + int32(p[5]) + int32(q[1]) + int32(q[5])
				r := int32(p[2]) + int32(p[6]) + int32(q[2]) + int32(q[6])
				cu[x/2] = byte((-6596*r - 22189*g + 28784*bl + 128<<18 + 1<<17) >> 18)
				cv[x/2] = byte((28784*r - 26145*g - 2639*bl + 128<<18 + 1<<17) >> 18)
			}
		}
	})
}

func luma(r, g, b byte) byte {
	return byte((11966*int32(r) + 40254*int32(g) + 4064*int32(b) + 16<<16 + 1<<15) >> 16)
}

// fromYUV turns yuv420p into BGRX pixels.
func fromYUV(in, px []byte, w, h int) {
	u, v := in[w*h:], in[w*h+w*h/4:]
	rows(h, func(from, to int) {
		for y := from; y < to; y++ {
			l, o := in[y*w:][:w], px[y*w*4:][:w*4]
			cu, cv := u[y/2*(w/2):][:w/2], v[y/2*(w/2):][:w/2]
			for x := range w {
				c, d, e := (int32(l[x])-16)*76309+1<<15, int32(cu[x/2])-128, int32(cv[x/2])-128
				p := o[x*4:][:4]
				p[0] = clamp((c + 138438*d) >> 16)
				p[1] = clamp((c - 13975*d - 34925*e) >> 16)
				p[2] = clamp((c + 117489*e) >> 16)
				p[3] = 255
			}
		}
	})
}

func clamp(v int32) byte { return byte(min(255, max(0, v))) }

// fromNV12 turns NV12, which has its colours in pairs, into BGRX pixels.
func fromNV12(in, px []byte, w, h int) {
	uv := in[w*h:]
	rows(h, func(from, to int) {
		for y := from; y < to; y++ {
			l, o, c2 := in[y*w:][:w], px[y*w*4:][:w*4], uv[y/2*w:][:w]
			for x := range w {
				c, d, e := (int32(l[x])-16)*76309+1<<15, int32(c2[x&^1])-128, int32(c2[x|1])-128
				p := o[x*4:][:4]
				p[0] = clamp((c + 138438*d) >> 16)
				p[1] = clamp((c - 13975*d - 34925*e) >> 16)
				p[2] = clamp((c + 117489*e) >> 16)
				p[3] = 255
			}
		}
	})
}
