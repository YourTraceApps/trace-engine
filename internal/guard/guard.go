// Package guard is the gateway's outer wall. It makes sure the gateway only
// listens on this computer, and turns away requests that come from a web
// page or that arrive under the wrong host name.
package guard

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"

	"aigate/internal/apierr"
)

// MaxBody is the largest request body accepted. Apps send images inline, so
// it is generous.
const MaxBody int64 = 64 << 20

// ollamaPort is refused as a listen port: apps treat that port as Ollama and
// change what they send.
const ollamaPort = 11434

// CheckLoopback returns nil only for 127.0.0.1 with a usable port. The
// gateway must never be reachable from another machine.
func CheckLoopback(addr string) error {
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("listen address %q must look like 127.0.0.1:<port>", addr)
	}
	if host != "127.0.0.1" {
		return fmt.Errorf("listen address %q is not allowed: the gateway only listens on 127.0.0.1", addr)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return fmt.Errorf("listen address %q has no usable port", addr)
	}
	if port == ollamaPort {
		return fmt.Errorf("port %d belongs to the AI engine; choose another", ollamaPort)
	}
	return nil
}

// Gate checks the Host header and the absence of an Origin header. It reads
// nothing from the body, so it is safe to run before the key check.
func Gate(port int, next http.Handler) http.Handler {
	allowed := map[string]bool{
		"127.0.0.1:" + strconv.Itoa(port): true,
		"localhost:" + strconv.Itoa(port): true,
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// A page on another site can point its own host name at 127.0.0.1
		// (DNS rebinding). Its requests then carry that other host name.
		if !allowed[r.Host] {
			apierr.Write(w, http.StatusForbidden, "forbidden", "bad_host",
				"This address is not allowed. Use 127.0.0.1.")
			return
		}
		// Browsers add Origin to cross-site requests, and Sec-Fetch-Site to
		// every request; desktop apps send neither.
		_, origin := r.Header["Origin"]
		_, fetchSite := r.Header["Sec-Fetch-Site"]
		if origin || fetchSite {
			apierr.Write(w, http.StatusForbidden, "forbidden", "browser_not_allowed",
				"Web pages cannot use this gateway.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// BodyCap reads the body into memory once, up to maxBody, so an oversize
// request gets a clean 413. It must run after the key check: otherwise any
// local program could make the gateway hold memory without a key.
func BodyCap(maxBody int64, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ContentLength > maxBody {
			tooLarge(w, maxBody)
			return
		}
		if r.Body != nil && r.Body != http.NoBody {
			data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
			if err != nil {
				var mbe *http.MaxBytesError
				if errors.As(err, &mbe) {
					tooLarge(w, maxBody)
					return
				}
				apierr.Write(w, http.StatusBadRequest, "invalid_request_error", "body_unreadable",
					"The request body could not be read.")
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(data))
			r.ContentLength = int64(len(data))
			r.TransferEncoding = nil
		}
		next.ServeHTTP(w, r)
	})
}

// Middleware is Gate followed by BodyCap, for callers with no key check in
// between.
func Middleware(port int, maxBody int64, next http.Handler) http.Handler {
	return Gate(port, BodyCap(maxBody, next))
}

func tooLarge(w http.ResponseWriter, maxBody int64) {
	apierr.Write(w, http.StatusRequestEntityTooLarge, "invalid_request_error", "body_too_large",
		fmt.Sprintf("The request is larger than the %d MB limit.", maxBody>>20))
}
