package components

import (
	"fmt"
	"time"
)

// OverwriteVersionField is posted by a conflict's "Overwrite with my draft"
// button: the newer saved version the draft is saved over.
const OverwriteVersionField = "overwrite_version"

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
	Version int64
	SaveURL string
	// DiscardURL reloads the saved scope, dropping the draft.
	DiscardURL string
	State      EditorState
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

// IsDirty reports whether the rendered draft differs from the saved scope:
// every state but EditorClean carries a posted, unsaved draft.
func (d EditorFrameData) IsDirty() bool {
	return d.State != EditorClean
}

// ChangeLabel is the unsaved bar's change count text.
func (d EditorFrameData) ChangeLabel() string {
	if d.Changes == 1 {
		return "1 change"
	}
	if d.Changes <= 0 {
		return "Unsaved changes"
	}
	return fmt.Sprintf("%d changes", d.Changes)
}

// SavedAtLabel formats the conflicting save's time for display.
func (c EditorConflictInfo) SavedAtLabel() string {
	if c.SavedAt.IsZero() {
		return "an unknown time"
	}
	return c.SavedAt.UTC().Format("2006-01-02 15:04 UTC")
}

// SavedByLabel names who saved the conflicting version.
func (c EditorConflictInfo) SavedByLabel() string {
	if c.SavedBy == "" {
		return "Someone"
	}
	return c.SavedBy
}
