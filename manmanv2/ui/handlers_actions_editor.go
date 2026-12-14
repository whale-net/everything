package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"text/template"

	"google.golang.org/protobuf/proto"

	"github.com/whale-net/everything/libs/go/htmxauth"
	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
	"github.com/whale-net/everything/manmanv2/ui/pages"
)

// actionScopeRef identifies the action scope an editor request targets.
type actionScopeRef struct {
	Level    string // "game" | "game_config"
	GameID   int64
	ConfigID int64 // zero at game level
}

// EntityID is the scope's owner id for the Get/SaveActionScope RPCs.
func (s actionScopeRef) EntityID() int64 {
	if s.Level == "game_config" {
		return s.ConfigID
	}
	return s.GameID
}

// SaveURL is where the editor form posts its whole scope.
func (s actionScopeRef) SaveURL() string {
	if s.Level == "game_config" {
		return components.ConfigActionsEditorURL(s.GameID, s.ConfigID)
	}
	return components.GameActionsEditorURL(s.GameID)
}

// DiscardURL reloads the saved scope as a bare form fragment.
func (s actionScopeRef) DiscardURL() string {
	return s.SaveURL() + "?fragment=form"
}

// Scope is the editor scope key the leave guard tracks.
func (s actionScopeRef) Scope() string {
	return fmt.Sprintf("%s:%d:actions", s.Level, s.EntityID())
}

func (s actionScopeRef) uiLevel() components.Level {
	if s.Level == "game_config" {
		return components.LevelConfig
	}
	return components.LevelGame
}

// actionFormErrors are draft values the UI could not parse; the draft is
// re-rendered with them instead of being saved.
type actionFormErrors []components.FieldError

func (e actionFormErrors) Error() string {
	msgs := make([]string, len(e))
	for i, fe := range e {
		msgs[i] = fe.Field + ": " + fe.Message
	}
	return strings.Join(msgs, "; ")
}

// handleActionsEditor serves the actions editor: GET loads the scope,
// POST saves the whole posted scope against its version.
func (app *App) handleActionsEditor(w http.ResponseWriter, r *http.Request, ref actionScopeRef) {
	switch r.Method {
	case http.MethodGet:
		app.handleActionsEditorLoad(w, r, ref)
	case http.MethodPost:
		app.handleActionsEditorSave(w, r, ref)
	default:
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	}
}

// actionsEditorData is the editor data shared by every render of ref.
func actionsEditorData(ref actionScopeRef, version int64) pages.ActionsEditorData {
	return pages.ActionsEditorData{
		Level:    ref.uiLevel(),
		GameID:   ref.GameID,
		ConfigID: ref.ConfigID,
		Frame: components.EditorFrameData{
			Scope:      ref.Scope(),
			Version:    version,
			SaveURL:    ref.SaveURL(),
			DiscardURL: ref.DiscardURL(),
			State:      components.EditorClean,
		},
		FieldTypes:   actionFieldTypes,
		ButtonStyles: actionButtonStyles,
		IconOptions:  getIconOptions(),
	}
}

func (app *App) handleActionsEditorLoad(w http.ResponseWriter, r *http.Request, ref actionScopeRef) {
	ctx := r.Context()
	scope, err := app.grpc.GetActionScope(ctx, ref.Level, ref.EntityID())
	if err != nil {
		slog.Error("failed to load action scope", "level", ref.Level, "entity_id", ref.EntityID(), "error", err)
		writeEditorLoadError(w, r, "Could not load the saved actions. Try again in a moment.")
		return
	}
	data := actionsEditorData(ref, scope.GetVersion())
	data.Rows = actionScopeRows(scope)

	if r.URL.Query().Get("fragment") == "form" {
		renderActionsEditorForm(w, r, data)
		return
	}

	game, err := app.grpc.GetGame(ctx, ref.GameID)
	if err != nil {
		slog.Error("failed to load game for actions editor", "game_id", ref.GameID, "error", err)
		http.Error(w, "Game not found", http.StatusNotFound)
		return
	}
	data.EntityName = game.GetName()
	data.LevelPath = []components.LevelPathItem{
		{Level: components.LevelGame, Name: game.GetName(), URL: components.GamePageURL(ref.GameID)},
	}
	if ref.Level == "game_config" {
		cfg, err := app.grpc.GetGameConfig(ctx, ref.ConfigID)
		if err != nil || cfg.GetGameId() != ref.GameID {
			slog.Error("failed to load config for actions editor", "config_id", ref.ConfigID, "error", err)
			http.Error(w, "Config not found", http.StatusNotFound)
			return
		}
		data.EntityName = cfg.GetName()
		data.LevelPath = append(data.LevelPath, components.LevelPathItem{
			Level: components.LevelConfig, Name: cfg.GetName(), URL: components.ConfigPageURL(ref.GameID, ref.ConfigID),
		})
	}
	data.LevelPath = append(data.LevelPath, components.LevelPathItem{Name: "Actions"})

	user := htmxauth.GetUser(ctx)
	title := data.EntityName + " actions"
	layoutData, err := app.buildTemplLayoutData(r, title, "games", user, nil)
	if err != nil {
		slog.Error("failed to build layout data", "error", err)
		http.Error(w, "Failed to build layout", http.StatusInternalServerError)
		return
	}
	if err := RenderTempl(w, r, title, pages.ActionsEditor(layoutData, data)); err != nil {
		slog.Error("failed to render actions editor", "error", err)
	}
}

func (app *App) handleActionsEditorSave(w http.ResponseWriter, r *http.Request, ref actionScopeRef) {
	ctx := r.Context()
	parseErr := r.ParseForm()
	version, saveVersion, verErr := postedEditorVersions(r.PostForm)
	data := actionsEditorData(ref, version)

	rows, err := parseActionScopeForm(r.PostForm)
	var formErrs actionFormErrors
	if err != nil && !errors.As(err, &formErrs) {
		// No rows could be rebuilt; an unswapped error keeps the draft on screen.
		slog.Warn("actions editor: malformed draft", "level", ref.Level, "entity_id", ref.EntityID(), "error", err)
		writeEditorToastError(w, r, http.StatusBadRequest, "The draft could not be read ("+err.Error()+"). Your edits are still on screen; reload to start over.")
		return
	}
	data.Rows = rows
	data.Selected = r.PostForm.Get(components.EditorSelectedField)
	if parseErr != nil || verErr != nil {
		slog.Warn("actions editor: unreadable draft", "level", ref.Level, "entity_id", ref.EntityID(), "form_error", parseErr, "version_error", verErr)
		data.Frame = editorFailedFrame(data.Frame, lostVersionMessage)
		renderActionsEditorForm(w, r, data)
		return
	}
	if formErrs != nil {
		data.Frame.State = components.EditorInvalid
		data.Frame.Errors = formErrs
		renderActionsEditorForm(w, r, data)
		return
	}

	// Structural edits (add, reorder, override, ...) re-render the draft
	// without saving.
	if op := r.PostForm.Get("op"); op != "" {
		var sel int
		data.Rows, sel = applyActionEditorOp(rows, op, func(gameActionID int64) *manmanpb.ActionDefinition {
			return app.inheritedGameAction(ctx, ref, gameActionID)
		})
		if sel >= 0 {
			data.Selected = pages.ActionItemKey(sel)
		}
		data.Frame.State = components.EditorDirty
		renderActionsEditorForm(w, r, data)
		return
	}

	if errs := validateActionTemplates(rows); len(errs) > 0 {
		data.Frame.State = components.EditorInvalid
		data.Frame.Errors = errs
		renderActionsEditorForm(w, r, data)
		return
	}

	saved, err := app.grpc.SaveActionScope(ctx, buildSaveActionScopeRequest(ref, saveVersion, rows))
	res := mapEditorSaveResult(data.Frame, r.PostForm, err, renderActionScopeSummary)
	data.Frame = res.Frame
	if err != nil {
		data.Rows = rows
		if res.Frame.State == components.EditorSaveFailed {
			slog.Error("action scope save failed", "level", ref.Level, "entity_id", ref.EntityID(), "error", err)
		}
		renderActionsEditorForm(w, r, data)
		return
	}
	slog.Info("action scope saved", "level", ref.Level, "entity_id", ref.EntityID(), "version", saved.GetVersion())
	data.Frame.Version = saved.GetVersion()
	data.Rows = actionScopeRows(saved)
	renderActionsEditorForm(w, r, data)
}

// inheritedGameAction loads the full inherited game action an override
// starts from; nil when it cannot be loaded.
func (app *App) inheritedGameAction(ctx context.Context, ref actionScopeRef, gameActionID int64) *manmanpb.ActionDefinition {
	scope, err := app.grpc.GetActionScope(ctx, ref.Level, ref.EntityID())
	if err != nil {
		slog.Warn("override starts from posted game action basics; scope load failed", "entity_id", ref.EntityID(), "error", err)
		return nil
	}
	for _, ov := range scope.GetInherited() {
		if ov.GetGameActionId() == gameActionID {
			return ov.GetGameAction()
		}
	}
	return nil
}

func renderActionsEditorForm(w http.ResponseWriter, r *http.Request, data pages.ActionsEditorData) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := pages.ActionsEditorFragment(data).Render(r.Context(), w); err != nil {
		slog.Error("failed to render actions editor form", "error", err)
	}
}

// actionScopeRows flattens a loaded scope into display-ordered editor rows.
func actionScopeRows(scope *manmanpb.ActionScope) []pages.ActionEditorRow {
	type ordered struct {
		order int32
		row   pages.ActionEditorRow
	}
	var all []ordered
	for _, ov := range scope.GetInherited() {
		all = append(all, ordered{ov.GetDisplayOrder(), pages.ActionEditorRow{
			Kind:         pages.ActionRowInherited,
			GameActionID: ov.GetGameActionId(),
			GameAction:   ov.GetGameAction(),
			Hidden:       ov.GetHidden(),
			Action:       ov.GetOverrideAction(),
		}})
	}
	for _, a := range scope.GetOwnActions() {
		all = append(all, ordered{a.GetDisplayOrder(), pages.ActionEditorRow{Kind: pages.ActionRowOwn, Action: a}})
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].order < all[j].order })
	rows := make([]pages.ActionEditorRow, len(all))
	for i, o := range all {
		rows[i] = o.row
	}
	return rows
}

// renderActionScopeSummary renders a conflicting scope as read-only text.
func renderActionScopeSummary(v any) string {
	scope, ok := v.(*manmanpb.ActionScope)
	if !ok {
		return ""
	}
	var b strings.Builder
	for i, row := range actionScopeRows(scope) {
		fmt.Fprintf(&b, "%d. %s (%s)", i+1, row.Label(), row.Name())
		if row.Overridden() {
			b.WriteString(" [overridden]")
		}
		if row.Hidden {
			b.WriteString(" [hidden]")
		}
		if row.Action != nil {
			fmt.Fprintf(&b, ": %s", row.Action.GetCommandTemplate())
		} else {
			fmt.Fprintf(&b, ": %s", row.GameAction.GetCommandTemplate())
		}
		b.WriteString("\n")
	}
	return b.String()
}

// formParser reads one row's posted values, collecting unparseable numbers.
type formParser struct {
	form url.Values
	errs actionFormErrors
}

func (p *formParser) str(name string) string { return p.form.Get(name) }

func (p *formParser) flag(name string) bool { return p.form.Get(name) == "true" }

func (p *formParser) int64(name string) int64 {
	s := strings.TrimSpace(p.form.Get(name))
	if s == "" {
		return 0
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		p.errs = append(p.errs, components.FieldError{Field: name, Message: "must be a whole number"})
	}
	return v
}

func (p *formParser) int32(name string) int32 {
	s := strings.TrimSpace(p.form.Get(name))
	if s == "" {
		return 0
	}
	v, err := strconv.ParseInt(s, 10, 32)
	if err != nil {
		p.errs = append(p.errs, components.FieldError{Field: name, Message: "must be a whole number"})
	}
	return int32(v)
}

func (p *formParser) float(name string) float64 {
	s := strings.TrimSpace(p.form.Get(name))
	if s == "" {
		return 0
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		p.errs = append(p.errs, components.FieldError{Field: name, Message: "must be a number"})
	}
	return v
}

// indexes reads an ordered list of posted indexes, e.g. "row" or "row.0.f".
func indexes(form url.Values, name string) ([]int, error) {
	var out []int
	for _, s := range form[name] {
		n, err := strconv.Atoi(s)
		if err != nil || n < 0 {
			return nil, fmt.Errorf("invalid %s index %q", name, s)
		}
		out = append(out, n)
	}
	return out, nil
}

func rowName(i int, name string) string { return "row." + strconv.Itoa(i) + "." + name }

// parseActionScopeForm reads the posted draft back into editor rows, in
// posted (display) order.
func parseActionScopeForm(form url.Values) ([]pages.ActionEditorRow, error) {
	p := &formParser{form: form}
	idx, err := indexes(form, "row")
	if err != nil {
		return nil, err
	}
	rows := make([]pages.ActionEditorRow, 0, len(idx))
	for _, i := range idx {
		var row pages.ActionEditorRow
		switch kind := pages.ActionRowKind(form.Get(rowName(i, "kind"))); kind {
		case pages.ActionRowOwn:
			row.Kind = kind
			if row.Action, err = parseAction(p, i); err != nil {
				return nil, err
			}
			row.Deleted = p.flag(rowName(i, "deleted"))
		case pages.ActionRowInherited:
			row.Kind = kind
			row.GameActionID = p.int64(rowName(i, "game_action_id"))
			row.GameAction = &manmanpb.ActionDefinition{
				ActionId:        row.GameActionID,
				DefinitionLevel: "game",
				Name:            p.str(rowName(i, "game_name")),
				Label:           p.str(rowName(i, "game_label")),
				CommandTemplate: p.str(rowName(i, "game_command")),
			}
			row.Hidden = p.flag(rowName(i, "hidden"))
			if p.flag(rowName(i, "overridden")) {
				if row.Action, err = parseAction(p, i); err != nil {
					return nil, err
				}
				row.Action.Name = row.GameAction.GetName()
			}
		default:
			return nil, fmt.Errorf("invalid kind %q for row %d", kind, i)
		}
		rows = append(rows, row)
	}
	if len(p.errs) > 0 {
		return rows, p.errs
	}
	return rows, nil
}

func parseAction(p *formParser, i int) (*manmanpb.ActionDefinition, error) {
	attr := func(name string) string { return rowName(i, "a."+name) }
	a := &manmanpb.ActionDefinition{
		ActionId:             p.int64(attr("action_id")),
		Name:                 strings.TrimSpace(p.str(attr("name"))),
		Label:                p.str(attr("label")),
		Description:          p.str(attr("description")),
		CommandTemplate:      p.str(attr("command_template")),
		GroupName:            p.str(attr("group_name")),
		ButtonStyle:          p.str(attr("button_style")),
		Icon:                 p.str(attr("icon")),
		RequiresConfirmation: p.flag(attr("requires_confirmation")),
		ConfirmationMessage:  p.str(attr("confirmation_message")),
		Enabled:              p.flag(attr("enabled")),
	}
	fieldIdx, err := indexes(p.form, rowName(i, "f"))
	if err != nil {
		return nil, err
	}
	for _, j := range fieldIdx {
		fa := func(name string) string { return rowName(i, "f."+strconv.Itoa(j)+"."+name) }
		f := &manmanpb.ActionInputField{
			FieldId:      p.int64(fa("field_id")),
			Name:         strings.TrimSpace(p.str(fa("name"))),
			Label:        p.str(fa("label")),
			Placeholder:  p.str(fa("placeholder")),
			HelpText:     p.str(fa("help_text")),
			FieldType:    p.str(fa("field_type")),
			Required:     p.flag(fa("required")),
			DefaultValue: p.str(fa("default_value")),
			Pattern:      p.str(fa("pattern")),
			MinValue:     p.float(fa("min_value")),
			MaxValue:     p.float(fa("max_value")),
			MinLength:    p.int32(fa("min_length")),
			MaxLength:    p.int32(fa("max_length")),
		}
		optIdx, err := indexes(p.form, fa("o"))
		if err != nil {
			return nil, err
		}
		for _, k := range optIdx {
			oa := func(name string) string { return fa("o." + strconv.Itoa(k) + "." + name) }
			f.Options = append(f.Options, &manmanpb.ActionInputOption{
				OptionId:  p.int64(oa("option_id")),
				Value:     p.str(oa("value")),
				Label:     p.str(oa("label")),
				IsDefault: p.flag(oa("is_default")),
			})
		}
		a.InputFields = append(a.InputFields, f)
	}
	return a, nil
}

// applyActionEditorOp applies one structural edit to the draft and returns
// the row to select afterwards (-1 keeps the posted selection). An op that
// names a row, field or option that does not exist leaves the draft as is.
// gameAction loads an inherited game action for an override to start from.
func applyActionEditorOp(rows []pages.ActionEditorRow, op string, gameAction func(int64) *manmanpb.ActionDefinition) ([]pages.ActionEditorRow, int) {
	// The shared list's add/reorder ops (action:add, action:up:N, ...).
	if lop, ok := components.ParseListOp(op); ok && lop.List == pages.ActionsListName {
		switch lop.Kind {
		case components.ListOpAdd:
			op = "add_action"
		case components.ListOpUp, components.ListOpDown:
			op = actionOpString(string(lop.Kind), lop.Index)
		default:
			return rows, -1
		}
	}
	parts := strings.Split(op, ":")
	args := make([]int, 0, len(parts)-1)
	for _, s := range parts[1:] {
		n, err := strconv.Atoi(s)
		if err != nil {
			return rows, -1
		}
		args = append(args, n)
	}
	selected := -1
	if len(args) > 0 && args[0] >= 0 && args[0] < len(rows) {
		selected = args[0]
	}
	row := func() *pages.ActionEditorRow {
		if len(args) < 1 || args[0] < 0 || args[0] >= len(rows) {
			return nil
		}
		return &rows[args[0]]
	}
	field := func() *manmanpb.ActionInputField {
		r := row()
		if r == nil || r.Action == nil || len(args) < 2 || args[1] < 0 || args[1] >= len(r.Action.InputFields) {
			return nil
		}
		return r.Action.InputFields[args[1]]
	}

	switch parts[0] {
	case "add_action":
		rows = append(rows, pages.ActionEditorRow{
			Kind:   pages.ActionRowOwn,
			Action: &manmanpb.ActionDefinition{Enabled: true, ButtonStyle: "primary"},
		})
		selected = len(rows) - 1
	case "up", "down":
		if row() == nil {
			return rows, -1
		}
		i := args[0]
		j := i - 1
		if parts[0] == "down" {
			j = i + 1
		}
		if j >= 0 && j < len(rows) {
			rows[i], rows[j] = rows[j], rows[i]
			selected = j
		}
	case "override":
		if r := row(); r != nil && r.Kind == pages.ActionRowInherited && r.Action == nil {
			src := r.GameAction
			if gameAction != nil {
				if full := gameAction(r.GameActionID); full != nil {
					src = full
				}
			}
			r.Action = overrideFrom(src)
		}
	case "revert":
		if r := row(); r != nil && r.Kind == pages.ActionRowInherited {
			r.Action = nil
		}
	case "add_field":
		if r := row(); r != nil && r.Action != nil {
			r.Action.InputFields = append(r.Action.InputFields, &manmanpb.ActionInputField{FieldType: "text"})
		}
	case "remove_field":
		if f := field(); f != nil {
			r := row()
			r.Action.InputFields = append(r.Action.InputFields[:args[1]], r.Action.InputFields[args[1]+1:]...)
		}
	case "add_option":
		if f := field(); f != nil {
			f.Options = append(f.Options, &manmanpb.ActionInputOption{})
		}
	case "remove_option":
		if f := field(); f != nil && len(args) >= 3 && args[2] >= 0 && args[2] < len(f.Options) {
			f.Options = append(f.Options[:args[2]], f.Options[args[2]+1:]...)
		}
	}
	return rows, selected
}

func actionOpString(op string, i int) string { return op + ":" + strconv.Itoa(i) }

// validateActionTemplates blocks a save whose command template does not
// parse or uses a parameter the action does not define.
func validateActionTemplates(rows []pages.ActionEditorRow) []components.FieldError {
	var errs []components.FieldError
	for i, row := range rows {
		if row.Action == nil || row.Deleted {
			continue
		}
		field := rowName(i, "a.command_template")
		src := row.Action.GetCommandTemplate()
		if _, err := template.New("action").Parse(src); err != nil {
			errs = append(errs, components.FieldError{Field: field, Message: row.Label() + ": the command template does not parse"})
			continue
		}
		defined := map[string]bool{}
		for _, f := range row.Action.GetInputFields() {
			defined[f.GetName()] = true
		}
		for _, ref := range pages.ActionTemplateRefs(src) {
			if !defined[ref] {
				errs = append(errs, components.FieldError{Field: field, Message: fmt.Sprintf("%s: {{ .%s }} is not a parameter; add it below or fix the template", row.Label(), ref)})
			}
		}
	}
	return errs
}

// overrideFrom copies a game action into a new config override of it.
func overrideFrom(src *manmanpb.ActionDefinition) *manmanpb.ActionDefinition {
	a := proto.Clone(src).(*manmanpb.ActionDefinition)
	a.ActionId = 0
	a.DefinitionLevel = "game_config"
	a.EntityId = 0
	a.CreatedAt, a.UpdatedAt = 0, 0
	for _, f := range a.InputFields {
		f.FieldId, f.ActionId = 0, 0
		for _, o := range f.Options {
			o.OptionId, o.FieldId = 0, 0
		}
	}
	return a
}

// buildSaveActionScopeRequest turns draft rows into the whole-scope save.
// Deleted own actions are omitted, which soft-deletes them; every row
// shares one display ordering.
func buildSaveActionScopeRequest(ref actionScopeRef, version int64, rows []pages.ActionEditorRow) *manmanpb.SaveActionScopeRequest {
	req := &manmanpb.SaveActionScopeRequest{Level: ref.Level, EntityId: ref.EntityID(), ExpectedVersion: version}
	pos := int32(0)
	for _, row := range rows {
		if row.Deleted {
			continue
		}
		pos++
		switch row.Kind {
		case pages.ActionRowOwn:
			a := withInputOrder(row.Action)
			a.DisplayOrder = pos
			req.OwnActions = append(req.OwnActions, a)
		case pages.ActionRowInherited:
			ov := &manmanpb.InheritedActionOverlay{
				GameActionId: row.GameActionID,
				Hidden:       row.Hidden,
				DisplayOrder: pos,
			}
			if row.Action != nil {
				ov.OverrideAction = withInputOrder(row.Action)
				ov.OverrideAction.Name = row.GameAction.GetName()
				ov.OverrideAction.DisplayOrder = pos
			}
			req.Inherited = append(req.Inherited, ov)
		}
	}
	return req
}

// withInputOrder clones an action, numbering its fields and options in
// their draft order.
func withInputOrder(src *manmanpb.ActionDefinition) *manmanpb.ActionDefinition {
	a := proto.Clone(src).(*manmanpb.ActionDefinition)
	for j, f := range a.InputFields {
		f.DisplayOrder = int32(j + 1)
		for k, o := range f.Options {
			o.DisplayOrder = int32(k + 1)
		}
	}
	return a
}
