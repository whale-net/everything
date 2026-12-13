package postgres

import (
	"context"

	"github.com/whale-net/everything/manmanv2/api/repository"
	manman "github.com/whale-net/everything/manmanv2/models"
)

var (
	_ repository.PatchScopeRepository  = (*ConfigurationPatchRepository)(nil)
	_ repository.VolumeScopeRepository = (*GameConfigVolumeRepository)(nil)
	_ repository.ActionScopeRepository = (*ActionRepository)(nil)
)

// LoadPatchScope returns the scope's live patches and current version.
func (r *ConfigurationPatchRepository) LoadPatchScope(ctx context.Context, key repository.PatchScopeKey) (*repository.PatchScope, error) {
	return nil, errScopeNotImplemented
}

// SavePatchScope atomically replaces the scope's live patches.
func (r *ConfigurationPatchRepository) SavePatchScope(ctx context.Context, key repository.PatchScopeKey, patches []*manman.ConfigurationPatch, meta repository.ScopeSaveMeta) (*repository.PatchScope, error) {
	return nil, errScopeNotImplemented
}

// LoadVolumeScope returns the config's live volumes with backup schedules.
func (r *GameConfigVolumeRepository) LoadVolumeScope(ctx context.Context, configID int64) (*repository.VolumeScope, error) {
	return nil, errScopeNotImplemented
}

// SaveVolumeScope atomically replaces the config's live volumes, backup
// schedules and pre-backup action order. Deleted volumes keep their rows and
// host data.
func (r *GameConfigVolumeRepository) SaveVolumeScope(ctx context.Context, configID int64, volumes []*repository.VolumeScopeEntry, meta repository.ScopeSaveMeta) (*repository.VolumeScope, error) {
	return nil, errScopeNotImplemented
}

// GetDeletedVolumeByName finds a soft-deleted volume for the reattach guard.
func (r *GameConfigVolumeRepository) GetDeletedVolumeByName(ctx context.Context, configID int64, name string) (*manman.GameConfigVolume, error) {
	return nil, errScopeNotImplemented
}

// LoadActionScope returns an owner's action list in saved order; at config
// level it includes inherited game actions with their overlay.
func (r *ActionRepository) LoadActionScope(ctx context.Context, key repository.ActionScopeKey) (*repository.ActionScope, error) {
	return nil, errScopeNotImplemented
}

// SaveActionScope atomically replaces an owner's actions and overlay.
func (r *ActionRepository) SaveActionScope(ctx context.Context, key repository.ActionScopeKey, actions []*repository.ActionScopeEntry, meta repository.ScopeSaveMeta) (*repository.ActionScope, error) {
	return nil, errScopeNotImplemented
}
