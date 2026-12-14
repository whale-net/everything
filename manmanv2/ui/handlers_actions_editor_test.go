package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	manmanpb "github.com/whale-net/everything/manmanv2/protos"
)

// fakeActionScopeAPIClient stores one config's action scope; a save
// replaces it and bumps the version unless saveErr is set.
type fakeActionScopeAPIClient struct {
	manmanpb.ManManAPIClient

	scope     *manmanpb.ActionScope
	saveErr   error
	saveCalls []*manmanpb.SaveActionScopeRequest
}

func (f *fakeActionScopeAPIClient) GetActionScope(ctx context.Context, in *manmanpb.GetActionScopeRequest, opts ...grpc.CallOption) (*manmanpb.GetActionScopeResponse, error) {
	return &manmanpb.GetActionScopeResponse{Scope: proto.Clone(f.scope).(*manmanpb.ActionScope)}, nil
}

func (f *fakeActionScopeAPIClient) SaveActionScope(ctx context.Context, in *manmanpb.SaveActionScopeRequest, opts ...grpc.CallOption) (*manmanpb.SaveActionScopeResponse, error) {
	f.saveCalls = append(f.saveCalls, in)
	if f.saveErr != nil {
		return nil, f.saveErr
	}
	gameActions := map[int64]*manmanpb.ActionDefinition{}
	for _, ov := range f.scope.GetInherited() {
		gameActions[ov.GetGameActionId()] = ov.GetGameAction()
	}
	next := &manmanpb.ActionScope{Level: in.Level, EntityId: in.EntityId, Version: f.scope.GetVersion() + 1}
	for i, a := range in.GetOwnActions() {
		a = proto.Clone(a).(*manmanpb.ActionDefinition)
		if a.ActionId == 0 {
			a.ActionId = int64(100 + i)
		}
		next.OwnActions = append(next.OwnActions, a)
	}
	for _, ov := range in.GetInherited() {
		ov = proto.Clone(ov).(*manmanpb.InheritedActionOverlay)
		ov.GameAction = gameActions[ov.GetGameActionId()]
		next.Inherited = append(next.Inherited, ov)
	}
	f.scope = next
	return &manmanpb.SaveActionScopeResponse{Scope: proto.Clone(next).(*manmanpb.ActionScope)}, nil
}

// newActionScopeFixture is config 3 (game 1) at v4: inherited "save" and
// "stop" game actions, "stop" hidden, plus one own action "announce".
func newActionScopeFixture() *fakeActionScopeAPIClient {
	return &fakeActionScopeAPIClient{scope: &manmanpb.ActionScope{
		Level: "game_config", EntityId: 3, Version: 4,
		Inherited: []*manmanpb.InheritedActionOverlay{
			{GameActionId: 1, DisplayOrder: 1, GameAction: &manmanpb.ActionDefinition{ActionId: 1, Name: "save", Label: "Save", CommandTemplate: "save-all"}},
			{GameActionId: 2, DisplayOrder: 3, Hidden: true, GameAction: &manmanpb.ActionDefinition{ActionId: 2, Name: "stop", Label: "Stop", CommandTemplate: "stop"}},
		},
		OwnActions: []*manmanpb.ActionDefinition{
			{ActionId: 7, Name: "announce", Label: "Announce", CommandTemplate: "say {{ .msg }}", Enabled: true, DisplayOrder: 2},
		},
	}}
}

var configActionsRef = actionScopeRef{Level: "game_config", GameID: 1, ConfigID: 3}

// actionsDraftForm is the form the editor posts for the fixture: save
// overridden, announce moved to the end, stop still hidden.
func actionsDraftForm(version string) url.Values {
	return url.Values{
		"expected_version": {version},
		"row":              {"0", "1", "2"},

		"row.0.kind":               {"inherited"},
		"row.0.game_action_id":     {"1"},
		"row.0.game_name":          {"save"},
		"row.0.game_label":         {"Save"},
		"row.0.game_command":       {"save-all"},
		"row.0.overridden":         {"true"},
		"row.0.a.action_id":        {"0"},
		"row.0.a.label":            {"Save world"},
		"row.0.a.command_template": {"save-all flush"},
		"row.0.a.enabled":          {"true"},

		"row.1.kind":           {"inherited"},
		"row.1.game_action_id": {"2"},
		"row.1.game_name":      {"stop"},
		"row.1.game_label":     {"Stop"},
		"row.1.game_command":   {"stop"},
		"row.1.hidden":         {"true"},

		"row.2.kind":               {"own"},
		"row.2.a.action_id":        {"7"},
		"row.2.a.name":             {"announce"},
		"row.2.a.label":            {"Announce"},
		"row.2.a.command_template": {"say {{ .msg }}"},
		"row.2.a.enabled":          {"true"},
		"row.2.f":                  {"0"},
		"row.2.f.0.name":           {"msg"},
		"row.2.f.0.field_type":     {"select"},
		"row.2.f.0.o":              {"0"},
		"row.2.f.0.o.0.value":      {"hi"},
	}
}

func postActionsEditor(t *testing.T, app *App, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, configActionsRef.SaveURL(), strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	w := httptest.NewRecorder()
	app.handleActionsEditor(w, req, configActionsRef)
	return w
}

func getActionsEditorForm(t *testing.T, app *App) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, configActionsRef.DiscardURL(), nil)
	w := httptest.NewRecorder()
	app.handleActionsEditor(w, req, configActionsRef)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	return w.Body.String()
}

// rowOrder returns the data-action-name values in rendered order.
func rowOrder(body string) []string {
	var names []string
	for _, part := range strings.Split(body, `data-action-name="`)[1:] {
		names = append(names, part[:strings.Index(part, `"`)])
	}
	return names
}

// Load then save posts the whole scope with the loaded version; reloading
// returns the same order, override and hidden flag.
func TestActionsEditor_SaveRoundTrip(t *testing.T) {
	api := newActionScopeFixture()
	app := &App{grpc: &ControlClient{api: api}}

	loaded := getActionsEditorForm(t, app)
	assert.Contains(t, loaded, `name="expected_version" value="4"`)
	assert.Equal(t, []string{"save", "announce", "stop"}, rowOrder(loaded))
	assert.Contains(t, loaded, `data-editor-dirty="false"`)

	w := postActionsEditor(t, app, actionsDraftForm("4"))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Len(t, api.saveCalls, 1)

	req := api.saveCalls[0]
	assert.Equal(t, "game_config", req.Level)
	assert.Equal(t, int64(3), req.EntityId)
	assert.Equal(t, int64(4), req.ExpectedVersion)
	require.Len(t, req.Inherited, 2, "every inherited row is posted, not a delta")
	require.Len(t, req.OwnActions, 1)
	assert.Equal(t, int64(1), req.Inherited[0].GameActionId)
	assert.Equal(t, int32(1), req.Inherited[0].DisplayOrder)
	require.NotNil(t, req.Inherited[0].OverrideAction)
	assert.Equal(t, "save", req.Inherited[0].OverrideAction.Name, "override keeps the game action's name")
	assert.Equal(t, "save-all flush", req.Inherited[0].OverrideAction.CommandTemplate)
	assert.True(t, req.Inherited[1].Hidden)
	assert.Nil(t, req.Inherited[1].OverrideAction)
	assert.Equal(t, int64(7), req.OwnActions[0].ActionId)
	assert.Equal(t, int32(3), req.OwnActions[0].DisplayOrder)
	require.Len(t, req.OwnActions[0].InputFields, 1)
	assert.Equal(t, "msg", req.OwnActions[0].InputFields[0].Name)
	require.Len(t, req.OwnActions[0].InputFields[0].Options, 1)
	assert.Equal(t, "hi", req.OwnActions[0].InputFields[0].Options[0].Value)

	saved := w.Body.String()
	assert.Contains(t, saved, `name="expected_version" value="5"`)
	assert.Contains(t, saved, `data-editor-dirty="false"`)

	reloaded := getActionsEditorForm(t, app)
	assert.Equal(t, []string{"save", "stop", "announce"}, rowOrder(reloaded))
	assert.Contains(t, reloaded, `data-action-badge="overridden"`)
	assert.Contains(t, reloaded, `data-action-badge="hidden"`)
	assert.Contains(t, reloaded, "save-all flush")
}

// A deleted own action is left out of the save, soft-deleting it.
func TestActionsEditor_DeletedOwnActionOmitted(t *testing.T) {
	api := newActionScopeFixture()
	app := &App{grpc: &ControlClient{api: api}}
	form := actionsDraftForm("4")
	form.Set("row.2.deleted", "true")

	w := postActionsEditor(t, app, form)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Len(t, api.saveCalls, 1)
	assert.Empty(t, api.saveCalls[0].OwnActions)
	assert.Len(t, api.saveCalls[0].Inherited, 2)
}

// The pre-backup guard rejection re-renders the draft with the volume
// names, and nothing is reloaded from the server.
func TestActionsEditor_PreBackupGuardKeepsDraft(t *testing.T) {
	api := newActionScopeFixture()
	st, err := status.New(codes.InvalidArgument, "invalid").WithDetails(&errdetails.BadRequest{
		FieldViolations: []*errdetails.BadRequest_FieldViolation{{
			Field:       "inherited[1].hidden",
			Description: `action "stop" is a pre-backup step of volume(s): world, saves`,
		}},
	})
	require.NoError(t, err)
	api.saveErr = st.Err()
	app := &App{grpc: &ControlClient{api: api}}

	w := postActionsEditor(t, app, actionsDraftForm("4"))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	body := w.Body.String()

	assert.Contains(t, body, "data-editor-validation-errors")
	assert.Contains(t, body, "world, saves")
	assert.Contains(t, body, `data-editor-dirty="true"`)
	assert.Contains(t, body, "data-editor-unsaved-bar")
	assert.Contains(t, body, `name="expected_version" value="4"`)
	// Draft edits survive: override text, posted order, hidden flag.
	assert.Contains(t, body, "save-all flush")
	assert.Equal(t, []string{"save", "stop", "announce"}, rowOrder(body))
	assert.Regexp(t, `name="row\.1\.hidden" value="true" class="[^"]*" checked`, body)
}

// A stale version re-renders the draft plus the newer saved content.
func TestActionsEditor_ConflictKeepsDraftAndShowsCurrent(t *testing.T) {
	api := newActionScopeFixture()
	current := proto.Clone(api.scope).(*manmanpb.ActionScope)
	current.Version = 6
	current.OwnActions[0].CommandTemplate = "broadcast {{ .msg }}"
	st, err := status.New(codes.FailedPrecondition, "stale").WithDetails(&manmanpb.ScopeConflict{
		CurrentVersion: 6,
		SavedBy:        "alice",
		SavedAt:        1764585000,
		CurrentContent: &manmanpb.ScopeConflict_ActionScope{ActionScope: current},
	})
	require.NoError(t, err)
	api.saveErr = st.Err()
	app := &App{grpc: &ControlClient{api: api}}

	w := postActionsEditor(t, app, actionsDraftForm("4"))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	body := w.Body.String()

	assert.Contains(t, body, "data-editor-conflict")
	assert.Contains(t, body, "alice")
	assert.Contains(t, body, "data-editor-conflict-current")
	assert.Contains(t, body, "broadcast {{ .msg }}")
	assert.Contains(t, body, "save-all flush", "draft is kept")
	assert.Contains(t, body, `data-editor-dirty="true"`)
}

// An unreachable API shows Retry, keeps the draft, and the retry re-posts
// the same version.
func TestActionsEditor_SaveFailureShowsRetry(t *testing.T) {
	api := newActionScopeFixture()
	api.saveErr = status.Error(codes.Unavailable, "conn refused")
	app := &App{grpc: &ControlClient{api: api}}

	w := postActionsEditor(t, app, actionsDraftForm("4"))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	body := w.Body.String()

	assert.Contains(t, body, "data-editor-save-failed")
	assert.Contains(t, body, "data-editor-retry")
	assert.Contains(t, body, saveUnreachableMessage)
	assert.Contains(t, body, "save-all flush")
	assert.Contains(t, body, `name="expected_version" value="4"`)

	api.saveErr = nil
	w = postActionsEditor(t, app, actionsDraftForm("4"))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Len(t, api.saveCalls, 2)
	assert.Equal(t, int64(4), api.saveCalls[1].ExpectedVersion)
	assert.NotContains(t, w.Body.String(), "data-editor-save-failed")
	assert.Contains(t, w.Body.String(), `name="expected_version" value="5"`)
}

// Structural ops re-render a dirty draft without saving.
func TestActionsEditor_OpsDoNotSave(t *testing.T) {
	api := newActionScopeFixture()
	app := &App{grpc: &ControlClient{api: api}}
	form := actionsDraftForm("4")
	form.Set("op", "add_action")

	w := postActionsEditor(t, app, form)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Empty(t, api.saveCalls)
	assert.Contains(t, w.Body.String(), `data-editor-dirty="true"`)
	assert.Len(t, rowOrder(w.Body.String()), 4)
}

// After a conflict, "Overwrite with my draft" saves against the newer version.
func TestActionsEditor_ConflictThenOverwriteSaves(t *testing.T) {
	api := newActionScopeFixture()
	st, err := status.New(codes.FailedPrecondition, "stale").WithDetails(&manmanpb.ScopeConflict{CurrentVersion: 6, SavedBy: "alice"})
	require.NoError(t, err)
	api.saveErr = st.Err()
	app := &App{grpc: &ControlClient{api: api}}

	w := postActionsEditor(t, app, actionsDraftForm("4"))
	assert.Contains(t, w.Body.String(), `name="overwrite_version" value="6"`)

	api.saveErr = nil
	form := actionsDraftForm("4")
	form.Set("overwrite_version", "6")
	w = postActionsEditor(t, app, form)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Len(t, api.saveCalls, 2)
	assert.Equal(t, int64(6), api.saveCalls[1].ExpectedVersion)
	assert.Contains(t, w.Body.String(), `data-editor-dirty="false"`)
	assert.NotContains(t, w.Body.String(), "data-editor-conflict")
}

// A draft without a readable version renders 200 with the draft kept.
func TestActionsEditor_MissingVersionKeepsDraft(t *testing.T) {
	api := newActionScopeFixture()
	app := &App{grpc: &ControlClient{api: api}}
	w := postActionsEditor(t, app, actionsDraftForm(""))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Empty(t, api.saveCalls)
	assert.Contains(t, w.Body.String(), "data-editor-save-failed")
	assert.Contains(t, w.Body.String(), "save-all flush")
}

// The shared list's reorder and add ops re-render the draft, select the
// moved or added row, and save nothing.
func TestActionsEditor_ListOpsSelectRow(t *testing.T) {
	api := newActionScopeFixture()
	app := &App{grpc: &ControlClient{api: api}}

	form := actionsDraftForm("4")
	form.Set("op", "action:up:2")
	w := postActionsEditor(t, app, form)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	body := w.Body.String()
	assert.Equal(t, []string{"save", "announce", "stop"}, rowOrder(body))
	assert.Contains(t, body, `name="selected" value="action-1"`)
	assert.Contains(t, body, `data-editor-dirty="true"`)

	form = actionsDraftForm("4")
	form.Set("op", "action:add")
	form.Set("selected", "action-0")
	w = postActionsEditor(t, app, form)
	body = w.Body.String()
	assert.Len(t, rowOrder(body), 4)
	assert.Contains(t, body, `name="selected" value="action-3"`)

	// A field op keeps the edited row selected.
	form = actionsDraftForm("4")
	form.Set("op", "add_field:2")
	w = postActionsEditor(t, app, form)
	assert.Contains(t, w.Body.String(), `name="selected" value="action-2"`)
	assert.Contains(t, w.Body.String(), `name="row.2.f.1.name"`)

	assert.Empty(t, api.saveCalls)
}

// A template using a parameter the action does not define blocks the save
// and keeps the draft, with the error in the red unsaved bar.
func TestActionsEditor_UndefinedTemplateParamBlocksSave(t *testing.T) {
	api := newActionScopeFixture()
	app := &App{grpc: &ControlClient{api: api}}
	form := actionsDraftForm("4")
	form.Set("row.2.a.command_template", "say {{ .msg }} {{ .who }}")
	form.Set("selected", "action-2")

	w := postActionsEditor(t, app, form)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	body := w.Body.String()
	assert.Empty(t, api.saveCalls)
	assert.Contains(t, body, "{{ .who }} is not a parameter")
	assert.Contains(t, body, "border-error bg-error/10")
	assert.Contains(t, body, "data-editor-save disabled")
	assert.Contains(t, body, `data-editor-dirty="true"`)
	assert.Contains(t, body, `value="say {{ .msg }} {{ .who }}"`)
	assert.Contains(t, body, `name="selected" value="action-2"`)

	// Fixing it saves.
	form.Set("row.2.a.command_template", "say {{ .msg }}")
	w = postActionsEditor(t, app, form)
	require.Len(t, api.saveCalls, 1)
	assert.Contains(t, w.Body.String(), `data-editor-dirty="false"`)
}

// A save response swaps the header's version label out of band.
func TestActionsEditor_SaveSwapsVersionLabel(t *testing.T) {
	api := newActionScopeFixture()
	app := &App{grpc: &ControlClient{api: api}}
	w := postActionsEditor(t, app, actionsDraftForm("4"))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Regexp(t, `id="actions-editor-version"[^>]*hx-swap-oob="true"[^>]*>\s*v5`, w.Body.String())
}
