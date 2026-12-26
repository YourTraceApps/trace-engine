// Package auth turns a request's key into the grant it belongs to, or
// refuses the request. Every request needs a key, local ones included.
package auth

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"aigate/internal/apierr"
	"aigate/internal/brand"
	"aigate/internal/store"
)

type ctxKey struct{}

// GrantFrom returns the grant that Middleware attached to the request.
func GrantFrom(ctx context.Context) (store.Grant, bool) {
	g, ok := ctx.Value(ctxKey{}).(store.Grant)
	return g, ok
}

// bearerKey extracts the key from an Authorization header value.
func bearerKey(header string) string {
	parts := strings.Fields(header)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "bearer") {
		return ""
	}
	return parts[1]
}

// requestKey is the key from Authorization: Bearer, or from x-api-key, the
// header Anthropic-style clients such as Claude Code send.
func requestKey(r *http.Request) string {
	if k := bearerKey(r.Header.Get("Authorization")); k != "" {
		return k
	}
	return strings.TrimSpace(r.Header.Get("X-Api-Key"))
}

// Middleware lets a request through only if it carries the key of a live
// grant. The header's value is never logged.
func Middleware(s *store.Store, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g, err := s.Lookup(requestKey(r))
		switch {
		case errors.Is(err, store.ErrRevoked):
			apierr.Write(w, http.StatusUnauthorized, "authentication_error", "access_revoked",
				"Access was revoked. Connect this app again.")
			return
		case errors.Is(err, store.ErrNotFound):
			apierr.Write(w, http.StatusUnauthorized, "authentication_error", "not_connected",
				"This app is not connected. Connect it in "+brand.Name+".")
			return
		case err != nil:
			apierr.Write(w, http.StatusInternalServerError, "server_error", "state_unavailable",
				brand.Name+" could not read its list of connected apps.")
			return
		}
		_ = s.Touch(g.ID) // a failed timestamp must not fail the request
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, g)))
	})
}
