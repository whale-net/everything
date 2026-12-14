package postgres

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/whale-net/everything/manmanv2/api/repository"
	manman "github.com/whale-net/everything/manmanv2/models"
)

var (
	_ repository.PatchScopeRepository  = (*ConfigurationPatchRepository)(nil)
	_ repository.VolumeScopeRepository = (*GameConfigVolumeRepository)(nil)
	_ repository.ActionScopeRepository = (*ActionRepository)(nil)
)

// --- Patch scope -------------------------------------------------------------

// LoadPatchScope returns the scope's live patches and current version.
func (r *ConfigurationPatchRepository) LoadPatchScope(ctx context.Context, key repository.PatchScopeKey) (*repository.PatchScope, error) {
	tx, err := r.db.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return nil, fmt.Errorf("begin transaction: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // read-only

	head, err := readScopeHead(ctx, tx, patchScopeVersions, patchScopeArgs(key))
	if err != nil {
		return nil, err
	}
	patches, err := listPatchScope(ctx, tx, key)
	if err != nil {
		return nil, err
	}
	return &repository.PatchScope{Key: key, Version: head.Version, Patches: patches}, nil
}

// SavePatchScope atomically replaces the scope's live patches.
func (r *ConfigurationPatchRepository) SavePatchScope(ctx context.Context, key repository.PatchScopeKey, patches []*manman.ConfigurationPatch, meta repository.ScopeSaveMeta) (*repository.PatchScope, error) {
	for _, p := range patches {
		if p == nil {
			return nil, fmt.Errorf("%w: nil patch", repository.ErrScopeInvalid)
		}
		p.StrategyID, p.PatchLevel, p.EntityID = key.StrategyID, key.PatchLevel, key.EntityID
	}
	if err := validatePatchTargets(patches); err != nil {
		return nil, err
	}

	var saved []*manman.ConfigurationPatch
	version, err := runScopeSave(ctx, r.db, patchScopeVersions, patchScopeArgs(key), meta, func(tx pgx.Tx) (bool, []byte, error) {
		current, err := listPatchScope(ctx, tx, key)
		if err != nil {
			return false, nil, err
		}
		diff, err := diffScope(current, patches, func(p *manman.ConfigurationPatch) int64 { return p.PatchID }, patchEqual)
		if err != nil {
			return false, nil, err
		}
		if diff.Empty() {
			saved = current
			return false, nil, nil
		}
		for _, p := range diff.Deletes {
			if _, err := softDeletePatch(ctx, tx, p.PatchID); err != nil {
				return false, nil, fmt.Errorf("delete patch %d: %w", p.PatchID, err)
			}
		}
		for _, p := range diff.Updates {
			if _, err := updatePatch(ctx, tx, p); err != nil {
				return false, nil, fmt.Errorf("update patch %d: %w", p.PatchID, err)
			}
		}
		for _, p := range diff.Inserts {
			if err := insertPatch(ctx, tx, p); err != nil {
				return false, nil, fmt.Errorf("insert patch: %w", err)
			}
		}
		if saved, err = listPatchScope(ctx, tx, key); err != nil {
			return false, nil, err
		}
		snapshot, err := marshalSnapshot(saved)
		return true, snapshot, err
	})
	if err != nil {
		return nil, err
	}
	return &repository.PatchScope{Key: key, Version: version, Patches: saved}, nil
}

// patchEqual compares the editable fields of two patches.
func patchEqual(a, b *manman.ConfigurationPatch) bool {
	return ptrEqual(a.PatchContent, b.PatchContent) &&
		a.PatchFormat == b.PatchFormat &&
		ptrEqual(a.VolumeID, b.VolumeID) &&
		ptrEqual(a.PathOverride, b.PathOverride) &&
		a.PatchOrder == b.PatchOrder &&
		ptrEqual(a.Label, b.Label) &&
		a.Disabled == b.Disabled
}

// validatePatchTargets rejects a scope whose patches set different targets:
// every patch that sets a volume or path override must set the same pair.
func validatePatchTargets(patches []*manman.ConfigurationPatch) error {
	var first *manman.ConfigurationPatch
	for _, p := range patches {
		if p.VolumeID == nil && p.PathOverride == nil {
			continue
		}
		if first == nil {
			first = p
			continue
		}
		if !ptrEqual(first.VolumeID, p.VolumeID) || !ptrEqual(first.PathOverride, p.PathOverride) {
			return fmt.Errorf("%w: patches of one file set different target volumes or paths", repository.ErrScopeInvalid)
		}
	}
	return nil
}

func ptrEqual[T comparable](a, b *T) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// --- Volume scope ------------------------------------------------------------

// LoadVolumeScope returns the config's live volumes with backup schedules.
func (r *GameConfigVolumeRepository) LoadVolumeScope(ctx context.Context, configID int64) (*repository.VolumeScope, error) {
	tx, err := r.db.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return nil, fmt.Errorf("begin transaction: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // read-only

	head, err := readScopeHead(ctx, tx, volumeScopeVersions, []any{configID})
	if err != nil {
		return nil, err
	}
	entries, err := loadVolumeEntries(ctx, tx, configID)
	if err != nil {
		return nil, err
	}
	return &repository.VolumeScope{ConfigID: configID, Version: head.Version, Volumes: entries}, nil
}

// SaveVolumeScope atomically replaces the config's live volumes, backup
// schedules and pre-backup action order. Deleted volumes keep their rows and
// host data.
func (r *GameConfigVolumeRepository) SaveVolumeScope(ctx context.Context, configID int64, volumes []*repository.VolumeScopeEntry, meta repository.ScopeSaveMeta) (*repository.VolumeScope, error) {
	names := make(map[string]bool, len(volumes))
	for _, e := range volumes {
		if e == nil || e.Volume == nil {
			return nil, fmt.Errorf("%w: nil volume", repository.ErrScopeInvalid)
		}
		e.Volume.ConfigID = configID
		if names[e.Volume.Name] {
			return nil, fmt.Errorf("%w: volume name %q appears more than once", repository.ErrScopeInvalid, e.Volume.Name)
		}
		names[e.Volume.Name] = true
		if e.BackupConfig == nil && len(e.PreBackupActionIDs) > 0 {
			return nil, fmt.Errorf("%w: volume %q has pre-backup actions but no backup schedule", repository.ErrScopeInvalid, e.Volume.Name)
		}
		if hasDuplicate(e.PreBackupActionIDs) {
			return nil, fmt.Errorf("%w: volume %q lists a pre-backup action more than once", repository.ErrScopeInvalid, e.Volume.Name)
		}
	}

	var saved []*repository.VolumeScopeEntry
	version, err := runScopeSave(ctx, r.db, volumeScopeVersions, []any{configID}, meta, func(tx pgx.Tx) (bool, []byte, error) {
		current, err := loadVolumeEntries(ctx, tx, configID)
		if err != nil {
			return false, nil, err
		}
		keepVolumeTypes(current, volumes)
		diff, err := diffScope(current, volumes, volumeEntryID, volumeEntryEqual)
		if err != nil {
			return false, nil, err
		}
		if diff.Empty() {
			saved = current
			return false, nil, nil
		}
		if err := checkVolumeActions(ctx, tx, volumes); err != nil {
			return false, nil, err
		}

		currentByID := make(map[int64]*repository.VolumeScopeEntry, len(current))
		for _, c := range current {
			currentByID[c.Volume.VolumeID] = c
		}
		// Deletes first so a removed name can be reused in the same save.
		for _, e := range diff.Deletes {
			if err := guardVolumeDelete(ctx, tx, e.Volume); err != nil {
				return false, nil, err
			}
			if _, err := softDeleteVolume(ctx, tx, e.Volume.VolumeID); err != nil {
				return false, nil, fmt.Errorf("delete volume %q: %w", e.Volume.Name, err)
			}
		}
		for _, e := range diff.Updates {
			if _, err := updateVolume(ctx, tx, e.Volume); err != nil {
				return false, nil, fmt.Errorf("update volume %q: %w", e.Volume.Name, err)
			}
			if err := syncBackupSchedule(ctx, tx, e.Volume.VolumeID, currentByID[e.Volume.VolumeID], e); err != nil {
				return false, nil, err
			}
		}
		for _, e := range diff.Inserts {
			if err := insertVolume(ctx, tx, e.Volume); err != nil {
				return false, nil, fmt.Errorf("insert volume %q: %w", e.Volume.Name, err)
			}
			// A reattached volume may carry a live schedule from before.
			prior, err := loadBackupSchedule(ctx, tx, e.Volume.VolumeID)
			if err != nil {
				return false, nil, err
			}
			if err := syncBackupSchedule(ctx, tx, e.Volume.VolumeID, prior, e); err != nil {
				return false, nil, err
			}
		}
		if saved, err = loadVolumeEntries(ctx, tx, configID); err != nil {
			return false, nil, err
		}
		snapshot, err := marshalSnapshot(saved)
		return true, snapshot, err
	})
	if err != nil {
		return nil, err
	}
	return &repository.VolumeScope{ConfigID: configID, Version: version, Volumes: saved}, nil
}

// GetDeletedVolumeByName finds a soft-deleted volume for the reattach guard.
func (r *GameConfigVolumeRepository) GetDeletedVolumeByName(ctx context.Context, configID int64, name string) (*manman.GameConfigVolume, error) {
	v, err := scanVolume(r.db.QueryRow(ctx, `
		SELECT `+volumeColumns+`
		FROM game_config_volumes
		WHERE config_id = $1 AND name = $2 AND deleted_at IS NOT NULL
	`, configID, name))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return v, err
}

func volumeEntryID(e *repository.VolumeScopeEntry) int64 { return e.Volume.VolumeID }

// keepVolumeTypes fills an empty VolumeType on a desired existing volume
// with its stored type, so an update never silently switches bind/named.
func keepVolumeTypes(current, desired []*repository.VolumeScopeEntry) {
	byID := make(map[int64]string, len(current))
	for _, c := range current {
		byID[c.Volume.VolumeID] = c.Volume.VolumeType
	}
	for _, d := range desired {
		if d.Volume.VolumeType == "" && d.Volume.VolumeID != 0 {
			d.Volume.VolumeType = byID[d.Volume.VolumeID]
		}
	}
}

// volumeEntryEqual compares a volume's editable fields, backup schedule and
// pre-backup action order.
func volumeEntryEqual(a, b *repository.VolumeScopeEntry) bool {
	va, vb := a.Volume, b.Volume
	return va.Name == vb.Name &&
		ptrEqual(va.Description, vb.Description) &&
		va.ContainerPath == vb.ContainerPath &&
		ptrEqual(va.HostSubpath, vb.HostSubpath) &&
		va.ReadOnly == vb.ReadOnly &&
		va.VolumeType == vb.VolumeType &&
		backupScheduleEqual(a, b)
}

func backupScheduleEqual(a, b *repository.VolumeScopeEntry) bool {
	if a.BackupConfig == nil || b.BackupConfig == nil {
		return a.BackupConfig == nil && b.BackupConfig == nil
	}
	ca, cb := a.BackupConfig, b.BackupConfig
	return ca.CadenceMinutes == cb.CadenceMinutes &&
		ca.BackupPath == cb.BackupPath &&
		ca.Enabled == cb.Enabled &&
		slices.Equal(a.PreBackupActionIDs, b.PreBackupActionIDs)
}

func hasDuplicate(ids []int64) bool {
	seen := make(map[int64]bool, len(ids))
	for _, id := range ids {
		if seen[id] {
			return true
		}
		seen[id] = true
	}
	return false
}

// loadVolumeEntries returns a config's live volumes with their live backup
// schedule (lowest id if several) and ordered pre-backup action ids.
func loadVolumeEntries(ctx context.Context, q dbtx, configID int64) ([]*repository.VolumeScopeEntry, error) {
	volumes, err := listLiveVolumes(ctx, q, configID)
	if err != nil {
		return nil, err
	}
	entries := make([]*repository.VolumeScopeEntry, 0, len(volumes))
	for _, v := range volumes {
		e, err := loadBackupSchedule(ctx, q, v.VolumeID)
		if err != nil {
			return nil, err
		}
		e.Volume = v
		entries = append(entries, e)
	}
	return entries, nil
}

// loadBackupSchedule returns a volume's live backup schedule and its ordered
// pre-backup action ids, as an entry without Volume set.
func loadBackupSchedule(ctx context.Context, q dbtx, volumeID int64) (*repository.VolumeScopeEntry, error) {
	e := &repository.VolumeScopeEntry{}
	cfg := &manman.BackupConfig{}
	err := q.QueryRow(ctx, `
		SELECT backup_config_id, volume_id, cadence_minutes, backup_path, enabled, last_backup_at, created_at, updated_at
		FROM backup_configs
		WHERE volume_id = $1 AND deleted_at IS NULL
		ORDER BY backup_config_id
		LIMIT 1
	`, volumeID).Scan(
		&cfg.BackupConfigID, &cfg.VolumeID, &cfg.CadenceMinutes, &cfg.BackupPath,
		&cfg.Enabled, &cfg.LastBackupAt, &cfg.CreatedAt, &cfg.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return e, nil
	}
	if err != nil {
		return nil, err
	}
	e.BackupConfig = cfg

	rows, err := q.Query(ctx, `
		SELECT action_id FROM backup_config_actions
		WHERE backup_config_id = $1
		ORDER BY display_order, action_id
	`, cfg.BackupConfigID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		e.PreBackupActionIDs = append(e.PreBackupActionIDs, id)
	}
	return e, rows.Err()
}

// syncBackupSchedule makes a volume's live schedule and pre-backup actions
// match want. cur may be nil or have a nil BackupConfig.
func syncBackupSchedule(ctx context.Context, tx pgx.Tx, volumeID int64, cur, want *repository.VolumeScopeEntry) error {
	var curCfg *manman.BackupConfig
	var curActions []int64
	if cur != nil {
		curCfg, curActions = cur.BackupConfig, cur.PreBackupActionIDs
	}

	if want.BackupConfig == nil {
		if curCfg == nil {
			return nil
		}
		_, err := tx.Exec(ctx, `
			UPDATE backup_configs SET deleted_at = NOW(), updated_at = NOW()
			WHERE volume_id = $1 AND deleted_at IS NULL
		`, volumeID)
		return err
	}

	cfg := want.BackupConfig
	cfg.VolumeID = volumeID
	if curCfg == nil {
		err := tx.QueryRow(ctx, `
			INSERT INTO backup_configs (volume_id, cadence_minutes, backup_path, enabled, created_at, updated_at)
			VALUES ($1, $2, $3, $4, NOW(), NOW())
			RETURNING backup_config_id, created_at, updated_at
		`, volumeID, cfg.CadenceMinutes, cfg.BackupPath, cfg.Enabled,
		).Scan(&cfg.BackupConfigID, &cfg.CreatedAt, &cfg.UpdatedAt)
		if err != nil {
			return fmt.Errorf("insert backup schedule: %w", err)
		}
		curActions = nil
	} else {
		cfg.BackupConfigID = curCfg.BackupConfigID
		if cfg.CadenceMinutes != curCfg.CadenceMinutes || cfg.BackupPath != curCfg.BackupPath || cfg.Enabled != curCfg.Enabled {
			if _, err := tx.Exec(ctx, `
				UPDATE backup_configs
				SET cadence_minutes = $2, backup_path = $3, enabled = $4, updated_at = NOW()
				WHERE backup_config_id = $1
			`, cfg.BackupConfigID, cfg.CadenceMinutes, cfg.BackupPath, cfg.Enabled); err != nil {
				return fmt.Errorf("update backup schedule: %w", err)
			}
		}
	}

	if slices.Equal(curActions, want.PreBackupActionIDs) {
		return nil
	}
	if _, err := tx.Exec(ctx, `DELETE FROM backup_config_actions WHERE backup_config_id = $1`, cfg.BackupConfigID); err != nil {
		return fmt.Errorf("clear pre-backup actions: %w", err)
	}
	for i, actionID := range want.PreBackupActionIDs {
		if _, err := tx.Exec(ctx, `
			INSERT INTO backup_config_actions (backup_config_id, action_id, display_order)
			VALUES ($1, $2, $3)
		`, cfg.BackupConfigID, actionID, i); err != nil {
			return fmt.Errorf("insert pre-backup action %d: %w", actionID, err)
		}
	}
	return nil
}

// checkVolumeActions rejects pre-backup action ids that are not live actions.
func checkVolumeActions(ctx context.Context, tx pgx.Tx, volumes []*repository.VolumeScopeEntry) error {
	var ids []int64
	for _, e := range volumes {
		ids = append(ids, e.PreBackupActionIDs...)
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := tx.Query(ctx, `
		SELECT action_id FROM action_definitions WHERE action_id = ANY($1) AND deleted_at IS NULL
	`, ids)
	if err != nil {
		return err
	}
	defer rows.Close()
	live := make(map[int64]bool, len(ids))
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return err
		}
		live[id] = true
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range ids {
		if !live[id] {
			return fmt.Errorf("%w: pre-backup action %d does not exist", repository.ErrScopeInvalid, id)
		}
	}
	return nil
}

// guardVolumeDelete rejects deleting a volume that live patches write into:
// their rendered files would have no target.
func guardVolumeDelete(ctx context.Context, tx pgx.Tx, v *manman.GameConfigVolume) error {
	var n int
	if err := tx.QueryRow(ctx, `
		SELECT COUNT(*) FROM configuration_patches WHERE volume_id = $1 AND deleted_at IS NULL
	`, v.VolumeID).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return fmt.Errorf("%w: volume %q is the target of %d config-file patch(es)", repository.ErrScopeInvalid, v.Name, n)
	}
	return nil
}
