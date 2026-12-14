package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/whale-net/everything/manmanv2/api/repository"
)

// defaultSavedBy attributes writes that carry no caller identity (per-row
// MCP/legacy edits).
const defaultSavedBy = "system"

// dbtx is the query surface shared by *pgxpool.Pool and pgx.Tx.
type dbtx interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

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

// whereKey renders "k1 = $1 AND k2 = $2 ..." for the table's key columns.
func (t scopeVersionTable) whereKey() string {
	parts := make([]string, len(t.keyCols))
	for i, c := range t.keyCols {
		parts[i] = fmt.Sprintf("%s = $%d", c, i+1)
	}
	return strings.Join(parts, " AND ")
}

// lockKey is the advisory-lock identity of one scope.
func (t scopeVersionTable) lockKey(key []any) string {
	parts := make([]string, 0, len(key)+1)
	parts = append(parts, t.table)
	for _, k := range key {
		parts = append(parts, fmt.Sprint(k))
	}
	return strings.Join(parts, ":")
}

// scopeHead is a scope's current saved version; Version 0 = never saved.
type scopeHead struct {
	Version  int64
	Conflict *repository.ErrScopeConflict // populated from the head row
}

// lockScopeHead serializes saves of one scope for the rest of tx and returns
// its current head.
func lockScopeHead(ctx context.Context, tx pgx.Tx, t scopeVersionTable, key []any) (*scopeHead, error) {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, t.lockKey(key)); err != nil {
		return nil, fmt.Errorf("lock scope %s: %w", t.table, err)
	}
	return readScopeHead(ctx, tx, t, key)
}

// readScopeHead returns a scope's latest version row without locking.
func readScopeHead(ctx context.Context, q dbtx, t scopeVersionTable, key []any) (*scopeHead, error) {
	query := fmt.Sprintf(`
		SELECT version, saved_by, saved_at, snapshot
		FROM %s WHERE %s
		ORDER BY version DESC LIMIT 1`, t.table, t.whereKey())
	c := &repository.ErrScopeConflict{}
	var snapshot []byte
	err := q.QueryRow(ctx, query, key...).Scan(&c.Current, &c.SavedBy, &c.SavedAt, &snapshot)
	if errors.Is(err, pgx.ErrNoRows) {
		return &scopeHead{Version: 0, Conflict: &repository.ErrScopeConflict{Snapshot: json.RawMessage("[]")}}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read scope head %s: %w", t.table, err)
	}
	c.Snapshot = json.RawMessage(snapshot)
	return &scopeHead{Version: c.Current, Conflict: c}, nil
}

// appendScopeVersion writes the next version row for a scope inside tx.
func appendScopeVersion(ctx context.Context, tx pgx.Tx, t scopeVersionTable, key []any, version int64, meta repository.ScopeSaveMeta, snapshot []byte) error {
	cols := append(append([]string{}, t.keyCols...), "version", "saved_by", "snapshot", "reason")
	placeholders := make([]string, len(cols))
	for i := range cols {
		placeholders[i] = fmt.Sprintf("$%d", i+1)
	}
	savedBy := meta.SavedBy
	if savedBy == "" {
		savedBy = defaultSavedBy
	}
	args := append(append([]any{}, key...), version, savedBy, snapshot, meta.Reason)
	query := fmt.Sprintf(`INSERT INTO %s (%s) VALUES (%s)`,
		t.table, strings.Join(cols, ", "), strings.Join(placeholders, ", "))
	if _, err := tx.Exec(ctx, query, args...); err != nil {
		return fmt.Errorf("append scope version %s: %w", t.table, err)
	}
	return nil
}

// scopeApply writes a scope's diff inside tx. It returns whether anything
// changed and, if so, the snapshot of the scope after the write.
type scopeApply func(tx pgx.Tx) (changed bool, snapshot []byte, err error)

// runScopeSave is the shared scope-save transaction: lock the head, check
// the expected version, apply the diff, and append a version row when
// something changed. It returns the scope's version after the save.
func runScopeSave(ctx context.Context, db *pgxpool.Pool, t scopeVersionTable, key []any, meta repository.ScopeSaveMeta, apply scopeApply) (int64, error) {
	tx, err := db.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin transaction: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after commit

	head, err := lockScopeHead(ctx, tx, t, key)
	if err != nil {
		return 0, err
	}
	if head.Version != meta.ExpectedVersion {
		return 0, head.Conflict
	}
	changed, snapshot, err := apply(tx)
	if err != nil {
		return 0, err
	}
	if !changed {
		return head.Version, nil
	}
	next := head.Version + 1
	if err := appendScopeVersion(ctx, tx, t, key, next, meta, snapshot); err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit scope save: %w", err)
	}
	return next, nil
}

// bumpScopeVersion appends a version for a per-row edit made inside tx, so
// scope editors holding the previous version see it as a concurrent write.
func bumpScopeVersion(ctx context.Context, tx pgx.Tx, t scopeVersionTable, key []any, snapshot []byte) error {
	head, err := lockScopeHead(ctx, tx, t, key)
	if err != nil {
		return err
	}
	return appendScopeVersion(ctx, tx, t, key, head.Version+1, repository.ScopeSaveMeta{}, snapshot)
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
// id and comparing matched rows with equal. A desired row whose non-zero id
// is not in current, or a repeated id, is an invalid save.
func diffScope[T any](current, desired []T, id func(T) int64, equal func(a, b T) bool) (scopeDiff[T], error) {
	var d scopeDiff[T]
	byID := make(map[int64]T, len(current))
	for _, c := range current {
		byID[id(c)] = c
	}
	seen := make(map[int64]bool, len(desired))
	for _, w := range desired {
		wid := id(w)
		if wid == 0 {
			d.Inserts = append(d.Inserts, w)
			continue
		}
		if seen[wid] {
			return scopeDiff[T]{}, fmt.Errorf("%w: id %d appears more than once", repository.ErrScopeInvalid, wid)
		}
		seen[wid] = true
		c, ok := byID[wid]
		if !ok {
			return scopeDiff[T]{}, fmt.Errorf("%w: id %d is not in this scope", repository.ErrScopeInvalid, wid)
		}
		if !equal(c, w) {
			d.Updates = append(d.Updates, w)
		}
	}
	for _, c := range current {
		if !seen[id(c)] {
			d.Deletes = append(d.Deletes, c)
		}
	}
	return d, nil
}

// marshalSnapshot encodes a scope's rows; nil encodes as an empty list.
func marshalSnapshot[T any](rows []T) ([]byte, error) {
	if rows == nil {
		rows = []T{}
	}
	return json.Marshal(rows)
}
