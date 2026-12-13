package postgres

import (
	"errors"
	"slices"
	"testing"

	"github.com/whale-net/everything/manmanv2/api/repository"
	manman "github.com/whale-net/everything/manmanv2/models"
)

type diffRow struct {
	ID    int64
	Value string
}

func diffRowID(r diffRow) int64         { return r.ID }
func diffRowEqual(a, b diffRow) bool    { return a.Value == b.Value }
func diffRowIDs(rows []diffRow) []int64 { return slicesMap(rows, diffRowID) }

func slicesMap[T, U any](in []T, f func(T) U) []U {
	out := make([]U, 0, len(in))
	for _, v := range in {
		out = append(out, f(v))
	}
	return out
}

func TestDiffScope(t *testing.T) {
	current := []diffRow{{1, "a"}, {2, "b"}, {3, "c"}}

	tests := []struct {
		name        string
		current     []diffRow
		desired     []diffRow
		wantInserts []int64
		wantUpdates []int64
		wantDeletes []int64
		wantInvalid bool
	}{
		{name: "both empty", wantInserts: []int64{}, wantUpdates: []int64{}, wantDeletes: []int64{}},
		{
			name: "unchanged list is empty", current: current,
			desired:     []diffRow{{1, "a"}, {2, "b"}, {3, "c"}},
			wantInserts: []int64{}, wantUpdates: []int64{}, wantDeletes: []int64{},
		},
		{
			name: "reordered but equal rows is empty", current: current,
			desired:     []diffRow{{3, "c"}, {1, "a"}, {2, "b"}},
			wantInserts: []int64{}, wantUpdates: []int64{}, wantDeletes: []int64{},
		},
		{
			name: "zero id inserts", current: current,
			desired:     []diffRow{{1, "a"}, {2, "b"}, {3, "c"}, {0, "d"}, {0, "e"}},
			wantInserts: []int64{0, 0}, wantUpdates: []int64{}, wantDeletes: []int64{},
		},
		{
			name: "changed row updates", current: current,
			desired:     []diffRow{{1, "a"}, {2, "B"}, {3, "c"}},
			wantInserts: []int64{}, wantUpdates: []int64{2}, wantDeletes: []int64{},
		},
		{
			name: "omitted rows delete", current: current,
			desired:     []diffRow{{2, "b"}},
			wantInserts: []int64{}, wantUpdates: []int64{}, wantDeletes: []int64{1, 3},
		},
		{
			name: "mixed", current: current,
			desired:     []diffRow{{3, "x"}, {0, "new"}},
			wantInserts: []int64{0}, wantUpdates: []int64{3}, wantDeletes: []int64{1, 2},
		},
		{name: "repeated id is invalid", current: current, desired: []diffRow{{1, "a"}, {1, "a"}}, wantInvalid: true},
		{name: "foreign id is invalid", current: current, desired: []diffRow{{99, "z"}}, wantInvalid: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d, err := diffScope(tc.current, tc.desired, diffRowID, diffRowEqual)
			if tc.wantInvalid {
				if !errors.Is(err, repository.ErrScopeInvalid) {
					t.Fatalf("err = %v, want ErrScopeInvalid", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("diffScope: %v", err)
			}
			if got := diffRowIDs(d.Inserts); !slices.Equal(got, tc.wantInserts) {
				t.Errorf("inserts = %v, want %v", got, tc.wantInserts)
			}
			if got := diffRowIDs(d.Updates); !slices.Equal(got, tc.wantUpdates) {
				t.Errorf("updates = %v, want %v", got, tc.wantUpdates)
			}
			if got := diffRowIDs(d.Deletes); !slices.Equal(got, tc.wantDeletes) {
				t.Errorf("deletes = %v, want %v", got, tc.wantDeletes)
			}
			wantEmpty := len(tc.wantInserts)+len(tc.wantUpdates)+len(tc.wantDeletes) == 0
			if d.Empty() != wantEmpty {
				t.Errorf("Empty() = %v, want %v", d.Empty(), wantEmpty)
			}
		})
	}
}

func TestScopeVersionTableSQL(t *testing.T) {
	if got, want := patchScopeVersions.whereKey(), "strategy_id = $1 AND patch_level = $2 AND entity_id = $3"; got != want {
		t.Errorf("whereKey = %q, want %q", got, want)
	}
	if got, want := volumeScopeVersions.whereKey(), "game_config_id = $1"; got != want {
		t.Errorf("whereKey = %q, want %q", got, want)
	}
	a := patchScopeVersions.lockKey([]any{int64(1), "game_config", int64(2)})
	b := patchScopeVersions.lockKey([]any{int64(1), "game_config", int64(3)})
	c := actionScopeVersions.lockKey([]any{"game_config", int64(2)})
	if a == b || a == c {
		t.Errorf("lock keys collide: %q %q %q", a, b, c)
	}
}

func TestMarshalSnapshotNilIsEmptyList(t *testing.T) {
	got, err := marshalSnapshot[*manman.ConfigurationPatch](nil)
	if err != nil {
		t.Fatalf("marshalSnapshot: %v", err)
	}
	if string(got) != "[]" {
		t.Errorf("snapshot = %s, want []", got)
	}
}

func i64(v int64) *int64  { return &v }
func sp(v string) *string { return &v }

func TestValidatePatchTargets(t *testing.T) {
	tests := []struct {
		name    string
		patches []*manman.ConfigurationPatch
		wantErr bool
	}{
		{name: "no targets", patches: []*manman.ConfigurationPatch{{}, {}}},
		{name: "one target", patches: []*manman.ConfigurationPatch{{VolumeID: i64(1), PathOverride: sp("a.json")}, {}}},
		{name: "same target twice", patches: []*manman.ConfigurationPatch{
			{VolumeID: i64(1), PathOverride: sp("a.json")}, {}, {VolumeID: i64(1), PathOverride: sp("a.json")},
		}},
		{name: "different volumes", wantErr: true, patches: []*manman.ConfigurationPatch{
			{VolumeID: i64(1)}, {VolumeID: i64(2)},
		}},
		{name: "different paths", wantErr: true, patches: []*manman.ConfigurationPatch{
			{PathOverride: sp("a.json")}, {PathOverride: sp("b.json")},
		}},
		{name: "volume only vs volume and path", wantErr: true, patches: []*manman.ConfigurationPatch{
			{VolumeID: i64(1)}, {VolumeID: i64(1), PathOverride: sp("a.json")},
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := validatePatchTargets(tc.patches)
			if tc.wantErr != (err != nil) {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
			if err != nil && !errors.Is(err, repository.ErrScopeInvalid) {
				t.Errorf("err = %v, want ErrScopeInvalid", err)
			}
		})
	}
}

func TestPatchEqual(t *testing.T) {
	base := func() *manman.ConfigurationPatch {
		return &manman.ConfigurationPatch{
			PatchID: 1, PatchContent: sp("  {\"a\":1}\n"), PatchFormat: "json_merge_patch",
			VolumeID: i64(4), PathOverride: sp("cfg.json"), PatchOrder: 2, Label: sp("L"),
		}
	}
	if !patchEqual(base(), base()) {
		t.Fatal("identical patches compare unequal")
	}
	tests := map[string]func(p *manman.ConfigurationPatch){
		"trailing whitespace": func(p *manman.ConfigurationPatch) { p.PatchContent = sp("  {\"a\":1}") },
		"leading whitespace":  func(p *manman.ConfigurationPatch) { p.PatchContent = sp("{\"a\":1}\n") },
		"nil content":         func(p *manman.ConfigurationPatch) { p.PatchContent = nil },
		"format":              func(p *manman.ConfigurationPatch) { p.PatchFormat = "yaml_merge" },
		"volume":              func(p *manman.ConfigurationPatch) { p.VolumeID = i64(5) },
		"volume cleared":      func(p *manman.ConfigurationPatch) { p.VolumeID = nil },
		"path override":       func(p *manman.ConfigurationPatch) { p.PathOverride = sp("other.json") },
		"order":               func(p *manman.ConfigurationPatch) { p.PatchOrder = 3 },
		"label":               func(p *manman.ConfigurationPatch) { p.Label = sp("M") },
		"label cleared":       func(p *manman.ConfigurationPatch) { p.Label = nil },
		"disabled":            func(p *manman.ConfigurationPatch) { p.Disabled = true },
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			p := base()
			mutate(p)
			if patchEqual(base(), p) {
				t.Errorf("patches differing in %s compare equal", name)
			}
		})
	}
}

func volEntry(id int64, name, volumeType string, schedule *manman.BackupConfig, actions ...int64) *repository.VolumeScopeEntry {
	return &repository.VolumeScopeEntry{
		Volume: &manman.GameConfigVolume{
			VolumeID: id, Name: name, ContainerPath: "/data/" + name, VolumeType: volumeType,
		},
		BackupConfig:       schedule,
		PreBackupActionIDs: actions,
	}
}

func TestKeepVolumeTypes(t *testing.T) {
	current := []*repository.VolumeScopeEntry{volEntry(1, "saves", "named", nil), volEntry(2, "mods", "bind", nil)}
	desired := []*repository.VolumeScopeEntry{
		volEntry(1, "saves", "", nil),
		volEntry(2, "mods", "named", nil),
		volEntry(0, "new", "", nil),
	}
	keepVolumeTypes(current, desired)
	got := []string{desired[0].Volume.VolumeType, desired[1].Volume.VolumeType, desired[2].Volume.VolumeType}
	if want := []string{"named", "named", ""}; !slices.Equal(got, want) {
		t.Errorf("volume types = %v, want %v", got, want)
	}
}

func TestVolumeEntryEqual(t *testing.T) {
	sched := func() *manman.BackupConfig {
		return &manman.BackupConfig{BackupConfigID: 9, CadenceMinutes: 60, BackupPath: "saves", Enabled: true}
	}
	base := func() *repository.VolumeScopeEntry { return volEntry(1, "saves", "bind", sched(), 10, 11) }
	if !volumeEntryEqual(base(), base()) {
		t.Fatal("identical entries compare unequal")
	}
	// A submitted schedule carries no id; it still matches the stored one.
	noID := base()
	noID.BackupConfig.BackupConfigID = 0
	if !volumeEntryEqual(base(), noID) {
		t.Error("schedule without id compares unequal to stored schedule")
	}
	tests := map[string]func(e *repository.VolumeScopeEntry){
		"name":                func(e *repository.VolumeScopeEntry) { e.Volume.Name = "renamed" },
		"type":                func(e *repository.VolumeScopeEntry) { e.Volume.VolumeType = "named" },
		"container path":      func(e *repository.VolumeScopeEntry) { e.Volume.ContainerPath = "/other" },
		"host subpath":        func(e *repository.VolumeScopeEntry) { e.Volume.HostSubpath = sp("x") },
		"read only":           func(e *repository.VolumeScopeEntry) { e.Volume.ReadOnly = true },
		"description":         func(e *repository.VolumeScopeEntry) { e.Volume.Description = sp("d") },
		"schedule removed":    func(e *repository.VolumeScopeEntry) { e.BackupConfig = nil },
		"cadence":             func(e *repository.VolumeScopeEntry) { e.BackupConfig.CadenceMinutes = 30 },
		"backup path":         func(e *repository.VolumeScopeEntry) { e.BackupConfig.BackupPath = "." },
		"enabled":             func(e *repository.VolumeScopeEntry) { e.BackupConfig.Enabled = false },
		"pre-backup order":    func(e *repository.VolumeScopeEntry) { e.PreBackupActionIDs = []int64{11, 10} },
		"pre-backup removed":  func(e *repository.VolumeScopeEntry) { e.PreBackupActionIDs = []int64{10} },
		"pre-backup appended": func(e *repository.VolumeScopeEntry) { e.PreBackupActionIDs = []int64{10, 11, 12} },
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			e := base()
			mutate(e)
			if volumeEntryEqual(base(), e) {
				t.Errorf("entries differing in %s compare equal", name)
			}
		})
	}
}

func TestHasDuplicate(t *testing.T) {
	if hasDuplicate([]int64{1, 2, 3}) || hasDuplicate(nil) {
		t.Error("hasDuplicate reported a duplicate in a unique list")
	}
	if !hasDuplicate([]int64{1, 2, 1}) {
		t.Error("hasDuplicate missed a duplicate")
	}
}

func act(id int64, level string, name string, order int) *manman.ActionDefinition {
	return &manman.ActionDefinition{ActionID: id, DefinitionLevel: level, Name: name, Label: name, DisplayOrder: order, Enabled: true}
}

func intPtr(v int) *int { return &v }

type listItem struct {
	ID        int64
	Inherited bool
	Hidden    bool
}

func listItems(entries []*repository.ActionScopeEntry) []listItem {
	out := make([]listItem, len(entries))
	for i, e := range entries {
		out[i] = listItem{e.Action.ActionID, e.Inherited, e.Hidden}
	}
	return out
}

func TestBuildConfigActionList(t *testing.T) {
	game := []*manman.ActionDefinition{
		act(1, manman.ActionLevelGame, "save", 0),
		act(2, manman.ActionLevelGame, "restart", 1),
		act(3, manman.ActionLevelGame, "kick", 2),
	}

	t.Run("no config changes inherits game order", func(t *testing.T) {
		got := listItems(buildConfigActionList(game, nil, nil))
		want := []listItem{{1, true, false}, {2, true, false}, {3, true, false}}
		if !slices.Equal(got, want) {
			t.Errorf("list = %+v, want %+v", got, want)
		}
	})

	t.Run("override replaces same-name game action in place", func(t *testing.T) {
		config := []*manman.ActionDefinition{act(10, manman.ActionLevelGameConfig, "restart", 1)}
		got := listItems(buildConfigActionList(game, config, nil))
		want := []listItem{{1, true, false}, {10, false, false}, {3, true, false}}
		if !slices.Equal(got, want) {
			t.Errorf("list = %+v, want %+v", got, want)
		}
	})

	t.Run("overlay reorders and hides, own actions sort in", func(t *testing.T) {
		config := []*manman.ActionDefinition{
			act(10, manman.ActionLevelGameConfig, "restart", 5),
			act(11, manman.ActionLevelGameConfig, "announce", 2),
		}
		overlays := map[int64]actionOverlay{
			1: {DisplayOrder: intPtr(9)},
			3: {Hidden: true},
			2: {Hidden: true}, // hide flag of an overridden action carries to the override
		}
		got := listItems(buildConfigActionList(game, config, overlays))
		// kick(2, inherited) ties announce(2, own): inherited first.
		want := []listItem{{3, true, true}, {11, false, false}, {10, false, true}, {1, true, false}}
		if !slices.Equal(got, want) {
			t.Errorf("list = %+v, want %+v", got, want)
		}
	})

	t.Run("overlay order does not mutate the game action", func(t *testing.T) {
		buildConfigActionList(game, nil, map[int64]actionOverlay{1: {DisplayOrder: intPtr(7)}})
		if game[0].DisplayOrder != 0 {
			t.Errorf("game action order mutated to %d", game[0].DisplayOrder)
		}
	})
}

func TestDesiredOverlay(t *testing.T) {
	game := []*manman.ActionDefinition{
		act(1, manman.ActionLevelGame, "save", 0),
		act(2, manman.ActionLevelGame, "restart", 1),
	}
	own := func(id int64, name string, hidden bool) *repository.ActionScopeEntry {
		return &repository.ActionScopeEntry{Action: act(id, manman.ActionLevelGameConfig, name, 0), Hidden: hidden}
	}
	inh := func(id int64, order int, hidden bool) *repository.ActionScopeEntry {
		return &repository.ActionScopeEntry{Action: act(id, manman.ActionLevelGame, "", order), Inherited: true, Hidden: hidden}
	}

	t.Run("game order and not hidden leaves no overlay", func(t *testing.T) {
		want, overrideOf, err := desiredOverlay(game, nil, nil, []*repository.ActionScopeEntry{inh(1, 0, false), inh(2, 1, false)})
		if err != nil {
			t.Fatalf("desiredOverlay: %v", err)
		}
		if len(want) != 0 || len(overrideOf) != 0 {
			t.Errorf("overlay = %+v overrideOf = %+v, want both empty", want, overrideOf)
		}
	})

	t.Run("reorder and hide", func(t *testing.T) {
		want, _, err := desiredOverlay(game, nil, nil, []*repository.ActionScopeEntry{inh(1, 4, false), inh(2, 1, true)})
		if err != nil {
			t.Fatalf("desiredOverlay: %v", err)
		}
		if ov := want[1]; ov.Hidden || ov.DisplayOrder == nil || *ov.DisplayOrder != 4 {
			t.Errorf("overlay[1] = %+v, want order 4 not hidden", ov)
		}
		if ov := want[2]; !ov.Hidden || ov.DisplayOrder != nil {
			t.Errorf("overlay[2] = %+v, want hidden with game order", ov)
		}
	})

	t.Run("hidden override sets the game action's flag", func(t *testing.T) {
		want, overrideOf, err := desiredOverlay(game, nil, []*repository.ActionScopeEntry{own(10, "restart", true)}, []*repository.ActionScopeEntry{inh(1, 0, false)})
		if err != nil {
			t.Fatalf("desiredOverlay: %v", err)
		}
		if !want[2].Hidden {
			t.Errorf("overlay[2] = %+v, want hidden", want[2])
		}
		if overrideOf[2] != 10 {
			t.Errorf("overrideOf[2] = %d, want 10", overrideOf[2])
		}
	})

	t.Run("absent game action keeps its overlay", func(t *testing.T) {
		cur := map[int64]actionOverlay{2: {Hidden: true}}
		want, _, err := desiredOverlay(game, cur, nil, []*repository.ActionScopeEntry{inh(1, 0, false)})
		if err != nil {
			t.Fatalf("desiredOverlay: %v", err)
		}
		if !want[2].Hidden {
			t.Errorf("overlay[2] = %+v, want kept hidden", want[2])
		}
		if len(cur) != 1 || !cur[2].Hidden {
			t.Errorf("current overlay mutated: %+v", cur)
		}
	})

	invalid := []struct {
		name      string
		own, inhs []*repository.ActionScopeEntry
	}{
		{name: "hiding a config-only action", own: []*repository.ActionScopeEntry{own(10, "announce", true)}},
		{name: "inheriting a non-game action", inhs: []*repository.ActionScopeEntry{inh(99, 0, false)}},
		{name: "inheriting twice", inhs: []*repository.ActionScopeEntry{inh(1, 0, false), inh(1, 0, false)}},
		{name: "inherited and overridden", own: []*repository.ActionScopeEntry{own(10, "save", false)}, inhs: []*repository.ActionScopeEntry{inh(1, 0, false)}},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := desiredOverlay(game, nil, tc.own, tc.inhs)
			if !errors.Is(err, repository.ErrScopeInvalid) {
				t.Errorf("err = %v, want ErrScopeInvalid", err)
			}
		})
	}
}

func TestActionEntryEqual(t *testing.T) {
	base := func() *repository.ActionScopeEntry {
		return &repository.ActionScopeEntry{
			Action:  act(1, manman.ActionLevelGame, "save", 0),
			Fields:  []*manman.ActionInputField{{FieldID: 7, ActionID: 1, Name: "slot", Label: "Slot", FieldType: "select"}},
			Options: []*manman.ActionInputOption{{OptionID: 8, FieldID: 0, Value: "a", Label: "A"}},
		}
	}
	// Submitted inputs carry no ids; they still match the stored ones.
	noIDs := base()
	noIDs.Fields[0].FieldID, noIDs.Fields[0].ActionID, noIDs.Options[0].OptionID = 0, 0, 0
	if !actionEntryEqual(base(), noIDs) {
		t.Error("inputs differing only in ids compare unequal")
	}
	changed := base()
	changed.Options[0].Value = "b"
	if actionEntryEqual(base(), changed) {
		t.Error("changed option value compares equal")
	}
	reordered := base()
	reordered.Action.DisplayOrder = 3
	if actionEntryEqual(base(), reordered) {
		t.Error("changed display order compares equal")
	}
}

func TestScopeErrorsMatchSentinels(t *testing.T) {
	var conflict error = &repository.ErrScopeConflict{Current: 3}
	if !errors.Is(conflict, repository.ErrScopeConflictSentinel) {
		t.Error("ErrScopeConflict does not match ErrScopeConflictSentinel")
	}
	var inUse error = &repository.ErrActionInUse{ActionName: "save", Volumes: []string{"saves"}}
	if !errors.Is(inUse, repository.ErrScopeInvalid) {
		t.Error("ErrActionInUse does not match ErrScopeInvalid")
	}
}
