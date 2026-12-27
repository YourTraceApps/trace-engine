// Command ready is the program behind Trace Engine's own jobs, the ones
// that need no program from the person. It is built into the gateway as
// internal/jobs/ready.wasm.gz; "go generate ./internal/jobs" makes that file.
//
//	ready photos <photo> <folder>   saves a smaller copy of a photo
//	ready try <range>               counts the primes in a range, to see
//	                                the computers work together
package main

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	_ "image/png"
	"os"
	"path/filepath"
	"strings"
)

const longest = 2048 // pixels on the longer side

func main() {
	switch a := os.Args; {
	case len(a) == 4 && a[1] == "photos":
		photo(a[2], a[3])
	case len(a) == 3 && a[1] == "try":
		try(a[2])
	default:
		fail(fmt.Errorf("usage: ready photos <photo> <folder> | ready try <range>"))
	}
}

func photo(file, folder string) {
	raw, err := os.ReadFile(file)
	fail(err)
	src, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		fail(fmt.Errorf("this isn't a JPEG or PNG photo"))
	}
	name := filepath.Base(file)
	out, err := os.Create(filepath.Join(folder, strings.TrimSuffix(name, filepath.Ext(name))+".jpg"))
	fail(err)
	w := bufio.NewWriter(out)
	fail(jpeg.Encode(w, turn(shrink(src), orientation(raw)), &jpeg.Options{Quality: 85}))
	fail(w.Flush())
	fail(out.Close())
}

// shrink averages the pixels each new pixel covers, over white. A photo
// that is small already keeps its size.
func shrink(src image.Image) *image.RGBA {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if m := max(w, h); m > longest {
		w, h = max(1, w*longest/m), max(1, h*longest/m)
	}
	// Over white, in one plain layout: far quicker than asking the photo
	// for each pixel.
	flat := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	if o, ok := src.(interface{ Opaque() bool }); !ok || !o.Opaque() {
		draw.Draw(flat, flat.Rect, image.White, image.Point{}, draw.Src)
		draw.Draw(flat, flat.Rect, src, b.Min, draw.Over)
	} else {
		draw.Draw(flat, flat.Rect, src, b.Min, draw.Src)
	}
	if w == b.Dx() && h == b.Dy() {
		return flat
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		y0, y1 := y*b.Dy()/h, (y+1)*b.Dy()/h
		for x := range w {
			x0, x1 := x*b.Dx()/w, (x+1)*b.Dx()/w
			var r, g, bl, n uint32
			for sy := y0; sy < y1; sy++ {
				row := flat.Pix[sy*flat.Stride+x0*4 : sy*flat.Stride+x1*4]
				for k := 0; k+3 < len(row); k += 4 {
					r, g, bl, n = r+uint32(row[k]), g+uint32(row[k+1]), bl+uint32(row[k+2]), n+1
				}
			}
			o := dst.PixOffset(x, y)
			dst.Pix[o], dst.Pix[o+1], dst.Pix[o+2], dst.Pix[o+3] = uint8(r/n), uint8(g/n), uint8(bl/n), 255
		}
	}
	return dst
}

// turn puts a photo the right way up. Cameras save it as the sensor saw it
// and note how to turn it (EXIF orientation, 1 to 8).
func turn(src *image.RGBA, how int) image.Image {
	if how < 2 || how > 8 {
		return src
	}
	w, h := src.Rect.Dx(), src.Rect.Dy()
	dw, dh := w, h
	if how >= 5 {
		dw, dh = h, w
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y := range h {
		for x := range w {
			p := [9][2]int{2: {w - 1 - x, y}, 3: {w - 1 - x, h - 1 - y}, 4: {x, h - 1 - y}, 5: {y, x},
				6: {h - 1 - y, x}, 7: {h - 1 - y, w - 1 - x}, 8: {y, w - 1 - x}}[how]
			dst.SetRGBA(p[0], p[1], src.RGBAAt(x, y))
		}
	}
	return dst
}

// orientation reads a JPEG's EXIF orientation, or 0 when it has none.
func orientation(b []byte) int {
	if len(b) < 4 || b[0] != 0xff || b[1] != 0xd8 {
		return 0
	}
	for i := 2; i+4 <= len(b) && b[i] == 0xff && b[i+1] != 0xda; {
		end := i + 2 + int(binary.BigEndian.Uint16(b[i+2:]))
		if end > len(b) || end < i+4 {
			return 0
		}
		if t, ok := bytes.CutPrefix(b[i+4:end], []byte("Exif\x00\x00")); ok && b[i+1] == 0xe1 && len(t) >= 8 {
			var o binary.ByteOrder = binary.BigEndian
			if t[0] == 'I' {
				o = binary.LittleEndian
			}
			at := int64(o.Uint32(t[4:]))
			if at+2 > int64(len(t)) {
				return 0
			}
			n := int64(o.Uint16(t[at:]))
			for e := at + 2; n > 0 && e+12 <= int64(len(t)); e, n = e+12, n-1 {
				if o.Uint16(t[e:]) == 0x0112 {
					return int(o.Uint16(t[e+8:]))
				}
			}
			return 0
		}
		i = end
	}
	return 0
}

func try(file string) {
	raw, err := os.ReadFile(file)
	fail(err)
	var from, to int
	_, err = fmt.Sscan(string(raw), &from, &to)
	fail(err)
	n := 0
	for i := max(from, 2); i < to; i++ {
		prime := true
		for d := 2; d*d <= i; d++ {
			if i%d == 0 {
				prime = false
				break
			}
		}
		if prime {
			n++
		}
	}
	fmt.Println(n)
}

func fail(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
