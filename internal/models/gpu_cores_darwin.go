package models

import (
	"context"
	"os/exec"
	"regexp"
	"strconv"
	"time"
)

var gpuCoreLine = regexp.MustCompile(`"gpu-core-count" = (\d+)`)

// gpuCores asks macOS how many graphics cores the chip has.
func gpuCores() int {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/sbin/ioreg", "-rc", "AGXAccelerator", "-d1").Output()
	if err != nil {
		return 0
	}
	m := gpuCoreLine.FindSubmatch(out)
	if m == nil {
		return 0
	}
	n, _ := strconv.Atoi(string(m[1]))
	return n
}
