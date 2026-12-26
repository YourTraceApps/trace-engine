package main

import (
	"bytes"
	"net"
	"strings"
	"testing"
)

func TestRefusesNonLoopback(t *testing.T) {
	var stderr bytes.Buffer
	code := run([]string{"--listen", "0.0.0.0:47631", "--state-dir", t.TempDir()}, &stderr)
	if code != 1 || !strings.Contains(stderr.String(), "127.0.0.1") {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
}

func TestPortInUseMessage(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	_, port, _ := net.SplitHostPort(l.Addr().String())
	var stderr bytes.Buffer
	code := run([]string{"--listen", "127.0.0.1:" + port, "--state-dir", t.TempDir()}, &stderr)
	if code != 1 || !strings.Contains(stderr.String(), port) || !strings.Contains(stderr.String(), "in use") {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
}

func TestBadUpstreamRefused(t *testing.T) {
	var stderr bytes.Buffer
	code := run([]string{"--upstream", "not a url", "--state-dir", t.TempDir()}, &stderr)
	if code != 1 || !strings.Contains(stderr.String(), "upstream") {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
}
