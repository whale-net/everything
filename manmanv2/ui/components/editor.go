package components

import "time"

// EditorState is which save-safety state an editor scope renders in.
type EditorState int

const (
	// EditorClean is the loaded or just-saved scope with no pending edits.
	EditorClean EditorState = iota
	// EditorDirty is a draft that differs from the loaded snapshot.
	EditorDirty
	// EditorInvalid is a draft the server rejected with field violations.
	EditorInvalid
	// EditorSaveFailed is a draft whose save failed for a transient reason.
	EditorSaveFailed
	// EditorConflict is a draft saved against a stale version.
	EditorConflict
)

// FieldError is one validation message, optionally tied to a form field.
type FieldError struct {
	Field   string
	Message string
}

// EditorConflictInfo is the newer saved version a stale draft collided with.
type EditorConflictInfo struct {
	CurrentVersion int64
	SavedBy        string
	SavedAt        time.Time
	// CurrentContent renders the scope as it is now saved, read-only.
	CurrentContent string
}

// EditorFrameData parameterises EditorFrame for one editor scope.
type EditorFrameData struct {
	// Scope identifies the edited scope, e.g. "config:12:patches:3".
	Scope string
	// Version is the scope version the draft was loaded from; posted as
	// expected_version with every save.
	Version   int64
	SaveURL   string
	State     EditorState
	Changes   int
	Errors    []FieldError
	Warnings  []string
	SaveError string
	Conflict  *EditorConflictInfo
}

// HasBlockingErrors reports whether Save must be disabled.
func (d EditorFrameData) HasBlockingErrors() bool {
	return len(d.Errors) > 0
}
