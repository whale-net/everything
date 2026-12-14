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
	"github.com/whale-net/everything/manmanv2/ui/components"
)

// fakeVolumesEditorAPIClient serves config 1's volume scope and action
// scope on top of the Config page fixture and records every save.
type fakeVolumesEditorAPIClient struct {
	*fakeConfigPageAPIClient

	scope       *manmanpb.GameConfigVolumeScope
	actionScope *manmanpb.ActionScope
	saveErr     error
	saveReqs    []*manmanpb.SaveGameConfigVolumeScopeRequest
}

func (f *fakeVolumesEditorAPIClient) GetGameConfigVolumeScope(ctx context.Context, in *manmanpb.GetGameConfigVolumeScopeRequest, opts ...grpc.CallOption) (*manmanpb.GetGameConfigVolumeScopeResponse, error) {
	return &manmanpb.GetGameConfigVolumeScopeResponse{Scope: f.scope}, nil
}

func (f *fakeVolumesEditorAPIClient) SaveGameConfigVolumeScope(ctx context.Context, in *manmanpb.SaveGameConfigVolumeScopeRequest, opts ...grpc.CallOption) (*manmanpb.SaveGameConfigVolumeScopeResponse, error) {
	f.saveReqs = append(f.saveReqs, in)
	if f.saveErr != nil {
		return nil, f.saveErr
	}
	saved := &manmanpb.GameConfigVolumeScope{GameConfigId: in.GetGameConfigId(), Version: in.GetExpectedVersion() + 1}
	for i, v := range in.GetVolumes() {
		c := proto.Clone(v).(*manmanpb.ScopedGameConfigVolume)
		c.IdentityAck, c.ReattachAck = nil, false
		if c.VolumeId == 0 {
			c.VolumeId = int64(100 + i)
		}
		saved.Volumes = append(saved.Volumes, c)
	}
	f.scope = saved
	return &manmanpb.SaveGameConfigVolumeScopeResponse{Scope: saved}, nil
}

func (f *fakeVolumesEditorAPIClient) GetActionScope(ctx context.Context, in *manmanpb.GetActionScopeRequest, opts ...grpc.CallOption) (*manmanpb.GetActionScopeResponse, error) {
	return &manmanpb.GetActionScopeResponse{Scope: f.actionScope}, nil
}

// volumesEditorFake: config 1 at v4 with "world" (bind, /data, backed up
// after action 11) and "mods" (named, /mods, read-only). The action scope
// has a game action overridden by the config, one hidden and one own.
func volumesEditorFake() *fakeVolumesEditorAPIClient {
	return &fakeVolumesEditorAPIClient{
		fakeConfigPageAPIClient: configPageFake(),
		scope: &manmanpb.GameConfigVolumeScope{
			GameConfigId: 1,
			Version:      4,
			Volumes: []*manmanpb.ScopedGameConfigVolume{
				{VolumeId: 7, Name: "world", VolumeType: "bind", ContainerPath: "/data", HostSubpath: "world",
					Backup: &manmanpb.ScopedBackupSchedule{BackupConfigId: 70, CadenceMinutes: 30, BackupPath: ".", Enabled: true, PreBackupActionIds: []int64{11}}},
				{VolumeId: 8, Name: "mods", VolumeType: "named", ContainerPath: "/mods", ReadOnly: true},
			},
		},
		actionScope: &manmanpb.ActionScope{
			Level:    "game_config",
			EntityId: 1,
			Inherited: []*manmanpb.InheritedActionOverlay{
				{GameActionId: 10, GameAction: &manmanpb.ActionDefinition{ActionId: 10, Name: "save", Label: "Save world"},
					OverrideAction: &manmanpb.ActionDefinition{ActionId: 11, Name: "save", Label: "Save world (config)", CommandTemplate: "save"}, DisplayOrder: 1},
				{GameActionId: 12, GameAction: &manmanpb.ActionDefinition{ActionId: 12, Name: "kick", Label: "Kick all"}, Hidden: true, DisplayOrder: 2},
			},
			OwnActions: []*manmanpb.ActionDefinition{{ActionId: 13, Name: "announce", Label: "Announce", CommandTemplate: "say Backing up…", DisplayOrder: 0}},
		},
	}
}

func volumesEditorServe(t *testing.T, f *fakeVolumesEditorAPIClient, method, target string, form url.Values, htmx bool) (int, http.Header, string) {
	t.Helper()
	app := &App{grpc: &ControlClient{api: f, workshop: f.fakeConfigPageAPIClient}}
	auth := devAuth(t)
	app.auth = auth
	var req *http.Request
	if form != nil {
		req = httptest.NewRequest(method, target, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		req = httptest.NewRequest(method, target, nil)
	}
	if htmx {
		req.Header.Set("HX-Request", "true")
	}
	w := httptest.NewRecorder()
	auth.RequireAuthFunc(app.handleGameDetail)(w, req)
	return w.Code, w.Header(), w.Body.String()
}

// savedVolumesForm is the form the editor posts for the loaded scope,
// unchanged, plus a blank added row.
func savedVolumesForm() url.Values {
	return url.Values{
		"expected_version":                 {"4"},
		"volumes[0].volume_id":             {"7"},
		"volumes[0].saved_name":            {"world"},
		"volumes[0].saved_type":            {"bind"},
		"volumes[0].backup_config_id":      {"70"},
		"volumes[0].name":                  {"world"},
		"volumes[0].description":           {""},
		"volumes[0].container_path":        {"/data"},
		"volumes[0].volume_type":           {"bind"},
		"volumes[0].host_subpath":          {"world"},
		"volumes[0].has_backup":            {"on"},
		"volumes[0].cadence_minutes":       {"30"},
		"volumes[0].backup_path":           {"."},
		"volumes[0].backup_enabled":        {"on"},
		"volumes[0].pre_backup_action_ids": {"11", ""},
		"volumes[1].volume_id":             {"8"},
		"volumes[1].saved_name":            {"mods"},
		"volumes[1].saved_type":            {"named"},
		"volumes[1].backup_config_id":      {"0"},
		"volumes[1].name":                  {"mods"},
		"volumes[1].container_path":        {"/mods"},
		"volumes[1].volume_type":           {"named"},
		"volumes[1].read_only":             {"on"},
		"volumes[1].cadence_minutes":       {"0"},
		"volumes[1].pre_backup_action_ids": {""},
		"volumes[2].volume_id":             {"0"},
		"volumes[2].backup_config_id":      {"0"},
		"volumes[2].name":                  {""},
		"volumes[2].container_path":        {""},
		"volumes[2].volume_type":           {"bind"},
		"volumes[2].cadence_minutes":       {"60"},
		"volumes[2].backup_path":           {"."},
		"volumes[2].backup_enabled":        {"on"},
		"volumes[2].pre_backup_action_ids": {""},
	}
}

const volumesEditorPath = "/games/1/configs/1/volumes"

func TestConfigVolumesEditor_GetRendersSavedScope(t *testing.T) {
	f := volumesEditorFake()
	code, _, body := volumesEditorServe(t, f, http.MethodGet, volumesEditorPath, nil, false)
	require.Equal(t, http.StatusOK, code, body)

	for _, want := range []string{
		`data-editor-scope="config:1:volumes"`,
		`name="expected_version" value="4"`,
		`aria-label="Level path"`,
		`name="volumes[0].name" value="world"`,
		`name="volumes[1].name" value="mods"`,
		`name="volumes[1].volume_type" value="named" class="radio radio-sm mt-0.5" checked`,
		`Save world (config)`,
		`Announce`,
		`data-volumes-overlap-guard`,
	} {
		assert.Contains(t, body, want)
	}
	// Hidden game actions and overridden originals are not pre-backup choices.
	assert.NotContains(t, body, "Kick all")
	assert.NotContains(t, body, `<option value="10"`)
	// A freshly loaded scope is clean: the unsaved bar is only a template.
	assert.Contains(t, body, `data-editor-dirty="false"`)
	assert.NotContains(t, body, `data-editor-leave-guard`)
	assert.Empty(t, f.saveReqs)
}

func TestConfigVolumesEditor_SaveSendsFullScopeWithVersion(t *testing.T) {
	f := volumesEditorFake()
	form := savedVolumesForm()
	form.Set("volumes[1].read_only", "")
	form.Set("volumes[0].cadence_minutes", "15")
	form["volumes[0].pre_backup_action_ids"] = []string{"13", "11", ""}
	form.Set("volumes[2].name", "logs")
	form.Set("volumes[2].container_path", "/logs")
	form.Del("volumes[2].has_backup")

	code, _, body := volumesEditorServe(t, f, http.MethodPost, volumesEditorPath, form, true)
	require.Equal(t, http.StatusOK, code, body)
	require.Len(t, f.saveReqs, 1)
	req := f.saveReqs[0]
	assert.Equal(t, int64(1), req.GetGameConfigId())
	assert.Equal(t, int64(4), req.GetExpectedVersion())
	require.Len(t, req.GetVolumes(), 3, "the whole list is sent, not a delta")

	world, mods, logs := req.GetVolumes()[0], req.GetVolumes()[1], req.GetVolumes()[2]
	assert.Equal(t, int64(7), world.GetVolumeId())
	assert.Equal(t, int64(70), world.GetBackup().GetBackupConfigId())
	assert.Equal(t, int32(15), world.GetBackup().GetCadenceMinutes())
	assert.Equal(t, []int64{13, 11}, world.GetBackup().GetPreBackupActionIds())
	assert.Nil(t, world.GetIdentityAck())
	assert.Equal(t, "named", mods.GetVolumeType(), "an untouched type is kept")
	assert.False(t, mods.GetReadOnly())
	assert.Nil(t, mods.GetBackup())
	assert.Equal(t, int64(0), logs.GetVolumeId())
	assert.Equal(t, "logs", logs.GetName())
	assert.Equal(t, "bind", logs.GetVolumeType())
	assert.False(t, logs.GetReattachAck())

	// The response is the stored scope at the new version, clean.
	assert.Contains(t, body, `name="expected_version" value="5"`)
	assert.Contains(t, body, `data-editor-dirty="false"`)
	assert.Contains(t, body, `name="volumes[2].volume_id" value="102"`)
}

func TestConfigVolumesEditor_RemovedVolumeIsDroppedFromSave(t *testing.T) {
	f := volumesEditorFake()
	form := savedVolumesForm()
	form.Set("volumes[0].remove", "on")
	form.Set("volumes[0].name", "renamed-but-removed")

	code, _, body := volumesEditorServe(t, f, http.MethodPost, volumesEditorPath, form, true)
	require.Equal(t, http.StatusOK, code, body)
	require.Len(t, f.saveReqs, 1)
	require.Len(t, f.saveReqs[0].GetVolumes(), 1)
	assert.Equal(t, int64(8), f.saveReqs[0].GetVolumes()[0].GetVolumeId())
}

func TestConfigVolumesEditor_IdentityChangeRequiresAck(t *testing.T) {
	cases := []struct {
		name string
		edit func(url.Values)
	}{
		{"rename", func(v url.Values) { v.Set("volumes[0].name", "world2") }},
		{"type switch", func(v url.Values) { v.Set("volumes[1].volume_type", "bind") }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := volumesEditorFake()
			form := savedVolumesForm()
			tc.edit(form)

			code, _, body := volumesEditorServe(t, f, http.MethodPost, volumesEditorPath, form, true)
			require.Equal(t, http.StatusOK, code, body)
			assert.Empty(t, f.saveReqs, "nothing is written without the acknowledgement")
			assert.Contains(t, body, "identity_ack")
			assert.Contains(t, body, "Each deployment will use a new, empty location. The old data stays on the host and is not cleaned up.")
			assert.Contains(t, body, `value="start_empty"`)
			assert.Contains(t, body, `data-editor-dirty="true"`)
			assert.Contains(t, body, `data-editor-save disabled`)
			assert.Contains(t, body, `data-unsupported="true"`, "move data is offered only as unsupported")
			// The draft comes back as typed.
			for k, vs := range form {
				if strings.HasSuffix(k, ".name") && vs[0] != "" {
					assert.Contains(t, body, `name="`+k+`" value="`+vs[0]+`"`)
				}
			}

			form.Set("volumes[0].identity_ack", "start_empty")
			form.Set("volumes[1].identity_ack", "start_empty")
			code, _, body = volumesEditorServe(t, f, http.MethodPost, volumesEditorPath, form, true)
			require.Equal(t, http.StatusOK, code, body)
			require.Len(t, f.saveReqs, 1)
			var acked int
			for _, v := range f.saveReqs[0].GetVolumes() {
				if v.GetIdentityAck() != nil {
					acked++
					assert.Equal(t, manmanpb.VolumeDataChoice_VOLUME_DATA_CHOICE_START_EMPTY, v.GetIdentityAck().GetDataChoice())
				}
			}
			assert.Equal(t, 1, acked, "only the changed volume carries the acknowledgement")
		})
	}
}

func TestConfigVolumesEditor_ReattachRequiresAck(t *testing.T) {
	f := volumesEditorFake()
	st, err := status.New(codes.InvalidArgument, "reattach").WithDetails(&errdetails.BadRequest{
		FieldViolations: []*errdetails.BadRequest_FieldViolation{
			// Request index 1: draft row 0 is removed, so the new row is draft row 2.
			{Field: "volumes[1].reattach_ack", Description: "a deleted volume named old exists"},
		},
	})
	require.NoError(t, err)
	f.saveErr = st.Err()

	form := savedVolumesForm()
	form.Set("volumes[0].remove", "on")
	form.Set("volumes[2].name", "old")
	form.Set("volumes[2].container_path", "/old")

	code, _, body := volumesEditorServe(t, f, http.MethodPost, volumesEditorPath, form, true)
	require.Equal(t, http.StatusOK, code, body)
	require.Len(t, f.saveReqs, 1)
	assert.Contains(t, body, "volumes[2].reattach_ack", "server field paths map back to draft rows")
	assert.Contains(t, body, `data-volume-reattach-ack`)
	assert.Contains(t, body, `name="volumes[2].needs_reattach_ack" value="true"`)
	assert.Contains(t, body, `name="volumes[2].name" value="old"`)
	assert.Regexp(t, `name="volumes\[0\]\.remove" value="true"[^>]*checked`, body)

	// Re-posting without ticking the box is caught before the RPC.
	f.saveErr = nil
	form.Set("volumes[2].needs_reattach_ack", "true")
	_, _, body = volumesEditorServe(t, f, http.MethodPost, volumesEditorPath, form, true)
	assert.Len(t, f.saveReqs, 1)
	assert.Contains(t, body, "reattaches its existing data")

	form.Set("volumes[2].reattach_ack", "on")
	_, _, _ = volumesEditorServe(t, f, http.MethodPost, volumesEditorPath, form, true)
	require.Len(t, f.saveReqs, 2)
	vols := f.saveReqs[1].GetVolumes()
	require.Len(t, vols, 2)
	assert.True(t, vols[1].GetReattachAck())
	assert.False(t, vols[0].GetReattachAck())
}

func TestConfigVolumesEditor_OverlapKeepsDraft(t *testing.T) {
	f := volumesEditorFake()
	form := savedVolumesForm()
	form.Set("volumes[1].container_path", "/data/mods/")

	code, _, body := volumesEditorServe(t, f, http.MethodPost, volumesEditorPath, form, true)
	require.Equal(t, http.StatusOK, code, body)
	assert.Empty(t, f.saveReqs)
	assert.Contains(t, body, "volumes[1].container_path")
	assert.Contains(t, body, `Inside the world volume (/data).`)
	assert.Contains(t, body, `name="volumes[1].container_path" value="/data/mods/"`)
	assert.Contains(t, body, `data-editor-save disabled`)
	assert.Contains(t, body, `name="expected_version" value="4"`)
}

func TestConfigVolumesEditor_ConflictAndFailureKeepDraft(t *testing.T) {
	conflict, err := status.New(codes.FailedPrecondition, "stale").WithDetails(&manmanpb.ScopeConflict{
		CurrentVersion: 6,
		SavedBy:        "alice",
		CurrentContent: &manmanpb.ScopeConflict_VolumeScope{VolumeScope: &manmanpb.GameConfigVolumeScope{
			Version: 6,
			Volumes: []*manmanpb.ScopedGameConfigVolume{{Name: "world", VolumeType: "bind", ContainerPath: "/srv"}},
		}},
	})
	require.NoError(t, err)

	cases := []struct {
		name  string
		err   error
		wants []string
	}{
		{"conflict", conflict.Err(), []string{"data-editor-conflict", "alice", "v6", "world  bind  /srv"}},
		{"unreachable", status.Error(codes.Unavailable, "down"), []string{"data-editor-save-failed", "data-editor-retry"}},
		{"internal", status.Error(codes.Internal, "db exploded"), []string{"data-editor-save-failed", "db exploded"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := volumesEditorFake()
			f.saveErr = tc.err
			form := savedVolumesForm()
			form.Set("volumes[0].description", "edited description")

			code, _, body := volumesEditorServe(t, f, http.MethodPost, volumesEditorPath, form, true)
			require.Equal(t, http.StatusOK, code, body)
			require.Len(t, f.saveReqs, 1)
			for _, want := range tc.wants {
				assert.Contains(t, body, want)
			}
			assert.Contains(t, body, `name="volumes[0].description" value="edited description"`)
			assert.Contains(t, body, `name="expected_version" value="4"`, "the draft keeps the version it was based on")
			assert.Contains(t, body, `data-editor-dirty="true"`)
		})
	}
}

func TestConfigVolumesEditor_RetiredRoutesRedirect(t *testing.T) {
	for _, p := range []string{"/volumes/create", "/volumes/7", "/volumes/7/backup-config"} {
		t.Run(p, func(t *testing.T) {
			f := volumesEditorFake()
			code, hdr, _ := volumesEditorServe(t, f, http.MethodPost, "/games/1/configs/1"+p, url.Values{}, false)
			assert.Equal(t, http.StatusSeeOther, code)
			assert.Equal(t, components.ConfigVolumesEditorURL(1, 1), hdr.Get("Location"))

			code, hdr, _ = volumesEditorServe(t, f, http.MethodPost, "/games/1/configs/1"+p, url.Values{}, true)
			assert.Equal(t, http.StatusNoContent, code)
			assert.Equal(t, components.ConfigVolumesEditorURL(1, 1), hdr.Get("HX-Redirect"))
			assert.Empty(t, f.saveReqs)
		})
	}
}

func TestConfigVolumesEditor_VolumeWithoutBackupGetsDefaultCadenceAndSaves(t *testing.T) {
	f := volumesEditorFake()
	code, _, body := volumesEditorServe(t, f, http.MethodGet, volumesEditorPath, nil, true)
	require.Equal(t, http.StatusOK, code, body)
	assert.Regexp(t, `(?s)name="volumes\[1\]\.cadence_minutes".*?<option value="60" selected>`, body)
	assert.Contains(t, body, " novalidate", "the browser must not block Save on a hidden field")

	form := savedVolumesForm()
	form.Set("volumes[1].description", "edited")
	code, _, body = volumesEditorServe(t, f, http.MethodPost, volumesEditorPath, form, true)
	require.Equal(t, http.StatusOK, code, body)
	require.Len(t, f.saveReqs, 1, "a cadence of 0 on a volume without a backup does not block the save")
	assert.Nil(t, f.saveReqs[0].GetVolumes()[1].GetBackup())
}

func TestConfigVolumesEditor_BackupWithoutCadenceIsInvalid(t *testing.T) {
	f := volumesEditorFake()
	form := savedVolumesForm()
	form.Set("volumes[1].has_backup", "on")
	form.Set("volumes[1].cadence_minutes", "")

	code, _, body := volumesEditorServe(t, f, http.MethodPost, volumesEditorPath, form, true)
	require.Equal(t, http.StatusOK, code, body)
	assert.Empty(t, f.saveReqs)
	assert.Contains(t, body, "volumes[1].cadence_minutes")
	assert.Contains(t, body, "at least 1 minute")
}

func TestConfigVolumesEditor_ConflictThenOverwriteSaves(t *testing.T) {
	conflict, err := status.New(codes.FailedPrecondition, "stale").WithDetails(&manmanpb.ScopeConflict{CurrentVersion: 6, SavedBy: "alice"})
	require.NoError(t, err)
	f := volumesEditorFake()
	f.saveErr = conflict.Err()
	form := savedVolumesForm()
	form.Set("volumes[0].description", "mine")

	_, _, body := volumesEditorServe(t, f, http.MethodPost, volumesEditorPath, form, true)
	assert.Contains(t, body, "Overwrite with my draft")
	assert.Contains(t, body, `name="overwrite_version" value="6"`)

	f.saveErr = nil
	form.Set("overwrite_version", "6")
	code, _, body := volumesEditorServe(t, f, http.MethodPost, volumesEditorPath, form, true)
	require.Equal(t, http.StatusOK, code, body)
	require.Len(t, f.saveReqs, 2)
	assert.Equal(t, int64(6), f.saveReqs[1].GetExpectedVersion())
	assert.Contains(t, body, `name="expected_version" value="7"`)
	assert.Contains(t, body, `name="volumes[0].description" value="mine"`)
	assert.Contains(t, body, `data-editor-dirty="false"`)
}

func TestConfigVolumesEditor_MissingVersionKeepsDraft(t *testing.T) {
	f := volumesEditorFake()
	form := savedVolumesForm()
	form.Del("expected_version")
	form.Set("volumes[0].description", "kept")

	code, _, body := volumesEditorServe(t, f, http.MethodPost, volumesEditorPath, form, true)
	require.Equal(t, http.StatusOK, code, body)
	assert.Empty(t, f.saveReqs)
	assert.Contains(t, body, "data-editor-save-failed")
	assert.Contains(t, body, `name="volumes[0].description" value="kept"`)
}

func TestConfigVolumesEditor_DeepLinkSelectsVolume(t *testing.T) {
	f := volumesEditorFake()
	code, _, body := volumesEditorServe(t, f, http.MethodGet, volumesEditorPath+"?volume=8", nil, false)
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, `name="selected" value="volume-8"`)
	assert.Regexp(t, `data-editor-detail="volume-7"[^>]*hidden`, body)
	assert.NotRegexp(t, `data-editor-detail="volume-8"[^>]*hidden`, body)
}

func TestConfigVolumesEditor_AddVolumeOpRendersWithoutSaving(t *testing.T) {
	f := volumesEditorFake()
	form := savedVolumesForm()
	form.Set("op", "volume:add")
	code, _, body := volumesEditorServe(t, f, http.MethodPost, volumesEditorPath, form, true)
	require.Equal(t, http.StatusOK, code, body)
	assert.Empty(t, f.saveReqs)
	assert.Contains(t, body, `name="volumes[3].volume_id" value="0"`)
	assert.Contains(t, body, `name="selected" value="new-3"`)
	assert.Contains(t, body, `data-editor-dirty="true"`)
	assert.Contains(t, body, `id="volumes-editor-version"`, "the header version swaps out of band")
}

func TestConfigVolumesEditor_StepOpsReorderAndRemove(t *testing.T) {
	f := volumesEditorFake()
	form := savedVolumesForm()
	form["volumes[0].pre_backup_action_ids"] = []string{"11", "13", ""}
	form.Set("op", "volume.0.step:down:0")
	_, _, body := volumesEditorServe(t, f, http.MethodPost, volumesEditorPath, form, true)
	assert.Empty(t, f.saveReqs)
	assert.Regexp(t, `(?s)name="volumes\[0\]\.pre_backup_action_ids" value="13".*name="volumes\[0\]\.pre_backup_action_ids" value="11"`, body)
	assert.Contains(t, body, `name="selected" value="volume-7"`)

	form.Set("op", "volume.0.step:remove:0")
	_, _, body = volumesEditorServe(t, f, http.MethodPost, volumesEditorPath, form, true)
	assert.Empty(t, f.saveReqs)
	assert.NotContains(t, body, `name="volumes[0].pre_backup_action_ids" value="11"`)
	assert.Contains(t, body, `name="volumes[0].pre_backup_action_ids" value="13"`)
}

func TestConfigVolumesEditor_RevertRestoresSavedVolume(t *testing.T) {
	f := volumesEditorFake()
	form := savedVolumesForm()
	form.Set("volumes[0].name", "renamed")
	form.Set("volumes[0].container_path", "/elsewhere")
	form.Set("volumes[2].name", "extra")
	form.Set("volumes[2].container_path", "/extra")
	form.Set("op", "revert:0")
	_, _, body := volumesEditorServe(t, f, http.MethodPost, volumesEditorPath, form, true)
	assert.Empty(t, f.saveReqs)
	assert.Contains(t, body, `name="volumes[0].name" value="world"`)
	assert.Contains(t, body, `name="volumes[0].container_path" value="/data"`)
	assert.Contains(t, body, `name="volumes[2].name" value="extra"`, "other volumes keep their draft")

	// Reverting a never-saved volume drops it.
	form.Set("op", "revert:2")
	_, _, body = volumesEditorServe(t, f, http.MethodPost, volumesEditorPath, form, true)
	assert.Empty(t, f.saveReqs)
	assert.NotContains(t, body, `value="extra"`)
	assert.NotContains(t, body, `name="volumes[2].volume_id"`)
}

func TestConfigVolumesEditor_SavedNewVolumeStaysSelected(t *testing.T) {
	f := volumesEditorFake()
	form := savedVolumesForm()
	form.Set("volumes[2].name", "logs")
	form.Set("volumes[2].container_path", "/logs")
	form.Set("selected", "new-2")
	_, _, body := volumesEditorServe(t, f, http.MethodPost, volumesEditorPath, form, true)
	require.Len(t, f.saveReqs, 1)
	assert.Contains(t, body, `name="selected" value="volume-102"`)
}

// A pre-backup step row shows its action's command text from the scope.
func TestConfigVolumesEditor_StepRowShowsCommand(t *testing.T) {
	f := volumesEditorFake()
	form := savedVolumesForm()
	form["volumes[0].pre_backup_action_ids"] = []string{"11", "13", ""}
	form.Set("op", "volume.0.step:down:0")
	_, _, body := volumesEditorServe(t, f, http.MethodPost, volumesEditorPath, form, true)
	assert.Regexp(t, `(?s)data-volume-step="13".*Announce</span> <span class="font-mono text-base-content/70" data-volume-step-command>say Backing up…</span>`, body)
	assert.Regexp(t, `(?s)data-volume-step="11".*Save world \(config\)</span> <span class="font-mono text-base-content/70" data-volume-step-command>save</span>`, body)
}

// Enter in a field submits the form's default button, which posts no op:
// the draft saves instead of running the first add/move/remove op.
func TestConfigVolumesEditor_EnterSaves(t *testing.T) {
	f := volumesEditorFake()
	_, _, page := volumesEditorServe(t, f, http.MethodGet, volumesEditorPath, nil, true)
	def := strings.Index(page, "data-editor-default-submit")
	first := strings.Index(page, `type="submit"`)
	op := strings.Index(page, `name="op"`)
	require.True(t, def > 0 && first > 0 && op > 0, page)
	assert.LessOrEqual(t, first, def, "the default save must be the form's first submit")
	assert.Less(t, def, op, "the default save must precede every op button")
	tag := page[strings.LastIndex(page[:def], "<button"):def]
	assert.NotContains(t, tag, "name=", "the default submit must post no op")

	form := savedVolumesForm()
	form.Set("volumes[0].description", "Typed then Enter")
	code, _, body := volumesEditorServe(t, f, http.MethodPost, volumesEditorPath, form, true)
	require.Equal(t, http.StatusOK, code, body)
	require.Len(t, f.saveReqs, 1, "a post with no op is a save")
	assert.Equal(t, "Typed then Enter", f.saveReqs[0].GetVolumes()[0].GetDescription())
	assert.Contains(t, body, `name="expected_version" value="5"`)
}

// A blocked save turns the one unsaved bar red and lists every error in it.
func TestConfigVolumesEditor_BlockedSaveShowsRedBarWithErrors(t *testing.T) {
	f := volumesEditorFake()
	form := savedVolumesForm()
	form.Set("volumes[1].container_path", "/data/mods/")
	form.Set("volumes[0].has_backup", "on")
	form.Set("volumes[0].cadence_minutes", "")

	code, _, body := volumesEditorServe(t, f, http.MethodPost, volumesEditorPath, form, true)
	require.Equal(t, http.StatusOK, code, body)
	assert.Empty(t, f.saveReqs)

	start := strings.Index(body, "<div data-editor-unsaved-bar")
	require.GreaterOrEqual(t, start, 0, body)
	end := strings.Index(body[start:], "</ul>")
	require.Greater(t, end, 0, body)
	bar := body[start : start+end]
	assert.Contains(t, bar, "border-error bg-error/10")
	assert.Contains(t, bar, "Fix 2 errors to save. Your draft is kept.")
	assert.Contains(t, bar, "data-editor-save disabled")
	assert.Contains(t, bar, "data-editor-validation-errors")
	assert.Contains(t, bar, "volumes[1].container_path")
	assert.Contains(t, bar, "volumes[0].cadence_minutes")
	assert.Equal(t, 1, strings.Count(body, "data-editor-validation-errors"), "errors render once, inside the bar")
}
