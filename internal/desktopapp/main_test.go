//go:build windows || linux

package desktopapp

import "testing"

func TestTurnOnAskedOnce(t *testing.T) {
	dir := t.TempDir()
	if turnOnAsked(dir) {
		t.Fatal("nobody asked")
	}
	askTurnOn(dir)
	if !turnOnAsked(dir) || turnOnAsked(dir) {
		t.Fatal("want one yes for one link")
	}
	askTurnOn(dir)
	markRunning(dir)
	if turnOnAsked(dir) {
		t.Fatal("a request from an earlier run was kept")
	}
}
