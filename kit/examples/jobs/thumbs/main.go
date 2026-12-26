// Command thumbs makes a small copy of a photo. It is an example of a
// program for Trace Engine's jobs. Build it and give it a folder of photos:
//
//	GOOS=wasip1 GOARCH=wasm go build -o thumbs.wasm ./kit/examples/jobs/thumbs
//	traceengine run thumbs.wasm --each photos/*.jpg --out small
//
// It gets the photo's path and the results folder as its two arguments.
package main

import (
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	_ "image/png"
	"os"
	"path/filepath"
	"strings"
)

const longest = 400 // pixels on the longer side

func main() {
	if len(os.Args) != 3 {
		fail(fmt.Errorf("usage: thumbs <photo> <folder>"))
	}
	in, err := os.Open(os.Args[1])
	fail(err)
	src, _, err := image.Decode(in)
	fail(err)
	name := filepath.Base(os.Args[1])
	name = strings.TrimSuffix(name, filepath.Ext(name)) + ".jpg"
	out, err := os.Create(filepath.Join(os.Args[2], name))
	fail(err)
	fail(jpeg.Encode(out, shrink(src), &jpeg.Options{Quality: 85}))
	fail(out.Close())
}

// shrink averages the pixels each new pixel covers.
func shrink(src image.Image) image.Image {
	b := src.Bounds()
	by := max(1, (max(b.Dx(), b.Dy())+longest-1)/longest)
	dst := image.NewRGBA(image.Rect(0, 0, max(1, b.Dx()/by), max(1, b.Dy()/by)))
	for y := range dst.Rect.Dy() {
		for x := range dst.Rect.Dx() {
			var r, g, bl, n uint64
			for sy := b.Min.Y + y*by; sy < min(b.Min.Y+(y+1)*by, b.Max.Y); sy++ {
				for sx := b.Min.X + x*by; sx < min(b.Min.X+(x+1)*by, b.Max.X); sx++ {
					cr, cg, cb, _ := src.At(sx, sy).RGBA()
					r, g, bl, n = r+uint64(cr), g+uint64(cg), bl+uint64(cb), n+1
				}
			}
			dst.SetRGBA(x, y, color.RGBA{uint8(r / n >> 8), uint8(g / n >> 8), uint8(bl / n >> 8), 255})
		}
	}
	return dst
}

func fail(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
