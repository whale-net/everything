package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/whale-net/everything/manmanv2/api/repository"
	"github.com/whale-net/everything/manmanv2/models"
)

type ConfigurationPatchRepository struct {
	db *pgxpool.Pool
}

func NewConfigurationPatchRepository(db *pgxpool.Pool) *ConfigurationPatchRepository {
	return &ConfigurationPatchRepository{db: db}
}

const patchColumns = `patch_id, strategy_id, patch_level, entity_id, patch_content, patch_format,
	volume_id, path_override, patch_order, label, disabled, created_at, updated_at`

func scanPatch(row pgx.Row) (*manman.ConfigurationPatch, error) {
	p := &manman.ConfigurationPatch{}
	err := row.Scan(
		&p.PatchID, &p.StrategyID, &p.PatchLevel, &p.EntityID, &p.PatchContent, &p.PatchFormat,
		&p.VolumeID, &p.PathOverride, &p.PatchOrder, &p.Label, &p.Disabled, &p.CreatedAt, &p.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return p, nil
}

func queryPatches(ctx context.Context, q dbtx, query string, args ...any) ([]*manman.ConfigurationPatch, error) {
	rows, err := q.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var patches []*manman.ConfigurationPatch
	for rows.Next() {
		p, err := scanPatch(rows)
		if err != nil {
			return nil, err
		}
		patches = append(patches, p)
	}
	return patches, rows.Err()
}

func patchScopeArgs(key repository.PatchScopeKey) []any {
	return []any{key.StrategyID, key.PatchLevel, key.EntityID}
}

// listPatchScope returns a scope's live patches in application order.
func listPatchScope(ctx context.Context, q dbtx, key repository.PatchScopeKey) ([]*manman.ConfigurationPatch, error) {
	return queryPatches(ctx, q, `
		SELECT `+patchColumns+`
		FROM configuration_patches
		WHERE strategy_id = $1 AND patch_level = $2 AND entity_id = $3 AND deleted_at IS NULL
		ORDER BY patch_order ASC, patch_id ASC
	`, patchScopeArgs(key)...)
}

// bumpPatchScope appends a version for a per-row patch edit made inside tx.
func bumpPatchScope(ctx context.Context, tx pgx.Tx, key repository.PatchScopeKey) error {
	patches, err := listPatchScope(ctx, tx, key)
	if err != nil {
		return err
	}
	snapshot, err := marshalSnapshot(patches)
	if err != nil {
		return err
	}
	return bumpScopeVersion(ctx, tx, patchScopeVersions, patchScopeArgs(key), snapshot)
}

func insertPatch(ctx context.Context, q dbtx, patch *manman.ConfigurationPatch) error {
	return q.QueryRow(ctx, `
		INSERT INTO configuration_patches (strategy_id, patch_level, entity_id, patch_content, patch_format,
			volume_id, path_override, patch_order, label, disabled)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		RETURNING patch_id, created_at, updated_at
	`,
		patch.StrategyID, patch.PatchLevel, patch.EntityID, patch.PatchContent, patch.PatchFormat,
		patch.VolumeID, patch.PathOverride, patch.PatchOrder, patch.Label, patch.Disabled,
	).Scan(&patch.PatchID, &patch.CreatedAt, &patch.UpdatedAt)
}

// updatePatch rewrites a live patch's editable fields and returns its scope.
func updatePatch(ctx context.Context, q dbtx, patch *manman.ConfigurationPatch) (repository.PatchScopeKey, error) {
	var key repository.PatchScopeKey
	err := q.QueryRow(ctx, `
		UPDATE configuration_patches
		SET patch_content = $2, patch_format = $3, volume_id = $4, path_override = $5, patch_order = $6,
		    label = $7, disabled = $8, updated_at = CURRENT_TIMESTAMP
		WHERE patch_id = $1 AND deleted_at IS NULL
		RETURNING strategy_id, patch_level, entity_id
	`,
		patch.PatchID, patch.PatchContent, patch.PatchFormat, patch.VolumeID, patch.PathOverride,
		patch.PatchOrder, patch.Label, patch.Disabled,
	).Scan(&key.StrategyID, &key.PatchLevel, &key.EntityID)
	return key, err
}

// softDeletePatch marks a live patch deleted and returns its scope.
func softDeletePatch(ctx context.Context, q dbtx, patchID int64) (repository.PatchScopeKey, error) {
	var key repository.PatchScopeKey
	err := q.QueryRow(ctx, `
		UPDATE configuration_patches SET deleted_at = NOW(), updated_at = CURRENT_TIMESTAMP
		WHERE patch_id = $1 AND deleted_at IS NULL
		RETURNING strategy_id, patch_level, entity_id
	`, patchID).Scan(&key.StrategyID, &key.PatchLevel, &key.EntityID)
	return key, err
}

func (r *ConfigurationPatchRepository) Create(ctx context.Context, patch *manman.ConfigurationPatch) (*manman.ConfigurationPatch, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin transaction: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after commit

	if err := insertPatch(ctx, tx, patch); err != nil {
		return nil, err
	}
	key := repository.PatchScopeKey{StrategyID: patch.StrategyID, PatchLevel: patch.PatchLevel, EntityID: patch.EntityID}
	if err := bumpPatchScope(ctx, tx, key); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return patch, nil
}

func (r *ConfigurationPatchRepository) Get(ctx context.Context, patchID int64) (*manman.ConfigurationPatch, error) {
	return scanPatch(r.db.QueryRow(ctx, `
		SELECT `+patchColumns+`
		FROM configuration_patches
		WHERE patch_id = $1 AND deleted_at IS NULL
	`, patchID))
}

func (r *ConfigurationPatchRepository) GetByStrategyAndEntity(ctx context.Context, strategyID int64, patchLevel string, entityID int64) (*manman.ConfigurationPatch, error) {
	return scanPatch(r.db.QueryRow(ctx, `
		SELECT `+patchColumns+`
		FROM configuration_patches
		WHERE strategy_id = $1 AND patch_level = $2 AND entity_id = $3 AND deleted_at IS NULL
		ORDER BY patch_order ASC, patch_id ASC
		LIMIT 1
	`, strategyID, patchLevel, entityID))
}

func (r *ConfigurationPatchRepository) ListByStrategyAndEntity(ctx context.Context, strategyID int64, patchLevel string, entityID int64) ([]*manman.ConfigurationPatch, error) {
	return listPatchScope(ctx, r.db, repository.PatchScopeKey{StrategyID: strategyID, PatchLevel: patchLevel, EntityID: entityID})
}

func (r *ConfigurationPatchRepository) List(ctx context.Context, strategyID *int64, patchLevel *string, entityID *int64) ([]*manman.ConfigurationPatch, error) {
	return queryPatches(ctx, r.db, `
		SELECT `+patchColumns+`
		FROM configuration_patches
		WHERE ($1::bigint IS NULL OR strategy_id = $1)
		  AND ($2::varchar IS NULL OR patch_level = $2)
		  AND ($3::bigint IS NULL OR entity_id = $3)
		  AND deleted_at IS NULL
		ORDER BY patch_order ASC, patch_id ASC
	`, strategyID, patchLevel, entityID)
}

func (r *ConfigurationPatchRepository) Update(ctx context.Context, patch *manman.ConfigurationPatch) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after commit

	key, err := updatePatch(ctx, tx, patch)
	if err != nil {
		return err
	}
	if err := bumpPatchScope(ctx, tx, key); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Delete soft-deletes a patch: the row is kept with deleted_at set and
// excluded from reads and rendering.
func (r *ConfigurationPatchRepository) Delete(ctx context.Context, patchID int64) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after commit

	key, err := softDeletePatch(ctx, tx, patchID)
	if err != nil {
		return err
	}
	if err := bumpPatchScope(ctx, tx, key); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
