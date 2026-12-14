package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/whale-net/everything/manmanv2/api/repository"
	"github.com/whale-net/everything/manmanv2/models"
	pb "github.com/whale-net/everything/manmanv2/protos"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// fakeVolumeScopeRepo holds one config's volume scope in memory and records saves.
type fakeVolumeScopeRepo struct {
	scope   *repository.VolumeScope
	deleted map[string]*manman.GameConfigVolume
	saveErr error
	saves   [][]*repository.VolumeScopeEntry
}

func (f *fakeVolumeScopeRepo) LoadVolumeScope(ctx context.Context, configID int64) (*repository.VolumeScope, error) {
	return f.scope, nil
}

func (f *fakeVolumeScopeRepo) SaveVolumeScope(ctx context.Context, configID int64, volumes []*repository.VolumeScopeEntry, meta repository.ScopeSaveMeta) (*repository.VolumeScope, error) {
	f.saves = append(f.saves, volumes)
	if f.saveErr != nil {
		return nil, f.saveErr
	}
	f.scope = &repository.VolumeScope{ConfigID: configID, Version: meta.ExpectedVersion + 1, Volumes: volumes}
	return f.scope, nil
}

func (f *fakeVolumeScopeRepo) GetDeletedVolumeByName(ctx context.Context, configID int64, name string) (*manman.GameConfigVolume, error) {
	return f.deleted[name], nil
}

// fakeActionScopeRepo serves a fixed config action list.
type fakeActionScopeRepo struct {
	actions []*repository.ActionScopeEntry
}

func (f *fakeActionScopeRepo) LoadActionScope(ctx context.Context, key repository.ActionScopeKey) (*repository.ActionScope, error) {
	return &repository.ActionScope{Key: key, Version: 1, Actions: f.actions}, nil
}

func (f *fakeActionScopeRepo) SaveActionScope(ctx context.Context, key repository.ActionScopeKey, actions []*repository.ActionScopeEntry, meta repository.ScopeSaveMeta) (*repository.ActionScope, error) {
	return nil, errors.New("not used")
}

const testConfigID = 1

func newVolumeScopeFixture() (*GameConfigVolumeHandler, *fakeVolumeScopeRepo, *fakeGameConfigVolumeRepo) {
	scopes := &fakeVolumeScopeRepo{
		scope: &repository.VolumeScope{ConfigID: testConfigID, Version: 3, Volumes: []*repository.VolumeScopeEntry{
			{Volume: &manman.GameConfigVolume{VolumeID: 10, ConfigID: testConfigID, Name: "data", ContainerPath: "/data", VolumeType: "bind"}},
			{Volume: &manman.GameConfigVolume{VolumeID: 11, ConfigID: testConfigID, Name: "saves", ContainerPath: "/saves", VolumeType: "named"}},
		}},
		deleted: map[string]*manman.GameConfigVolume{},
	}
	actions := &fakeActionScopeRepo{actions: []*repository.ActionScopeEntry{
		{Action: &manman.ActionDefinition{ActionID: 100, Name: "save"}},
		{Action: &manman.ActionDefinition{ActionID: 101, Name: "hidden"}, Hidden: true},
	}}
	legacy := &fakeGameConfigVolumeRepo{volumes: map[int64]*manman.GameConfigVolume{}}
	return NewGameConfigVolumeHandler(legacy).WithScopes(scopes, actions), scopes, legacy
}

// savedVolumes mirrors the fixture's current scope as a request list.
func savedVolumes() []*pb.ScopedGameConfigVolume {
	return []*pb.ScopedGameConfigVolume{
		{VolumeId: 10, Name: "data", ContainerPath: "/data", VolumeType: "bind"},
		{VolumeId: 11, Name: "saves", ContainerPath: "/saves", VolumeType: "named"},
	}
}

func saveVolumes(h *GameConfigVolumeHandler, version int64, vols []*pb.ScopedGameConfigVolume) (*pb.SaveGameConfigVolumeScopeResponse, error) {
	return h.SaveGameConfigVolumeScope(context.Background(), &pb.SaveGameConfigVolumeScopeRequest{
		GameConfigId: testConfigID, ExpectedVersion: version, Volumes: vols,
	})
}

func fieldViolations(t *testing.T, err error) []*errdetails.BadRequest_FieldViolation {
	t.Helper()
	st := status.Convert(err)
	if st.Code() != codes.InvalidArgument {
		t.Fatalf("code = %v, want InvalidArgument (%v)", st.Code(), err)
	}
	for _, d := range st.Details() {
		if br, ok := d.(*errdetails.BadRequest); ok {
			return br.FieldViolations
		}
	}
	t.Fatalf("no BadRequest detail on %v", err)
	return nil
}

func hasViolation(vs []*errdetails.BadRequest_FieldViolation, field string) bool {
	for _, v := range vs {
		if v.Field == field {
			return true
		}
	}
	return false
}

func TestSaveVolumeScopeRejectsOverlappingMountPaths(t *testing.T) {
	tests := []struct {
		name    string
		a, b    string
		overlap bool
	}{
		{name: "equal", a: "/data", b: "/data", overlap: true},
		{name: "nested", a: "/data", b: "/data/sub", overlap: true},
		{name: "trailing slash equal", a: "/data/", b: "/data", overlap: true},
		{name: "root contains all", a: "/", b: "/x", overlap: true},
		{name: "shared prefix not nested", a: "/data", b: "/database", overlap: false},
		{name: "siblings", a: "/a/b", b: "/a/c", overlap: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, scopes, _ := newVolumeScopeFixture()
			vols := savedVolumes()
			vols[0].ContainerPath = tt.a
			vols[1].ContainerPath = tt.b
			_, err := saveVolumes(h, 3, vols)
			if !tt.overlap {
				if err != nil {
					t.Fatalf("save: %v", err)
				}
				return
			}
			if !hasViolation(fieldViolations(t, err), "volumes[1].container_path") {
				t.Errorf("missing container_path violation: %v", err)
			}
			if len(scopes.saves) != 0 {
				t.Errorf("rejected save wrote %d times", len(scopes.saves))
			}
		})
	}
}

func TestSaveVolumeScopeRejectsNonPositiveBackupCadence(t *testing.T) {
	h, scopes, _ := newVolumeScopeFixture()
	vols := savedVolumes()
	vols[0].Backup = &pb.ScopedBackupSchedule{CadenceMinutes: 0, BackupPath: ".", Enabled: true}
	_, err := saveVolumes(h, 3, vols)
	if !hasViolation(fieldViolations(t, err), "volumes[0].cadence_minutes") {
		t.Errorf("missing cadence_minutes violation: %v", err)
	}
	if len(scopes.saves) != 0 {
		t.Errorf("rejected save wrote %d times", len(scopes.saves))
	}

	vols[0].Backup.CadenceMinutes = 30
	if _, err := saveVolumes(h, 3, vols); err != nil {
		t.Fatalf("save with cadence 30: %v", err)
	}
}

func TestSaveVolumeScopeIdentityGuard(t *testing.T) {
	startEmpty := &pb.VolumeIdentityAck{DataChoice: pb.VolumeDataChoice_VOLUME_DATA_CHOICE_START_EMPTY}
	move := &pb.VolumeIdentityAck{DataChoice: pb.VolumeDataChoice_VOLUME_DATA_CHOICE_MOVE}
	tests := []struct {
		name   string
		mutate func(v *pb.ScopedGameConfigVolume)
		ok     bool
	}{
		{name: "rename without ack", mutate: func(v *pb.ScopedGameConfigVolume) { v.Name = "data2" }},
		{name: "type switch without ack", mutate: func(v *pb.ScopedGameConfigVolume) { v.VolumeType = "named" }},
		{name: "rename with move ack", mutate: func(v *pb.ScopedGameConfigVolume) { v.Name = "data2"; v.IdentityAck = move }},
		{name: "rename with start_empty ack", ok: true, mutate: func(v *pb.ScopedGameConfigVolume) { v.Name = "data2"; v.IdentityAck = startEmpty }},
		{name: "type switch with start_empty ack", ok: true, mutate: func(v *pb.ScopedGameConfigVolume) { v.VolumeType = "named"; v.IdentityAck = startEmpty }},
		{name: "omitted type keeps saved type", ok: true, mutate: func(v *pb.ScopedGameConfigVolume) { v.VolumeType = "" }},
		{name: "non-identity edit needs no ack", ok: true, mutate: func(v *pb.ScopedGameConfigVolume) { v.ReadOnly = true; v.ContainerPath = "/data2" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, scopes, _ := newVolumeScopeFixture()
			vols := savedVolumes()
			tt.mutate(vols[0])
			_, err := saveVolumes(h, 3, vols)
			if tt.ok {
				if err != nil {
					t.Fatalf("save: %v", err)
				}
				if len(scopes.saves) != 1 {
					t.Fatalf("saves = %d, want 1", len(scopes.saves))
				}
				return
			}
			vs := fieldViolations(t, err)
			if !hasViolation(vs, "volumes[0].identity_ack") {
				t.Errorf("missing identity_ack violation: %v", vs)
			}
			if len(scopes.saves) != 0 {
				t.Errorf("rejected save wrote %d times", len(scopes.saves))
			}
		})
	}
}

func TestSaveVolumeScopeIdentityMessageNamesConsequences(t *testing.T) {
	h, _, _ := newVolumeScopeFixture()
	vols := savedVolumes()
	vols[0].Name = "renamed"
	vs := fieldViolations(t, func() error { _, err := saveVolumes(h, 3, vols); return err }())
	desc := vs[0].Description
	for _, want := range []string{"new, empty location", "old data stays on the host", "not cleaned up"} {
		if !strings.Contains(desc, want) {
			t.Errorf("description %q missing %q", desc, want)
		}
	}
}

func TestSaveVolumeScopeReattachGuard(t *testing.T) {
	tests := []struct {
		name    string
		setup   func(*fakeVolumeScopeRepo)
		vols    func() []*pb.ScopedGameConfigVolume
		ack     bool
		wantErr bool
	}{
		{
			name:  "previously deleted name without ack",
			setup: func(r *fakeVolumeScopeRepo) { r.deleted["old"] = &manman.GameConfigVolume{VolumeID: 9, Name: "old"} },
			vols: func() []*pb.ScopedGameConfigVolume {
				return append(savedVolumes(), &pb.ScopedGameConfigVolume{Name: "old", ContainerPath: "/old", VolumeType: "named"})
			},
			wantErr: true,
		},
		{
			name:  "previously deleted name with ack",
			setup: func(r *fakeVolumeScopeRepo) { r.deleted["old"] = &manman.GameConfigVolume{VolumeID: 9, Name: "old"} },
			vols: func() []*pb.ScopedGameConfigVolume {
				return append(savedVolumes(), &pb.ScopedGameConfigVolume{Name: "old", ContainerPath: "/old", VolumeType: "named"})
			},
			ack: true,
		},
		{
			name: "name removed in the same save without ack",
			vols: func() []*pb.ScopedGameConfigVolume {
				return []*pb.ScopedGameConfigVolume{
					savedVolumes()[0],
					{Name: "saves", ContainerPath: "/saves", VolumeType: "named"},
				}
			},
			wantErr: true,
		},
		{
			name: "fresh name needs no ack",
			vols: func() []*pb.ScopedGameConfigVolume {
				return append(savedVolumes(), &pb.ScopedGameConfigVolume{Name: "fresh", ContainerPath: "/fresh", VolumeType: "bind"})
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, scopes, _ := newVolumeScopeFixture()
			if tt.setup != nil {
				tt.setup(scopes)
			}
			vols := tt.vols()
			newIdx := len(vols) - 1
			vols[newIdx].ReattachAck = tt.ack
			_, err := saveVolumes(h, 3, vols)
			if !tt.wantErr {
				if err != nil {
					t.Fatalf("save: %v", err)
				}
				return
			}
			vs := fieldViolations(t, err)
			field := "volumes[" + string(rune('0'+newIdx)) + "].reattach_ack"
			if !hasViolation(vs, field) {
				t.Errorf("missing %s violation: %v", field, vs)
			}
			if len(scopes.saves) != 0 {
				t.Errorf("rejected save wrote %d times", len(scopes.saves))
			}
		})
	}
}

func TestSaveVolumeScopePreBackupActionsMustBeEffective(t *testing.T) {
	tests := []struct {
		name    string
		ids     []int64
		wantBad []string
	}{
		{name: "visible action", ids: []int64{100}},
		{name: "hidden action", ids: []int64{100, 101}, wantBad: []string{"volumes[0].backup.pre_backup_action_ids[1]"}},
		{name: "unknown action", ids: []int64{999}, wantBad: []string{"volumes[0].backup.pre_backup_action_ids[0]"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, scopes, _ := newVolumeScopeFixture()
			vols := savedVolumes()
			vols[0].Backup = &pb.ScopedBackupSchedule{CadenceMinutes: 60, Enabled: true, PreBackupActionIds: tt.ids}
			_, err := saveVolumes(h, 3, vols)
			if len(tt.wantBad) == 0 {
				if err != nil {
					t.Fatalf("save: %v", err)
				}
				got := scopes.saves[0][0].PreBackupActionIDs
				if len(got) != len(tt.ids) || got[0] != tt.ids[0] {
					t.Errorf("saved pre-backup ids = %v, want %v", got, tt.ids)
				}
				return
			}
			vs := fieldViolations(t, err)
			for _, f := range tt.wantBad {
				if !hasViolation(vs, f) {
					t.Errorf("missing %s violation: %v", f, vs)
				}
			}
			if len(scopes.saves) != 0 {
				t.Errorf("rejected save wrote %d times", len(scopes.saves))
			}
		})
	}
}

func TestSaveVolumeScopeConflictAndFailureMapping(t *testing.T) {
	t.Run("stale expected version", func(t *testing.T) {
		h, scopes, _ := newVolumeScopeFixture()
		_, err := saveVolumes(h, 2, savedVolumes())
		st := status.Convert(err)
		if st.Code() != codes.FailedPrecondition {
			t.Fatalf("code = %v, want FailedPrecondition", st.Code())
		}
		var conflict *pb.ScopeConflict
		for _, d := range st.Details() {
			if c, ok := d.(*pb.ScopeConflict); ok {
				conflict = c
			}
		}
		if conflict == nil || conflict.CurrentVersion != 3 || len(conflict.GetVolumeScope().GetVolumes()) != 2 {
			t.Errorf("conflict detail = %v, want version 3 with 2 volumes", conflict)
		}
		if len(scopes.saves) != 0 {
			t.Errorf("stale save wrote %d times", len(scopes.saves))
		}
	})
	t.Run("repository conflict carries snapshot", func(t *testing.T) {
		h, scopes, _ := newVolumeScopeFixture()
		snap, _ := json.Marshal([]*repository.VolumeScopeEntry{
			{Volume: &manman.GameConfigVolume{VolumeID: 12, ConfigID: testConfigID, Name: "other", ContainerPath: "/o"}},
		})
		scopes.saveErr = &repository.ErrScopeConflict{Current: 4, SavedBy: "bob", Snapshot: snap}
		_, err := saveVolumes(h, 3, savedVolumes())
		st := status.Convert(err)
		if st.Code() != codes.FailedPrecondition {
			t.Fatalf("code = %v, want FailedPrecondition", st.Code())
		}
		c, ok := st.Details()[0].(*pb.ScopeConflict)
		if !ok || c.CurrentVersion != 4 || c.SavedBy != "bob" || c.GetVolumeScope().GetVolumes()[0].Name != "other" {
			t.Errorf("conflict detail = %v", st.Details())
		}
	})
	t.Run("repository invalid", func(t *testing.T) {
		h, scopes, _ := newVolumeScopeFixture()
		scopes.saveErr = &repository.ErrActionInUse{ActionName: "save", Volumes: []string{"data"}}
		_, err := saveVolumes(h, 3, savedVolumes())
		if got := status.Code(err); got != codes.InvalidArgument {
			t.Errorf("code = %v, want InvalidArgument", got)
		}
	})
	t.Run("repository failure is retryable", func(t *testing.T) {
		h, scopes, _ := newVolumeScopeFixture()
		scopes.saveErr = errors.New("connection reset")
		_, err := saveVolumes(h, 3, savedVolumes())
		if got := status.Code(err); got != codes.Unavailable {
			t.Errorf("code = %v, want Unavailable", got)
		}
		if !strings.Contains(err.Error(), "nothing was written") {
			t.Errorf("error %q does not say nothing was written", err)
		}
	})
}

// Removing a volume is a soft delete through the scope save: the handler
// never hard-deletes the row and holds no host command publisher.
func TestSaveVolumeScopeDeleteIsSoftAndSendsNoHostCommand(t *testing.T) {
	h, scopes, legacy := newVolumeScopeFixture()
	legacy.volumes[11] = &manman.GameConfigVolume{VolumeID: 11, ConfigID: testConfigID, Name: "saves"}
	resp, err := saveVolumes(h, 3, savedVolumes()[:1])
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	if len(scopes.saves) != 1 || len(scopes.saves[0]) != 1 || scopes.saves[0][0].Volume.VolumeID != 10 {
		t.Fatalf("saved list = %v, want only volume 10", scopes.saves)
	}
	if _, ok := legacy.volumes[11]; !ok {
		t.Error("removed volume was hard-deleted")
	}
	if resp.Scope.Version != 4 || len(resp.Scope.Volumes) != 1 {
		t.Errorf("response scope = %v", resp.Scope)
	}
	if h.repo != legacy || h.scopes != scopes {
		t.Error("handler dependencies changed")
	}
}

func TestVolumeScopeRoundTripPreservesFields(t *testing.T) {
	h, _, _ := newVolumeScopeFixture()
	vols := savedVolumes()
	vols[0].Description = "world data"
	vols[0].HostSubpath = "world"
	vols[0].ReadOnly = true
	vols[0].Backup = &pb.ScopedBackupSchedule{CadenceMinutes: 30, BackupPath: "world", Enabled: true, PreBackupActionIds: []int64{100}}
	if _, err := saveVolumes(h, 3, vols); err != nil {
		t.Fatalf("save: %v", err)
	}
	got, err := h.GetGameConfigVolumeScope(context.Background(), &pb.GetGameConfigVolumeScopeRequest{GameConfigId: testConfigID})
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	v := got.Scope.Volumes[0]
	if got.Scope.Version != 4 || v.Description != "world data" || v.HostSubpath != "world" || !v.ReadOnly ||
		v.VolumeType != "bind" || v.Backup.GetCadenceMinutes() != 30 || v.Backup.GetPreBackupActionIds()[0] != 100 {
		t.Errorf("round-tripped volume = %v (version %d)", v, got.Scope.Version)
	}
}

func TestVolumeScopeRPCsRequireConfigID(t *testing.T) {
	h, _, _ := newVolumeScopeFixture()
	if _, err := h.GetGameConfigVolumeScope(context.Background(), &pb.GetGameConfigVolumeScopeRequest{}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("get code = %v, want InvalidArgument", status.Code(err))
	}
	if _, err := h.SaveGameConfigVolumeScope(context.Background(), &pb.SaveGameConfigVolumeScopeRequest{}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("save code = %v, want InvalidArgument", status.Code(err))
	}
	unconfigured := NewGameConfigVolumeHandler(&fakeGameConfigVolumeRepo{})
	if _, err := unconfigured.SaveGameConfigVolumeScope(context.Background(), &pb.SaveGameConfigVolumeScopeRequest{GameConfigId: 1}); status.Code(err) != codes.Unimplemented {
		t.Errorf("unconfigured code = %v, want Unimplemented", status.Code(err))
	}
}
