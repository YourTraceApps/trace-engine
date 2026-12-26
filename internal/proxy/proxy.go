// Package proxy forwards requests to one upstream model server and streams
// the reply back without parsing or rebuilding it.
package proxy

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"

	"aigate/internal/apierr"
)

// NewTransport returns the transport used to reach the upstream. It has no
// response or overall timeout: a cold model can take minutes to answer, and
// some apps wait up to 300 seconds themselves.
func NewTransport() *http.Transport {
	return &http.Transport{
		DialContext:           (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
		DisableCompression:    true, // never re-encode the stream
		ResponseHeaderTimeout: 0,
		IdleConnTimeout:       0,
		MaxIdleConnsPerHost:   8,
	}
}

// Options are optional hooks. Both may be nil.
type Options struct {
	// OnError answers the app when the upstream cannot be reached. The
	// default says Ollama is not running.
	OnError func(w http.ResponseWriter, r *http.Request)
	// Tap may replace a successful reply's body with one that passes the
	// same bytes through, for example to read usage counts.
	Tap func(resp *http.Response)
}

// New returns a handler that forwards each request's path and query to
// upstream. The only changes it makes are removing the caller's
// Authorization and X-Api-Key headers and removing upstream CORS headers from the reply.
func New(upstream *url.URL, opts ...Options) http.Handler {
	var o Options
	if len(opts) > 0 {
		o = opts[0]
	}
	return &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(upstream)
			pr.Out.Header.Del("Authorization")
			pr.Out.Header.Del("X-Api-Key")
		},
		Transport:     NewTransport(),
		FlushInterval: -1, // flush every write, so stream chunks are not held back
		ModifyResponse: func(resp *http.Response) error {
			for k := range resp.Header {
				if strings.HasPrefix(k, "Access-Control-") {
					resp.Header.Del(k)
				}
			}
			if o.Tap != nil && resp.StatusCode/100 == 2 {
				o.Tap(resp)
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if errors.Is(r.Context().Err(), context.Canceled) {
				return // the app went away; there is nobody to answer
			}
			if o.OnError != nil {
				o.OnError(w, r)
				return
			}
			apierr.Write(w, http.StatusServiceUnavailable, "upstream_unavailable", "ollama_not_running",
				"The AI engine is not running. Turn Trace Engine off and on again, or choose Set Up in its settings, then try again.")
		},
		ErrorLog: nil,
	}
}
