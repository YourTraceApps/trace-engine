//go:build !linux

package appwindow

import "net"

// Host is this computer's side of running apps for others. Here the gateway
// cannot do it alone: on a Mac the Trace Engine app does (server/windows.go).
type Host struct{}

func NewHost(string) *Host   { return nil }
func (*Host) Serve(net.Conn) {}
func (*Host) Close()         {}
