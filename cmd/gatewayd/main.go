// Command gatewayd is the gateway. It listens on this computer only, checks
// each app's key, and forwards requests to the local model server.
package main

import (
	"io"
	"os"

	"aigate/internal/gatewaycmd"
	"aigate/internal/jobs"
)

func main() {
	jobs.UseHelper()
	os.Exit(run(os.Args[1:], os.Stderr))
}

func run(args []string, stderr io.Writer) int { return gatewaycmd.Run(args, stderr) }
