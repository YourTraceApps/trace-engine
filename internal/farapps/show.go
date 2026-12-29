package farapps

import (
	"bufio"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"aigate/internal/adminclient"
	"aigate/internal/appwindow"
)

// Show opens an app the person runs on another computer, in a window here,
// and returns when it closes. page is a web page for it to open, or "". When
// the other computer isn't there, the copy here opens instead.
func Show(ctx context.Context, c *adminclient.Client, dir, key, page string) error {
	r, ok := Rules(dir)[key]
	if !ok {
		return errors.New("That app isn't set to run on another computer any more.")
	}
	return show(ctx, c, dir, key, r, page)
}

// ShowOn is Show for an app that is only on another computer.
func ShowOn(ctx context.Context, c *adminclient.Client, dir string, r Rule) error {
	return show(ctx, c, dir, Key(r.Name)+"@"+r.Computer, r, "")
}

func show(ctx context.Context, c *adminclient.Client, dir, key string, r Rule, page string) error {
	if u, err := url.Parse(page); page != "" && (err != nil || u.Scheme != "http" && u.Scheme != "https") {
		page = "" // only web pages go across: files are on this computer
	}
	sock := filepath.Join(dir, fmt.Sprintf("app-%x.sock", sha256.Sum256([]byte(key)))[:20]+".sock")
	if pass(sock, page) {
		return nil // already open: that window came forward
	}
	pages := make(chan string, 16)
	if page != "" {
		pages <- page
	}
	_ = os.Remove(sock)
	if ln, err := net.Listen("unix", sock); err == nil {
		_ = os.Chmod(sock, 0o600)
		defer ln.Close()
		go take(ln, pages)
	}
	back := func(why error) error {
		if r.Local != "" && openHere(dir, r.Local, page) == nil {
			return nil
		}
		return why
	}
	conn, err := c.Window(ctx, r.Computer)
	if err != nil {
		return back(err)
	}
	used := make(chan int64, 1)
	came := false
	err = appwindow.View(ctx, appwindow.NewLink(conn), appwindow.Shown{App: r.App, Name: r.Name, From: r.ComputerName, Pages: pages, Opened: func() {
		came = true
		go func() {
			id, _ := c.Used(context.Background(), "app", r.Name, r.ComputerName)
			used <- id
		}()
	}})
	if !came && err != nil {
		return back(err)
	}
	if came {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		select {
		case id := <-used:
			if id != 0 {
				_ = c.UseEnded(ctx, id)
			}
		case <-ctx.Done():
		}
	}
	return err
}

// pass gives the page to the window that already shows this app.
func pass(sock, page string) bool {
	c, err := net.DialTimeout("unix", sock, time.Second)
	if err != nil {
		return false
	}
	defer c.Close()
	_, err = fmt.Fprintln(c, page)
	return err == nil
}

func take(ln net.Listener, pages chan<- string) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
		if line, err := bufio.NewReader(c).ReadString('\n'); err == nil {
			select {
			case pages <- strings.TrimSpace(line):
			default:
			}
		}
		c.Close()
	}
}
