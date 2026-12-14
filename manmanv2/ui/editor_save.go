package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
)

// EditorSaveResult is the editor state a save's gRPC outcome maps to,
// always carrying the posted draft so no form value is dropped.
type EditorSaveResult struct {
	Frame components.EditorFrameData
	Draft url.Values
}

// saveUnreachableMessage is shown when the control API did not answer.
const saveUnreachableMessage = "the control API did not answer."

// lostVersionMessage is shown when a posted draft has no readable version.
const lostVersionMessage = "the editor lost track of which version this draft is based on. Copy your edits, then Discard to reload."

// postedEditorVersions reads a posted draft's versions: draft is the version
// the draft was loaded from (re-rendered on failure), save is the version
// the save is checked against, the conflict's newer version when the user
// chose "Overwrite with my draft".
func postedEditorVersions(form url.Values) (draft, save int64, err error) {
	draft, err = strconv.ParseInt(form.Get("expected_version"), 10, 64)
	if err != nil {
		return 0, 0, fmt.Errorf("expected_version: %w", err)
	}
	save = draft
	if v := form.Get(components.OverwriteVersionField); v != "" {
		if save, err = strconv.ParseInt(v, 10, 64); err != nil {
			return 0, 0, fmt.Errorf("%s: %w", components.OverwriteVersionField, err)
		}
	}
	return draft, save, nil
}

// writeEditorLoadError reports a failed editor load. An htmx request (Discard)
// keeps the form in place, so the reason goes to a toast.
func writeEditorLoadError(w http.ResponseWriter, r *http.Request, message string) {
	writeEditorToastError(w, r, http.StatusBadGateway, message)
}

// writeEditorToastError answers with an error status that htmx is told not
// to swap, so the form and its draft stay as typed; the reason goes to a toast.
func writeEditorToastError(w http.ResponseWriter, r *http.Request, code int, message string) {
	writeHTMXError(w, r, code, message)
}

// setToast shows a toast after an htmx response via the body's showToast
// event; type is a daisyUI alert variant (success, error, ...).
func setToast(w http.ResponseWriter, toastType, message string) {
	if b, err := json.Marshal(map[string]any{"showToast": map[string]string{"target": "body", "type": toastType, "message": message}}); err == nil {
		w.Header().Set("HX-Trigger", string(b))
	}
}

// editorFailedFrame marks a frame whose posted draft could not be processed,
// so the form re-renders with the draft and the reason.
func editorFailedFrame(base components.EditorFrameData, message string) components.EditorFrameData {
	base.State = components.EditorSaveFailed
	base.SaveError = message
	return base
}

// editorNonDraftFields are posted controls that are not part of a draft.
var editorNonDraftFields = map[string]bool{
	"expected_version":               true,
	components.OverwriteVersionField: true,
	components.EditorOpField:         true,
	components.EditorSelectedField:   true,
}

// countEditorDraftChanges counts the draft fields whose values differ from
// the saved snapshot, ignoring version, op and selection controls.
func countEditorDraftChanges(saved, draft url.Values) int {
	n := 0
	seen := map[string]bool{}
	for _, vals := range []url.Values{saved, draft} {
		for k := range vals {
			if seen[k] || editorNonDraftFields[k] {
				continue
			}
			seen[k] = true
			if !slices.Equal(saved[k], draft[k]) {
				n++
			}
		}
	}
	return n
}

// editorDraftFrame marks a frame re-rendered after a list op: Dirty with its
// change count, or Clean when the draft matches the saved snapshot again.
func editorDraftFrame(base components.EditorFrameData, saved, draft url.Values) components.EditorFrameData {
	base.Changes = countEditorDraftChanges(saved, draft)
	if base.Changes > 0 {
		base.State = components.EditorDirty
	} else {
		base.State = components.EditorClean
	}
	return base
}

// saveEditorDraft saves a posted draft at its posted version and maps the
// outcome. save returns the new version; it is never called for a draft
// whose version cannot be read, and a stale version is the API's to reject.
func saveEditorDraft(base components.EditorFrameData, draft url.Values, save func(version int64) (int64, error), renderCurrent func(any) string) EditorSaveResult {
	version, saveVersion, err := postedEditorVersions(draft)
	if err != nil {
		return EditorSaveResult{Frame: editorFailedFrame(base, lostVersionMessage), Draft: draft}
	}
	base.Version = version
	newVersion, saveErr := save(saveVersion)
	res := mapEditorSaveResult(base, draft, saveErr, renderCurrent)
	if saveErr == nil {
		res.Frame.Version = newVersion
	}
	return res
}

// mapEditorSaveResult maps a scope Save RPC's error (nil on success) to the
// editor state to re-render. renderCurrent renders a ScopeConflict's
// current content for display.
func mapEditorSaveResult(base components.EditorFrameData, draft url.Values, err error, renderCurrent func(any) string) EditorSaveResult {
	frame := base
	frame.Errors = nil
	frame.Warnings = nil
	frame.SaveError = ""
	frame.Conflict = nil
	res := EditorSaveResult{Frame: frame, Draft: draft}

	if err == nil {
		res.Frame.State = components.EditorClean
		res.Frame.Changes = 0
		return res
	}

	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		res.Frame.State = components.EditorSaveFailed
		res.Frame.SaveError = saveUnreachableMessage
		return res
	}

	st, ok := status.FromError(err)
	if !ok {
		res.Frame.State = components.EditorSaveFailed
		res.Frame.SaveError = err.Error()
		return res
	}

	switch st.Code() {
	case codes.InvalidArgument:
		res.Frame.State = components.EditorInvalid
		res.Frame.Errors = fieldErrors(st)
		return res
	case codes.FailedPrecondition:
		if conflict := scopeConflict(st); conflict != nil {
			res.Frame.State = components.EditorConflict
			res.Frame.Conflict = conflictInfo(conflict, renderCurrent)
			return res
		}
		// A rule rejection without a conflict (e.g. an action still in use)
		// is shown like a validation error.
		res.Frame.State = components.EditorInvalid
		res.Frame.Errors = []components.FieldError{{Message: st.Message()}}
		return res
	case codes.Unavailable, codes.DeadlineExceeded, codes.Canceled:
		res.Frame.State = components.EditorSaveFailed
		res.Frame.SaveError = saveUnreachableMessage
		return res
	default:
		res.Frame.State = components.EditorSaveFailed
		res.Frame.SaveError = st.Message()
		if res.Frame.SaveError == "" {
			res.Frame.SaveError = st.Code().String()
		}
		return res
	}
}

// fieldErrors reads a status's BadRequest field violations, falling back to
// the status message when it carries none.
func fieldErrors(st *status.Status) []components.FieldError {
	var out []components.FieldError
	for _, d := range st.Details() {
		br, ok := d.(*errdetails.BadRequest)
		if !ok {
			continue
		}
		for _, v := range br.GetFieldViolations() {
			out = append(out, components.FieldError{Field: v.GetField(), Message: v.GetDescription()})
		}
	}
	if len(out) == 0 {
		out = []components.FieldError{{Message: st.Message()}}
	}
	return out
}

func scopeConflict(st *status.Status) *manmanpb.ScopeConflict {
	for _, d := range st.Details() {
		if c, ok := d.(*manmanpb.ScopeConflict); ok {
			return c
		}
	}
	return nil
}

func conflictInfo(c *manmanpb.ScopeConflict, renderCurrent func(any) string) *components.EditorConflictInfo {
	info := &components.EditorConflictInfo{
		CurrentVersion: c.GetCurrentVersion(),
		SavedBy:        c.GetSavedBy(),
	}
	if c.GetSavedAt() > 0 {
		info.SavedAt = time.Unix(c.GetSavedAt(), 0).UTC()
	}
	if renderCurrent != nil {
		var current any
		switch v := c.GetCurrentContent().(type) {
		case *manmanpb.ScopeConflict_PatchScope:
			current = v.PatchScope
		case *manmanpb.ScopeConflict_VolumeScope:
			current = v.VolumeScope
		case *manmanpb.ScopeConflict_ActionScope:
			current = v.ActionScope
		}
		if current != nil {
			info.CurrentContent = renderCurrent(current)
		}
	}
	return info
}

// grpcErrorMessage is an API error as a user-facing reason: the server's own
// message for rule and lookup failures, a retry hint for anything else.
func grpcErrorMessage(err error) string {
	// Unwrap to the API's own status so client-side wrapping text is dropped.
	var se interface{ GRPCStatus() *status.Status }
	if !errors.As(err, &se) {
		return "the control API did not answer. Try again."
	}
	st := se.GRPCStatus()
	switch st.Code() {
	case codes.InvalidArgument, codes.FailedPrecondition, codes.NotFound, codes.AlreadyExists, codes.PermissionDenied:
		if st.Message() != "" {
			return st.Message()
		}
	}
	return "the control API did not answer. Try again."
}
