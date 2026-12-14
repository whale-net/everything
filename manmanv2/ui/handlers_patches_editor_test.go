package main

import (
	"context"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	manmanpb "github.com/whale-net/everything/manmanv2/protos"
)

// fakePatchesEditorAPIClient serves one game (1), config (3), deployment
// (7 on server 2) and two config files, and records patch scope saves.
type fakePatchesEditorAPIClient struct {
	manmanpb.ManManAPIClient

	scope     *manmanpb.ConfigurationPatchScope
	getErr    error
	saveErr   error
	warnings  []string
	getCalls  []*manmanpb.GetConfigurationPatchScopeRequest
	saveCalls []*manmanpb.SaveConfigurationPatchScopeRequest
}

func (f *fakePatchesEditorAPIClient) GetGame(ctx context.Context, in *manmanpb.GetGameRequest, opts ...grpc.CallOption) (*manmanpb.GetGameResponse, error) {
	return &manmanpb.GetGameResponse{Game: &manmanpb.Game{GameId: 1, Name: "Valheim"}}, nil
}

func (f *fakePatchesEditorAPIClient) GetGameConfig(ctx context.Context, in *manmanpb.GetGameConfigRequest, opts ...grpc.CallOption) (*manmanpb.GetGameConfigResponse, error) {
	if in.ConfigId != 3 {
		return nil, status.Error(codes.NotFound, "no config")
	}
	return &manmanpb.GetGameConfigResponse{Config: &manmanpb.GameConfig{ConfigId: 3, GameId: 1, Name: "vanilla"}}, nil
}

func (f *fakePatchesEditorAPIClient) GetServerGameConfig(ctx context.Context, in *manmanpb.GetServerGameConfigRequest, opts ...grpc.CallOption) (*manmanpb.GetServerGameConfigResponse, error) {
	if in.ServerGameConfigId != 7 {
		return nil, status.Error(codes.NotFound, "no deployment")
	}
	return &manmanpb.GetServerGameConfigResponse{Config: &manmanpb.ServerGameConfig{ServerGameConfigId: 7, ServerId: 2, GameConfigId: 3}}, nil
}

func (f *fakePatchesEditorAPIClient) GetServer(ctx context.Context, in *manmanpb.GetServerRequest, opts ...grpc.CallOption) (*manmanpb.GetServerResponse, error) {
	return &manmanpb.GetServerResponse{Server: &manmanpb.Server{ServerId: 2, Name: "host-01"}}, nil
}

func (f *fakePatchesEditorAPIClient) ListConfigurationStrategies(ctx context.Context, in *manmanpb.ListConfigurationStrategiesRequest, opts ...grpc.CallOption) (*manmanpb.ListConfigurationStrategiesResponse, error) {
	return &manmanpb.ListConfigurationStrategiesResponse{Strategies: []*manmanpb.ConfigurationStrategy{
		{StrategyId: 31, GameId: 1, Name: "Server settings", StrategyType: "file_json", TargetPath: "/config/settings.json", ApplyOrder: 1},
		{StrategyId: 32, GameId: 1, Name: "World", StrategyType: "file_yaml", TargetPath: "/config/world.yaml", ApplyOrder: 2},
		{StrategyId: 40, GameId: 1, Name: "Env", StrategyType: "env_vars", ApplyOrder: 3},
	}}, nil
}

func (f *fakePatchesEditorAPIClient) ListGameConfigVolumes(ctx context.Context, in *manmanpb.ListGameConfigVolumesRequest, opts ...grpc.CallOption) (*manmanpb.ListGameConfigVolumesResponse, error) {
	return &manmanpb.ListGameConfigVolumesResponse{Volumes: []*manmanpb.GameConfigVolume{
		{VolumeId: 9, ConfigId: 3, Name: "world", ContainerPath: "/data"},
	}}, nil
}

func (f *fakePatchesEditorAPIClient) GetConfigurationPatchScope(ctx context.Context, in *manmanpb.GetConfigurationPatchScopeRequest, opts ...grpc.CallOption) (*manmanpb.GetConfigurationPatchScopeResponse, error) {
	f.getCalls = append(f.getCalls, in)
	if f.getErr != nil {
		return nil, f.getErr
	}
	return &manmanpb.GetConfigurationPatchScopeResponse{Scope: f.scope}, nil
}

func (f *fakePatchesEditorAPIClient) SaveConfigurationPatchScope(ctx context.Context, in *manmanpb.SaveConfigurationPatchScopeRequest, opts ...grpc.CallOption) (*manmanpb.SaveConfigurationPatchScopeResponse, error) {
	f.saveCalls = append(f.saveCalls, in)
	if f.saveErr != nil {
		return nil, f.saveErr
	}
	f.scope = &manmanpb.ConfigurationPatchScope{
		StrategyId: in.StrategyId,
		Level:      in.Level,
		EntityId:   in.EntityId,
		Version:    in.ExpectedVersion + 1,
	}
	for i, p := range in.Patches {
		saved := &manmanpb.ScopedConfigurationPatch{
			PatchId: p.PatchId, PatchContent: p.PatchContent, PatchFormat: p.PatchFormat, PatchOrder: p.PatchOrder,
			Disabled: p.Disabled, Label: p.Label, VolumeId: p.VolumeId, PathOverride: p.PathOverride,
		}
		if saved.PatchId == 0 {
			saved.PatchId = int64(100 + i)
		}
		f.scope.Patches = append(f.scope.Patches, saved)
	}
	return &manmanpb.SaveConfigurationPatchScopeResponse{Scope: f.scope, Warnings: f.warnings}, nil
}

func newPatchesEditorFake() *fakePatchesEditorAPIClient {
	return &fakePatchesEditorAPIClient{scope: &manmanpb.ConfigurationPatchScope{
		StrategyId: 31, Level: "game_config", EntityId: 3, Version: 4,
		Patches: []*manmanpb.ScopedConfigurationPatch{
			{PatchId: 5, PatchContent: "{\"a\": 1}", PatchOrder: 1, Label: "first"},
		},
	}}
}

func patchesEditorApp(api *fakePatchesEditorAPIClient) *App {
	return &App{grpc: &ControlClient{api: api}}
}

// patchForm is a one-patch draft as the editor form posts it.
func patchForm(content string) url.Values {
	return url.Values{
		"expected_version":        {"4"},
		"patch_count":             {"1"},
		"patches.0.id":            {"5"},
		"patches.0.format":        {""},
		"patches.0.order":         {"1"},
		"patches.0.label":         {"first"},
		"patches.0.volume_id":     {"9"},
		"patches.0.path_override": {"cfg/settings.json"},
		"patches.0.content":       {content},
	}
}

func postConfigPatches(t *testing.T, app *App, strategy string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/games/1/configs/3/patches/"+strategy, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	w := httptest.NewRecorder()
	app.handleConfigPatchesEditor(w, req, "1", "3", strategy)
	return w
}

// textareaContent is the exact content a rendered textarea holds.
func textareaContent(t *testing.T, body string, name string) string {
	t.Helper()
	start := strings.Index(body, `<textarea name="`+name+`"`)
	require.GreaterOrEqual(t, start, 0, "textarea %s missing: %s", name, body)
	open := strings.Index(body[start:], ">")
	end := strings.Index(body[start:], "</textarea>")
	raw := body[start+open+1 : start+end]
	// The HTML parser drops the first newline after <textarea>.
	return html.UnescapeString(strings.TrimPrefix(raw, "\n"))
}

func TestPatchesEditor_GetLoadsConfigScope(t *testing.T) {
	api := newPatchesEditorFake()
	api.scope.Patches[0].PatchContent = "\n  {\"a\": 1}\n\t "
	req := httptest.NewRequest(http.MethodGet, "/games/1/configs/3/patches/31", nil)
	req.Header.Set("HX-Request", "true")
	w := httptest.NewRecorder()
	patchesEditorApp(api).handleConfigPatchesEditor(w, req, "1", "3", "31")

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Len(t, api.getCalls, 1)
	assert.Equal(t, int64(31), api.getCalls[0].StrategyId)
	assert.Equal(t, "game_config", api.getCalls[0].Level)
	assert.Equal(t, int64(3), api.getCalls[0].EntityId)
	body := w.Body.String()
	assert.Equal(t, "\n  {\"a\": 1}\n\t ", textareaContent(t, body, "patches.0.content"))
	assert.Contains(t, body, `name="expected_version" value="4"`)
	assert.Contains(t, body, `data-editor-dirty="false"`)
}

func TestPatchesEditor_DefaultsToFirstFile(t *testing.T) {
	api := newPatchesEditorFake()
	req := httptest.NewRequest(http.MethodGet, "/games/1/configs/3/patches", nil)
	w := httptest.NewRecorder()
	patchesEditorApp(api).handleConfigPatchesEditor(w, req, "1", "3", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Len(t, api.getCalls, 1)
	assert.Equal(t, int64(31), api.getCalls[0].StrategyId)
}

func TestPatchesEditor_UnknownFileIs404(t *testing.T) {
	api := newPatchesEditorFake()
	req := httptest.NewRequest(http.MethodGet, "/games/1/configs/3/patches/40", nil)
	w := httptest.NewRecorder()
	// 40 is an env_vars strategy, not a config file.
	patchesEditorApp(api).handleConfigPatchesEditor(w, req, "1", "3", "40")
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestPatchesEditor_SaveRoundTripsContentByteForByte(t *testing.T) {
	api := newPatchesEditorFake()
	app := patchesEditorApp(api)
	content := "\n\n  {\"a\": 1,\n   \"b\": \"x  \"}  \n\t\n"

	w := postConfigPatches(t, app, "31", patchForm(content))

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Len(t, api.saveCalls, 1)
	save := api.saveCalls[0]
	assert.Equal(t, int64(31), save.StrategyId)
	assert.Equal(t, "game_config", save.Level)
	assert.Equal(t, int64(3), save.EntityId)
	assert.Equal(t, int64(4), save.ExpectedVersion, "the draft's version must be posted")
	require.Len(t, save.Patches, 1)
	p := save.Patches[0]
	assert.Equal(t, content, p.PatchContent)
	assert.Equal(t, int64(5), p.PatchId)
	assert.Equal(t, int32(1), p.PatchOrder)
	assert.Equal(t, "first", p.Label)
	assert.Equal(t, int64(9), p.VolumeId)
	assert.Equal(t, "cfg/settings.json", p.PathOverride)

	body := w.Body.String()
	assert.Equal(t, content, textareaContent(t, body, "patches.0.content"), "saved content must re-render unchanged")
	assert.Contains(t, body, `name="expected_version" value="5"`)
	assert.Contains(t, body, `data-editor-dirty="false"`)

	// Reloading returns the same bytes.
	req := httptest.NewRequest(http.MethodGet, "/games/1/configs/3/patches/31", nil)
	req.Header.Set("HX-Request", "true")
	rw := httptest.NewRecorder()
	app.handleConfigPatchesEditor(rw, req, "1", "3", "31")
	assert.Equal(t, content, textareaContent(t, rw.Body.String(), "patches.0.content"))
}

func TestPatchesEditor_SaveFoldsBrowserCRLFUnlessLoadedWithCRLF(t *testing.T) {
	api := newPatchesEditorFake()
	app := patchesEditorApp(api)

	postConfigPatches(t, app, "31", patchForm("{\r\n\"a\": 1\r\n}"))
	require.Len(t, api.saveCalls, 1)
	assert.Equal(t, "{\n\"a\": 1\n}", api.saveCalls[0].Patches[0].PatchContent)

	form := patchForm("{\r\n\"a\": 1\r\n}")
	form.Set("patches.0.crlf", "true")
	postConfigPatches(t, app, "31", form)
	require.Len(t, api.saveCalls, 2)
	assert.Equal(t, "{\r\n\"a\": 1\r\n}", api.saveCalls[1].Patches[0].PatchContent)
}

func TestPatchesEditor_SaveOmitsDeletedPatches(t *testing.T) {
	api := newPatchesEditorFake()
	form := patchForm("{}")
	form.Set("patch_count", "2")
	form.Set("patches.1.id", "6")
	form.Set("patches.1.order", "2")
	form.Set("patches.1.content", "{\"gone\": true}")
	form.Set("patches.1.remove", "true")
	postConfigPatches(t, patchesEditorApp(api), "31", form)
	require.Len(t, api.saveCalls, 1)
	require.Len(t, api.saveCalls[0].Patches, 1)
	assert.Equal(t, int64(5), api.saveCalls[0].Patches[0].PatchId)
}

func TestPatchesEditor_DeploymentLevelSavesDeploymentScope(t *testing.T) {
	api := newPatchesEditorFake()
	form := patchForm("{}")
	req := httptest.NewRequest(http.MethodPost, "/deployments/7/patches/31", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	w := httptest.NewRecorder()
	patchesEditorApp(api).handleDeploymentPatchesEditor(w, req, "7", "31")

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Len(t, api.saveCalls, 1)
	assert.Equal(t, "server_game_config", api.saveCalls[0].Level)
	assert.Equal(t, int64(7), api.saveCalls[0].EntityId)
	assert.Contains(t, w.Body.String(), `hx-post="/deployments/7/patches/31"`)
}

func TestPatchesEditor_InvalidJSONKeepsDraftAndSkipsSave(t *testing.T) {
	api := newPatchesEditorFake()
	content := "  {\"a\": 1,  \n"
	w := postConfigPatches(t, patchesEditorApp(api), "31", patchForm(content))

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Empty(t, api.saveCalls, "an unparseable patch must not be sent")
	body := w.Body.String()
	assert.Equal(t, content, textareaContent(t, body, "patches.0.content"))
	assert.Contains(t, body, "data-editor-validation-errors")
	assert.Contains(t, body, "patch 1 is not valid JSON")
	assert.Contains(t, body, `data-editor-dirty="true"`)
	assert.Regexp(t, `<button[^>]*data-editor-save[^>]*disabled`, body)
	assert.Contains(t, body, `name="expected_version" value="4"`)
}

func TestPatchesEditor_DisabledInvalidPatchIsNotParseChecked(t *testing.T) {
	api := newPatchesEditorFake()
	form := patchForm("{not json")
	form.Set("patches.0.disabled", "true")
	postConfigPatches(t, patchesEditorApp(api), "31", form)
	require.Len(t, api.saveCalls, 1)
	assert.True(t, api.saveCalls[0].Patches[0].Disabled)
}

func TestPatchesEditor_InvalidYAMLKeepsDraft(t *testing.T) {
	api := newPatchesEditorFake()
	content := "a: [1, 2\n"
	w := postConfigPatches(t, patchesEditorApp(api), "32", patchForm(content))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Empty(t, api.saveCalls)
	assert.Contains(t, w.Body.String(), "patch 1 is not valid YAML")
	assert.Equal(t, content, textareaContent(t, w.Body.String(), "patches.0.content"))
}

func TestPatchesEditor_ConflictKeepsDraftAndShowsCurrent(t *testing.T) {
	api := newPatchesEditorFake()
	savedAt := time.Date(2026, 12, 1, 10, 30, 0, 0, time.UTC)
	st, err := status.New(codes.FailedPrecondition, "stale").WithDetails(&manmanpb.ScopeConflict{
		CurrentVersion: 6,
		SavedBy:        "alice",
		SavedAt:        savedAt.Unix(),
		CurrentContent: &manmanpb.ScopeConflict_PatchScope{PatchScope: &manmanpb.ConfigurationPatchScope{
			Version: 6,
			Patches: []*manmanpb.ScopedConfigurationPatch{{PatchId: 5, PatchContent: `{"theirs": true}`, PatchOrder: 1, Label: "first"}},
		}},
	})
	require.NoError(t, err)
	api.saveErr = st.Err()
	content := "  {\"mine\": true}\n"

	w := postConfigPatches(t, patchesEditorApp(api), "31", patchForm(content))

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Len(t, api.saveCalls, 1)
	body := w.Body.String()
	assert.Equal(t, content, textareaContent(t, body, "patches.0.content"), "draft must be kept")
	assert.Contains(t, body, "data-editor-conflict")
	assert.Contains(t, body, "alice")
	assert.Contains(t, body, "v6")
	assert.Contains(t, body, html.EscapeString(`{"theirs": true}`))
	assert.Contains(t, body, `name="expected_version" value="4"`, "draft keeps its own version")
	assert.Contains(t, body, `data-editor-dirty="true"`)
}

func TestPatchesEditor_SaveFailureShowsRetryAndKeepsDraft(t *testing.T) {
	api := newPatchesEditorFake()
	api.saveErr = status.Error(codes.Unavailable, "connection refused")
	content := "{\"a\": 2}\n  "

	w := postConfigPatches(t, patchesEditorApp(api), "31", patchForm(content))

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	body := w.Body.String()
	assert.Contains(t, body, "data-editor-save-failed")
	assert.Contains(t, body, "data-editor-retry")
	assert.Contains(t, body, saveUnreachableMessage)
	assert.Equal(t, content, textareaContent(t, body, "patches.0.content"))
	assert.Contains(t, body, `name="expected_version" value="4"`)
	assert.Contains(t, body, `data-editor-dirty="true"`)
}

func TestPatchesEditor_ServerFieldViolationsAndWarningsRender(t *testing.T) {
	api := newPatchesEditorFake()
	st, err := status.New(codes.InvalidArgument, "invalid").WithDetails(&errdetails.BadRequest{
		FieldViolations: []*errdetails.BadRequest_FieldViolation{
			{Field: "patches[0].volume_id", Description: "patches of one file must target the same volume"},
		},
	})
	require.NoError(t, err)
	api.saveErr = st.Err()
	w := postConfigPatches(t, patchesEditorApp(api), "31", patchForm("{}"))
	body := w.Body.String()
	assert.Contains(t, body, "patches.0.volume_id")
	assert.NotContains(t, body, "patches[0].volume_id")
	assert.Contains(t, body, "patches of one file must target the same volume")
	assert.Contains(t, body, `data-editor-dirty="true"`)

	api.saveErr = nil
	api.warnings = []string{"key \"zzz\" is not in the base template"}
	w = postConfigPatches(t, patchesEditorApp(api), "31", patchForm(`{"zzz": 1}`))
	body = w.Body.String()
	assert.Contains(t, body, "data-editor-validation-warnings")
	assert.Contains(t, body, html.EscapeString(`key "zzz" is not in the base template`))
	assert.Contains(t, body, `data-editor-dirty="false"`)
}

func TestPatchesEditor_AddPatchAppendsDraftRowWithoutSaving(t *testing.T) {
	api := newPatchesEditorFake()
	form := patchForm("{}")
	form.Set("op", "add")
	w := postConfigPatches(t, patchesEditorApp(api), "31", form)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Empty(t, api.saveCalls)
	body := w.Body.String()
	assert.Contains(t, body, `name="patch_count" value="2"`)
	assert.Contains(t, body, `name="patches.1.order" value="2"`)
	assert.Contains(t, body, `data-editor-dirty="true"`)
}

func TestPatchesEditor_ParseErrorNamesTheContentInput(t *testing.T) {
	api := newPatchesEditorFake()
	w := postConfigPatches(t, patchesEditorApp(api), "31", patchForm("{not json"))
	body := w.Body.String()
	assert.Contains(t, body, `<span class="font-mono">patches.0.content</span>`)
	assert.Contains(t, body, `name="patches.0.content"`)
}

func TestPatchesEditor_ServerViolationIndexSkipsRemovedRows(t *testing.T) {
	api := newPatchesEditorFake()
	st, err := status.New(codes.InvalidArgument, "invalid").WithDetails(&errdetails.BadRequest{
		FieldViolations: []*errdetails.BadRequest_FieldViolation{
			{Field: "patches[0].patch_content", Description: "bad content"},
		},
	})
	require.NoError(t, err)
	api.saveErr = st.Err()
	form := patchForm("{}")
	form.Set("patch_count", "2")
	form.Set("patches.0.remove", "true")
	form.Set("patches.1.id", "0")
	form.Set("patches.1.order", "2")
	form.Set("patches.1.content", "{}")
	w := postConfigPatches(t, patchesEditorApp(api), "31", form)
	assert.Contains(t, w.Body.String(), `<span class="font-mono">patches.1.content</span>`)
}

func TestPatchesEditor_PreloadFailureStillSaves(t *testing.T) {
	api := newPatchesEditorFake()
	api.getErr = status.Error(codes.Unavailable, "down")
	w := postConfigPatches(t, patchesEditorApp(api), "31", patchForm(`{"a": 2}`))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Len(t, api.saveCalls, 1)
	assert.Equal(t, int64(4), api.saveCalls[0].ExpectedVersion)
	body := w.Body.String()
	assert.Contains(t, body, `name="expected_version" value="5"`)
	assert.Contains(t, body, `data-editor-dirty="false"`)
}

func TestPatchesEditor_APIErrorAndBadVersionKeepDraft(t *testing.T) {
	api := newPatchesEditorFake()
	api.saveErr = status.Error(codes.Internal, "db exploded")
	w := postConfigPatches(t, patchesEditorApp(api), "31", patchForm(`{"kept": true}`))
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "db exploded")
	assert.Equal(t, `{"kept": true}`, textareaContent(t, w.Body.String(), "patches.0.content"))

	api.saveErr = nil
	form := patchForm(`{"kept": true}`)
	form.Set("expected_version", "")
	w = postConfigPatches(t, patchesEditorApp(api), "31", form)
	require.Equal(t, http.StatusOK, w.Code)
	assert.Len(t, api.saveCalls, 1, "a draft without a version is not saved")
	assert.Contains(t, w.Body.String(), "data-editor-save-failed")
	assert.Equal(t, `{"kept": true}`, textareaContent(t, w.Body.String(), "patches.0.content"))
}

func TestPatchesEditor_ConflictThenOverwriteSaves(t *testing.T) {
	api := newPatchesEditorFake()
	st, err := status.New(codes.FailedPrecondition, "stale").WithDetails(&manmanpb.ScopeConflict{CurrentVersion: 6, SavedBy: "alice"})
	require.NoError(t, err)
	api.saveErr = st.Err()
	w := postConfigPatches(t, patchesEditorApp(api), "31", patchForm(`{"mine": 1}`))
	body := w.Body.String()
	assert.Contains(t, body, `name="overwrite_version" value="6"`)
	assert.Contains(t, body, `name="expected_version" value="4"`)

	api.saveErr = nil
	form := patchForm(`{"mine": 1}`)
	form.Set("overwrite_version", "6")
	w = postConfigPatches(t, patchesEditorApp(api), "31", form)
	require.Len(t, api.saveCalls, 2)
	assert.Equal(t, int64(6), api.saveCalls[1].ExpectedVersion)
	assert.Contains(t, w.Body.String(), `name="expected_version" value="7"`)
	assert.Contains(t, w.Body.String(), `data-editor-dirty="false"`)
}
