package models

import (
	"strconv"
	"strings"
)

// Choice is a model the gateway can recommend and download.
type Choice struct {
	Name string `json:"name"`
	// Tier is how the choice is described to people: Strong, Balanced, Light.
	Tier string `json:"tier"`
	// SizeGB is the approximate download size.
	SizeGB float64 `json:"size_gb"`
	// MinMemoryGB is the least memory a Mac should have to run it well.
	MinMemoryGB int    `json:"min_memory_gb"`
	Note        string `json:"note"`
}

// Choices is the recommended list, strongest first. Picked from published
// benchmarks and guides on 27 November 2026, and rechecked monthly. Sizes are Ollama's download sizes.
var Choices = []Choice{
	{Name: "qwen3.8:27b", Tier: "Strong", SizeGB: 17.7, MinMemoryGB: 32, Note: "The strongest that fits 32 GB. Tool use and long documents."},
	{Name: "gpt-oss:20b", Tier: "Fast", SizeGB: 13.8, MinMemoryGB: 24, Note: "Quick. Tested by Trace for dependable tool use."},
	{Name: "gemma4:12b", Tier: "Balanced", SizeGB: 8.0, MinMemoryGB: 16, Note: "A good all-rounder for 16 GB Macs."},
	{Name: "qwen3.5:4b", Tier: "Light", SizeGB: 3.3, MinMemoryGB: 8, Note: "Small and quick. Best for short text tasks."},
}

// Recommend returns the strongest choice that fits memoryGB, or false if
// the Mac is too small for any.
func Recommend(memoryGB int) (Choice, bool) {
	for _, c := range Choices {
		if memoryGB >= c.MinMemoryGB {
			return c, true
		}
	}
	return Choice{}, false
}

// System describes this computer.
type System struct {
	Chip     string `json:"chip"`
	MemoryGB int    `json:"memory_gb"`
	// GPUMemoryGB is the graphics card's own memory: on Windows and Linux
	// the first NVIDIA card's, or the largest other card's; 0 without one or
	// when the system doesn't say. On Apple silicon it is 0, since the
	// graphics share the computer's memory.
	GPUMemoryGB int `json:"gpu_memory_gb"`
	// GPUName is that card's name, "" without one.
	GPUName string `json:"gpu_name,omitempty"`
	// GPUVendor is its maker (VendorNVIDIA and so on), "" without one.
	GPUVendor string `json:"gpu_vendor,omitempty"`
	// GPUCores is how many graphics cores Apple silicon has, 0 elsewhere:
	// other makers count theirs differently, so adding them up says nothing.
	GPUCores int `json:"gpu_cores,omitempty"`
}

// ThisMac reads the processor name, memory size and graphics memory.
// (Named for the first platform; system_*.go have the Windows and Linux
// versions.)
func ThisMac() System {
	chip, mem := systemInfo()
	vendor, name, gb := graphicsCard()
	return System{Chip: strings.TrimSpace(chip), MemoryGB: int((mem + (1 << 29)) >> 30),
		GPUMemoryGB: gb, GPUName: name, GPUVendor: vendor, GPUCores: gpuCores()}
}

// parseGPUMemory reads the first line of
// "nvidia-smi --query-gpu=memory.total --format=csv,noheader,nounits" (MiB)
// as whole GB, rounded; 0 if it cannot.
func parseGPUMemory(out string) int {
	line, _, _ := strings.Cut(strings.TrimSpace(out), "\n")
	mib, err := strconv.ParseFloat(strings.TrimSpace(line), 64)
	if err != nil || mib <= 0 || mib > 1<<30 {
		return 0
	}
	return int(mib/1024 + 0.5)
}
