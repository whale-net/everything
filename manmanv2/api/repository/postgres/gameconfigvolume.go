package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/whale-net/everything/manmanv2/models"
)

type GameConfigVolumeRepository struct {
	db *pgxpool.Pool
}

func NewGameConfigVolumeRepository(db *pgxpool.Pool) *GameConfigVolumeRepository {
	return &GameConfigVolumeRepository{db: db}
}

const volumeColumns = `volume_id, config_id, name, description, container_path, host_subpath, read_only, volume_type, created_at, deleted_at`

func scanVolume(row pgx.Row) (*manman.GameConfigVolume, error) {
	v := &manman.GameConfigVolume{}
	err := row.Scan(
		&v.VolumeID, &v.ConfigID, &v.Name, &v.Description, &v.ContainerPath,
		&v.HostSubpath, &v.ReadOnly, &v.VolumeType, &v.CreatedAt, &v.DeletedAt,
	)
	if err != nil {
		return nil, err
	}
	return v, nil
}

// listLiveVolumes returns a config's live volumes in creation order.
func listLiveVolumes(ctx context.Context, q dbtx, configID int64) ([]*manman.GameConfigVolume, error) {
	rows, err := q.Query(ctx, `
		SELECT `+volumeColumns+`
		FROM game_config_volumes
		WHERE config_id = $1 AND deleted_at IS NULL
		ORDER BY volume_id
	`, configID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var volumes []*manman.GameConfigVolume
	for rows.Next() {
		v, err := scanVolume(rows)
		if err != nil {
			return nil, err
		}
		volumes = append(volumes, v)
	}
	return volumes, rows.Err()
}

// insertVolume creates a volume. A soft-deleted volume of the same config
// and name is reattached (deleted_at cleared, fields replaced) instead, so it
// keeps its row id and data location.
func insertVolume(ctx context.Context, q dbtx, volume *manman.GameConfigVolume) error {
	err := q.QueryRow(ctx, `
		INSERT INTO game_config_volumes (config_id, name, description, container_path, host_subpath, read_only, volume_type)
		VALUES ($1, $2, $3, $4, $5, $6, COALESCE(NULLIF($7, ''), 'bind'))
		ON CONFLICT (config_id, name) DO UPDATE SET
			description = EXCLUDED.description,
			container_path = EXCLUDED.container_path,
			host_subpath = EXCLUDED.host_subpath,
			read_only = EXCLUDED.read_only,
			volume_type = EXCLUDED.volume_type,
			deleted_at = NULL
		WHERE game_config_volumes.deleted_at IS NOT NULL
		RETURNING volume_id, created_at, volume_type
	`,
		volume.ConfigID, volume.Name, volume.Description, volume.ContainerPath,
		volume.HostSubpath, volume.ReadOnly, volume.VolumeType,
	).Scan(&volume.VolumeID, &volume.CreatedAt, &volume.VolumeType)
	if err == pgx.ErrNoRows {
		return fmt.Errorf("volume %q already exists in config %d", volume.Name, volume.ConfigID)
	}
	return err
}

// updateVolume rewrites a live volume's fields; an empty VolumeType keeps the
// stored type. Returns the volume's config id.
func updateVolume(ctx context.Context, q dbtx, volume *manman.GameConfigVolume) (int64, error) {
	var configID int64
	err := q.QueryRow(ctx, `
		UPDATE game_config_volumes
		SET name = $2, description = $3, container_path = $4, host_subpath = $5, read_only = $6,
		    volume_type = COALESCE(NULLIF($7, ''), volume_type)
		WHERE volume_id = $1 AND deleted_at IS NULL
		RETURNING config_id
	`,
		volume.VolumeID, volume.Name, volume.Description, volume.ContainerPath,
		volume.HostSubpath, volume.ReadOnly, volume.VolumeType,
	).Scan(&configID)
	return configID, err
}

// softDeleteVolume marks a live volume deleted and stops its backup
// schedules. Host data and patch references are left untouched. Returns the
// volume's config id.
func softDeleteVolume(ctx context.Context, q dbtx, volumeID int64) (int64, error) {
	var configID int64
	err := q.QueryRow(ctx, `
		UPDATE game_config_volumes SET deleted_at = NOW()
		WHERE volume_id = $1 AND deleted_at IS NULL
		RETURNING config_id
	`, volumeID).Scan(&configID)
	if err != nil {
		return 0, err
	}
	_, err = q.Exec(ctx, `
		UPDATE backup_configs SET deleted_at = NOW(), updated_at = NOW()
		WHERE volume_id = $1 AND deleted_at IS NULL
	`, volumeID)
	return configID, err
}

func (r *GameConfigVolumeRepository) Create(ctx context.Context, volume *manman.GameConfigVolume) (*manman.GameConfigVolume, error) {
	err := r.inTxWithBump(ctx, func(tx pgx.Tx) (int64, error) {
		return volume.ConfigID, insertVolume(ctx, tx, volume)
	})
	if err != nil {
		return nil, err
	}
	return volume, nil
}

func (r *GameConfigVolumeRepository) Get(ctx context.Context, volumeID int64) (*manman.GameConfigVolume, error) {
	return scanVolume(r.db.QueryRow(ctx, `
		SELECT `+volumeColumns+`
		FROM game_config_volumes
		WHERE volume_id = $1 AND deleted_at IS NULL
	`, volumeID))
}

func (r *GameConfigVolumeRepository) ListByGameConfig(ctx context.Context, configID int64) ([]*manman.GameConfigVolume, error) {
	return listLiveVolumes(ctx, r.db, configID)
}

func (r *GameConfigVolumeRepository) Update(ctx context.Context, volume *manman.GameConfigVolume) error {
	return r.inTxWithBump(ctx, func(tx pgx.Tx) (int64, error) {
		return updateVolume(ctx, tx, volume)
	})
}

// Delete soft-deletes a volume: the row and its host data are kept, so
// re-creating the same name reattaches it. Patches that targeted it fall back
// to their strategy's own target path.
func (r *GameConfigVolumeRepository) Delete(ctx context.Context, volumeID int64) error {
	return r.inTxWithBump(ctx, func(tx pgx.Tx) (int64, error) {
		if _, err := tx.Exec(ctx, `UPDATE configuration_patches SET volume_id = NULL WHERE volume_id = $1`, volumeID); err != nil {
			return 0, err
		}
		return softDeleteVolume(ctx, tx, volumeID)
	})
}

// inTxWithBump runs a per-row volume write and appends a version to the
// affected config's volume scope in the same transaction.
func (r *GameConfigVolumeRepository) inTxWithBump(ctx context.Context, write func(tx pgx.Tx) (int64, error)) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after commit

	configID, err := write(tx)
	if err != nil {
		return err
	}
	entries, err := loadVolumeEntries(ctx, tx, configID)
	if err != nil {
		return err
	}
	snapshot, err := marshalSnapshot(entries)
	if err != nil {
		return err
	}
	if err := bumpScopeVersion(ctx, tx, volumeScopeVersions, []any{configID}, snapshot); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
