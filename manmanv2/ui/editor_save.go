package main

import (
	"context"
	"errors"
	"net/url"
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
