package main

import (
	"net/http"

	"github.com/a-h/templ"
)

// Toast variants: daisyUI alert modifiers the showToast listener applies.
const (
	toastSuccess = "success"
	toastError   = "error"
)

// isHTMXRequest reports whether r was issued by htmx.
func isHTMXRequest(r *http.Request) bool {
	return r.Header.Get("HX-Request") != ""
}

// writeHTMXError reports a failed htmx request without letting the error body
// replace the swap target (htmx 4 swaps 4xx/5xx responses).
func writeHTMXError(w http.ResponseWriter, r *http.Request, code int, message string) {
	http.Error(w, message, code)
}

// renderFormWithErrors re-renders a form that failed validation or on the
// server with 200, so the typed input and its inline errors stay on screen.
func renderFormWithErrors(w http.ResponseWriter, r *http.Request, form templ.Component, message string) {
	_ = form.Render(r.Context(), w)
}

// writeActionResult answers a tree/pane/header action with a toast: success
// when err is nil, otherwise the reason (or the missing permission).
func writeActionResult(w http.ResponseWriter, r *http.Request, err error, action, success string) {
}

// actionErrorMessage is err as a plain-language reason for a failed action.
func actionErrorMessage(err error, action string) string {
	return grpcErrorMessage(err)
}

// permissionDeniedMessage names the permission a PermissionDenied err lacks.
func permissionDeniedMessage(err error, action string) (string, bool) {
	return "", false
}
