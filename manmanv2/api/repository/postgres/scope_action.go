package postgres

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/whale-net/everything/manmanv2/api/repository"
	manman "github.com/whale-net/everything/manmanv2/models"
)

const actionColumns = `action_id, definition_level, entity_id, name, label, description, command_template,
	display_order, group_name, button_style, icon, requires_confirmation,
	confirmation_message, enabled, created_at, updated_at`

func scanAction(row pgx.Row) (*manman.ActionDefinition, error) {
	a := &manman.ActionDefinition{}
	err := row.Scan(
		&a.ActionID, &a.DefinitionLevel, &a.EntityID, &a.Name, &a.Label, &a.Description, &a.CommandTemplate,
		&a.DisplayOrder, &a.GroupName, &a.ButtonStyle, &a.Icon, &a.RequiresConfirmation,
		&a.ConfirmationMessage, &a.Enabled, &a.CreatedAt, &a.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return a, nil
}

// listLiveActions returns an owner's live actions (enabled or not) in
// display order.
func listLiveActions(ctx context.Context, q dbtx, level string, entityID int64) ([]*manman.ActionDefinition, error) {
	rows, err := q.Query(ctx, `
		SELECT `+actionColumns+`
		FROM action_definitions
		WHERE definition_level = $1 AND entity_id = $2 AND deleted_at IS NULL
		ORDER BY display_order, action_id
	`, level, entityID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var actions []*manman.ActionDefinition
	for rows.Next() {
		a, err := scanAction(rows)
		if err != nil {
			return nil, err
		}
		actions = append(actions, a)
	}
	return actions, rows.Err()
}

// loadActionInputs returns an action's input fields and options. Options
// link to fields by 0-based field position in FieldID, the convention
// writeActionInputs takes.
func loadActionInputs(ctx context.Context, q dbtx, actionID int64) ([]*manman.ActionInputField, []*manman.ActionInputOption, error) {
	rows, err := q.Query(ctx, `
		SELECT field_id, action_id, name, label, field_type, required,
		       placeholder, help_text, default_value, display_order,
		       pattern, min_value, max_value, min_length, max_length,
		       created_at, updated_at
		FROM action_input_fields
		WHERE action_id = $1
		ORDER BY display_order, field_id
	`, actionID)
	if err != nil {
		return nil, nil, err
	}
	var fields []*manman.ActionInputField
	fieldIndex := map[int64]int64{}
	for rows.Next() {
		f := &manman.ActionInputField{}
		if err := rows.Scan(
			&f.FieldID, &f.ActionID, &f.Name, &f.Label, &f.FieldType, &f.Required,
			&f.Placeholder, &f.HelpText, &f.DefaultValue, &f.DisplayOrder,
			&f.Pattern, &f.MinValue, &f.MaxValue, &f.MinLength, &f.MaxLength,
			&f.CreatedAt, &f.UpdatedAt,
		); err != nil {
			rows.Close()
			return nil, nil, err
		}
		fieldIndex[f.FieldID] = int64(len(fields))
		fields = append(fields, f)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	if len(fields) == 0 {
		return nil, nil, nil
	}

	optRows, err := q.Query(ctx, `
		SELECT o.option_id, o.field_id, o.value, o.label, o.display_order, o.is_default, o.created_at, o.updated_at
		FROM action_input_options o
		JOIN action_input_fields f ON f.field_id = o.field_id
		WHERE f.action_id = $1
		ORDER BY f.display_order, f.field_id, o.display_order, o.option_id
	`, actionID)
	if err != nil {
		return nil, nil, err
	}
	defer optRows.Close()
	var options []*manman.ActionInputOption
	for optRows.Next() {
		o := &manman.ActionInputOption{}
		if err := optRows.Scan(&o.OptionID, &o.FieldID, &o.Value, &o.Label, &o.DisplayOrder, &o.IsDefault, &o.CreatedAt, &o.UpdatedAt); err != nil {
			return nil, nil, err
		}
		o.FieldID = fieldIndex[o.FieldID]
		options = append(options, o)
	}
	return fields, options, optRows.Err()
}

// actionOverlay is a config's hide flag and display order for one inherited
// game action.
type actionOverlay struct {
	Hidden       bool
	DisplayOrder *int
}

func (o actionOverlay) empty() bool { return !o.Hidden && o.DisplayOrder == nil }

func loadActionOverlays(ctx context.Context, q dbtx, configID int64) (map[int64]actionOverlay, error) {
	rows, err := q.Query(ctx, `
		SELECT action_id, hidden, display_order FROM game_config_action_overlays WHERE config_id = $1
	`, configID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	overlays := map[int64]actionOverlay{}
	for rows.Next() {
		var id int64
		var o actionOverlay
		if err := rows.Scan(&id, &o.Hidden, &o.DisplayOrder); err != nil {
			return nil, err
		}
		overlays[id] = o
	}
	return overlays, rows.Err()
}

// buildConfigActionList merges a game's actions with a config's actions and
// overlay into the config's list: a config action named like a game action
// replaces it, inherited actions take the overlay's order and hide flag, and
// the result is sorted by display order (inherited before own on ties).
func buildConfigActionList(gameActions, configActions []*manman.ActionDefinition, overlays map[int64]actionOverlay) []*repository.ActionScopeEntry {
	own := make(map[string]*manman.ActionDefinition, len(configActions))
	for _, c := range configActions {
		own[c.Name] = c
	}
	overridden := map[string]bool{}
	var entries []*repository.ActionScopeEntry
	for _, g := range gameActions {
		ov := overlays[g.ActionID]
		if c, ok := own[g.Name]; ok {
			overridden[g.Name] = true
			entries = append(entries, &repository.ActionScopeEntry{Action: c, Hidden: ov.Hidden})
			continue
		}
		inherited := *g
		if ov.DisplayOrder != nil {
			inherited.DisplayOrder = *ov.DisplayOrder
		}
		entries = append(entries, &repository.ActionScopeEntry{Action: &inherited, Inherited: true, Hidden: ov.Hidden})
	}
	for _, c := range configActions {
		if !overridden[c.Name] {
			entries = append(entries, &repository.ActionScopeEntry{Action: c})
		}
	}
	sort.SliceStable(entries, func(i, j int) bool {
		a, b := entries[i], entries[j]
		if a.Action.DisplayOrder != b.Action.DisplayOrder {
			return a.Action.DisplayOrder < b.Action.DisplayOrder
		}
		if a.Inherited != b.Inherited {
			return a.Inherited
		}
		return a.Action.ActionID < b.Action.ActionID
	})
	return entries
}

// loadConfigActionList returns a config's merged action list, optionally
// with each action's input fields and options.
func loadConfigActionList(ctx context.Context, q dbtx, configID, gameID int64, withInputs bool) ([]*repository.ActionScopeEntry, error) {
	gameActions, err := listLiveActions(ctx, q, manman.ActionLevelGame, gameID)
	if err != nil {
		return nil, err
	}
	configActions, err := listLiveActions(ctx, q, manman.ActionLevelGameConfig, configID)
	if err != nil {
		return nil, err
	}
	overlays, err := loadActionOverlays(ctx, q, configID)
	if err != nil {
		return nil, err
	}
	entries := buildConfigActionList(gameActions, configActions, overlays)
	if withInputs {
		if err := fillActionInputs(ctx, q, entries); err != nil {
			return nil, err
		}
	}
	return entries, nil
}

func fillActionInputs(ctx context.Context, q dbtx, entries []*repository.ActionScopeEntry) error {
	for _, e := range entries {
		fields, options, err := loadActionInputs(ctx, q, e.Action.ActionID)
		if err != nil {
			return err
		}
		e.Fields, e.Options = fields, options
	}
	return nil
}

func configGameID(ctx context.Context, q dbtx, configID int64) (int64, error) {
	var gameID int64
	err := q.QueryRow(ctx, `SELECT game_id FROM game_configs WHERE config_id = $1`, configID).Scan(&gameID)
	if err != nil {
		return 0, fmt.Errorf("game config %d: %w", configID, err)
	}
	return gameID, nil
}

// loadActionScopeEntries returns an owner's action list with inputs.
func loadActionScopeEntries(ctx context.Context, q dbtx, key repository.ActionScopeKey) ([]*repository.ActionScopeEntry, error) {
	switch key.DefinitionLevel {
	case manman.ActionLevelGame:
		actions, err := listLiveActions(ctx, q, manman.ActionLevelGame, key.EntityID)
		if err != nil {
			return nil, err
		}
		entries := make([]*repository.ActionScopeEntry, len(actions))
		for i, a := range actions {
			entries[i] = &repository.ActionScopeEntry{Action: a}
		}
		return entries, fillActionInputs(ctx, q, entries)
	case manman.ActionLevelGameConfig:
		gameID, err := configGameID(ctx, q, key.EntityID)
		if err != nil {
			return nil, err
		}
		return loadConfigActionList(ctx, q, key.EntityID, gameID, true)
	default:
		return nil, fmt.Errorf("%w: action scope level %q", repository.ErrScopeInvalid, key.DefinitionLevel)
	}
}

// bumpActionScope appends a version for a per-row action edit made inside
// tx. Deployment-level actions have no editor scope and are skipped.
func bumpActionScope(ctx context.Context, tx pgx.Tx, level string, entityID int64) error {
	if level != manman.ActionLevelGame && level != manman.ActionLevelGameConfig {
		return nil
	}
	key := repository.ActionScopeKey{DefinitionLevel: level, EntityID: entityID}
	entries, err := loadActionScopeEntries(ctx, tx, key)
	if err != nil {
		return err
	}
	snapshot, err := marshalSnapshot(entries)
	if err != nil {
		return err
	}
	return bumpScopeVersion(ctx, tx, actionScopeVersions, []any{level, entityID}, snapshot)
}

// LoadActionScope returns an owner's action list in saved order; at config
// level it includes inherited game actions with their overlay.
func (r *ActionRepository) LoadActionScope(ctx context.Context, key repository.ActionScopeKey) (*repository.ActionScope, error) {
	tx, err := r.db.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return nil, fmt.Errorf("begin transaction: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // read-only

	head, err := readScopeHead(ctx, tx, actionScopeVersions, []any{key.DefinitionLevel, key.EntityID})
	if err != nil {
		return nil, err
	}
	entries, err := loadActionScopeEntries(ctx, tx, key)
	if err != nil {
		return nil, err
	}
	return &repository.ActionScope{Key: key, Version: head.Version, Actions: entries}, nil
}

// SaveActionScope atomically replaces an owner's actions and overlay.
func (r *ActionRepository) SaveActionScope(ctx context.Context, key repository.ActionScopeKey, actions []*repository.ActionScopeEntry, meta repository.ScopeSaveMeta) (*repository.ActionScope, error) {
	if key.DefinitionLevel != manman.ActionLevelGame && key.DefinitionLevel != manman.ActionLevelGameConfig {
		return nil, fmt.Errorf("%w: action scope level %q", repository.ErrScopeInvalid, key.DefinitionLevel)
	}
	for _, e := range actions {
		if e == nil || e.Action == nil {
			return nil, fmt.Errorf("%w: nil action", repository.ErrScopeInvalid)
		}
		if key.DefinitionLevel == manman.ActionLevelGame && (e.Inherited || e.Hidden) {
			return nil, fmt.Errorf("%w: game actions cannot be inherited or hidden", repository.ErrScopeInvalid)
		}
	}

	var saved []*repository.ActionScopeEntry
	version, err := runScopeSave(ctx, r.db, actionScopeVersions, []any{key.DefinitionLevel, key.EntityID}, meta, func(tx pgx.Tx) (bool, []byte, error) {
		changed, err := applyActionScope(ctx, tx, key, actions)
		if err != nil {
			return false, nil, err
		}
		if saved, err = loadActionScopeEntries(ctx, tx, key); err != nil {
			return false, nil, err
		}
		if !changed {
			return false, nil, nil
		}
		snapshot, err := marshalSnapshot(saved)
		return true, snapshot, err
	})
	if err != nil {
		return nil, err
	}
	return &repository.ActionScope{Key: key, Version: version, Actions: saved}, nil
}

// applyActionScope diffs and writes an owner's actions (and, at config
// level, the overlay) inside tx. It writes nothing and reports false when
// the desired list matches the stored one.
func applyActionScope(ctx context.Context, tx pgx.Tx, key repository.ActionScopeKey, desired []*repository.ActionScopeEntry) (bool, error) {
	var own, inherited []*repository.ActionScopeEntry
	for _, e := range desired {
		if e.Inherited {
			inherited = append(inherited, e)
			continue
		}
		e.Action.DefinitionLevel, e.Action.EntityID = key.DefinitionLevel, key.EntityID
		own = append(own, e)
	}

	currentOwnActions, err := listLiveActions(ctx, tx, key.DefinitionLevel, key.EntityID)
	if err != nil {
		return false, err
	}
	currentOwn := make([]*repository.ActionScopeEntry, len(currentOwnActions))
	for i, a := range currentOwnActions {
		currentOwn[i] = &repository.ActionScopeEntry{Action: a}
	}
	if err := fillActionInputs(ctx, tx, currentOwn); err != nil {
		return false, err
	}
	diff, err := diffScope(currentOwn, own, func(e *repository.ActionScopeEntry) int64 { return e.Action.ActionID }, actionEntryEqual)
	if err != nil {
		return false, err
	}

	var curOverlay, wantOverlay map[int64]actionOverlay
	var overrideOf map[int64]int64 // game action id -> desired/current override id
	if key.DefinitionLevel == manman.ActionLevelGameConfig {
		gameID, err := configGameID(ctx, tx, key.EntityID)
		if err != nil {
			return false, err
		}
		gameActions, err := listLiveActions(ctx, tx, manman.ActionLevelGame, gameID)
		if err != nil {
			return false, err
		}
		if curOverlay, err = loadActionOverlays(ctx, tx, key.EntityID); err != nil {
			return false, err
		}
		wantOverlay, overrideOf, err = desiredOverlay(gameActions, curOverlay, own, inherited)
		if err != nil {
			return false, err
		}
	} else if len(inherited) > 0 {
		return false, fmt.Errorf("%w: game actions cannot be inherited", repository.ErrScopeInvalid)
	}

	overlayChanged := !maps.EqualFunc(curOverlay, wantOverlay, func(a, b actionOverlay) bool {
		return a.Hidden == b.Hidden && ptrEqual(a.DisplayOrder, b.DisplayOrder)
	})
	if diff.Empty() && !overlayChanged {
		return false, nil
	}

	if err := guardActionRemovals(ctx, tx, key, diff.Deletes, curOverlay, wantOverlay, overrideOf); err != nil {
		return false, err
	}

	for _, e := range diff.Deletes {
		if _, err := tx.Exec(ctx, `UPDATE action_definitions SET deleted_at = NOW() WHERE action_id = $1`, e.Action.ActionID); err != nil {
			return false, fmt.Errorf("delete action %q: %w", e.Action.Name, err)
		}
	}
	for _, e := range diff.Updates {
		if err := updateActionRow(ctx, tx, e.Action); err != nil {
			return false, err
		}
		if err := writeActionInputs(ctx, tx, e.Action.ActionID, e.Fields, e.Options); err != nil {
			return false, err
		}
	}
	for _, e := range diff.Inserts {
		id, err := upsertAction(ctx, tx, e.Action)
		if err != nil {
			return false, err
		}
		if err := writeActionInputs(ctx, tx, id, e.Fields, e.Options); err != nil {
			return false, err
		}
	}
	if overlayChanged {
		if err := writeActionOverlays(ctx, tx, key.EntityID, wantOverlay); err != nil {
			return false, err
		}
	}
	return true, nil
}

// desiredOverlay computes a config's overlay from its desired list: an
// inherited entry sets its game action's hide flag and order (nil when it
// matches the game's own order); an override sets the hide flag of the game
// action it replaces. Game actions absent from the list keep their overlay.
// Also returns game action id -> override action id for overridden actions.
func desiredOverlay(gameActions []*manman.ActionDefinition, current map[int64]actionOverlay, own, inherited []*repository.ActionScopeEntry) (map[int64]actionOverlay, map[int64]int64, error) {
	gameByID := make(map[int64]*manman.ActionDefinition, len(gameActions))
	gameByName := make(map[string]*manman.ActionDefinition, len(gameActions))
	for _, g := range gameActions {
		gameByID[g.ActionID] = g
		gameByName[g.Name] = g
	}
	want := maps.Clone(current)
	if want == nil {
		want = map[int64]actionOverlay{}
	}
	overrideOf := map[int64]int64{}

	for _, e := range own {
		g, ok := gameByName[e.Action.Name]
		if !ok {
			if e.Hidden {
				return nil, nil, fmt.Errorf("%w: only inherited or overriding actions can be hidden (%q)", repository.ErrScopeInvalid, e.Action.Name)
			}
			continue
		}
		overrideOf[g.ActionID] = e.Action.ActionID
		ov := want[g.ActionID]
		ov.Hidden = e.Hidden
		want[g.ActionID] = ov
	}
	seen := map[int64]bool{}
	for _, e := range inherited {
		g, ok := gameByID[e.Action.ActionID]
		if !ok {
			return nil, nil, fmt.Errorf("%w: inherited action %d is not a game action of this config", repository.ErrScopeInvalid, e.Action.ActionID)
		}
		if seen[g.ActionID] {
			return nil, nil, fmt.Errorf("%w: inherited action %q appears more than once", repository.ErrScopeInvalid, g.Name)
		}
		seen[g.ActionID] = true
		if _, overridden := overrideOf[g.ActionID]; overridden {
			return nil, nil, fmt.Errorf("%w: action %q is both inherited and overridden", repository.ErrScopeInvalid, g.Name)
		}
		ov := actionOverlay{Hidden: e.Hidden}
		if e.Action.DisplayOrder != g.DisplayOrder {
			order := e.Action.DisplayOrder
			ov.DisplayOrder = &order
		}
		want[g.ActionID] = ov
	}
	for id, ov := range want {
		if ov.empty() {
			delete(want, id)
		}
	}
	return want, overrideOf, nil
}

func writeActionOverlays(ctx context.Context, tx pgx.Tx, configID int64, want map[int64]actionOverlay) error {
	keep := make([]int64, 0, len(want))
	for id, ov := range want {
		keep = append(keep, id)
		if _, err := tx.Exec(ctx, `
			INSERT INTO game_config_action_overlays (config_id, action_id, hidden, display_order)
			VALUES ($1, $2, $3, $4)
			ON CONFLICT (config_id, action_id) DO UPDATE SET
				hidden = EXCLUDED.hidden, display_order = EXCLUDED.display_order, updated_at = NOW()
		`, configID, id, ov.Hidden, ov.DisplayOrder); err != nil {
			return fmt.Errorf("write action overlay %d: %w", id, err)
		}
	}
	_, err := tx.Exec(ctx, `
		DELETE FROM game_config_action_overlays WHERE config_id = $1 AND NOT (action_id = ANY($2))
	`, configID, keep)
	return err
}

// guardActionRemovals rejects deleting an action, or newly hiding one at
// config level, while a live volume uses it as a pre-backup step.
func guardActionRemovals(ctx context.Context, tx pgx.Tx, key repository.ActionScopeKey, deletes []*repository.ActionScopeEntry, cur, want map[int64]actionOverlay, overrideOf map[int64]int64) error {
	for _, e := range deletes {
		volumes, err := preBackupVolumes(ctx, tx, []int64{e.Action.ActionID}, nil)
		if err != nil {
			return err
		}
		if len(volumes) > 0 {
			return &repository.ErrActionInUse{ActionName: e.Action.Name, Volumes: volumes}
		}
	}
	if key.DefinitionLevel != manman.ActionLevelGameConfig {
		return nil
	}
	for gameActionID, ov := range want {
		if !ov.Hidden || cur[gameActionID].Hidden {
			continue
		}
		ids := []int64{gameActionID}
		if o, ok := overrideOf[gameActionID]; ok && o != 0 {
			ids = append(ids, o)
		}
		configID := key.EntityID
		volumes, err := preBackupVolumes(ctx, tx, ids, &configID)
		if err != nil {
			return err
		}
		if len(volumes) > 0 {
			var name string
			if err := tx.QueryRow(ctx, `SELECT name FROM action_definitions WHERE action_id = $1`, gameActionID).Scan(&name); err != nil {
				return err
			}
			return &repository.ErrActionInUse{ActionName: name, Volumes: volumes}
		}
	}
	return nil
}

// preBackupVolumes names the live volumes (optionally of one config) whose
// live backup schedule runs any of actionIDs as a pre-backup step.
func preBackupVolumes(ctx context.Context, q dbtx, actionIDs []int64, configID *int64) ([]string, error) {
	rows, err := q.Query(ctx, `
		SELECT DISTINCT v.name
		FROM backup_config_actions bca
		JOIN backup_configs bc ON bc.backup_config_id = bca.backup_config_id AND bc.deleted_at IS NULL
		JOIN game_config_volumes v ON v.volume_id = bc.volume_id AND v.deleted_at IS NULL
		WHERE bca.action_id = ANY($1)
		  AND ($2::bigint IS NULL OR v.config_id = $2)
		ORDER BY v.name
	`, actionIDs, configID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		names = append(names, n)
	}
	return names, rows.Err()
}

// actionEntryEqual compares an action's editable columns and inputs.
func actionEntryEqual(a, b *repository.ActionScopeEntry) bool {
	x, y := a.Action, b.Action
	if x.Name != y.Name || x.Label != y.Label || !ptrEqual(x.Description, y.Description) ||
		x.CommandTemplate != y.CommandTemplate || x.DisplayOrder != y.DisplayOrder ||
		!ptrEqual(x.GroupName, y.GroupName) || x.ButtonStyle != y.ButtonStyle || !ptrEqual(x.Icon, y.Icon) ||
		x.RequiresConfirmation != y.RequiresConfirmation || !ptrEqual(x.ConfirmationMessage, y.ConfirmationMessage) ||
		x.Enabled != y.Enabled {
		return false
	}
	ia, errA := normalizedInputs(a)
	ib, errB := normalizedInputs(b)
	return errA == nil && errB == nil && bytes.Equal(ia, ib)
}

// normalizedInputs encodes an entry's fields and options without ids or
// timestamps, so stored and submitted inputs compare by content.
func normalizedInputs(e *repository.ActionScopeEntry) ([]byte, error) {
	fields := make([]manman.ActionInputField, len(e.Fields))
	for i, f := range e.Fields {
		fields[i] = *f
		fields[i].FieldID, fields[i].ActionID = 0, 0
		fields[i].CreatedAt, fields[i].UpdatedAt = time.Time{}, time.Time{}
	}
	options := make([]manman.ActionInputOption, len(e.Options))
	for i, o := range e.Options {
		options[i] = *o
		options[i].OptionID = 0
		options[i].CreatedAt, options[i].UpdatedAt = time.Time{}, time.Time{}
	}
	return json.Marshal(struct {
		F []manman.ActionInputField
		O []manman.ActionInputOption
	}{fields, options})
}
