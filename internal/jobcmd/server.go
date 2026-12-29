package jobcmd

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"aigate/internal/adminclient"
)

const commandUsage = `Commands for Trace Engine, for a computer with no screen:

  status             what this computer and the others are doing
  join               add this computer to your others
  share always       work for your other computers whenever this one is on
  share idle         only when nobody is using it and it has power
  share off          don't work for them
  add                add another computer that is running join
  add you@server     put Trace Engine on a Linux server and add it, over ssh
  jobs on|off        run jobs for your other computers, or stop
  combine on|off     run big AI models together with your other computers, or stop
  apps on|off        let your other computers use this one's apps, or stop
  storage on|off     let your other computers keep files on this one, or stop
                     (storage on <folder> to say where)
  storage            the storage on your other computers, and how to open it
  open               list the apps on your other computers
  open <app>         use one of them here
  setup [model]      install what answers questions, and a model if named
  run <program>      give your computers a job (run --help says more)

Each takes --state-dir <dir> if Trace Engine's folder isn't the usual one.
`

// Has reports whether name is one of this package's commands.
func Has(name string) bool {
	switch name {
	case "run", "status", "join", "add", "share", "jobs", "setup", "apps", "combine", "storage", "open", "help":
		return true
	}
	return false
}

// Command runs one command against the gateway on this computer.
func Command(args []string, stateDir string, in io.Reader, stdout, stderr io.Writer) int {
	if args[0] == "run" {
		return Run(args[1:], stateDir, stdout, stderr)
	}
	name, rest := args[0], []string{}
	for i := 1; i < len(args); i++ {
		if args[i] == "--state-dir" && i+1 < len(args) {
			i++
			stateDir = args[i]
			continue
		}
		rest = append(rest, args[i])
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	c := adminclient.New(stateDir)
	var err error
	switch {
	case name == "status" && len(rest) == 0:
		err = status(ctx, c, stdout)
	case name == "join" && len(rest) == 0:
		err = join(ctx, c, in, stdout)
	case name == "add" && len(rest) == 0:
		err = add(ctx, c, in, stdout)
	case name == "add" && len(rest) == 1:
		err = addServer(ctx, c, rest[0], stdout)
	case name == "jobs" && len(rest) == 1 && (rest[0] == "on" || rest[0] == "off"):
		if err = c.SetJobs(ctx, rest[0] == "on"); err == nil {
			fmt.Fprintf(stdout, "Jobs for your other computers are %s.\n", rest[0])
		}
	case name == "share" && len(rest) == 1 && (rest[0] == "always" || rest[0] == "idle" || rest[0] == "off"):
		on, idle := rest[0] != "off", rest[0] == "idle"
		ch := adminclient.RulesChange{Share: &on}
		if on {
			ch.OnlyIdle, ch.NotOnBattery = &idle, &idle
		}
		if err = c.SetRules(ctx, ch); err == nil {
			fmt.Fprintln(stdout, map[string]string{
				"always": "This computer works for your others whenever it's on.",
				"idle":   "This computer works for your others when nobody is using it and it has power.",
				"off":    "This computer doesn't work for your others.",
			}[rest[0]])
		}
	case name == "combine" && len(rest) == 1 && (rest[0] == "on" || rest[0] == "off"):
		on := rest[0] == "on"
		if err = c.SetRules(ctx, adminclient.RulesChange{Combine: &on}); err == nil {
			fmt.Fprintln(stdout, map[string]string{"on": "This computer can run big AI models together with your others.", "off": "This computer doesn't run AI models together with your others."}[rest[0]])
		}
	case name == "apps" && len(rest) == 1 && (rest[0] == "on" || rest[0] == "off"):
		if err = c.SetWindows(ctx, rest[0] == "on"); err == nil {
			fmt.Fprintln(stdout, map[string]string{"on": "Your other computers can use this one's apps.", "off": "Your other computers can't use this one's apps."}[rest[0]])
		}
	case name == "storage" && len(rest) == 0:
		err = drives(ctx, c, stdout)
	case name == "storage" && (len(rest) == 1 && rest[0] == "off" || len(rest) <= 2 && rest[0] == "on"):
		err = storage(ctx, c, rest, stdout)
	case name == "open":
		err = openApp(ctx, c, strings.Join(rest, " "), stdout)
	case name == "setup" && len(rest) <= 1:
		model := ""
		if len(rest) == 1 {
			model = rest[0]
		}
		err = setup(ctx, c, model, stdout)
	default:
		fmt.Fprint(stderr, commandUsage)
		return 2
	}
	if err != nil {
		if errors.Is(err, adminclient.ErrNotRunning) {
			err = errors.New("Trace Engine isn't running on this computer. Start it and try again.")
		}
		if errors.Is(err, context.Canceled) {
			err = errors.New("Stopped.")
		}
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

// whyText says why a computer isn't taking work, from the gateway's code.
func whyText(why string) string {
	switch why {
	case "off":
		return "switched off"
	case "paused":
		return "paused"
	case "in_use":
		return "someone is using it"
	case "on_battery":
		return "on battery"
	}
	return "starting"
}

func status(ctx context.Context, c *adminclient.Client, out io.Writer) error {
	p, err := c.Pool(ctx)
	if err != nil {
		return err
	}
	sharing := "on"
	if !p.SharingNow.OK {
		sharing = "waiting (" + whyText(p.SharingNow.Why) + ")"
	}
	fmt.Fprintf(out, "%s (this computer)\n  sharing %s, jobs %s\n", p.Self.Name, sharing, onOff(p.Jobs))
	if p.Self.Hardware != "" {
		fmt.Fprintf(out, "  %s\n", p.Self.Hardware)
	}
	if ms, err := c.Models(ctx); err == nil {
		for _, m := range ms {
			fmt.Fprintf(out, "  model %s\n", m.Name)
		}
	}
	if len(p.Members) == 0 {
		fmt.Fprintln(out, "Not working with other computers yet. Use join to add this one.")
	}
	for _, m := range p.Members {
		state := "away"
		if m.Status != nil && !m.Status.Away {
			state = "ready"
			if !m.Status.Sharing {
				state = "not sharing right now (" + whyText(m.Status.Why) + ")"
			}
		}
		fmt.Fprintf(out, "%s\n  %s\n", m.Name, state)
		if m.Status != nil && m.Status.Hardware != "" {
			fmt.Fprintf(out, "  %s\n", m.Status.Hardware)
		}
	}
	return nil
}

// join waits to be added from another computer, and asks the person here
// to compare the codes, as the window does.
func join(ctx context.Context, c *adminclient.Client, in io.Reader, out io.Writer) error {
	p, err := c.Pool(ctx)
	if err != nil {
		return err
	}
	before := len(p.Members)
	if err := c.OpenJoin(ctx); err != nil {
		return err
	}
	closeWindow := func() {
		end, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = c.CloseJoin(end)
	}
	fmt.Fprintf(out, "On your other computer, open Trace Engine › Settings › Computers and press Connect beside \"%s\".\n(On one with no screen, run add.) Waiting…\n", p.Self.Name)
	answers := make(chan string)
	go func() {
		defer close(answers)
		for s := bufio.NewScanner(in); s.Scan(); {
			select {
			case answers <- strings.ToLower(strings.TrimSpace(s.Text())):
			case <-ctx.Done():
				return
			}
		}
	}()
	asked := ""
	for {
		select {
		case <-ctx.Done():
			closeWindow()
			return ctx.Err()
		case <-time.After(700 * time.Millisecond):
		}
		if p, err = c.Pool(ctx); err != nil {
			return err
		}
		if len(p.Members) > before {
			fmt.Fprintf(out, "Joined. This computer now works with %s.\n", p.Members[len(p.Members)-1].Name)
			return nil
		}
		if p.Join.Error != "" {
			return errors.New(p.Join.Error)
		}
		if !p.Join.Open {
			return errors.New("No computer was added in time. Run join to try again.")
		}
		if p.Join.Code == "" || p.Join.Confirmed || p.Join.Code == asked {
			continue
		}
		asked = p.Join.Code
		fmt.Fprintf(out, "\n%s wants to add this computer.\nDoes it show the code %s? Type yes or no:\n", p.Join.FromName, asked)
		var a string
		var ok bool
		select {
		case <-ctx.Done():
			closeWindow()
			return ctx.Err()
		case a, ok = <-answers:
		}
		if ok && (a == "yes" || a == "y") {
			if err := c.ConfirmJoin(ctx, asked); err != nil {
				return err
			}
			fmt.Fprintln(out, "Now finish on the other computer.")
			continue
		}
		if err := c.RejectJoin(ctx); err != nil {
			return err
		}
		closeWindow()
		return errors.New("Not joined.")
	}
}

// add finds a computer that is waiting in join, and adds it once the person
// says both show the same code.
func add(ctx context.Context, c *adminclient.Client, in io.Reader, out io.Writer) error {
	fmt.Fprintln(out, "Looking for a computer that is waiting to join…")
	var found []adminclient.NearbyComputer
	for end := time.Now().Add(time.Minute); len(found) == 0; {
		var err error
		if found, err = c.Nearby(ctx); err != nil {
			return err
		}
		if len(found) == 0 && time.Now().After(end) {
			return errors.New("No computer is waiting. Run join on the other one, then try again.")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
	lines := bufio.NewScanner(in)
	pick := found[0]
	if len(found) > 1 {
		for i, n := range found {
			fmt.Fprintf(out, "  %d  %s\n", i+1, n.Name)
		}
		fmt.Fprintln(out, "Which one? Type its number:")
		var n int
		if !lines.Scan() {
			return errors.New("Nothing was added.")
		}
		if _, err := fmt.Sscan(lines.Text(), &n); err != nil || n < 1 || n > len(found) {
			return errors.New("That isn't one of the numbers. Nothing was added.")
		}
		pick = found[n-1]
	}
	code, err := c.Hello(ctx, pick.ID)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "Does %s show the code %s? Type yes or no:\n", pick.Name, code)
	a := ""
	if lines.Scan() {
		a = strings.ToLower(strings.TrimSpace(lines.Text()))
	}
	if a != "yes" && a != "y" {
		return errors.New("Nothing was added.")
	}
	fmt.Fprintln(out, "Say yes on the other computer too.")
	if err := c.ApprovePool(ctx, pick.ID); err != nil {
		return err
	}
	fmt.Fprintf(out, "Added. This computer now works with %s.\n", pick.Name)
	return nil
}

// setup installs the AI engine if nothing answers yet, and a model.
func setup(ctx context.Context, c *adminclient.Client, model string, out io.Writer) error {
	e, err := c.Engine(ctx)
	if err != nil {
		return err
	}
	if !e.Running {
		if _, err := c.Models(ctx); err == nil {
			e.Running = true // one the person installed is answering
		}
	}
	if !e.Running {
		fmt.Fprintf(out, "Installing the AI engine (about %d MB)…\n", e.DownloadMB)
		if err := c.InstallEngine(ctx); err != nil {
			return err
		}
		shown := -10
		for {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Second):
			}
			if e, err = c.Engine(ctx); err != nil {
				return err
			}
			if e.Error != "" {
				return errors.New(e.Error)
			}
			if p := int(e.Percent); p >= shown+10 {
				shown = p
				fmt.Fprintf(out, "  %d%%\n", p)
			}
			if e.Running && !e.Active {
				break
			}
		}
	}
	fmt.Fprintln(out, "The AI engine is ready.")
	if model == "" {
		return nil
	}
	fmt.Fprintf(out, "Downloading %s…\n", model)
	shown := -10
	if err := c.Pull(ctx, model, func(p adminclient.Progress) {
		if n := int(p.Percent); n >= shown+10 {
			shown = n
			fmt.Fprintf(out, "  %d%%\n", n)
		}
	}); err != nil {
		return err
	}
	fmt.Fprintf(out, "%s is ready.\n", model)
	return nil
}
