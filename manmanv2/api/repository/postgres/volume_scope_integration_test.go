//go:build integration

// Real-Postgres coverage for the volumes editor's scope save
// (SAVE_SAFETY.md test plan #1, #9): concurrent saves, backup schedule and
// pre-backup action order saved in the same transaction, type preservation.
package postgres

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/whale-net/everything/manmanv2/api/repository"
	manman "github.com/whale-net/everything/manmanv2/models"
)

func volumeDraft(name, volumeType string) *repository.VolumeScopeEntry {
	return &repository.VolumeScopeEntry{Volume: &manman.GameConfigVolume{
		Name: name, ContainerPath: "/data/" + name, VolumeType: volumeType,
	}}
}

// cloneVolumeEntries copies a loaded list so two drafts can diverge.
func cloneVolumeEntries(in []*repository.VolumeScopeEntry) []*repository.VolumeScopeEntry {
	out := make([]*repository.VolumeScopeEntry, len(in))
	for i, e := range in {
		v := *e.Volume
		c := &repository.VolumeScopeEntry{Volume: &v, PreBackupActionIDs: slices.Clone(e.PreBackupActionIDs)}
		if e.BackupConfig != nil {
			b := *e.BackupConfig
			c.BackupConfig = &b
		}
		out[i] = c
	}
	return out
}

func (f volumeFixture) mustSaveScope(t *testing.T, entries []*repository.VolumeScopeEntry, meta repository.ScopeSaveMeta) *repository.VolumeScope {
	t.Helper()
	saved, err := f.repo.SaveVolumeScope(context.Background(), f.configA, entries, meta)
	if err != nil {
		t.Fatalf("SaveVolumeScope: %v", err)
	}
	return saved
}

func (f volumeFixture) mustLoadScope(t *testing.T) *repository.VolumeScope {
	t.Helper()
	got, err := f.repo.LoadVolumeScope(context.Background(), f.configA)
	if err != nil {
		t.Fatalf("LoadVolumeScope: %v", err)
	}
	return got
}

func (f volumeFixture) gameActions(t *testing.T, names ...string) []int64 {
	t.Helper()
	var gameID int64
	mustScan(t, f.pool, `SELECT game_id FROM game_configs WHERE config_id = $1`, []any{&gameID}, f.configA)
	ids := make([]int64, len(names))
	for i, n := range names {
		ids[i] = createAction(t, f.pool, manman.ActionLevelGame, gameID, n, i)
	}
	return ids
}

// TestVolumeScope_ConcurrentSaveSecondConflicts: two saves from version N --
// the first wins, the second gets a conflict, the first's rows are kept.
func TestVolumeScope_ConcurrentSaveSecondConflicts(t *testing.T) {
	f := newVolumeHarness(t)
	ctx := context.Background()

	base := f.mustSaveScope(t, []*repository.VolumeScopeEntry{volumeDraft("saves", "named")}, repository.ScopeSaveMeta{SavedBy: "seed"})
	if base.Version != 1 {
		t.Fatalf("first save version = %d, want 1", base.Version)
	}

	draftA, draftB := cloneVolumeEntries(base.Volumes), cloneVolumeEntries(base.Volumes)
	draftA[0].Volume.ContainerPath = "/srv/alice"
	draftB[0].Volume.ContainerPath = "/srv/bob"

	won := f.mustSaveScope(t, draftA, repository.ScopeSaveMeta{ExpectedVersion: 1, SavedBy: "alice"})
	_, err := f.repo.SaveVolumeScope(ctx, f.configA, draftB, repository.ScopeSaveMeta{ExpectedVersion: 1, SavedBy: "bob"})
	var conflict *repository.ErrScopeConflict
	if !errors.As(err, &conflict) {
		t.Fatalf("stale save err = %v, want *ErrScopeConflict", err)
	}
	if conflict.Current != won.Version || conflict.SavedBy != "alice" || !strings.Contains(string(conflict.Snapshot), "/srv/alice") {
		t.Errorf("conflict = {Current:%d SavedBy:%q Snapshot:%s}, want alice's version %d", conflict.Current, conflict.SavedBy, conflict.Snapshot, won.Version)
	}

	got := f.mustLoadScope(t)
	if got.Version != won.Version || len(got.Volumes) != 1 || got.Volumes[0].Volume.ContainerPath != "/srv/alice" {
		t.Errorf("after conflict: version %d volumes %+v, want alice's save", got.Version, got.Volumes)
	}
}

// TestVolumeScope_BackupScheduleAndPreBackupOrderRoundTrip: the schedule and
// ordered pre-backup actions save with the volume, reorder in place, and an
// unchanged resave writes nothing.
func TestVolumeScope_BackupScheduleAndPreBackupOrderRoundTrip(t *testing.T) {
	f := newVolumeHarness(t)
	actions := f.gameActions(t, "save_world", "announce", "flush")

	entry := volumeDraft("saves", "named")
	entry.BackupConfig = &manman.BackupConfig{CadenceMinutes: 30, BackupPath: "worlds", Enabled: true}
	entry.PreBackupActionIDs = []int64{actions[2], actions[0], actions[1]}
	saved := f.mustSaveScope(t, []*repository.VolumeScopeEntry{entry}, repository.ScopeSaveMeta{SavedBy: "alice"})

	got := f.mustLoadScope(t)
	if len(got.Volumes) != 1 || got.Volumes[0].BackupConfig == nil {
		t.Fatalf("loaded volumes = %+v, want one with a schedule", got.Volumes)
	}
	e := got.Volumes[0]
	if c := e.BackupConfig; c.CadenceMinutes != 30 || c.BackupPath != "worlds" || !c.Enabled {
		t.Errorf("schedule = %+v, want 30m worlds enabled", c)
	}
	if !slices.Equal(e.PreBackupActionIDs, entry.PreBackupActionIDs) {
		t.Errorf("pre-backup order = %v, want %v", e.PreBackupActionIDs, entry.PreBackupActionIDs)
	}

	reorder := cloneVolumeEntries(got.Volumes)
	reorder[0].PreBackupActionIDs = []int64{actions[1], actions[2], actions[0]}
	reordered := f.mustSaveScope(t, reorder, repository.ScopeSaveMeta{ExpectedVersion: saved.Version, SavedBy: "alice"})
	if reordered.Version != saved.Version+1 {
		t.Errorf("reorder version = %d, want %d", reordered.Version, saved.Version+1)
	}
	got = f.mustLoadScope(t)
	if !slices.Equal(got.Volumes[0].PreBackupActionIDs, reorder[0].PreBackupActionIDs) {
		t.Errorf("pre-backup order after reorder = %v, want %v", got.Volumes[0].PreBackupActionIDs, reorder[0].PreBackupActionIDs)
	}
	if got.Volumes[0].BackupConfig.BackupConfigID != e.BackupConfig.BackupConfigID {
		t.Errorf("reorder replaced the schedule row (%d -> %d)", e.BackupConfig.BackupConfigID, got.Volumes[0].BackupConfig.BackupConfigID)
	}

	again := f.mustSaveScope(t, cloneVolumeEntries(got.Volumes), repository.ScopeSaveMeta{ExpectedVersion: reordered.Version, SavedBy: "bob"})
	if again.Version != reordered.Version {
		t.Errorf("no-op save version = %d, want unchanged %d", again.Version, reordered.Version)
	}
	if n := countRows(t, f.pool, `SELECT COUNT(*) FROM game_config_volume_scope_versions WHERE game_config_id = $1`, f.configA); n != int(reordered.Version) {
		t.Errorf("version rows = %d, want %d", n, reordered.Version)
	}
}

// TestVolumeScope_UpdateKeepsVolumeType: an update that leaves the type
// empty keeps the stored type (bind or named).
func TestVolumeScope_UpdateKeepsVolumeType(t *testing.T) {
	f := newVolumeHarness(t)

	saved := f.mustSaveScope(t, []*repository.VolumeScopeEntry{volumeDraft("saves", "named")}, repository.ScopeSaveMeta{SavedBy: "alice"})
	edit := cloneVolumeEntries(saved.Volumes)
	edit[0].Volume.VolumeType = ""
	edit[0].Volume.ReadOnly = true
	f.mustSaveScope(t, edit, repository.ScopeSaveMeta{ExpectedVersion: saved.Version, SavedBy: "alice"})

	got := f.mustLoadScope(t).Volumes[0].Volume
	if got.VolumeType != "named" || !got.ReadOnly {
		t.Errorf("volume = type %q read_only %v, want named/true", got.VolumeType, got.ReadOnly)
	}
}

// TestVolumeScope_InvalidSavesWriteNothing: duplicate names and unknown
// pre-backup actions are rejected with the version unchanged.
func TestVolumeScope_InvalidSavesWriteNothing(t *testing.T) {
	f := newVolumeHarness(t)
	ctx := context.Background()

	saved := f.mustSaveScope(t, []*repository.VolumeScopeEntry{volumeDraft("saves", "bind")}, repository.ScopeSaveMeta{SavedBy: "alice"})

	unknown := cloneVolumeEntries(saved.Volumes)
	unknown[0].BackupConfig = &manman.BackupConfig{CadenceMinutes: 60, BackupPath: ".", Enabled: true}
	unknown[0].PreBackupActionIDs = []int64{999999}

	cases := map[string][]*repository.VolumeScopeEntry{
		"duplicate name":            {volumeDraft("dup", "bind"), volumeDraft("dup", "bind")},
		"unknown pre-backup action": unknown,
	}
	for name, entries := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := f.repo.SaveVolumeScope(ctx, f.configA, entries, repository.ScopeSaveMeta{ExpectedVersion: saved.Version, SavedBy: "bob"})
			if !errors.Is(err, repository.ErrScopeInvalid) {
				t.Fatalf("err = %v, want ErrScopeInvalid", err)
			}
			got := f.mustLoadScope(t)
			if got.Version != saved.Version || len(got.Volumes) != 1 || got.Volumes[0].BackupConfig != nil {
				t.Errorf("after rejected save: version %d volumes %+v, want unchanged", got.Version, got.Volumes)
			}
		})
	}
}
