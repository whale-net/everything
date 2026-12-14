//go:build integration

// Real-Postgres coverage for soft delete through the scope editors
// (SAVE_SAFETY.md test plan #6, soft-delete half): deleting a patch, volume
// or action sets deleted_at, hides it from reads, keeps its row, and appends
// a new scope version. Deleting a volume never touches host data or patches;
// a deleted volume's name reattaches its row.
//
// Run it explicitly (requires a working Docker daemon):
//
//	bazel test //manmanv2/api/repository/postgres:soft_delete_restore_integration_test --test_output=all
package postgres

import (
	"context"
	"errors"
	"testing"

	"github.com/whale-net/everything/manmanv2/api/repository"
	manman "github.com/whale-net/everything/manmanv2/models"
)

func TestSoftDelete_PatchRemovedByScopeSave(t *testing.T) {
	f := newScopeFixture(t)
	ctx := context.Background()
	repo := NewConfigurationPatchRepository(f.pool)
	key := repository.PatchScopeKey{StrategyID: f.strategyID, PatchLevel: "game_config", EntityID: f.configID}

	saved, err := repo.SavePatchScope(ctx, key, []*manman.ConfigurationPatch{
		{PatchContent: strPtr("keep"), PatchFormat: "json_merge_patch", PatchOrder: 0},
		{PatchContent: strPtr("drop"), PatchFormat: "json_merge_patch", PatchOrder: 1},
	}, repository.ScopeSaveMeta{SavedBy: "alice"})
	if err != nil {
		t.Fatalf("SavePatchScope: %v", err)
	}
	keep, drop := saved.Patches[0], saved.Patches[1]

	after, err := repo.SavePatchScope(ctx, key, []*manman.ConfigurationPatch{keep}, repository.ScopeSaveMeta{ExpectedVersion: saved.Version, SavedBy: "alice"})
	if err != nil {
		t.Fatalf("SavePatchScope (delete): %v", err)
	}
	if after.Version != saved.Version+1 {
		t.Errorf("delete save version = %d, want %d", after.Version, saved.Version+1)
	}
	if len(after.Patches) != 1 || after.Patches[0].PatchID != keep.PatchID {
		t.Errorf("saved patches = %v, want only %d", patchIDsOf(after.Patches), keep.PatchID)
	}

	if deletedAtOf(t, f.pool, "configuration_patches", "patch_id", drop.PatchID) == nil {
		t.Error("deleted patch row has no deleted_at")
	}
	if _, err := repo.Get(ctx, drop.PatchID); err == nil {
		t.Error("Get returned a deleted patch")
	}
	listed, err := repo.List(ctx, &f.strategyID, nil, nil)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if ids := patchIDsOf(listed); len(ids) != 1 || ids[0] != keep.PatchID {
		t.Errorf("List = %v, want only %d", ids, keep.PatchID)
	}
	if n := countRows(t, f.pool, `SELECT COUNT(*) FROM configuration_patches WHERE patch_id = $1`, drop.PatchID); n != 1 {
		t.Errorf("deleted patch rows = %d, want 1 (kept)", n)
	}
}

func TestSoftDelete_PatchPerRowDelete(t *testing.T) {
	f := newScopeFixture(t)
	ctx := context.Background()
	repo := NewConfigurationPatchRepository(f.pool)

	p, err := repo.Create(ctx, &manman.ConfigurationPatch{
		StrategyID: f.strategyID, PatchLevel: "game_config", EntityID: f.configID,
		PatchContent: strPtr("x"), PatchFormat: "json_merge_patch",
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	key := repository.PatchScopeKey{StrategyID: f.strategyID, PatchLevel: "game_config", EntityID: f.configID}
	before, err := repo.LoadPatchScope(ctx, key)
	if err != nil {
		t.Fatalf("LoadPatchScope: %v", err)
	}

	if err := repo.Delete(ctx, p.PatchID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if deletedAtOf(t, f.pool, "configuration_patches", "patch_id", p.PatchID) == nil {
		t.Error("per-row Delete did not set deleted_at")
	}
	got, err := repo.LoadPatchScope(ctx, key)
	if err != nil {
		t.Fatalf("LoadPatchScope: %v", err)
	}
	if got.Version != before.Version+1 || len(got.Patches) != 0 {
		t.Errorf("after Delete: version %d, %d patches; want %d, 0", got.Version, len(got.Patches), before.Version+1)
	}
	if err := repo.Delete(ctx, p.PatchID); err == nil {
		t.Error("second Delete of the same patch succeeded, want an error")
	}
}

func TestSoftDelete_VolumeRemovedByScopeSaveAndReattached(t *testing.T) {
	f := newScopeFixture(t)
	ctx := context.Background()
	repo := NewGameConfigVolumeRepository(f.pool)

	saved, err := repo.SaveVolumeScope(ctx, f.configID, []*repository.VolumeScopeEntry{
		{Volume: &manman.GameConfigVolume{Name: "mods", ContainerPath: "/data/mods", VolumeType: "bind"}},
		{
			Volume:       &manman.GameConfigVolume{Name: "worlds", ContainerPath: "/data/worlds", HostSubpath: strPtr("worlds"), VolumeType: "named"},
			BackupConfig: &manman.BackupConfig{CadenceMinutes: 60, BackupPath: ".", Enabled: true},
		},
	}, repository.ScopeSaveMeta{SavedBy: "alice"})
	if err != nil {
		t.Fatalf("SaveVolumeScope: %v", err)
	}
	mods, worlds := saved.Volumes[0], saved.Volumes[1]
	if worlds.Volume.Name != "worlds" || worlds.BackupConfig == nil {
		t.Fatalf("saved volumes = %+v, want mods then worlds with a schedule", saved.Volumes)
	}

	after, err := repo.SaveVolumeScope(ctx, f.configID, []*repository.VolumeScopeEntry{mods}, repository.ScopeSaveMeta{ExpectedVersion: saved.Version, SavedBy: "alice"})
	if err != nil {
		t.Fatalf("SaveVolumeScope (delete): %v", err)
	}
	if after.Version != saved.Version+1 || len(after.Volumes) != 1 {
		t.Errorf("after delete: version %d, %d volumes; want %d, 1", after.Version, len(after.Volumes), saved.Version+1)
	}

	worldsID := worlds.Volume.VolumeID
	if deletedAtOf(t, f.pool, "game_config_volumes", "volume_id", worldsID) == nil {
		t.Error("deleted volume row has no deleted_at")
	}
	if deletedAtOf(t, f.pool, "backup_configs", "backup_config_id", worlds.BackupConfig.BackupConfigID) == nil {
		t.Error("deleted volume's backup schedule is still live")
	}
	if _, err := repo.Get(ctx, worldsID); err == nil {
		t.Error("Get returned a deleted volume")
	}
	listed, err := repo.ListByGameConfig(ctx, f.configID)
	if err != nil {
		t.Fatalf("ListByGameConfig: %v", err)
	}
	if len(listed) != 1 || listed[0].VolumeID != mods.Volume.VolumeID {
		t.Errorf("ListByGameConfig = %d volumes, want only mods", len(listed))
	}

	deleted, err := repo.GetDeletedVolumeByName(ctx, f.configID, "worlds")
	if err != nil || deleted == nil || deleted.VolumeID != worldsID || deleted.DeletedAt == nil {
		t.Fatalf("GetDeletedVolumeByName = %+v, %v; want volume %d", deleted, err, worldsID)
	}
	if live, err := repo.GetDeletedVolumeByName(ctx, f.configID, "mods"); err != nil || live != nil {
		t.Errorf("GetDeletedVolumeByName(mods) = %+v, %v; want nil for a live volume", live, err)
	}

	// Creating the same name reattaches the old row and its data location.
	back, err := repo.SaveVolumeScope(ctx, f.configID, []*repository.VolumeScopeEntry{
		mods,
		{Volume: &manman.GameConfigVolume{Name: "worlds", ContainerPath: "/data/worlds", HostSubpath: strPtr("worlds"), VolumeType: "named"}},
	}, repository.ScopeSaveMeta{ExpectedVersion: after.Version, SavedBy: "alice"})
	if err != nil {
		t.Fatalf("SaveVolumeScope (reattach): %v", err)
	}
	if len(back.Volumes) != 2 || back.Volumes[1].Volume.VolumeID != worldsID {
		t.Errorf("reattached volumes = %+v, want worlds back as volume %d", back.Volumes, worldsID)
	}
	if deletedAtOf(t, f.pool, "game_config_volumes", "volume_id", worldsID) != nil {
		t.Error("reattached volume still has deleted_at")
	}
}

func TestSoftDelete_VolumeTargetedByPatchCannotBeDeleted(t *testing.T) {
	f := newScopeFixture(t)
	ctx := context.Background()
	repo := NewGameConfigVolumeRepository(f.pool)

	saved, err := repo.SaveVolumeScope(ctx, f.configID, []*repository.VolumeScopeEntry{
		{Volume: &manman.GameConfigVolume{Name: "cfg", ContainerPath: "/data/cfg", VolumeType: "named"}},
	}, repository.ScopeSaveMeta{SavedBy: "alice"})
	if err != nil {
		t.Fatalf("SaveVolumeScope: %v", err)
	}
	volumeID := saved.Volumes[0].Volume.VolumeID
	if _, err := NewConfigurationPatchRepository(f.pool).Create(ctx, &manman.ConfigurationPatch{
		StrategyID: f.strategyID, PatchLevel: "game_config", EntityID: f.configID,
		PatchContent: strPtr("{}"), PatchFormat: "json_merge_patch", VolumeID: &volumeID,
	}); err != nil {
		t.Fatalf("seed patch: %v", err)
	}

	_, err = repo.SaveVolumeScope(ctx, f.configID, nil, repository.ScopeSaveMeta{ExpectedVersion: saved.Version, SavedBy: "alice"})
	if !errors.Is(err, repository.ErrScopeInvalid) {
		t.Fatalf("err = %v, want ErrScopeInvalid", err)
	}
	got, err := repo.LoadVolumeScope(ctx, f.configID)
	if err != nil {
		t.Fatalf("LoadVolumeScope: %v", err)
	}
	if got.Version != saved.Version || len(got.Volumes) != 1 {
		t.Errorf("after rejected delete: version %d, %d volumes; want %d, 1", got.Version, len(got.Volumes), saved.Version)
	}
}

func TestSoftDelete_ActionRemovedByScopeSave(t *testing.T) {
	f := newScopeFixture(t)
	ctx := context.Background()
	repo := NewActionRepository(f.pool)
	key := repository.ActionScopeKey{DefinitionLevel: manman.ActionLevelGame, EntityID: f.gameID}

	saved, err := repo.SaveActionScope(ctx, key, []*repository.ActionScopeEntry{
		{Action: scopeAction(manman.ActionLevelGame, f.gameID, "keep", 0)},
		{Action: scopeAction(manman.ActionLevelGame, f.gameID, "drop", 1)},
	}, repository.ScopeSaveMeta{SavedBy: "alice"})
	if err != nil {
		t.Fatalf("SaveActionScope: %v", err)
	}
	dropID := saved.Actions[1].Action.ActionID

	after, err := repo.SaveActionScope(ctx, key, saved.Actions[:1], repository.ScopeSaveMeta{ExpectedVersion: saved.Version, SavedBy: "alice"})
	if err != nil {
		t.Fatalf("SaveActionScope (delete): %v", err)
	}
	if after.Version != saved.Version+1 || len(after.Actions) != 1 {
		t.Errorf("after delete: version %d, %d actions; want %d, 1", after.Version, len(after.Actions), saved.Version+1)
	}
	if deletedAtOf(t, f.pool, "action_definitions", "action_id", dropID) == nil {
		t.Error("deleted action row has no deleted_at")
	}
	listed, err := repo.ListByLevel(ctx, manman.ActionLevelGame, f.gameID)
	if err != nil {
		t.Fatalf("ListByLevel: %v", err)
	}
	if len(listed) != 1 || listed[0].Name != "keep" {
		t.Errorf("ListByLevel = %d actions, want only keep", len(listed))
	}
}

func patchIDsOf(patches []*manman.ConfigurationPatch) []int64 {
	ids := make([]int64, len(patches))
	for i, p := range patches {
		ids[i] = p.PatchID
	}
	return ids
}
