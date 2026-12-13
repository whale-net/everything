//go:build integration

// Real-Postgres coverage for the patch editor's scope save
// (SAVE_SAFETY.md test plan #1, #4, #5): concurrent saves from one version,
// byte-exact round trip, no-op saves, target validation and rollback.
package postgres

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/whale-net/everything/manmanv2/api/repository"
	manman "github.com/whale-net/everything/manmanv2/models"
)

func (f patchFixture) scopeKey() repository.PatchScopeKey {
	return repository.PatchScopeKey{StrategyID: f.strategyA, PatchLevel: "game_config", EntityID: f.gameConfigID}
}

func (f patchFixture) versionRows(t *testing.T, key repository.PatchScopeKey) int {
	t.Helper()
	return countRows(t, f.pool, `
		SELECT COUNT(*) FROM configuration_patch_scope_versions
		WHERE strategy_id = $1 AND patch_level = $2 AND entity_id = $3`,
		key.StrategyID, key.PatchLevel, key.EntityID)
}

func draftPatch(content string, order int) *manman.ConfigurationPatch {
	return &manman.ConfigurationPatch{PatchContent: strPtr(content), PatchFormat: "json_merge_patch", PatchOrder: order}
}

// clonePatches copies a loaded list so two drafts can diverge.
func clonePatches(in []*manman.ConfigurationPatch) []*manman.ConfigurationPatch {
	out := make([]*manman.ConfigurationPatch, len(in))
	for i, p := range in {
		c := *p
		out[i] = &c
	}
	return out
}

func (f patchFixture) mustSave(t *testing.T, patches []*manman.ConfigurationPatch, meta repository.ScopeSaveMeta) *repository.PatchScope {
	t.Helper()
	saved, err := f.repo.SavePatchScope(context.Background(), f.scopeKey(), patches, meta)
	if err != nil {
		t.Fatalf("SavePatchScope: %v", err)
	}
	return saved
}

func (f patchFixture) mustLoad(t *testing.T) *repository.PatchScope {
	t.Helper()
	got, err := f.repo.LoadPatchScope(context.Background(), f.scopeKey())
	if err != nil {
		t.Fatalf("LoadPatchScope: %v", err)
	}
	return got
}

// TestPatchScope_ConcurrentSaveSecondConflicts: two saves from version N --
// the first wins, the second gets a conflict carrying the first's content,
// and the first's rows are unchanged.
func TestPatchScope_ConcurrentSaveSecondConflicts(t *testing.T) {
	f := newPatchHarness(t)
	ctx := context.Background()

	if v := f.mustLoad(t).Version; v != 0 {
		t.Fatalf("new scope version = %d, want 0", v)
	}
	base := f.mustSave(t, []*manman.ConfigurationPatch{draftPatch("base", 0)}, repository.ScopeSaveMeta{ExpectedVersion: 0, SavedBy: "seed"})
	if base.Version != 1 {
		t.Fatalf("first save version = %d, want 1", base.Version)
	}

	draftA, draftB := clonePatches(base.Patches), clonePatches(base.Patches)
	draftA[0].PatchContent = strPtr("from-alice")
	draftB[0].PatchContent = strPtr("from-bob")

	won := f.mustSave(t, draftA, repository.ScopeSaveMeta{ExpectedVersion: 1, SavedBy: "alice"})
	if won.Version != 2 {
		t.Fatalf("winning save version = %d, want 2", won.Version)
	}

	_, err := f.repo.SavePatchScope(ctx, f.scopeKey(), draftB, repository.ScopeSaveMeta{ExpectedVersion: 1, SavedBy: "bob"})
	var conflict *repository.ErrScopeConflict
	if !errors.As(err, &conflict) || !errors.Is(err, repository.ErrScopeConflictSentinel) {
		t.Fatalf("stale save err = %v, want *ErrScopeConflict", err)
	}
	if conflict.Current != 2 || conflict.SavedBy != "alice" || conflict.SavedAt.IsZero() {
		t.Errorf("conflict = {Current:%d SavedBy:%q SavedAt:%v}, want version 2 by alice", conflict.Current, conflict.SavedBy, conflict.SavedAt)
	}
	if !strings.Contains(string(conflict.Snapshot), "from-alice") || strings.Contains(string(conflict.Snapshot), "from-bob") {
		t.Errorf("conflict snapshot = %s, want the winning content", conflict.Snapshot)
	}

	got := f.mustLoad(t)
	if got.Version != 2 || len(got.Patches) != 1 || *got.Patches[0].PatchContent != "from-alice" {
		t.Errorf("after conflict: version %d contents %v, want version 2 [from-alice]", got.Version, patchContents(got.Patches))
	}
	if got.Patches[0].PatchID != base.Patches[0].PatchID {
		t.Errorf("patch id changed from %d to %d", base.Patches[0].PatchID, got.Patches[0].PatchID)
	}
	if n := f.versionRows(t, f.scopeKey()); n != 2 {
		t.Errorf("version rows = %d, want 2", n)
	}
}

// TestPatchScope_PerRowEditIsConcurrentWrite: a per-row Create (MCP or
// legacy path) bumps the scope version, so an editor holding the older
// version gets a conflict instead of overwriting it.
func TestPatchScope_PerRowEditIsConcurrentWrite(t *testing.T) {
	f := newPatchHarness(t)
	ctx := context.Background()

	base := f.mustSave(t, []*manman.ConfigurationPatch{draftPatch("editor", 0)}, repository.ScopeSaveMeta{SavedBy: "alice"})
	f.seed(t, f.strategyA, "game_config", f.gameConfigID, "per-row", 1)

	_, err := f.repo.SavePatchScope(ctx, f.scopeKey(), clonePatches(base.Patches), repository.ScopeSaveMeta{ExpectedVersion: base.Version, SavedBy: "alice"})
	var conflict *repository.ErrScopeConflict
	if !errors.As(err, &conflict) {
		t.Fatalf("save after per-row edit err = %v, want *ErrScopeConflict", err)
	}
	if conflict.Current != base.Version+1 || conflict.SavedBy != defaultSavedBy {
		t.Errorf("conflict = {Current:%d SavedBy:%q}, want {%d %q}", conflict.Current, conflict.SavedBy, base.Version+1, defaultSavedBy)
	}
	if got := patchContents(f.mustLoad(t).Patches); len(got) != 2 {
		t.Errorf("patches after conflict = %v, want the editor and per-row patches", got)
	}
}

// TestPatchScope_RoundTripFidelity: save then load keeps order, disabled
// flags, labels, whitespace in patch_content, path_override and volume_id.
func TestPatchScope_RoundTripFidelity(t *testing.T) {
	f := newPatchHarness(t)
	ctx := context.Background()

	volume, err := NewGameConfigVolumeRepository(f.pool).Create(ctx, &manman.GameConfigVolume{
		ConfigID: f.gameConfigID, Name: "cfg", ContainerPath: "/data/cfg", VolumeType: "named",
	})
	if err != nil {
		t.Fatalf("seed volume: %v", err)
	}

	later := &manman.ConfigurationPatch{
		PatchContent: strPtr("  {\"a\": 1}\n\n"), PatchFormat: "json_merge_patch", PatchOrder: 2,
		Label: strPtr("first label"), Disabled: true,
		VolumeID: &volume.VolumeID, PathOverride: strPtr("conf/server.json"),
	}
	earlier := &manman.ConfigurationPatch{
		PatchContent: strPtr("\t{\"b\": 2}  "), PatchFormat: "json_merge_patch", PatchOrder: 1,
		VolumeID: &volume.VolumeID, PathOverride: strPtr("conf/server.json"),
	}
	saved := f.mustSave(t, []*manman.ConfigurationPatch{later, earlier}, repository.ScopeSaveMeta{SavedBy: "alice"})

	got := f.mustLoad(t)
	if got.Version != saved.Version {
		t.Errorf("load version %d != save version %d", got.Version, saved.Version)
	}
	if want := []string{"\t{\"b\": 2}  ", "  {\"a\": 1}\n\n"}; !equalStrings(patchContents(got.Patches), want) {
		t.Fatalf("contents = %q, want %q (patch_order, byte for byte)", patchContents(got.Patches), want)
	}
	first, second := got.Patches[0], got.Patches[1]
	if first.Label != nil || first.Disabled {
		t.Errorf("patch 1 label=%v disabled=%v, want nil/false", first.Label, first.Disabled)
	}
	if second.Label == nil || *second.Label != "first label" || !second.Disabled {
		t.Errorf("patch 2 label=%v disabled=%v, want \"first label\"/true", second.Label, second.Disabled)
	}
	for _, p := range got.Patches {
		if p.VolumeID == nil || *p.VolumeID != volume.VolumeID {
			t.Errorf("patch %d volume_id = %v, want %d", p.PatchID, p.VolumeID, volume.VolumeID)
		}
		if p.PathOverride == nil || *p.PathOverride != "conf/server.json" {
			t.Errorf("patch %d path_override = %v, want conf/server.json", p.PatchID, p.PathOverride)
		}
		if p.PatchOrder < 1 || p.PatchFormat != "json_merge_patch" {
			t.Errorf("patch %d order=%d format=%q", p.PatchID, p.PatchOrder, p.PatchFormat)
		}
	}
}

// TestPatchScope_NoOpSaveWritesNothing: saving an unchanged draft returns the
// same version and touches no rows.
func TestPatchScope_NoOpSaveWritesNothing(t *testing.T) {
	f := newPatchHarness(t)

	saved := f.mustSave(t, []*manman.ConfigurationPatch{draftPatch(" keep ", 0), draftPatch("two", 1)}, repository.ScopeSaveMeta{SavedBy: "alice"})
	before := f.mustLoad(t)

	// An editor resubmits ids and content only, without timestamps.
	resubmit := make([]*manman.ConfigurationPatch, len(before.Patches))
	for i, p := range before.Patches {
		resubmit[i] = &manman.ConfigurationPatch{
			PatchID: p.PatchID, PatchContent: p.PatchContent, PatchFormat: p.PatchFormat, PatchOrder: p.PatchOrder,
		}
	}
	again := f.mustSave(t, resubmit, repository.ScopeSaveMeta{ExpectedVersion: saved.Version, SavedBy: "bob"})
	if again.Version != saved.Version {
		t.Errorf("no-op save version = %d, want unchanged %d", again.Version, saved.Version)
	}
	if n := f.versionRows(t, f.scopeKey()); n != 1 {
		t.Errorf("version rows = %d, want 1", n)
	}
	after := f.mustLoad(t)
	for i := range before.Patches {
		if !after.Patches[i].UpdatedAt.Equal(before.Patches[i].UpdatedAt) {
			t.Errorf("patch %d updated_at moved on a no-op save", before.Patches[i].PatchID)
		}
	}
}

// TestPatchScope_ConflictingTargetsRejected: patches of one file at one
// level that set different targets are rejected and nothing is written.
func TestPatchScope_ConflictingTargetsRejected(t *testing.T) {
	f := newPatchHarness(t)
	ctx := context.Background()

	volume, err := NewGameConfigVolumeRepository(f.pool).Create(ctx, &manman.GameConfigVolume{
		ConfigID: f.gameConfigID, Name: "cfg", ContainerPath: "/data/cfg", VolumeType: "bind",
	})
	if err != nil {
		t.Fatalf("seed volume: %v", err)
	}
	a, b := draftPatch("a", 0), draftPatch("b", 1)
	a.VolumeID = &volume.VolumeID
	b.PathOverride = strPtr("other.json")

	_, err = f.repo.SavePatchScope(ctx, f.scopeKey(), []*manman.ConfigurationPatch{a, b}, repository.ScopeSaveMeta{SavedBy: "alice"})
	if !errors.Is(err, repository.ErrScopeInvalid) {
		t.Fatalf("err = %v, want ErrScopeInvalid", err)
	}
	got := f.mustLoad(t)
	if got.Version != 0 || len(got.Patches) != 0 {
		t.Errorf("after rejected save: version %d, %d patches; want 0, 0", got.Version, len(got.Patches))
	}
}

// TestPatchScope_FailedSaveRollsBack: a write error mid-save (after the
// delete of an omitted patch) rolls the whole save back.
func TestPatchScope_FailedSaveRollsBack(t *testing.T) {
	f := newPatchHarness(t)
	ctx := context.Background()

	saved := f.mustSave(t, []*manman.ConfigurationPatch{draftPatch("survivor", 0)}, repository.ScopeSaveMeta{SavedBy: "alice"})

	bad := draftPatch("bad target", 0)
	missing := int64(999999)
	bad.VolumeID = &missing // FK violation on insert
	_, err := f.repo.SavePatchScope(ctx, f.scopeKey(), []*manman.ConfigurationPatch{bad}, repository.ScopeSaveMeta{ExpectedVersion: saved.Version, SavedBy: "bob"})
	if err == nil {
		t.Fatal("save with a missing volume succeeded, want an error")
	}
	if errors.Is(err, repository.ErrScopeConflictSentinel) {
		t.Fatalf("err = %v, want a write error, not a conflict", err)
	}

	got := f.mustLoad(t)
	if got.Version != saved.Version {
		t.Errorf("version = %d, want unchanged %d", got.Version, saved.Version)
	}
	if !equalStrings(patchContents(got.Patches), []string{"survivor"}) || got.Patches[0].PatchID != saved.Patches[0].PatchID {
		t.Errorf("patches = %v, want the original survivor", patchContents(got.Patches))
	}
	if at := deletedAtOf(t, f.pool, "configuration_patches", "patch_id", saved.Patches[0].PatchID); at != nil {
		t.Errorf("omitted patch left soft-deleted at %v after rollback", at)
	}
}

// TestPatchScope_ForeignIDRejected: a patch id from another scope cannot be
// saved into this one.
func TestPatchScope_ForeignIDRejected(t *testing.T) {
	f := newPatchHarness(t)
	ctx := context.Background()

	other := f.seed(t, f.strategyA, "game_config", f.otherConfigID, "other config", 0)
	_, err := f.repo.SavePatchScope(ctx, f.scopeKey(), []*manman.ConfigurationPatch{{
		PatchID: other.PatchID, PatchContent: strPtr("stolen"), PatchFormat: "json_merge_patch",
	}}, repository.ScopeSaveMeta{SavedBy: "alice"})
	if !errors.Is(err, repository.ErrScopeInvalid) {
		t.Fatalf("err = %v, want ErrScopeInvalid", err)
	}
	got, err := f.repo.Get(ctx, other.PatchID)
	if err != nil || *got.PatchContent != "other config" {
		t.Errorf("other scope's patch changed: %v %v", got, err)
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
