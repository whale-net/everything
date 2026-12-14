package components

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"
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
	Changes    int
	Errors     []FieldError
	Warnings   []string
	SaveError  string
	Conflict   *EditorConflictInfo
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

// SinceLabel names what the change count is measured against: the loaded
// version, or the loaded settings for a scope without versions.
func (d EditorFrameData) SinceLabel() string {
	if d.Version > 0 {
		return fmt.Sprintf("since v%d.", d.Version)
	}
	return "since you opened it."
}

// FixLabel is the red bar's count of blocking errors.
func (d EditorFrameData) FixLabel() string {
	if len(d.Errors) == 1 {
		return "Fix 1 error to save. Your draft is kept."
	}
	return fmt.Sprintf("Fix %d errors to save. Your draft is kept.", len(d.Errors))
}

func unsavedBarClass(d EditorFrameData) string {
	base := "flex flex-wrap items-center gap-3 rounded-box border px-3 py-2 mb-4 text-sm "
	if d.HasBlockingErrors() {
		return base + "border-error bg-error/10"
	}
	return base + "border-warning bg-warning/10"
}

// SavedAtLabel formats the conflicting save's time for display.
func (c EditorConflictInfo) SavedAtLabel() string {
	if c.SavedAt.IsZero() {
		return "an unknown time"
	}
	return c.SavedAt.UTC().Format("2006-01-02 15:04 UTC")
}

// Headline says who saved over the draft; a scope without versions names
// no version number.
func (c EditorConflictInfo) Headline() string {
	if c.CurrentVersion > 0 {
		return fmt.Sprintf("%s saved v%d at %s, after you opened this draft.", c.SavedByLabel(), c.CurrentVersion, c.SavedAtLabel())
	}
	who := c.SavedBy
	if who == "" {
		who = "Someone else"
	}
	if c.SavedAt.IsZero() {
		return who + " saved this since you opened it."
	}
	return fmt.Sprintf("%s saved this at %s, since you opened it.", who, c.SavedAtLabel())
}

// OverwriteHint explains what "Overwrite with my draft" replaces.
func (c EditorConflictInfo) OverwriteHint() string {
	if c.CurrentVersion > 0 {
		return fmt.Sprintf("Replaces v%d with your draft. Discard instead to keep their version.", c.CurrentVersion)
	}
	return "Replaces their changes with your draft. Discard instead to keep their version."
}

// SavedByLabel names who saved the conflicting version.
func (c EditorConflictInfo) SavedByLabel() string {
	if c.SavedBy == "" {
		return "Someone"
	}
	return c.SavedBy
}

// EditorOpField is the posted submit-button name carrying a list op.
const EditorOpField = "op"

// EditorSelectedField is the default posted name keeping an EditorLayout's
// selection across round trips; it never counts as a draft change.
const EditorSelectedField = "selected"

// EditorBadge is a small status badge on an EditorLayout list item.
type EditorBadge struct {
	Label string
	// Variant is a daisyUI badge color (info, warning, error, ...); empty
	// renders badge-ghost.
	Variant string
}

// EditorItem is one entry of an EditorLayout's master list.
type EditorItem struct {
	// Key is stable within the scope and posted as the selection.
	Key   string
	Label string
	// Meta is secondary text such as a machine name.
	Meta   string
	Badges []EditorBadge
	// Muted dims a hidden or to-be-deleted item.
	Muted bool
	// Invalid flags an item with validation errors.
	Invalid bool
	// Detail is the item's form fields, shown when the item is selected.
	Detail templ.Component
}

// OrderedListData configures add/reorder/remove ops for an ordered list.
// Each op posts the whole draft as op=<Name>:<kind>[:<index>].
type OrderedListData struct {
	// Name namespaces this list's ops, e.g. "volume" or "volume.2.step".
	Name string
	// AddLabel enables Add when set.
	AddLabel   string
	Reorder    bool
	Remove     bool
	ItemNoun   string
	EmptyLabel string
}

// OrderedListItem is one row of an OrderedList.
type OrderedListItem struct {
	Key   string
	Muted bool
	// Body is the row's fields or summary.
	Body templ.Component
}

// EditorLayoutData parameterises EditorLayout: the ordered item list on
// the left and the selected item's form on the right.
type EditorLayoutData struct {
	// ID is unique on the page; it prefixes element ids.
	ID       string
	Title    string
	Items    []EditorItem
	Selected string
	// SelectedField overrides EditorSelectedField.
	SelectedField string
	List          OrderedListData
}

// ListOpKind is one OrderedList operation.
type ListOpKind string

const (
	ListOpAdd    ListOpKind = "add"
	ListOpUp     ListOpKind = "up"
	ListOpDown   ListOpKind = "down"
	ListOpRemove ListOpKind = "remove"
	ListOpSelect ListOpKind = "select"
)

// ListOp is a parsed op posted by an OrderedList or EditorLayout.
type ListOp struct {
	List  string
	Kind  ListOpKind
	Index int
}

// ListOpValue is the posted op value for a list op; index is ignored by add.
func ListOpValue(list string, kind ListOpKind, index int) string {
	if kind == ListOpAdd {
		return list + ":" + string(kind)
	}
	return list + ":" + string(kind) + ":" + strconv.Itoa(index)
}

// ParseListOp reads an op value posted by ListOpValue.
func ParseListOp(op string) (ListOp, bool) {
	parts := strings.Split(strings.TrimSpace(op), ":")
	if len(parts) < 2 || parts[0] == "" {
		return ListOp{}, false
	}
	out := ListOp{List: parts[0], Kind: ListOpKind(parts[1])}
	switch out.Kind {
	case ListOpAdd:
		if len(parts) != 2 {
			return ListOp{}, false
		}
		return out, true
	case ListOpUp, ListOpDown, ListOpRemove, ListOpSelect:
		if len(parts) != 3 {
			return ListOp{}, false
		}
		i, err := strconv.Atoi(parts[2])
		if err != nil || i < 0 {
			return ListOp{}, false
		}
		out.Index = i
		return out, true
	}
	return ListOp{}, false
}

// ApplyListOp applies op to a copy of items and returns it with the index to
// select afterwards (-1 when none). newItem builds the row Add appends.
func ApplyListOp[T any](items []T, op ListOp, newItem func() T) ([]T, int) {
	out := append([]T(nil), items...)
	n := len(out)
	if op.Kind == ListOpAdd {
		if newItem == nil {
			return out, -1
		}
		return append(out, newItem()), n
	}
	if op.Index < 0 || op.Index >= n {
		return out, -1
	}
	i := op.Index
	switch op.Kind {
	case ListOpUp:
		if i == 0 {
			return out, i
		}
		out[i-1], out[i] = out[i], out[i-1]
		return out, i - 1
	case ListOpDown:
		if i == n-1 {
			return out, i
		}
		out[i+1], out[i] = out[i], out[i+1]
		return out, i + 1
	case ListOpRemove:
		out = append(out[:i], out[i+1:]...)
		if len(out) == 0 {
			return out, -1
		}
		return out, min(i, len(out)-1)
	case ListOpSelect:
		return out, i
	}
	return out, -1
}

func (d EditorLayoutData) selectedField() string {
	if d.SelectedField != "" {
		return d.SelectedField
	}
	return EditorSelectedField
}

// selectedKey is the selected item's key, falling back to the first item.
func (d EditorLayoutData) selectedKey() string {
	for _, it := range d.Items {
		if it.Key == d.Selected {
			return it.Key
		}
	}
	if len(d.Items) > 0 {
		return d.Items[0].Key
	}
	return ""
}

func (d EditorLayoutData) emptyLabel() string {
	if d.List.EmptyLabel != "" {
		return d.List.EmptyLabel
	}
	return "Nothing here yet."
}

func (d OrderedListData) noun() string {
	if d.ItemNoun != "" {
		return d.ItemNoun
	}
	return "item"
}

func (d OrderedListData) op(kind ListOpKind, i int) string {
	return ListOpValue(d.Name, kind, i)
}

func (d OrderedListData) emptyLabel() string {
	if d.EmptyLabel != "" {
		return d.EmptyLabel
	}
	return "None yet."
}

func editorBadgeClass(b EditorBadge) string {
	if b.Variant == "" {
		return "badge badge-xs badge-ghost"
	}
	return "badge badge-xs badge-soft badge-" + b.Variant
}

// editorItemClass styles a list item's select button; the layout script
// swaps the same two class sets when the selection changes.
func editorItemClass(selected bool) string {
	base := "btn btn-sm h-auto min-h-11 py-2 flex-1 min-w-0 overflow-hidden flex-col flex-nowrap items-start justify-center gap-0.5 text-left font-normal "
	if selected {
		return base + "btn-soft btn-primary"
	}
	return base + "btn-ghost"
}
