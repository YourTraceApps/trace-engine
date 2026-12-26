// Command gatewayctl is a development tool for making and revoking keys by
// hand, before the app with its approval window exists. It is not shipped
// to users: it writes to the state file directly, and the gateway itself
// has no network route that creates a key.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"aigate/internal/brand"
	"aigate/internal/store"
)

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

const usage = `usage:
  gatewayctl key create --name <app> [--state-dir <dir>]
  gatewayctl key list [--state-dir <dir>]
  gatewayctl key revoke [--state-dir <dir>] <grant-id>
  gatewayctl connect list [--state-dir <dir>]
  gatewayctl connect approve|deny [--state-dir <dir>] <code>
`

// defaultStateDir is the system's place for app data: Application Support
// on macOS, %AppData% on Windows, ~/.config on Linux.
func defaultStateDir() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, brand.DirName)
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) >= 1 && args[0] == "connect" {
		return runConnect(args[1:], stdout, stderr)
	}
	if len(args) < 2 || args[0] != "key" {
		fmt.Fprint(stderr, usage)
		return 2
	}
	fs := flag.NewFlagSet("gatewayctl", flag.ContinueOnError)
	fs.SetOutput(stderr)
	name := fs.String("name", "", "the app's name")
	stateDir := fs.String("state-dir", defaultStateDir(), "folder for the gateway's state")
	if err := fs.Parse(args[2:]); err != nil {
		return 2
	}
	fail := func(format string, a ...any) int {
		fmt.Fprintf(stderr, "gatewayctl: "+format+"\n", a...)
		return 1
	}
	if err := os.MkdirAll(*stateDir, 0o700); err != nil {
		return fail("cannot create state folder: %v", err)
	}
	st, err := store.Open(filepath.Join(*stateDir, "state.db"))
	if err != nil {
		return fail("%v", err)
	}
	defer st.Close()

	switch args[1] {
	case "create":
		if *name == "" {
			return fail("give the app a name with --name")
		}
		key, g, err := st.CreateGrant(*name)
		if err != nil {
			return fail("%v", err)
		}
		fmt.Fprintf(stdout, "grant: %s\napp:   %s\nkey:   %s\n\nThis key is shown once. Store it now.\n", g.ID, g.AppName, key)
	case "list":
		grants, err := st.List()
		if err != nil {
			return fail("%v", err)
		}
		for _, g := range grants {
			state, used := "active", "never used"
			if g.Revoked {
				state = "revoked"
			}
			if g.LastUsedAt != nil {
				used = "last used " + g.LastUsedAt.Format(time.DateTime)
			}
			u, err := st.UsageTotal(g.ID)
			if err != nil {
				return fail("%v", err)
			}
			fmt.Fprintf(stdout, "%s  %-8s  %s  (%s; %d requests, %d tokens in, %d out)\n",
				g.ID, state, g.AppName, used, u.Requests, u.PromptTokens, u.CompletionTokens)
		}
	case "revoke":
		if fs.NArg() != 1 {
			return fail("give the grant ID to revoke")
		}
		if err := st.Revoke(fs.Arg(0)); errors.Is(err, store.ErrNotFound) {
			return fail("no grant with ID %s", fs.Arg(0))
		} else if err != nil {
			return fail("%v", err)
		}
		fmt.Fprintf(stdout, "revoked %s\n", fs.Arg(0))
	default:
		fmt.Fprint(stderr, usage)
		return 2
	}
	return 0
}
