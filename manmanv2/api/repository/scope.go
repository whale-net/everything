package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	manman "github.com/whale-net/everything/manmanv2/models"
)

// ErrScopeInvalid marks a scope save rejected before any write because the
// submitted list is malformed (unknown or repeated ids, conflicting targets).
var ErrScopeInvalid = errors.New("invalid scope save")

// ErrActionInUse is returned when a save hides or deletes an action that
// volumes use as a pre-backup step. Nothing was written.
type ErrActionInUse struct {
	ActionName string
	Volumes    []string
}

func (e *ErrActionInUse) Error() string {
	return fmt.Sprintf("action %q is a pre-backup step of volume(s) %s",
		e.ActionName, strings.Join(e.Volumes, ", "))
}

func (e *ErrActionInUse) Is(target error) bool { return target == ErrScopeInvalid }

// ErrScopeConflictSentinel matches any *ErrScopeConflict via errors.Is.
var ErrScopeConflictSentinel = errors.New("scope save conflict")

// ErrScopeConflict is returned when a scope save's expected version is not
// the scope's current version. Nothing was written; the fields describe the
// current saved state so a caller can build a merge without a second read.
type ErrScopeConflict struct {
	Current  int64
	SavedBy  string
	SavedAt  time.Time
	Snapshot json.RawMessage
}

func (e *ErrScopeConflict) Error() string {
	return fmt.Sprintf("scope save conflict: current version %d saved by %q at %s",
		e.Current, e.SavedBy, e.SavedAt.Format(time.RFC3339))
}

func (e *ErrScopeConflict) Is(target error) bool { return target == ErrScopeConflictSentinel }

// ScopeSaveMeta carries the optimistic-concurrency and attribution fields
// common to every scope save.
type ScopeSaveMeta struct {
	ExpectedVersion int64 // 0 = scope has never been saved
	SavedBy         string
	Reason          *string
}

// PatchScopeKey identifies all patches of one strategy (file) at one level
// for one entity.
type PatchScopeKey struct {
	StrategyID int64
	PatchLevel string
	EntityID   int64
}

// PatchScope is the live patch list of one scope, in patch_order.
type PatchScope struct {
	Key     PatchScopeKey
	Version int64
	Patches []*manman.ConfigurationPatch
}

// VolumeScopeEntry is one volume with its backup schedule and ordered
// pre-backup actions. BackupConfig nil = no schedule.
type VolumeScopeEntry struct {
	Volume             *manman.GameConfigVolume
	BackupConfig       *manman.BackupConfig
	PreBackupActionIDs []int64
}

// VolumeScope is the live volume list of one game config.
type VolumeScope struct {
	ConfigID int64
	Version  int64
	Volumes  []*VolumeScopeEntry
}

// ActionScopeKey identifies one action owner: a game, or a game config.
type ActionScopeKey struct {
	DefinitionLevel string // "game" or "game_config"
	EntityID        int64
}

// ActionScopeEntry is one action in an owner's list. At config level an
// Inherited entry is a game action shown through the config overlay; Hidden
// and DisplayOrder are the overlay's. A config action named like a game
// action overrides it. Options link to Fields by 0-based field position in
// FieldID.
type ActionScopeEntry struct {
	Action    *manman.ActionDefinition
	Fields    []*manman.ActionInputField
	Options   []*manman.ActionInputOption
	Inherited bool
	Hidden    bool
}

// ActionScope is an owner's action list in saved display order.
type ActionScope struct {
	Key     ActionScopeKey
	Version int64
	Actions []*ActionScopeEntry
}

// PatchScopeRepository loads and atomically saves a patch scope.
type PatchScopeRepository interface {
	LoadPatchScope(ctx context.Context, key PatchScopeKey) (*PatchScope, error)
	// SavePatchScope replaces the scope's live patches with patches in one
	// transaction. An unchanged list writes nothing and returns the same
	// version. Returns *ErrScopeConflict on a stale ExpectedVersion.
	SavePatchScope(ctx context.Context, key PatchScopeKey, patches []*manman.ConfigurationPatch, meta ScopeSaveMeta) (*PatchScope, error)
}

// VolumeScopeRepository loads and atomically saves a config's volumes,
// including backup schedules and pre-backup action order.
type VolumeScopeRepository interface {
	LoadVolumeScope(ctx context.Context, configID int64) (*VolumeScope, error)
	SaveVolumeScope(ctx context.Context, configID int64, volumes []*VolumeScopeEntry, meta ScopeSaveMeta) (*VolumeScope, error)
	// GetDeletedVolumeByName returns the soft-deleted volume of configID
	// named name, or nil if none exists.
	GetDeletedVolumeByName(ctx context.Context, configID int64, name string) (*manman.GameConfigVolume, error)
}

// ActionScopeRepository loads and atomically saves an action owner's list
// and, at config level, its overlay of inherited game actions.
type ActionScopeRepository interface {
	LoadActionScope(ctx context.Context, key ActionScopeKey) (*ActionScope, error)
	SaveActionScope(ctx context.Context, key ActionScopeKey, actions []*ActionScopeEntry, meta ScopeSaveMeta) (*ActionScope, error)
}
