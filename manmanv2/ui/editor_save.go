package main

import (
	"net/url"

	"github.com/whale-net/everything/manmanv2/ui/components"
)

// EditorSaveResult is the editor state a save's gRPC outcome maps to,
// always carrying the posted draft so no form value is dropped.
type EditorSaveResult struct {
	Frame components.EditorFrameData
	Draft url.Values
}

// mapEditorSaveResult maps a scope Save RPC's error (nil on success) to the
// editor state to re-render. renderCurrent renders a ScopeConflict's
// current content for display.
func mapEditorSaveResult(base components.EditorFrameData, draft url.Values, err error, renderCurrent func(any) string) EditorSaveResult {
	// TODO(implementation): OK, InvalidArgument, FailedPrecondition+ScopeConflict, Unavailable/Internal/timeout.
	return EditorSaveResult{Frame: base, Draft: draft}
}
