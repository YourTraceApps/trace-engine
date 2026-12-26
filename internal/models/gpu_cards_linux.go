package models

import "path/filepath"

// otherCard finds an AMD or Intel card that Vulkan can use: with no Vulkan
// driver installed, models run on the processor whatever the card.
func otherCard() gpuCard {
	driver := false
	for _, dir := range []string{"/usr/share/vulkan/icd.d", "/etc/vulkan/icd.d", "/usr/local/share/vulkan/icd.d"} {
		if m, _ := filepath.Glob(filepath.Join(dir, "*.json")); len(m) > 0 {
			driver = true
		}
	}
	if !driver {
		return gpuCard{}
	}
	return readDRM("/sys/class/drm", []string{"/usr/share/misc/pci.ids", "/usr/share/hwdata/pci.ids"})
}
