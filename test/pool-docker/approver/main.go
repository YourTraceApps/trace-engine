// Command approver is the approving side of a pairing, for cross-system tests
// where the two computers can't find each other on the network (a Mac and a
// Docker container). It is told the joining computer's address instead of
// finding it, then does everything else exactly as the gateway does: hello and
// reveal (prints the code), waits for the joining computer's person to confirm,
// approves, and pings the new member over the encrypted connection.
//
//	approver -peer HOST:PORT -peer-id ID -peer-name NAME
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"aigate/internal/pool"
	"aigate/internal/store"
)

func main() {
	peer := flag.String("peer", "", "the joining computer's pool address, host:port")
	peerID := flag.String("peer-id", "", "the joining computer's id")
	peerName := flag.String("peer-name", "", "the joining computer's name")
	port := flag.Int("port", 47632, "the pool port this computer would listen on, sent to the joining computer")
	flag.Parse()
	if *peer == "" || *peerID == "" {
		fail("usage: approver -peer HOST:PORT -peer-id ID -peer-name NAME")
	}
	dir, err := os.MkdirTemp("", "approver")
	check(err)
	defer os.RemoveAll(dir)
	id, err := pool.LoadOrCreateIdentity(dir)
	check(err)
	st, err := store.Open(filepath.Join(dir, "state.db"))
	check(err)
	defer st.Close()
	n := pool.NewNode(id, st, pool.NewFakeDiscovery(), *port)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	w := pool.Waiting{ID: *peerID, Name: *peerName, Addr: *peer}
	code, err := n.Hello(ctx, w)
	check(err)
	fmt.Printf("CODE %s\n", code) // the harness compares this with the joining computer's screen
	fmt.Printf("SELF %s %s\n", id.ID, id.Name)
	check(n.Approve(ctx, *peerID)) // waits until the joining computer confirms
	ms, err := st.Members()
	check(err)
	if len(ms) != 1 || ms[0].ID != *peerID {
		fail("approved, but the member list is %v", ms)
	}
	name, err := n.Ping(ctx, ms[0])
	check(err)
	fmt.Printf("PAIRED %s (ping answered by %q over the encrypted connection)\n", ms[0].Name, name)
}

func check(err error) {
	if err != nil {
		fail("%v", err)
	}
}

func fail(format string, a ...any) {
	fmt.Fprintf(os.Stderr, "FAIL: "+format+"\n", a...)
	os.Exit(1)
}
