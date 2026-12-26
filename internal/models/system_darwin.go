package models

import (
	"encoding/binary"
	"syscall"
)

func systemInfo() (string, uint64) {
	chip, _ := syscall.Sysctl("machdep.cpu.brand_string")
	var mem uint64
	if raw, err := syscall.Sysctl("hw.memsize"); err == nil {
		// syscall.Sysctl returns the raw value as a string and drops a
		// trailing zero byte; pad back to 8 bytes.
		b := []byte(raw)
		for len(b) < 8 {
			b = append(b, 0)
		}
		mem = binary.LittleEndian.Uint64(b[:8])
	}
	return chip, mem
}
