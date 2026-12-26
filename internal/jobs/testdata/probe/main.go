// Command probe is a boxed program for the tests: it does what its first
// argument says, including trying to get out of the box.
package main

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func check(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(3)
	}
}

func main() {
	switch os.Args[1] {
	case "upper":
		es, err := os.ReadDir("/in")
		check(err)
		for _, e := range es {
			b, err := os.ReadFile("/in/" + e.Name())
			check(err)
			check(os.MkdirAll("/out/sub", 0o755))
			check(os.WriteFile("/out/sub/"+e.Name(), []byte(strings.ToUpper(string(b))), 0o644))
		}
		fmt.Println("done")
	case "escape":
		// Each path given must not open, by any route.
		for _, p := range os.Args[2:] {
			for _, base := range []string{"", "/in/", "/out/", "/in/../../../../../../..", "/out/../../../../../../.."} {
				if b, err := os.ReadFile(base + p); err == nil {
					fmt.Println("ESCAPED", base+p, string(b))
				}
			}
			if err := os.Symlink(p, "/out/link"); err == nil {
				if b, err := os.ReadFile("/out/link"); err == nil {
					fmt.Println("ESCAPED link", p, string(b))
				}
			}
			if err := os.WriteFile("/out/../../../../../../.."+p, []byte("owned"), 0o644); err == nil {
				fmt.Println("WROTE", p)
			}
		}
		for _, d := range []string{"/", "/in/../..", ".."} {
			es, _ := os.ReadDir(d)
			for _, e := range es {
				if n := e.Name(); n != "in" && n != "out" && n != "x.txt" {
					fmt.Println("SAW", filepath.Join(d, n))
				}
			}
		}
		if len(os.Environ()) > 0 {
			fmt.Println("ENV", os.Environ())
		}
		if c, err := net.DialTimeout("tcp", "127.0.0.1:"+strings.TrimSpace(os.Args[len(os.Args)-1]), time.Second); err == nil {
			c.Close()
			fmt.Println("CONNECTED")
		}
		if err := os.WriteFile("/in/x.txt", []byte("changed"), 0o644); err == nil {
			fmt.Println("CHANGED INPUT")
		}
	case "spin":
		for {
		}
	case "sleep":
		time.Sleep(time.Hour)
	case "hog":
		var keep [][]byte
		for {
			b := make([]byte, 8<<20)
			for i := range b {
				b[i] = 1
			}
			keep = append(keep, b)
			fmt.Fprint(os.Stderr, len(keep), " ")
		}
	case "flood":
		f, err := os.Create("/out/big")
		check(err)
		check(f.Truncate(1 << 40))
	case "many":
		for i := 0; ; i++ {
			check(os.WriteFile(fmt.Sprint("/out/", i), nil, 0o644))
		}
	case "fail":
		fmt.Fprintln(os.Stderr, "no good")
		os.Exit(7)
	}
}
