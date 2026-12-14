//go:build integration

// Real-Postgres coverage for pre-backup steps under the config action list
// (SAVE_SAFETY.md test plan #9): reordering, overriding or hiding config
// actions leaves the stored pre-backup order unchanged, and a step naming an
// overridden game action runs the config's override.
package postgres

import (
	"context"
	"slices"
	"testing"

	"github.com/whale-net/everything/manmanv2/api/repository"
	manman "github.com/whale-net/everything/manmanv2/models"
)

func backupActionIDs(t *testing.T, list func(context.Context, int64) ([]*manman.BackupConfigAction, error), backupConfigID int64) []int64 {
	t.Helper()
	got, err := list(context.Background(), backupConfigID)
	if err != nil {
		t.Fatalf("list backup actions: %v", err)
	}
	ids := make([]int64, len(got))
	for i, a := range got {
		ids[i] = a.ActionID
	}
	return ids
}

func TestBackupEffectiveActions_ConfigOverrideAndReorder(t *testing.T) {
	f := newScopeFixture(t)
	ctx := context.Background()
	actions := NewActionRepository(f.pool)
	backups := NewBackupConfigRepository(f.pool)

	gameSave := createAction(t, f.pool, manman.ActionLevelGame, f.gameID, "save_world", 0)
	gameFlush := createAction(t, f.pool, manman.ActionLevelGame, f.gameID, "flush", 1)

	volumes := NewGameConfigVolumeRepository(f.pool)
	vs, err := volumes.SaveVolumeScope(ctx, f.configID, []*repository.VolumeScopeEntry{{
		Volume:             &manman.GameConfigVolume{Name: "worlds", ContainerPath: "/data/worlds", VolumeType: "named"},
		BackupConfig:       &manman.BackupConfig{CadenceMinutes: 60, BackupPath: ".", Enabled: true},
		PreBackupActionIDs: []int64{gameFlush, gameSave},
	}}, repository.ScopeSaveMeta{SavedBy: "alice"})
	if err != nil {
		t.Fatalf("SaveVolumeScope: %v", err)
	}
	backupConfigID := vs.Volumes[0].BackupConfig.BackupConfigID
	stored := []int64{gameFlush, gameSave}

	if got := backupActionIDs(t, backups.ListEffectiveActions, backupConfigID); !slices.Equal(got, stored) {
		t.Fatalf("effective actions before override = %v, want %v", got, stored)
	}

	// Override save_world at config level and move flush after it.
	cfg, err := actions.LoadActionScope(ctx, repository.ActionScopeKey{DefinitionLevel: manman.ActionLevelGameConfig, EntityID: f.configID})
	if err != nil {
		t.Fatalf("LoadActionScope: %v", err)
	}
	var desired []*repository.ActionScopeEntry
	for _, e := range cfg.Actions {
		if e.Action.Name == "flush" {
			a := *e.Action
			a.DisplayOrder = 7
			desired = append(desired, &repository.ActionScopeEntry{Action: &a, Inherited: true})
		}
	}
	desired = append(desired, &repository.ActionScopeEntry{Action: scopeAction(manman.ActionLevelGameConfig, f.configID, "save_world", 0)})
	saved, err := actions.SaveActionScope(ctx, repository.ActionScopeKey{DefinitionLevel: manman.ActionLevelGameConfig, EntityID: f.configID},
		desired, repository.ScopeSaveMeta{ExpectedVersion: cfg.Version, SavedBy: "alice"})
	if err != nil {
		t.Fatalf("SaveActionScope: %v", err)
	}
	var overrideID int64
	for _, e := range saved.Actions {
		if e.Action.Name == "save_world" {
			overrideID = e.Action.ActionID
		}
	}
	if overrideID == 0 || overrideID == gameSave {
		t.Fatalf("override id = %d, want a new config action", overrideID)
	}

	if got := backupActionIDs(t, backups.ListActions, backupConfigID); !slices.Equal(got, stored) {
		t.Errorf("stored pre-backup order = %v, want unchanged %v", got, stored)
	}
	if got, want := backupActionIDs(t, backups.ListEffectiveActions, backupConfigID), []int64{gameFlush, overrideID}; !slices.Equal(got, want) {
		t.Errorf("effective actions after override = %v, want %v", got, want)
	}

	reloaded, err := volumes.LoadVolumeScope(ctx, f.configID)
	if err != nil {
		t.Fatalf("LoadVolumeScope: %v", err)
	}
	if got := reloaded.Volumes[0].PreBackupActionIDs; !slices.Equal(got, stored) {
		t.Errorf("volume scope pre-backup order = %v, want unchanged %v", got, stored)
	}
	if reloaded.Version != vs.Version {
		t.Errorf("action save moved the volume scope version %d -> %d", vs.Version, reloaded.Version)
	}
}
