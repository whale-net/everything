package main

import (
	"context"
	"encoding/base64"
	"net/http"

	"github.com/whale-net/everything/libs/go/grpcauth"
	"github.com/whale-net/everything/libs/go/htmxauth"
)

// devBearerPrefix matches htmxauth's AuthModeNone dev-identity bearer prefix;
// leaflab-api accepts it only under GRPC_AUTH_MODE=none.
const devBearerPrefix = "htmxauth-dev:"

// defaultDevSub is the default AUTH_MODE=none identity. It sends no bearer:
// leaflab-api treats a missing bearer as this user under GRPC_AUTH_MODE=none.
const defaultDevSub = "dev-user"

// authModeNone reports whether the UI runs without sign-in.
func (app *App) authModeNone() bool {
	return app.config != nil && app.config.AuthMode == "none"
}

// devAccessToken returns the dev bearer identifying user under AUTH_MODE=none,
// or "" for the default dev user.
func devAccessToken(user htmxauth.UserInfo) string {
	if user.Sub == "" || user.Sub == defaultDevSub {
		return ""
	}
	return devBearerPrefix + base64.RawURLEncoding.EncodeToString([]byte(user.Sub))
}

// devRequestAccessToken returns the dev bearer for the dev user selected on r
// (?dev_user= or the htmxauth_dev_user cookie), or "" for the default user.
func (app *App) devRequestAccessToken(r *http.Request) string {
	if app.auth == nil || r == nil {
		return ""
	}
	user, err := app.auth.CurrentUser(r)
	if err != nil || user == nil {
		return ""
	}
	return devAccessToken(*user)
}

// withAccessToken forwards the access token on gRPC calls. Under AUTH_MODE=none
// only a selected non-default dev user attaches its dev bearer.
func (app *App) withAccessToken(next http.HandlerFunc) http.HandlerFunc {
	if app.authModeNone() {
		return func(w http.ResponseWriter, r *http.Request) {
			if token := app.devRequestAccessToken(r); token != "" {
				r = r.WithContext(grpcauth.WithUserToken(r.Context(), token))
			}
			next(w, r)
		}
	}
	return app.auth.WithAccessToken(next)
}

// reacquireGRPCContext is htmxauth's ReacquireGRPCContext for SSE deliveries;
// under AUTH_MODE=none it attaches the selected dev user's dev bearer, if any.
func (app *App) reacquireGRPCContext(r *http.Request, cancel context.CancelFunc) (context.Context, error) {
	if app.authModeNone() {
		if token := app.devRequestAccessToken(r); token != "" {
			return grpcauth.WithUserToken(r.Context(), token), nil
		}
		return r.Context(), nil
	}
	return app.auth.ReacquireGRPCContext(r, cancel)
}
