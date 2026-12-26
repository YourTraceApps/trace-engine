package models

import "testing"

func TestParseGPUMemory(t *testing.T) {
	for in, want := range map[string]int{
		"12288\n":       12,
		"24564\n8192\n": 24,
		" 8192 ":        8,
		"":              0,
		"[N/A]":         0,
		"-1":            0,
	} {
		if got := parseGPUMemory(in); got != want {
			t.Errorf("parseGPUMemory(%q) = %d, want %d", in, got, want)
		}
	}
}
