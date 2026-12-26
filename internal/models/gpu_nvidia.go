//go:build linux || windows

package models

import (
	"context"
	"os/exec"
	"time"
)

// graphicsCard is the NVIDIA card if its tool answers, else the best other.
func graphicsCard() (vendor, name string, gb int) {
	if gb = gpuMemoryGB(); gb > 0 {
		return VendorNVIDIA, gpuName(), gb
	}
	c := otherCard()
	return c.vendor, c.name, c.gb()
}

// gpuMemoryGB asks nvidia-smi, when present, for the first card's memory.
func gpuMemoryGB() int {
	bin, err := exec.LookPath("nvidia-smi")
	if err != nil {
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "--query-gpu=memory.total", "--format=csv,noheader,nounits")
	hideWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return 0
	}
	return parseGPUMemory(string(out))
}

// gpuName asks nvidia-smi, when present, for the first card's name.
func gpuName() string {
	bin, err := exec.LookPath("nvidia-smi")
	if err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "--query-gpu=name", "--format=csv,noheader")
	hideWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return parseGPUName(string(out))
}
