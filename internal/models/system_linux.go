package models

import (
	"bufio"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
)

func systemInfo() (string, uint64) {
	var chip string
	var mem uint64
	if f, err := os.Open("/proc/cpuinfo"); err == nil {
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			// x86 has "model name"; many ARM boards only have "Hardware".
			if k, v, ok := strings.Cut(sc.Text(), ":"); ok && (strings.TrimSpace(k) == "model name" || strings.TrimSpace(k) == "Hardware") {
				chip = strings.TrimSpace(v)
				break
			}
		}
		f.Close()
	}
	if f, err := os.Open("/proc/meminfo"); err == nil {
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			if fields := strings.Fields(sc.Text()); len(fields) >= 2 && fields[0] == "MemTotal:" {
				kb, _ := strconv.ParseUint(fields[1], 10, 64)
				mem = kb * 1024
				break
			}
		}
		f.Close()
	}
	if chip == "" {
		chip = map[string]string{"arm64": "ARM processor", "amd64": "x86-64 processor"}[runtime.GOARCH]
	}
	return chip, mem
}

func hideWindow(*exec.Cmd) {}
