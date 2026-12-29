package jobcmd

import (
	"context"
	"fmt"
	"io"
	"path/filepath"

	"aigate/internal/adminclient"
)

// storage turns keeping files for the other computers on or off.
func storage(ctx context.Context, c *adminclient.Client, args []string, out io.Writer) error {
	folder := ""
	if len(args) == 2 {
		f, err := filepath.Abs(args[1])
		if err != nil {
			return err
		}
		folder = f
	}
	if err := c.SetStorage(ctx, args[0] == "on", folder); err != nil {
		return err
	}
	s, err := c.Storage(ctx)
	if err != nil {
		return err
	}
	if s.On {
		fmt.Fprintf(out, "Your other computers can keep files here, in %s (%.0f GB free).\n", s.Folder, s.FreeGB)
	} else {
		fmt.Fprintf(out, "Your other computers can't reach files here. What they kept is still in %s.\n", s.Folder)
	}
	return nil
}

// drives lists the storage on the other computers, and what a file manager
// needs to open each.
func drives(ctx context.Context, c *adminclient.Client, out io.Writer) error {
	p, err := c.Pool(ctx)
	if err != nil {
		return err
	}
	if len(p.Members) == 0 {
		fmt.Fprintln(out, "Connect another computer first, with join.")
	}
	for _, m := range p.Members {
		d, err := c.Drive(ctx, m.ID)
		if err != nil {
			fmt.Fprintf(out, "%s\n  %v\n", m.Name, err)
			continue
		}
		fmt.Fprintf(out, "%s\n  address   %s\n  user      %s\n  password  %s\n", m.Name, d.URL, d.User, d.Password)
	}
	return nil
}
