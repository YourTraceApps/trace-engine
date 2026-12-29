package adminclient

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/url"
	"time"
)

// Window connects to member id to use an app there (internal/appwindow).
func (c *Client) Window(ctx context.Context, id string) (net.Conn, error) {
	req, err := c.request(ctx, http.MethodGet, "/admin/pool/members/"+url.PathEscape(id)+"/window", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "trace-window/1")
	var conn net.Conn
	hc := &http.Client{Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		var err error
		conn, err = (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, addr)
		return conn, err
	}}}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, ErrNotRunning
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		defer resp.Body.Close()
		return nil, readError(resp)
	}
	return upgraded{conn, resp.Body.(io.ReadWriteCloser)}, nil
}

// upgraded reads and writes through the reply's body, which has whatever
// arrived with the reply, and closes the connection under it.
type upgraded struct {
	net.Conn
	rw io.ReadWriteCloser
}

func (u upgraded) Read(p []byte) (int, error)  { return u.rw.Read(p) }
func (u upgraded) Write(p []byte) (int, error) { return u.rw.Write(p) }
func (u upgraded) Close() error                { return u.rw.Close() }
