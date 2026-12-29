//go:build !linux && !windows

package appwindow

import (
	"context"
	"errors"
)

// View is for Windows and Linux. On a Mac the Trace Engine app shows the window.
func View(context.Context, *Link, Shown) error {
	return errors.New("On this computer, open it from the Trace Engine app.")
}
