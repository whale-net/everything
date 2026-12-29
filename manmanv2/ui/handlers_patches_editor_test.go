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

	scope *manmanpb.ConfigurationPatchScope
	// levelScopes overrides scope per level ("game_config", ...).
	levelScopes map[string]*manmanpb.ConfigurationPatchScope
	strategies  []*manmanpb.ConfigurationStrategy
	patches     []*manmanpb.ConfigurationPatch
	sessions    []*manmanpb.Session
	deployments []*manmanpb.ServerGameConfig
	getErr      error
	saveErr     error
	warnings    []string
	getCalls    []*manmanpb.GetConfigurationPatchScopeRequest
	saveCalls   []*manmanpb.SaveConfigurationPatchScopeRequest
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

func (f *fakePatchesEditorAPIClient) ListConfigurationPatches(ctx context.Context, in *manmanpb.ListConfigurationPatchesRequest, opts ...grpc.CallOption) (*manmanpb.ListConfigurationPatchesResponse, error) {
	var out []*manmanpb.ConfigurationPatch
	for _, p := range f.patches {
		if (in.StrategyId != nil && p.StrategyId != *in.StrategyId) || (in.PatchLevel != nil && p.PatchLevel != *in.PatchLevel) || (in.EntityId != nil && p.EntityId != *in.EntityId) {
			continue
		}
		out = append(out, p)
	}
	return &manmanpb.ListConfigurationPatchesResponse{Patches: out}, nil
}

func (f *fakePatchesEditorAPIClient) ListSessions(ctx context.Context, in *manmanpb.ListSessionsRequest, opts ...grpc.CallOption) (*manmanpb.ListSessionsResponse, error) {
	var out []*manmanpb.Session
	for _, s := range f.sessions {
		if in.ServerGameConfigId != 0 && s.ServerGameConfigId != in.ServerGameConfigId {
			continue
		}
		if in.LiveOnly && s.Status != "running" && s.Status != "starting" {
			continue
		}
		out = append(out, s)
	}
	return &manmanpb.ListSessionsResponse{Sessions: out}, nil
}

func (f *fakePatchesEditorAPIClient) ListServerGameConfigs(ctx context.Context, in *manmanpb.ListServerGameConfigsRequest, opts ...grpc.CallOption) (*manmanpb.ListServerGameConfigsResponse, error) {
	return &manmanpb.ListServerGameConfigsResponse{Configs: f.deployments}, nil
}

func (f *fakePatchesEditorAPIClient) ListServers(ctx context.Context, in *manmanpb.ListServersRequest, opts ...grpc.CallOption) (*manmanpb.ListServersResponse, error) {
	return &manmanpb.ListServersResponse{Servers: []*manmanpb.Server{{ServerId: 2, Name: "host-01"}, {ServerId: 4, Name: "host-04"}}}, nil
}

func (f *fakePatchesEditorAPIClient) ListBackupConfigs(ctx context.Context, in *manmanpb.ListBackupConfigsRequest, opts ...grpc.CallOption) (*manmanpb.ListBackupConfigsResponse, error) {
	return &manmanpb.ListBackupConfigsResponse{}, nil
}

func (f *fakePatchesEditorAPIClient) ListBackups(ctx context.Context, in *manmanpb.ListBackupsRequest, opts ...grpc.CallOption) (*manmanpb.ListBackupsResponse, error) {
	return &manmanpb.ListBackupsResponse{}, nil
}

func (f *fakePatchesEditorAPIClient) ListConfigurationStrategies(ctx context.Context, in *manmanpb.ListConfigurationStrategiesRequest, opts ...grpc.CallOption) (*manmanpb.ListConfigurationStrategiesResponse, error) {
	if f.strategies != nil {
		return &manmanpb.ListConfigurationStrategiesResponse{Strategies: f.strategies}, nil
	}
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
	if sc, ok := f.levelScopes[in.Level]; ok {
		return &manmanpb.GetConfigurationPatchScopeResponse{Scope: sc}, nil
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
	// The volume is picked once per file, so its error names that select.
	assert.Contains(t, body, `<span class="font-mono">volume_id</span>`)
	assert.Contains(t, body, `name="volume_id"`)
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

// propertiesPatchesFake serves server.properties (strategy 50) with two
// config patches: one plain key=value, one with a comment line.
func propertiesPatchesFake() *fakePatchesEditorAPIClient {
	api := newPatchesEditorFake()
	api.strategies = []*manmanpb.ConfigurationStrategy{
		{StrategyId: 50, GameId: 1, Name: "server.properties", StrategyType: "file_properties", TargetPath: "/data/server.properties", BaseTemplate: "level-name=world\nmax-players=10\n", ApplyOrder: 1},
		{StrategyId: 51, GameId: 1, Name: "ops.json", StrategyType: "file_json", TargetPath: "/data/ops.json", BaseTemplate: "[]", ApplyOrder: 2},
		{StrategyId: 52, GameId: 1, Name: "motd.yml", StrategyType: "file_yaml", TargetPath: "/plugins/motd.yml", ApplyOrder: 3},
	}
	api.scope = &manmanpb.ConfigurationPatchScope{
		StrategyId: 50, Level: "game_config", EntityId: 3, Version: 7,
		Patches: []*manmanpb.ScopedConfigurationPatch{
			{PatchId: 1, PatchContent: "difficulty=hard\nmax-players=20", PatchOrder: 10, Label: "Base", VolumeId: 9},
			{PatchId: 2, PatchContent: "# bigger\nmax-players=40\n", PatchOrder: 20, VolumeId: 9},
		},
	}
	return api
}

func getPatches(t *testing.T, app *App, url string, htmx bool, serve func(w http.ResponseWriter, r *http.Request)) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, url, nil)
	if htmx {
		req.Header.Set("HX-Request", "true")
	}
	w := httptest.NewRecorder()
	serve(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	return w.Body.String()
}

func getConfigPatches(t *testing.T, app *App, strategy string, htmx bool) string {
	return getPatches(t, app, "/games/1/configs/3/patches/"+strategy, htmx, func(w http.ResponseWriter, r *http.Request) {
		app.handleConfigPatchesEditor(w, r, "1", "3", strategy)
	})
}

func getDeploymentPatches(t *testing.T, app *App, strategy string, htmx bool) string {
	return getPatches(t, app, "/deployments/7/patches/"+strategy, htmx, func(w http.ResponseWriter, r *http.Request) {
		app.handleDeploymentPatchesEditor(w, r, "7", strategy)
	})
}

// section is body from the first marker to the next end marker.
func section(t *testing.T, body, start, end string) string {
	t.Helper()
	i := strings.Index(body, start)
	require.GreaterOrEqual(t, i, 0, "%s missing", start)
	j := strings.Index(body[i:], end)
	require.GreaterOrEqual(t, j, 0, "%s not closed", start)
	return body[i : i+j]
}

func TestPatchesEditor_PropertiesPatchesEditAsKeyRows(t *testing.T) {
	api := propertiesPatchesFake()
	body := getConfigPatches(t, patchesEditorApp(api), "50", true)

	// Plain key=value lines open as rows; the commented patch stays text.
	assert.Contains(t, body, `name="patches.0.mode" value="rows"`)
	assert.Contains(t, body, `name="patches.0.rows.0.key" value="difficulty"`)
	assert.Contains(t, body, `name="patches.0.rows.1.value" value="20"`)
	assert.NotContains(t, body, `name="patches.0.content"`)
	assert.NotContains(t, body, `name="patches.1.mode"`)
	assert.Equal(t, "# bigger\nmax-players=40\n", textareaContent(t, body, "patches.1.content"))
	assert.Regexp(t, `value="mode:1:rows"[^>]*disabled`, body, "Rows is offered only for plain key=value text")
}

func TestPatchesEditor_KeyRowsSaveAsKeyValueLines(t *testing.T) {
	api := propertiesPatchesFake()
	form := url.Values{
		"expected_version":       {"7"},
		"volume_id":              {"9"},
		"patch_count":            {"1"},
		"patches.0.id":           {"1"},
		"patches.0.order":        {"10"},
		"patches.0.mode":         {"rows"},
		"patches.0.row_count":    {"3"},
		"patches.0.trailing_nl":  {"true"},
		"patches.0.rows.0.key":   {"difficulty"},
		"patches.0.rows.0.value": {"normal"},
		"patches.0.rows.1.key":   {""},
		"patches.0.rows.1.value": {""},
		"patches.0.rows.2.key":   {"pvp"},
		"patches.0.rows.2.value": {"true"},
	}
	w := postConfigPatches(t, patchesEditorApp(api), "50", form)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Len(t, api.saveCalls, 1)
	p := api.saveCalls[0].Patches[0]
	assert.Equal(t, "difficulty=normal\npvp=true\n", p.PatchContent, "blank rows are dropped, the trailing newline kept")
	assert.Equal(t, int64(9), p.VolumeId)
}

func TestPatchesEditor_KeyRowOpsAndModeSwitchKeepTheDraft(t *testing.T) {
	api := propertiesPatchesFake()
	base := url.Values{
		"expected_version":       {"7"},
		"patch_count":            {"1"},
		"patches.0.id":           {"1"},
		"patches.0.order":        {"10"},
		"patches.0.mode":         {"rows"},
		"patches.0.row_count":    {"1"},
		"patches.0.rows.0.key":   {"difficulty"},
		"patches.0.rows.0.value": {"peaceful"},
	}
	with := func(op string) url.Values {
		f := url.Values{}
		for k, v := range base {
			f[k] = v
		}
		f.Set("op", op)
		return f
	}

	body := postConfigPatches(t, patchesEditorApp(api), "50", with("patch.0.row:add")).Body.String()
	assert.Contains(t, body, `name="patches.0.row_count" value="2"`)
	assert.Contains(t, body, `name="patches.0.rows.0.value" value="peaceful"`)
	assert.Contains(t, body, `data-editor-dirty="true"`)

	body = postConfigPatches(t, patchesEditorApp(api), "50", with("patch.0.row:remove:0")).Body.String()
	assert.Contains(t, body, `name="patches.0.row_count" value="0"`)

	body = postConfigPatches(t, patchesEditorApp(api), "50", with("mode:0:text")).Body.String()
	assert.Equal(t, "difficulty=peaceful", textareaContent(t, body, "patches.0.content"))
	assert.NotContains(t, body, `name="patches.0.mode"`)
	assert.Empty(t, api.saveCalls, "draft ops never save")
}

func TestPatchesEditor_MoveSwapsApplyOrderWithoutSaving(t *testing.T) {
	api := propertiesPatchesFake()
	form := url.Values{
		"expected_version":  {"7"},
		"patch_count":       {"2"},
		"patches.0.id":      {"1"},
		"patches.0.order":   {"10"},
		"patches.0.content": {"a=1"},
		"patches.1.id":      {"2"},
		"patches.1.order":   {"20"},
		"patches.1.content": {"b=2"},
		"op":                {"patch:down:0"},
	}
	body := postConfigPatches(t, patchesEditorApp(api), "50", form).Body.String()
	assert.Empty(t, api.saveCalls)
	assert.Contains(t, body, `name="patches.0.id" value="2"`)
	assert.Contains(t, body, `name="patches.0.order" value="10"`)
	assert.Contains(t, body, `name="patches.1.id" value="1"`)
	assert.Contains(t, body, `name="patches.1.order" value="20"`)
	assert.Contains(t, body, `name="selected" value="patch-1"`, "the moved patch stays selected")
}

func TestPatchesEditor_PreviewNamesThePatchBehindEachLine(t *testing.T) {
	api := propertiesPatchesFake()
	body := getConfigPatches(t, patchesEditorApp(api), "50", true)
	preview := section(t, body, "data-patches-preview", "</table>")
	// Keys are sorted; base keys stay unmarked and the last writer wins.
	assert.Regexp(t, `(?s)data-preview-line="1">.*?P1</span></td><td[^>]*>difficulty=hard<`, preview)
	assert.Regexp(t, `data-preview-line="2"><td[^>]*>2</td><td[^>]*></td><td[^>]*>level-name=world<`, preview)
	assert.Regexp(t, `(?s)data-preview-line="3">.*?P2</span></td><td[^>]*>max-players=40<`, preview)
	assert.NotContains(t, preview, "max-players=20")
}

func TestPatchesEditor_JSONPreviewAppliesOpsAndSkipsInvalidPatches(t *testing.T) {
	api := propertiesPatchesFake()
	api.scope = &manmanpb.ConfigurationPatchScope{StrategyId: 51, Level: "game_config", EntityId: 3, Version: 2,
		Patches: []*manmanpb.ScopedConfigurationPatch{
			{PatchId: 1, PatchFormat: "json_patch", PatchContent: `[{"op": "add", "path": "/-", "value": {"name": "Steve"}}]`, PatchOrder: 1},
		}}
	body := getConfigPatches(t, patchesEditorApp(api), "51", true)
	preview := section(t, body, "data-patches-preview", "</table>")
	assert.Contains(t, preview, html.EscapeString(`"name": "Steve"`))
	assert.Regexp(t, `>\s*P1`, preview)

	form := url.Values{
		"expected_version": {"2"}, "patch_count": {"1"}, "op": {"preview"},
		"patches.0.id": {"1"}, "patches.0.format": {"json_patch"}, "patches.0.order": {"1"},
		"patches.0.content": {`[{"op": "add", "path": "/-", "value": {"name": "Alex"}`},
	}
	body = postConfigPatches(t, patchesEditorApp(api), "51", form).Body.String()
	assert.Empty(t, api.saveCalls)
	assert.Contains(t, body, "P1 is left out of the preview")
	assert.Equal(t, `[{"op": "add", "path": "/-", "value": {"name": "Alex"}`, textareaContent(t, body, "patches.0.content"))
}

func TestPatchesEditor_ConfigPageShowsLayersFilesAndDeployments(t *testing.T) {
	api := propertiesPatchesFake()
	now := time.Now().Unix()
	api.deployments = []*manmanpb.ServerGameConfig{
		{ServerGameConfigId: 7, ServerId: 2, GameConfigId: 3},
		{ServerGameConfigId: 8, ServerId: 4, GameConfigId: 3},
		{ServerGameConfigId: 99, ServerId: 2, GameConfigId: 77},
	}
	api.sessions = []*manmanpb.Session{
		{SessionId: 1, ServerGameConfigId: 7, Status: "running", StartedAt: now - 3600},
		{SessionId: 2, ServerGameConfigId: 8, Status: "stopped", StartedAt: now - 7200},
	}
	api.patches = []*manmanpb.ConfigurationPatch{
		{PatchId: 1, StrategyId: 50, PatchLevel: "game_config", EntityId: 3, VolumeId: 9, UpdatedAt: now - 60},
		{PatchId: 2, StrategyId: 50, PatchLevel: "game_config", EntityId: 3, VolumeId: 9, UpdatedAt: now - 9000},
		{PatchId: 3, StrategyId: 50, PatchLevel: "server_game_config", EntityId: 7, PatchContent: "max-players=99", UpdatedAt: now - 9000},
	}
	body := getConfigPatches(t, patchesEditorApp(api), "50", false)

	layers := section(t, body, "data-patches-layers", "data-patches-preview")
	game := strings.Index(layers, `data-patches-layer="game"`)
	cfg := strings.Index(layers, `data-patches-layer="config"`)
	dep := strings.Index(layers, `data-patches-layer="deployment"`)
	assert.True(t, game >= 0 && game < cfg && cfg < dep, "layers stack in apply order: game, config, deployment")
	assert.Contains(t, layers, ">level-name=world<", "the base template is the game layer")
	assert.Contains(t, layers, "max-players=99")
	assert.Contains(t, layers, "Overrides max-players")
	assert.Contains(t, layers, `href="/deployments/7/patches/50"`)

	files := section(t, body, `data-testid="patches-editor-files"`, "</nav>")
	assert.Contains(t, files, ">world</span>", "files group under the volume their patches target")
	assert.Contains(t, files, "2 patches")
	assert.Contains(t, files, "Not on a volume")
	assert.Contains(t, files, "no volume mounts /plugins")

	applies := section(t, body, "data-patches-applies", "</section>")
	host01 := section(t, applies, `data-patches-deployment="host-01"`, "</div>")
	assert.Contains(t, host01, "Needs restart", "running since before the last save")
	host04 := section(t, applies, `data-patches-deployment="host-04"`, "</div>")
	assert.NotContains(t, host04, "Needs restart")
	assert.Contains(t, host04, "Gets it on next start")
}

func TestPatchesEditor_DeploymentShowsConfigLayerReadOnlyAndRestartBadges(t *testing.T) {
	api := propertiesPatchesFake()
	now := time.Now().Unix()
	api.levelScopes = map[string]*manmanpb.ConfigurationPatchScope{
		"server_game_config": {StrategyId: 50, Level: "server_game_config", EntityId: 7, Version: 3,
			Patches: []*manmanpb.ScopedConfigurationPatch{
				{PatchId: 30, PatchContent: "motd=dev", PatchOrder: 1},
				{PatchId: 31, PatchContent: "pvp=false", PatchOrder: 2},
			}},
	}
	api.sessions = []*manmanpb.Session{{SessionId: 1, ServerGameConfigId: 7, Status: "running", StartedAt: now - 3600}}
	api.patches = []*manmanpb.ConfigurationPatch{
		{PatchId: 30, StrategyId: 50, PatchLevel: "server_game_config", EntityId: 7, UpdatedAt: now - 60},
		{PatchId: 31, StrategyId: 50, PatchLevel: "server_game_config", EntityId: 7, UpdatedAt: now - 9000},
	}
	body := getDeploymentPatches(t, patchesEditorApp(api), "50", false)

	// Shared deployment chrome.
	assert.Contains(t, body, `id="deployment-header-7"`)
	assert.Contains(t, body, "data-deployment-rail")

	layers := section(t, body, "data-patches-layers", "data-patches-preview")
	cfg := section(t, layers, `data-patches-layer="config"`, `data-patches-editable`)
	assert.Contains(t, cfg, "data-patches-readonly")
	assert.Contains(t, cfg, ">difficulty=hard<")
	assert.NotContains(t, cfg, "<input", "config patches are read-only here")
	assert.Contains(t, cfg, `href="/games/1/configs/3/patches/50"`)
	editable := section(t, layers, `data-patches-editable`, "data-editor-details")
	assert.Contains(t, editable, "host-01 patches")

	// Only the patch saved after the session started needs a restart.
	item30 := section(t, body, `data-editor-item="patch-30"`, "</li>")
	assert.Contains(t, item30, "Needs restart")
	item31 := section(t, body, `data-editor-item="patch-31"`, "</li>")
	assert.NotContains(t, item31, "Needs restart")
	assert.Contains(t, body, "data-patches-needs-restart")

	// A drafted change on a running deployment is flagged too.
	form := url.Values{
		"expected_version": {"3"}, "patch_count": {"2"}, "op": {"preview"},
		"patches.0.id": {"30"}, "patches.0.order": {"1"}, "patches.0.content": {"motd=dev"},
		"patches.1.id": {"31"}, "patches.1.order": {"2"}, "patches.1.content": {"pvp=true"},
	}
	req := httptest.NewRequest(http.MethodPost, "/deployments/7/patches/50", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	w := httptest.NewRecorder()
	patchesEditorApp(api).handleDeploymentPatchesEditor(w, req, "7", "50")
	item31 = section(t, w.Body.String(), `data-editor-item="patch-31"`, "</li>")
	assert.Contains(t, item31, "Needs restart")
	assert.Contains(t, item31, "Unsaved")
	// Preview: config patches first, the deployment's own win.
	preview := section(t, w.Body.String(), "data-patches-preview", "</table>")
	assert.Regexp(t, `(?s)host-01 P2</span></td><td[^>]*>pvp=true<`, preview)
	assert.Regexp(t, `(?s)>\s*P1</span></td><td[^>]*>difficulty=hard<`, preview)
}

func TestPatchesEditor_NotRunningDeploymentNeedsNoRestart(t *testing.T) {
	api := propertiesPatchesFake()
	api.sessions = []*manmanpb.Session{{SessionId: 1, ServerGameConfigId: 7, Status: "stopped", StartedAt: 1}}
	api.patches = []*manmanpb.ConfigurationPatch{{PatchId: 1, StrategyId: 50, PatchLevel: "server_game_config", EntityId: 7, UpdatedAt: time.Now().Unix()}}
	body := getDeploymentPatches(t, patchesEditorApp(api), "50", false)
	assert.NotContains(t, body, "Needs restart")
}
