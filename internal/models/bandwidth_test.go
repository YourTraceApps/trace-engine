package models

import "testing"

func TestBandwidthTable(t *testing.T) {
	for _, c := range []struct {
		sys  System
		want float64
	}{
		{System{Chip: "Apple M1"}, 68},
		{System{Chip: "Apple M1 Pro"}, 200},
		{System{Chip: "Apple M1 Max"}, 400},
		{System{Chip: "Apple M2"}, 100},
		{System{Chip: "Apple M2 Pro"}, 200},
		{System{Chip: "Apple M2 Max"}, 400},
		{System{Chip: "Apple M3"}, 100},
		{System{Chip: "Apple M3 Pro"}, 150},
		{System{Chip: "Apple M3 Max"}, 400},
		{System{Chip: "Apple M1 Ultra"}, 800},
		{System{Chip: "Apple M2 Ultra"}, 800},
		{System{Chip: "Apple M3 Ultra"}, 819},
		{System{Chip: "Apple M4"}, 120},
		{System{Chip: "Apple M4 Pro"}, 273},
		{System{Chip: "Apple M4 Max"}, 546},
		{System{Chip: "AMD Ryzen 9", GPUName: "NVIDIA GeForce RTX 3060"}, 360},
		{System{GPUName: "NVIDIA GeForce RTX 3070"}, 448},
		{System{GPUName: "NVIDIA GeForce RTX 3080"}, 760},
		{System{GPUName: "NVIDIA GeForce RTX 3090"}, 936},
		{System{GPUName: "NVIDIA GeForce RTX 4060"}, 272},
		{System{GPUName: "NVIDIA GeForce RTX 4070"}, 504},
		{System{GPUName: "NVIDIA GeForce RTX 4080"}, 717},
		{System{GPUName: "NVIDIA GeForce RTX 4090"}, 1008},
		{System{Chip: "Intel(R) Core(TM) i7"}, 40},
		{System{}, 40},
	} {
		if got := BandwidthGBs(c.sys); got != c.want {
			t.Errorf("BandwidthGBs(%+v) = %v, want %v", c.sys, got, c.want)
		}
	}
}

func TestParseGPUName(t *testing.T) {
	if got := parseGPUName("NVIDIA GeForce RTX 4070\nNVIDIA GeForce RTX 3060\n"); got != "NVIDIA GeForce RTX 4070" {
		t.Fatalf("got %q", got)
	}
	if got := parseGPUName(""); got != "" {
		t.Fatalf("got %q", got)
	}
}
