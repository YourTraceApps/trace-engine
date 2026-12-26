package models

import (
	"regexp"
	"strings"
)

// unknownBandwidthGBs is the memory bandwidth assumed for a computer the
// table does not know.
const unknownBandwidthGBs = 40

var appleBandwidth = map[string]float64{
	"m1": 68, "m1 pro": 200, "m1 max": 400, "m1 ultra": 800,
	"m2": 100, "m2 pro": 200, "m2 max": 400, "m2 ultra": 800,
	"m3": 100, "m3 pro": 150, "m3 max": 400, "m3 ultra": 819,
	"m4": 120, "m4 pro": 273, "m4 max": 546,
}

var nvidiaBandwidth = map[string]float64{
	"3060": 360, "3070": 448, "3080": 760, "3090": 936,
	"4060": 272, "4070": 504, "4080": 717, "4090": 1008,
}

// radeonBandwidth and arcBandwidth are keyed by model number, with the
// slower card's figure where cards share one.
var radeonBandwidth = map[string]float64{
	"6600": 224, "6700": 320, "6800": 512, "6900": 512,
	"7600": 288, "7700": 432, "7800": 624, "7900": 576,
	"9060": 320, "9070": 644,
}

var arcBandwidth = map[string]float64{"a750": 512, "a770": 512, "b570": 380, "b580": 456}

var (
	appleChip  = regexp.MustCompile(`\bm(\d)(?: (pro|max|ultra))?\b`)
	rtxCard    = regexp.MustCompile(`\brtx\s*(\d{4})\b`)
	radeonCard = regexp.MustCompile(`\brx\s*(\d{4})\b`)
	arcCard    = regexp.MustCompile(`\barc\b.*?\b([ab]\d{3})\b`)
)

// BandwidthGBs is the memory bandwidth, in GB a second, of the chip or
// graphics card that runs models on sys. It feeds the speed estimate; a
// computer not in the table counts as 40.
func BandwidthGBs(sys System) float64 {
	if m := rtxCard.FindStringSubmatch(strings.ToLower(sys.GPUName)); m != nil {
		if bw, ok := nvidiaBandwidth[m[1]]; ok {
			return bw
		}
	}
	for _, t := range []struct {
		card  *regexp.Regexp
		known map[string]float64
	}{{radeonCard, radeonBandwidth}, {arcCard, arcBandwidth}} {
		if m := t.card.FindStringSubmatch(strings.ToLower(sys.GPUName)); m != nil && t.known[m[1]] > 0 {
			return t.known[m[1]]
		}
	}
	chip := strings.ToLower(sys.Chip)
	if strings.Contains(chip, "apple") || strings.HasPrefix(chip, "m") {
		if m := appleChip.FindStringSubmatch(chip); m != nil {
			key := "m" + m[1]
			if m[2] != "" {
				key += " " + m[2]
			}
			if bw, ok := appleBandwidth[key]; ok {
				return bw
			}
		}
	}
	return unknownBandwidthGBs
}

// parseGPUName reads the first line of
// "nvidia-smi --query-gpu=name --format=csv,noheader".
func parseGPUName(out string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(out), "\n")
	return strings.TrimSpace(line)
}
