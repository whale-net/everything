package ui

import (
	"net/http"

	"github.com/whale-net/everything/libs/go/htmxauth"
)

// IsOperator reports whether user holds the operator role. A missing role
// list (nil) refuses, so a deployment with no roles mapper fails closed.
// htmxauth's AuthModeNone sentinel "*" is the local-development holder of
// every role.
func IsOperator(user *htmxauth.UserInfo, role string) bool {
	if user == nil || user.Roles == nil {
		return false
	}
	for _, r := range user.Roles {
		if r == role || r == "*" {
			return true
		}
	}
	return false
}

// operatorOnly refuses the request before the handler reads or changes
// anything. No sign-in is sent to /auth/login by htmxauth's RequireAuth; a
// signed-in person without the operator role is refused with 403.
func (a *App) operatorOnly(next http.HandlerFunc) http.HandlerFunc {
	return a.auth.RequireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, err := a.auth.CurrentUser(r)
		if err != nil || !IsOperator(user, a.cfg.OperatorRole) {
			http.Error(w, "The calling operator role is required.", http.StatusForbidden)
			return
		}
		next(w, r)
	})).ServeHTTP
}
