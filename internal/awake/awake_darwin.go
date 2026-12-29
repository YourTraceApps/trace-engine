package awake

import (
	"os"
	"strconv"
)

// hold uses the system's caffeinate, which ends with this program (-w).
func hold() func() {
	return tools([]string{"/usr/bin/caffeinate", "-i", "-w", strconv.Itoa(os.Getpid())})
}
