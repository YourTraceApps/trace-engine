package models

import (
	"encoding/binary"

	"golang.org/x/sys/windows/registry"
)

// displayClass is where Windows keeps each display driver's details.
const displayClass = `SYSTEM\CurrentControlSet\Control\Class\{4d36e968-e325-11ce-bfc1-08002be10318}`

// otherCard finds the best card Windows has a display driver for.
func otherCard() gpuCard {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, displayClass, registry.ENUMERATE_SUB_KEYS)
	if err != nil {
		return gpuCard{}
	}
	defer k.Close()
	names, _ := k.ReadSubKeyNames(-1)
	var best gpuCard
	for _, n := range names {
		s, err := registry.OpenKey(registry.LOCAL_MACHINE, displayClass+`\`+n, registry.QUERY_VALUE)
		if err != nil {
			continue // "Properties" is closed to ordinary users
		}
		id, _, _ := s.GetStringValue("MatchingDeviceId")
		name, _, _ := s.GetStringValue("DriverDesc")
		size, _, err := s.GetIntegerValue("HardwareInformation.qwMemorySize")
		if err != nil { // some drivers write it as bytes
			if b, _, err := s.GetBinaryValue("HardwareInformation.qwMemorySize"); err == nil && len(b) == 8 {
				size = binary.LittleEndian.Uint64(b)
			}
		}
		s.Close()
		if v := vendorOf(id); v != "" && size >= minCardBytes {
			best = better(best, gpuCard{vendor: v, name: name, bytes: size})
		}
	}
	return best
}
