package jobcmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"aigate/internal/adminclient"
	"aigate/internal/appwindow"
)

// openApp lists the apps on the person's other computers, or shows the one
// called name here.
func openApp(ctx context.Context, c *adminclient.Client, name string, out io.Writer) error {
	p, err := c.Pool(ctx)
	if err != nil {
		return err
	}
	if len(p.Members) == 0 {
		return errors.New("Connect another computer first, with join.")
	}
	var why []string
	for _, m := range p.Members {
		conn, err := c.Window(ctx, m.ID)
		if err != nil {
			why = append(why, err.Error())
			continue
		}
		l := appwindow.NewLink(conn)
		apps, err := listApps(l)
		if err != nil {
			l.Close()
			why = append(why, err.Error())
			continue
		}
		if name == "" {
			fmt.Fprintf(out, "On %s:\n", m.Name)
			for _, a := range apps {
				fmt.Fprintln(out, "  "+a.Name)
			}
			l.Close()
			continue
		}
		for _, a := range apps {
			if strings.EqualFold(a.Name, name) || a.ID == name {
				fmt.Fprintf(out, "%s is running on %s.\n", a.Name, m.Name)
				return appwindow.View(ctx, l, appwindow.Shown{App: a.ID, Name: a.Name, From: m.Name})
			}
		}
		l.Close()
	}
	if name != "" && len(why) == 0 {
		return errors.New("None of your other computers has an app called " + name + ".")
	}
	if len(why) > 0 {
		return errors.New(strings.Join(why, "\n"))
	}
	return nil
}

func listApps(l *appwindow.Link) ([]appwindow.App, error) {
	t := time.AfterFunc(15*time.Second, l.Close)
	defer t.Stop()
	if err := l.Send("listApps", nil); err != nil {
		return nil, err
	}
	for {
		m, _, err := l.Receive()
		if err != nil {
			return nil, errors.New("The other computer didn't answer.")
		}
		if m == nil {
			continue
		}
		var apps []appwindow.App
		var text string
		if m.Name == "apps" && m.Value(&apps) {
			return apps, nil
		}
		if m.Name == "problem" && m.Value(&text) {
			return nil, errors.New(text)
		}
	}
}
