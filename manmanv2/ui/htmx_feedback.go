package main

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/a-h/templ"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Toast variants: daisyUI alert modifiers the showToast listener applies.
const (
	toastSuccess = "success"
	toastError   = "error"
)

// permissionMetadataKeys are the ErrorInfo metadata keys a PermissionDenied
// status may use to name the role or permission it lacks.
var permissionMetadataKeys = []string{"permission", "required_permission", "role", "required_role"}

// isHTMXRequest reports whether r was issued by htmx.
func isHTMXRequest(r *http.Request) bool {
	return r.Header.Get("HX-Request") != ""
}

// preventSwap tells htmx not to swap this response into the target.
func preventSwap(w http.ResponseWriter) {
	w.Header().Set("HX-Reswap", "none")
}

// writeHTMXError reports a failed request. For htmx the body is never swapped
// (htmx 4 swaps 4xx/5xx by default) and the reason goes to an error toast.
func writeHTMXError(w http.ResponseWriter, r *http.Request, code int, message string) {
	if isHTMXRequest(r) {
		setToast(w, toastError, message)
		preventSwap(w)
	}
	http.Error(w, message, code)
}

// renderFormWithErrors re-renders a form that failed validation or on the
// server with 200, so the typed input and its inline errors stay on screen.
// A non-empty message is also shown as an error toast.
func renderFormWithErrors(w http.ResponseWriter, r *http.Request, form templ.Component, message string) {
	if message != "" {
		setToast(w, toastError, message)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if err := form.Render(r.Context(), w); err != nil {
		slog.ErrorContext(r.Context(), "render form with errors", "error", err)
	}
}

// writeActionResult answers a tree/pane/header action that has no fragment
// to swap: a success toast when err is nil, otherwise the reason (naming the
// missing permission on PermissionDenied). action reads after "to", e.g.
// "restart this deployment".
func writeActionResult(w http.ResponseWriter, r *http.Request, err error, action, success string) {
	if err != nil {
		writeHTMXError(w, r, httpStatusForError(err), actionErrorMessage(err, action))
		return
	}
	setToast(w, toastSuccess, success)
	w.WriteHeader(http.StatusNoContent)
}

// actionErrorMessage is err as a plain-language reason for a failed action.
func actionErrorMessage(err error, action string) string {
	if msg, ok := permissionDeniedMessage(err, action); ok {
		return msg
	}
	reason := grpcErrorMessage(err)
	if action == "" {
		return "Failed: " + reason
	}
	return "Could not " + action + ": " + reason
}

// permissionDeniedMessage names the permission a PermissionDenied err lacks;
// ok is false for any other error.
func permissionDeniedMessage(err error, action string) (string, bool) {
	st, ok := grpcStatus(err)
	if !ok || st.Code() != codes.PermissionDenied {
		return "", false
	}
	what := action
	if what == "" {
		what = "do that"
	}
	msg := "You don't have permission to " + what + "."
	if perm := missingPermission(st); perm != "" {
		msg = "You don't have permission to " + what + " (requires " + perm + ")."
	}
	return msg, true
}

// missingPermission reads the role/permission a PermissionDenied status
// names in its ErrorInfo metadata, if any.
func missingPermission(st *status.Status) string {
	for _, d := range st.Details() {
		info, ok := d.(*errdetails.ErrorInfo)
		if !ok {
			continue
		}
		for _, k := range permissionMetadataKeys {
			if v := info.GetMetadata()[k]; v != "" {
				return v
			}
		}
	}
	return ""
}

// httpStatusForError maps an API error onto the HTTP status the UI answers
// with; the status is informational only, since htmx won't swap the body.
func httpStatusForError(err error) int {
	st, ok := grpcStatus(err)
	if !ok {
		return http.StatusBadGateway
	}
	switch st.Code() {
	case codes.PermissionDenied:
		return http.StatusForbidden
	case codes.Unauthenticated:
		return http.StatusUnauthorized
	case codes.NotFound:
		return http.StatusNotFound
	case codes.InvalidArgument:
		return http.StatusBadRequest
	case codes.FailedPrecondition, codes.AlreadyExists, codes.Aborted:
		return http.StatusConflict
	default:
		return http.StatusBadGateway
	}
}

// grpcStatus unwraps err to the API's own status, dropping client wrapping.
func grpcStatus(err error) (*status.Status, bool) {
	var se interface{ GRPCStatus() *status.Status }
	if err == nil || !errors.As(err, &se) {
		return nil, false
	}
	return se.GRPCStatus(), true
}
