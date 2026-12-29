//go:build !linux && !windows

package farapps

import "errors"

// The Mac app does all this itself.

var errMac = errors.New("On this computer, use the Trace Engine app.")

func hook(string, string, Rule, []byte) error { return errMac }
func unhook(string, string, Rule) error       { return errMac }
func openHere(string, string, string) error   { return errMac }
func firefoxFolders() []string                { return nil }
func firefoxOpen(string) bool                 { return false }
