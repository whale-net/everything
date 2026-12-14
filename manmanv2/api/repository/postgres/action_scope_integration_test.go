//go:build integration

// Real-Postgres coverage for the actions editor's scope save and the
// session's effective action list (SAVE_SAFETY.md test plan #1, #9):
// concurrent saves, config-level override/hide/reorder round trip, the
// pre-backup guard, and GetSessionActions honouring the config's list.
package postgres

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/whale-net/everything/manmanv2/api/repository"
	manman "github.com/whale-net/everything/manmanv2/models"
)

func gameScopeKey(f scopeFixture) repository.ActionScopeKey {
	return repository.ActionScopeKey{DefinitionLevel: manman.ActionLevelGame, EntityID: f.gameID}
}

func configScopeKey(f scopeFixture) repository.ActionScopeKey {
	return repository.ActionScopeKey{DefinitionLevel: manman.ActionLevelGameConfig, EntityID: f.configID}
}

func ownEntry(level string, entityID int64, name string, order int) *repository.ActionScopeEntry {
	return &repository.ActionScopeEntry{Action: scopeAction(level, entityID, name, order)}
}

func mustSaveActions(t *testing.T, repo *ActionRepository, key repository.ActionScopeKey, entries []*repository.ActionScopeEntry, meta repository.ScopeSaveMeta) *repository.ActionScope {
	t.Helper()
	saved, err := repo.SaveActionScope(context.Background(), key, entries, meta)
	if err != nil {
		t.Fatalf("SaveActionScope(%s): %v", key.DefinitionLevel, err)
	}
	return saved
}

func mustLoadActions(t *testing.T, repo *ActionRepository, key repository.ActionScopeKey) *repository.ActionScope {
	t.Helper()
	got, err := repo.LoadActionScope(context.Background(), key)
	if err != nil {
		t.Fatalf("LoadActionScope(%s): %v", key.DefinitionLevel, err)
	}
	return got
}

// cloneActionEntries copies a loaded list so two drafts can diverge.
func cloneActionEntries(in []*repository.ActionScopeEntry) []*repository.ActionScopeEntry {
	out := make([]*repository.ActionScopeEntry, len(in))
	for i, e := range in {
		a := *e.Action
		out[i] = &repository.ActionScopeEntry{Action: &a, Fields: e.Fields, Options: e.Options, Inherited: e.Inherited, Hidden: e.Hidden}
	}
	return out
}

type actionRow struct {
	Name      string
	Inherited bool
	Hidden    bool
}

func actionRows(entries []*repository.ActionScopeEntry) []actionRow {
	out := make([]actionRow, len(entries))
	for i, e := range entries {
		out[i] = actionRow{e.Action.Name, e.Inherited, e.Hidden}
	}
	return out
}

// seedGameActionList saves save(0), restart(1), kick(2) as the game's list.
func seedGameActionList(t *testing.T, f scopeFixture, repo *ActionRepository) map[string]int64 {
	t.Helper()
	saved := mustSaveActions(t, repo, gameScopeKey(f), []*repository.ActionScopeEntry{
		ownEntry(manman.ActionLevelGame, f.gameID, "save", 0),
		ownEntry(manman.ActionLevelGame, f.gameID, "restart", 1),
		ownEntry(manman.ActionLevelGame, f.gameID, "kick", 2),
	}, repository.ScopeSaveMeta{SavedBy: "seed"})
	ids := map[string]int64{}
	for _, e := range saved.Actions {
		ids[e.Action.Name] = e.Action.ActionID
	}
	return ids
}

// TestActionScope_ConcurrentSaveSecondConflicts: two saves from version N --
// the first wins, the second gets a conflict, the first's rows are kept.
func TestActionScope_ConcurrentSaveSecondConflicts(t *testing.T) {
	f := newScopeFixture(t)
	repo := NewActionRepository(f.pool)
	seedGameActionList(t, f, repo)
	base := mustLoadActions(t, repo, gameScopeKey(f))

	draftA, draftB := cloneActionEntries(base.Actions), cloneActionEntries(base.Actions)
	draftA[0].Action.Label = "Save (alice)"
	draftB[0].Action.Label = "Save (bob)"

	won := mustSaveActions(t, repo, gameScopeKey(f), draftA, repository.ScopeSaveMeta{ExpectedVersion: base.Version, SavedBy: "alice"})
	_, err := repo.SaveActionScope(context.Background(), gameScopeKey(f), draftB, repository.ScopeSaveMeta{ExpectedVersion: base.Version, SavedBy: "bob"})
	var conflict *repository.ErrScopeConflict
	if !errors.As(err, &conflict) {
		t.Fatalf("stale save err = %v, want *ErrScopeConflict", err)
	}
	if conflict.Current != won.Version || conflict.SavedBy != "alice" {
		t.Errorf("conflict = {Current:%d SavedBy:%q}, want {%d alice}", conflict.Current, conflict.SavedBy, won.Version)
	}
	got := mustLoadActions(t, repo, gameScopeKey(f))
	if got.Version != won.Version || got.Actions[0].Action.Label != "Save (alice)" {
		t.Errorf("after conflict: version %d first label %q, want alice's save", got.Version, got.Actions[0].Action.Label)
	}
}

// TestActionScope_ConfigOverlayRoundTrip: reorder, hide and override at
// config level, save and load -> same order and flags; resaving the loaded
// list is a no-op; the game's own list is untouched.
func TestActionScope_ConfigOverlayRoundTrip(t *testing.T) {
	f := newScopeFixture(t)
	repo := NewActionRepository(f.pool)
	ids := seedGameActionList(t, f, repo)
	gameBefore := mustLoadActions(t, repo, gameScopeKey(f))

	inherited := mustLoadActions(t, repo, configScopeKey(f))
	if inherited.Version != 0 || len(inherited.Actions) != 3 {
		t.Fatalf("fresh config list = version %d, %d actions; want 0, 3", inherited.Version, len(inherited.Actions))
	}
	byName := map[string]*repository.ActionScopeEntry{}
	for _, e := range cloneActionEntries(inherited.Actions) {
		byName[e.Action.Name] = e
	}
	byName["save"].Action.DisplayOrder = 5
	byName["kick"].Hidden = true
	override := ownEntry(manman.ActionLevelGameConfig, f.configID, "restart", 1)
	override.Action.CommandTemplate = "config restart"
	added := ownEntry(manman.ActionLevelGameConfig, f.configID, "announce", 3)

	saved := mustSaveActions(t, repo, configScopeKey(f),
		[]*repository.ActionScopeEntry{byName["save"], override, byName["kick"], added},
		repository.ScopeSaveMeta{SavedBy: "alice"})
	if saved.Version != 1 {
		t.Fatalf("config save version = %d, want 1", saved.Version)
	}

	got := mustLoadActions(t, repo, configScopeKey(f))
	want := []actionRow{{"restart", false, false}, {"kick", true, true}, {"announce", false, false}, {"save", true, false}}
	if rows := actionRows(got.Actions); !slices.Equal(rows, want) {
		t.Fatalf("config list = %+v, want %+v", rows, want)
	}
	if got.Actions[0].Action.ActionID == ids["restart"] || got.Actions[0].Action.CommandTemplate != "config restart" {
		t.Errorf("restart entry = %+v, want the config override", got.Actions[0].Action)
	}
	if got.Actions[3].Action.DisplayOrder != 5 {
		t.Errorf("inherited save order = %d, want 5", got.Actions[3].Action.DisplayOrder)
	}

	again := mustSaveActions(t, repo, configScopeKey(f), cloneActionEntries(got.Actions), repository.ScopeSaveMeta{ExpectedVersion: got.Version, SavedBy: "bob"})
	if again.Version != got.Version {
		t.Errorf("no-op save version = %d, want unchanged %d", again.Version, got.Version)
	}

	gameAfter := mustLoadActions(t, repo, gameScopeKey(f))
	if gameAfter.Version != gameBefore.Version || !slices.Equal(actionRows(gameAfter.Actions), actionRows(gameBefore.Actions)) {
		t.Errorf("config save changed the game list: %+v -> %+v", actionRows(gameBefore.Actions), actionRows(gameAfter.Actions))
	}
	if gameAfter.Actions[0].Action.DisplayOrder != 0 {
		t.Errorf("game save order = %d, want 0 (overlay is config-only)", gameAfter.Actions[0].Action.DisplayOrder)
	}
}

// TestActionScope_SessionUsesEffectiveList: a session lists the config's
// override in place of the game action, omits hidden ones, uses the saved
// order, and lists deployment actions after.
func TestActionScope_SessionUsesEffectiveList(t *testing.T) {
	f := newScopeFixture(t)
	repo := NewActionRepository(f.pool)
	seedGameActionList(t, f, repo)
	sgcID, sessionID := f.seedSession(t)

	cfg := mustLoadActions(t, repo, configScopeKey(f))
	entries := cloneActionEntries(cfg.Actions)
	var desired []*repository.ActionScopeEntry
	for _, e := range entries {
		switch e.Action.Name {
		case "save":
			e.Action.DisplayOrder = 9
			desired = append(desired, e)
		case "kick":
			e.Hidden = true
			desired = append(desired, e)
		}
	}
	override := ownEntry(manman.ActionLevelGameConfig, f.configID, "restart", 1)
	desired = append(desired, override)
	saved := mustSaveActions(t, repo, configScopeKey(f), desired, repository.ScopeSaveMeta{SavedBy: "alice"})
	var overrideID int64
	for _, e := range saved.Actions {
		if e.Action.Name == "restart" {
			overrideID = e.Action.ActionID
		}
	}
	createAction(t, f.pool, manman.ActionLevelServerGameConfig, sgcID, "deploy_only", 0)

	got, err := repo.GetSessionActions(context.Background(), sessionID)
	if err != nil {
		t.Fatalf("GetSessionActions: %v", err)
	}
	var names []string
	for _, a := range got {
		names = append(names, a.Name)
	}
	if want := []string{"restart", "save", "deploy_only"}; !slices.Equal(names, want) {
		t.Fatalf("session actions = %v, want %v", names, want)
	}
	if got[0].ActionID != overrideID {
		t.Errorf("session restart id = %d, want config override %d", got[0].ActionID, overrideID)
	}
}

// TestActionScope_PreBackupActionCannotBeHiddenOrDeleted: hiding (config) or
// deleting (game) an action a volume runs before backups is rejected with
// the volume named, and nothing is written.
func TestActionScope_PreBackupActionCannotBeHiddenOrDeleted(t *testing.T) {
	f := newScopeFixture(t)
	ctx := context.Background()
	repo := NewActionRepository(f.pool)
	ids := seedGameActionList(t, f, repo)

	vol := &repository.VolumeScopeEntry{
		Volume:             &manman.GameConfigVolume{Name: "worlds", ContainerPath: "/data/worlds", VolumeType: "named"},
		BackupConfig:       &manman.BackupConfig{CadenceMinutes: 60, BackupPath: ".", Enabled: true},
		PreBackupActionIDs: []int64{ids["kick"]},
	}
	if _, err := NewGameConfigVolumeRepository(f.pool).SaveVolumeScope(ctx, f.configID, []*repository.VolumeScopeEntry{vol}, repository.ScopeSaveMeta{SavedBy: "alice"}); err != nil {
		t.Fatalf("SaveVolumeScope: %v", err)
	}

	assertInUse := func(t *testing.T, err error) {
		t.Helper()
		var inUse *repository.ErrActionInUse
		if !errors.As(err, &inUse) || !errors.Is(err, repository.ErrScopeInvalid) {
			t.Fatalf("err = %v, want *ErrActionInUse", err)
		}
		if inUse.ActionName != "kick" || !slices.Equal(inUse.Volumes, []string{"worlds"}) {
			t.Errorf("in-use = %+v, want kick used by [worlds]", inUse)
		}
	}

	t.Run("hide at config level", func(t *testing.T) {
		cfg := mustLoadActions(t, repo, configScopeKey(f))
		draft := cloneActionEntries(cfg.Actions)
		for _, e := range draft {
			if e.Action.Name == "kick" {
				e.Hidden = true
			}
		}
		_, err := repo.SaveActionScope(ctx, configScopeKey(f), draft, repository.ScopeSaveMeta{ExpectedVersion: cfg.Version, SavedBy: "bob"})
		assertInUse(t, err)
		if after := mustLoadActions(t, repo, configScopeKey(f)); after.Version != cfg.Version || after.Actions[2].Hidden {
			t.Errorf("after rejected hide: version %d rows %+v", after.Version, actionRows(after.Actions))
		}
	})

	t.Run("delete at game level", func(t *testing.T) {
		game := mustLoadActions(t, repo, gameScopeKey(f))
		var draft []*repository.ActionScopeEntry
		for _, e := range cloneActionEntries(game.Actions) {
			if e.Action.Name != "kick" {
				draft = append(draft, e)
			}
		}
		_, err := repo.SaveActionScope(ctx, gameScopeKey(f), draft, repository.ScopeSaveMeta{ExpectedVersion: game.Version, SavedBy: "bob"})
		assertInUse(t, err)
		if after := mustLoadActions(t, repo, gameScopeKey(f)); after.Version != game.Version || len(after.Actions) != 3 {
			t.Errorf("after rejected delete: version %d, %d actions", after.Version, len(after.Actions))
		}
	})
}
