package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"aigate/internal/runfile"
)

// runConnect lists and decides connect requests through the running
// gateway's admin routes, as the menu-bar app will.
func runConnect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("gatewayctl connect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	stateDir := fs.String("state-dir", defaultStateDir(), "folder for the gateway's state")
	if len(args) < 1 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	verb := args[0]
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	fail := func(format string, a ...any) int {
		fmt.Fprintf(stderr, "gatewayctl: "+format+"\n", a...)
		return 1
	}
	port, err := runfile.ReadPort(*stateDir)
	if err != nil {
		return fail("the gateway does not seem to be running (no %s)", runfile.FileName)
	}
	secret, err := runfile.ReadSecret(*stateDir)
	if err != nil {
		return fail("cannot read %s: %v", runfile.SecretFile, err)
	}
	call := func(method, path string) (*http.Response, error) {
		req, _ := http.NewRequest(method, "http://127.0.0.1:"+strconv.Itoa(port)+path, nil)
		req.Header.Set("X-Admin-Secret", secret)
		return (&http.Client{Timeout: 5 * time.Second}).Do(req)
	}

	switch verb {
	case "list":
		resp, err := call("GET", "/admin/pending")
		if err != nil {
			return fail("%v", err)
		}
		defer resp.Body.Close()
		var list []struct {
			UserCode string    `json:"user_code"`
			AppName  string    `json:"app_name"`
			Expires  time.Time `json:"expires_at"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
			return fail("unexpected answer: %v", err)
		}
		if len(list) == 0 {
			fmt.Fprintln(stdout, "No apps are waiting.")
		}
		for _, p := range list {
			fmt.Fprintf(stdout, "%-12s  %s  (expires %s)\n", p.UserCode, p.AppName, p.Expires.Local().Format(time.TimeOnly))
		}
	case "approve", "deny":
		if fs.NArg() != 1 {
			return fail("give the code the app shows, for example TULIP-42")
		}
		resp, err := call("POST", "/admin/pending/"+fs.Arg(0)+"/"+verb)
		if err != nil {
			return fail("%v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			body, _ := io.ReadAll(resp.Body)
			return fail("%s: %s", resp.Status, body)
		}
		fmt.Fprintf(stdout, "%sd %s\n", map[string]string{"approve": "approve", "deny": "denie"}[verb], fs.Arg(0))
	default:
		fmt.Fprint(stderr, usage)
		return 2
	}
	return 0
}
