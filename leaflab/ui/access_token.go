package main

import (
	"context"
	"net/http"
)

// authModeNone reports whether the UI runs without sign-in. There the
// authenticator's access token is the placeholder "dev-token", which
// leaflab-api rejects, so no token may be attached to gRPC calls.
func (app *App) authModeNone() bool {
	return app.config != nil && app.config.AuthMode == "none"
}

// withAccessToken is htmxauth's WithAccessToken, except that in AUTH_MODE=none
// the request passes through without a token on its context.
func (app *App) withAccessToken(next http.HandlerFunc) http.HandlerFunc {
	if app.authModeNone() {
		return next
	}
	return app.auth.WithAccessToken(next)
}

// reacquireGRPCContext is htmxauth's ReacquireGRPCContext for SSE deliveries,
// returning the bare request context in AUTH_MODE=none.
func (app *App) reacquireGRPCContext(r *http.Request, cancel context.CancelFunc) (context.Context, error) {
	if app.authModeNone() {
		return r.Context(), nil
	}
	return app.auth.ReacquireGRPCContext(r, cancel)
}
