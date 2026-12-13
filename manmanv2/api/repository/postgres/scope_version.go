package postgres

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/whale-net/everything/manmanv2/api/repository"
)

// errScopeNotImplemented marks scope-save paths not yet built.
var errScopeNotImplemented = errors.New("scope save: not implemented")

// scopeVersionTable describes one append-only *_scope_versions table and the
// columns that key a scope within it.
type scopeVersionTable struct {
	table   string
	keyCols []string
}

var (
	patchScopeVersions = scopeVersionTable{
		table:   "configuration_patch_scope_versions",
		keyCols: []string{"strategy_id", "patch_level", "entity_id"},
	}
	volumeScopeVersions = scopeVersionTable{
		table:   "game_config_volume_scope_versions",
		keyCols: []string{"game_config_id"},
	}
	actionScopeVersions = scopeVersionTable{
		table:   "action_scope_versions",
		keyCols: []string{"definition_level", "entity_id"},
	}
)

// scopeHead is a scope's current saved version; Version 0 = never saved.
type scopeHead struct {
	Version  int64
	Conflict *repository.ErrScopeConflict // populated from the head row
}

// lockScopeHead serializes saves of one scope for the rest of tx and returns
// its current head.
func lockScopeHead(ctx context.Context, tx pgx.Tx, t scopeVersionTable, key []any) (*scopeHead, error) {
	return nil, errScopeNotImplemented
}

// appendScopeVersion writes the next version row for a scope inside tx.
func appendScopeVersion(ctx context.Context, tx pgx.Tx, t scopeVersionTable, key []any, version int64, meta repository.ScopeSaveMeta, snapshot []byte) error {
	return errScopeNotImplemented
}

// scopeDiff is the row-level change set that turns a scope's current rows
// into the desired rows. Rows with id 0 are new.
type scopeDiff[T any] struct {
	Inserts []T
	Updates []T
	Deletes []T
}

// Empty reports whether applying the diff would change nothing.
func (d scopeDiff[T]) Empty() bool {
	return len(d.Inserts) == 0 && len(d.Updates) == 0 && len(d.Deletes) == 0
}

// diffScope computes the change set from current to desired, matching rows by
// id and comparing matched rows with equal.
func diffScope[T any](current, desired []T, id func(T) int64, equal func(a, b T) bool) (scopeDiff[T], error) {
	return scopeDiff[T]{}, errScopeNotImplemented
}
