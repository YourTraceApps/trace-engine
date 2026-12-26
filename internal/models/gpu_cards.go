package models

// Finding graphics cards that nvidia-smi doesn't know. The parsing has no
// build constraint; gpu_cards_linux.go and gpu_cards_windows.go call it.

import (
	"bufio"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Makers of graphics cards, as System.GPUVendor says them.
const (
	VendorNVIDIA = "nvidia"
	VendorAMD    = "amd"
	VendorIntel  = "intel"
)

// minCardBytes is the least memory of its own a card needs to count.
// Graphics built into a processor set aside less, and gain little over the
// processor.
const minCardBytes = 4<<30 - 256<<20

// gpuCard is one graphics card. bytes is 0 when it has memory of its own
// but the system doesn't say how much.
type gpuCard struct {
	vendor, name string
	bytes        uint64
}

func (c gpuCard) gb() int { return int((c.bytes + 1<<29) >> 30) }

// better picks the card with more memory.
func better(a, b gpuCard) gpuCard {
	if a.vendor == "" || (b.vendor != "" && b.bytes > a.bytes) {
		return b
	}
	return a
}

// readDRM finds the best AMD or Intel card in a /sys/class/drm tree. pciIDs
// are the places a list of card names may be.
func readDRM(dir string, pciIDs []string) gpuCard {
	var best gpuCard
	devices, _ := filepath.Glob(filepath.Join(dir, "card[0-9]*", "device"))
	for _, d := range devices {
		if strings.Contains(filepath.Base(filepath.Dir(d)), "-") {
			continue // a socket on the card, not a card
		}
		read := func(name string) string {
			b, _ := os.ReadFile(filepath.Join(d, name))
			return strings.TrimSpace(string(b))
		}
		c := gpuCard{}
		switch read("vendor") {
		case "0x1002":
			n, _ := strconv.ParseUint(read("mem_info_vram_total"), 10, 64)
			if n < minCardBytes {
				continue
			}
			c = gpuCard{vendor: VendorAMD, name: read("product_name"), bytes: n}
		case "0x8086":
			// The system doesn't say how much memory an Intel card has. A
			// window onto that much of it means it has its own.
			if largestWindow(read("resource")) < minCardBytes {
				continue
			}
			c = gpuCard{vendor: VendorIntel}
		default:
			continue
		}
		if c.name == "" {
			c.name = pciName(pciIDs, strings.TrimPrefix(read("vendor"), "0x"), strings.TrimPrefix(read("device"), "0x"))
		}
		if c.name == "" {
			c.name = map[string]string{VendorAMD: "AMD graphics card", VendorIntel: "Intel graphics card"}[c.vendor]
		}
		best = better(best, c)
	}
	return best
}

// largestWindow reads a PCI device's "resource" file ("start end flags" on
// each line, in hex) and returns the size of its largest region.
func largestWindow(s string) uint64 {
	var most uint64
	for _, line := range strings.Split(s, "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		start, err1 := strconv.ParseUint(f[0], 0, 64)
		end, err2 := strconv.ParseUint(f[1], 0, 64)
		if err1 == nil && err2 == nil && end > start && end-start+1 > most {
			most = end - start + 1
		}
	}
	return most
}

// pciName looks a card up in the first pci.ids there is. The name people
// know is in brackets: "Navi 32 [Radeon RX 7700 XT / 7800 XT]".
func pciName(files []string, vendor, device string) string {
	for _, p := range files {
		f, err := os.Open(p)
		if err != nil {
			continue
		}
		defer f.Close()
		in := false
		for sc := bufio.NewScanner(f); sc.Scan(); {
			line := sc.Text()
			switch {
			case line == "" || line[0] == '#' || strings.HasPrefix(line, "\t\t"):
			case line[0] != '\t':
				if in {
					return ""
				}
				in = strings.HasPrefix(line, vendor+" ")
			case in && strings.HasPrefix(line, "\t"+device+" "):
				name := strings.TrimSpace(line[1+len(device):])
				if a, b := strings.LastIndex(name, "["), strings.LastIndex(name, "]"); a >= 0 && b > a {
					name = name[a+1 : b]
				}
				return name
			}
		}
		return ""
	}
	return ""
}

// vendorOf reads the maker from a Windows device ID, "PCI\VEN_1002&DEV_…".
func vendorOf(id string) string {
	id = strings.ToUpper(id)
	switch {
	case strings.Contains(id, "VEN_10DE"):
		return VendorNVIDIA
	case strings.Contains(id, "VEN_1002"):
		return VendorAMD
	case strings.Contains(id, "VEN_8086"):
		return VendorIntel
	}
	return ""
}
