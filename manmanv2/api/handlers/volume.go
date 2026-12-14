package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/whale-net/everything/manmanv2/models"
	"github.com/whale-net/everything/manmanv2/api/repository"
	pb "github.com/whale-net/everything/manmanv2/protos"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// GameConfigVolumeHandler handles GameConfigVolume-related RPCs
type GameConfigVolumeHandler struct {
	repo    repository.GameConfigVolumeRepository
	scopes  repository.VolumeScopeRepository
	actions repository.ActionScopeRepository
}

func NewGameConfigVolumeHandler(repo repository.GameConfigVolumeRepository) *GameConfigVolumeHandler {
	return &GameConfigVolumeHandler{repo: repo}
}

// WithScopes enables the volume scope RPCs: scopes loads and saves a config's
// volumes, actions resolves the config's effective action list for
// pre-backup validation.
func (h *GameConfigVolumeHandler) WithScopes(scopes repository.VolumeScopeRepository, actions repository.ActionScopeRepository) *GameConfigVolumeHandler {
	h.scopes = scopes
	h.actions = actions
	return h
}

// GetGameConfigVolumeScope returns all live volumes of one config with their
// backup schedules and the scope's current version.
func (h *GameConfigVolumeHandler) GetGameConfigVolumeScope(ctx context.Context, req *pb.GetGameConfigVolumeScopeRequest) (*pb.GetGameConfigVolumeScopeResponse, error) {
	if h.scopes == nil {
		return nil, status.Error(codes.Unimplemented, "volume scopes are not configured")
	}
	if req.GameConfigId <= 0 {
		return nil, volumeScopeInvalid("game_config_id is required", violation("game_config_id", "required"))
	}
	scope, err := h.scopes.LoadVolumeScope(ctx, req.GameConfigId)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "failed to load volume scope: %v", err)
	}
	return &pb.GetGameConfigVolumeScopeResponse{Scope: volumeScopeToProto(scope.ConfigID, scope.Version, scope.Volumes)}, nil
}

// SaveGameConfigVolumeScope validates and atomically saves all volumes of one
// config. Deleted volumes are soft-deleted; host data is never touched.
func (h *GameConfigVolumeHandler) SaveGameConfigVolumeScope(ctx context.Context, req *pb.SaveGameConfigVolumeScopeRequest) (*pb.SaveGameConfigVolumeScopeResponse, error) {
	if h.scopes == nil {
		return nil, status.Error(codes.Unimplemented, "volume scopes are not configured")
	}
	if req.GameConfigId <= 0 {
		return nil, volumeScopeInvalid("game_config_id is required", violation("game_config_id", "required"))
	}
	configID := req.GameConfigId

	current, err := h.scopes.LoadVolumeScope(ctx, configID)
	if err != nil {
		return nil, status.Errorf(codes.Unavailable, "failed to load volume scope: %v", err)
	}
	if current.Version != req.ExpectedVersion {
		return nil, volumeScopeConflict(&repository.ErrScopeConflict{Current: current.Version}, current.Volumes)
	}

	violations := validateVolumeShapes(req.Volumes)
	violations = append(violations, validateVolumeIdentity(current.Volumes, req.Volumes)...)
	reattach, err := h.validateVolumeReattach(ctx, configID, current.Volumes, req.Volumes)
	if err != nil {
		return nil, status.Errorf(codes.Unavailable, "failed to check deleted volumes: %v", err)
	}
	violations = append(violations, reattach...)
	actions, err := h.validatePreBackupActions(ctx, configID, req.Volumes)
	if err != nil {
		return nil, status.Errorf(codes.Unavailable, "failed to load effective action list: %v", err)
	}
	violations = append(violations, actions...)
	if len(violations) > 0 {
		return nil, volumeScopeInvalid("volume scope is invalid", violations...)
	}

	entries := make([]*repository.VolumeScopeEntry, len(req.Volumes))
	for i, v := range req.Volumes {
		entries[i] = scopedVolumeFromProto(configID, v)
	}
	saved, err := h.scopes.SaveVolumeScope(ctx, configID, entries, repository.ScopeSaveMeta{ExpectedVersion: req.ExpectedVersion})
	if err != nil {
		return nil, volumeScopeSaveError(err)
	}
	return &pb.SaveGameConfigVolumeScopeResponse{Scope: volumeScopeToProto(saved.ConfigID, saved.Version, saved.Volumes)}, nil
}

// validateVolumeShapes checks required fields and rejects container paths
// that are equal to or nested inside another volume's path.
func validateVolumeShapes(volumes []*pb.ScopedGameConfigVolume) []*errdetails.BadRequest_FieldViolation {
	var out []*errdetails.BadRequest_FieldViolation
	paths := make([]string, len(volumes))
	for i, v := range volumes {
		if v == nil {
			out = append(out, violation(fmt.Sprintf("volumes[%d]", i), "volume is empty"))
			continue
		}
		if strings.TrimSpace(v.Name) == "" {
			out = append(out, violation(fmt.Sprintf("volumes[%d].name", i), "name is required"))
		}
		switch v.VolumeType {
		case "", "bind", "named":
		default:
			out = append(out, violation(fmt.Sprintf("volumes[%d].volume_type", i), fmt.Sprintf("unknown volume type %q", v.VolumeType)))
		}
		if b := v.Backup; b != nil && b.CadenceMinutes < 1 {
			out = append(out, violation(fmt.Sprintf("volumes[%d].cadence_minutes", i), "backup cadence must be at least 1 minute"))
		}
		if !strings.HasPrefix(v.ContainerPath, "/") {
			out = append(out, violation(fmt.Sprintf("volumes[%d].container_path", i), "container path must be absolute"))
			continue
		}
		paths[i] = path.Clean(v.ContainerPath)
	}
	for i := range paths {
		for j := 0; j < i; j++ {
			if paths[i] == "" || paths[j] == "" || !mountPathsOverlap(paths[i], paths[j]) {
				continue
			}
			out = append(out, violation(fmt.Sprintf("volumes[%d].container_path", i),
				fmt.Sprintf("container path %s overlaps volume %q at %s", paths[i], volumes[j].Name, paths[j])))
		}
	}
	return out
}

// mountPathsOverlap reports whether two cleaned absolute paths are equal or
// one contains the other.
func mountPathsOverlap(a, b string) bool {
	if a == b || a == "/" || b == "/" {
		return true
	}
	return strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}

// validateVolumeIdentity rejects renaming a saved volume or switching it
// between bind and named unless the request acknowledges start_empty.
func validateVolumeIdentity(current []*repository.VolumeScopeEntry, volumes []*pb.ScopedGameConfigVolume) []*errdetails.BadRequest_FieldViolation {
	byID := make(map[int64]*manman.GameConfigVolume, len(current))
	for _, c := range current {
		byID[c.Volume.VolumeID] = c.Volume
	}
	var out []*errdetails.BadRequest_FieldViolation
	for i, v := range volumes {
		if v == nil || v.VolumeId == 0 {
			continue
		}
		saved, ok := byID[v.VolumeId]
		if !ok {
			out = append(out, violation(fmt.Sprintf("volumes[%d].volume_id", i), fmt.Sprintf("volume %d is not in this config", v.VolumeId)))
			continue
		}
		renamed := v.Name != saved.Name
		retyped := v.VolumeType != "" && v.VolumeType != saved.VolumeType
		if !renamed && !retyped {
			continue
		}
		field := fmt.Sprintf("volumes[%d].identity_ack", i)
		switch v.GetIdentityAck().GetDataChoice() {
		case pb.VolumeDataChoice_VOLUME_DATA_CHOICE_START_EMPTY:
		case pb.VolumeDataChoice_VOLUME_DATA_CHOICE_MOVE:
			out = append(out, violation(field, "moving volume data is not supported; acknowledge start_empty instead"))
		default:
			out = append(out, violation(field, fmt.Sprintf(
				"changing the name or type of volume %q gives each deployment a new, empty location; the old data stays on the host and is not cleaned up. Acknowledge start_empty to continue",
				saved.Name)))
		}
	}
	return out
}

// validateVolumeReattach requires reattach_ack on a new volume whose name
// belongs to a deleted volume, or to a saved volume this save removes.
func (h *GameConfigVolumeHandler) validateVolumeReattach(ctx context.Context, configID int64, current []*repository.VolumeScopeEntry, volumes []*pb.ScopedGameConfigVolume) ([]*errdetails.BadRequest_FieldViolation, error) {
	kept := make(map[int64]bool, len(volumes))
	for _, v := range volumes {
		if v != nil && v.VolumeId != 0 {
			kept[v.VolumeId] = true
		}
	}
	removed := make(map[string]bool)
	for _, c := range current {
		if !kept[c.Volume.VolumeID] {
			removed[c.Volume.Name] = true
		}
	}
	var out []*errdetails.BadRequest_FieldViolation
	for i, v := range volumes {
		if v == nil || v.VolumeId != 0 || v.ReattachAck {
			continue
		}
		deleted := removed[v.Name]
		if !deleted {
			prior, err := h.scopes.GetDeletedVolumeByName(ctx, configID, v.Name)
			if err != nil {
				return nil, err
			}
			deleted = prior != nil
		}
		if deleted {
			out = append(out, violation(fmt.Sprintf("volumes[%d].reattach_ack", i), fmt.Sprintf(
				"a deleted volume named %q exists; creating it reattaches that volume's existing data. Acknowledge reattach to continue", v.Name)))
		}
	}
	return out, nil
}

// validatePreBackupActions requires every pre-backup action to be in the
// config's effective (visible) action list.
func (h *GameConfigVolumeHandler) validatePreBackupActions(ctx context.Context, configID int64, volumes []*pb.ScopedGameConfigVolume) ([]*errdetails.BadRequest_FieldViolation, error) {
	needed := false
	for _, v := range volumes {
		if len(v.GetBackup().GetPreBackupActionIds()) > 0 {
			needed = true
			break
		}
	}
	if !needed || h.actions == nil {
		return nil, nil
	}
	scope, err := h.actions.LoadActionScope(ctx, repository.ActionScopeKey{DefinitionLevel: manman.ActionLevelGameConfig, EntityID: configID})
	if err != nil {
		return nil, err
	}
	effective := make(map[int64]bool, len(scope.Actions))
	for _, a := range scope.Actions {
		if !a.Hidden {
			effective[a.Action.ActionID] = true
		}
	}
	var out []*errdetails.BadRequest_FieldViolation
	for i, v := range volumes {
		for j, id := range v.GetBackup().GetPreBackupActionIds() {
			if !effective[id] {
				out = append(out, violation(fmt.Sprintf("volumes[%d].backup.pre_backup_action_ids[%d]", i, j),
					fmt.Sprintf("action %d is not in this config's action list", id)))
			}
		}
	}
	return out, nil
}

func violation(field, desc string) *errdetails.BadRequest_FieldViolation {
	return &errdetails.BadRequest_FieldViolation{Field: field, Description: desc}
}

// volumeScopeInvalid builds INVALID_ARGUMENT with a BadRequest detail.
func volumeScopeInvalid(msg string, violations ...*errdetails.BadRequest_FieldViolation) error {
	st := status.New(codes.InvalidArgument, msg)
	if withDetail, err := st.WithDetails(&errdetails.BadRequest{FieldViolations: violations}); err == nil {
		st = withDetail
	}
	return st.Err()
}

// volumeScopeConflict builds FAILED_PRECONDITION carrying the current scope.
func volumeScopeConflict(c *repository.ErrScopeConflict, volumes []*repository.VolumeScopeEntry) error {
	detail := &pb.ScopeConflict{
		CurrentVersion: c.Current,
		SavedBy:        c.SavedBy,
	}
	if !c.SavedAt.IsZero() {
		detail.SavedAt = c.SavedAt.Unix()
	}
	detail.CurrentContent = &pb.ScopeConflict_VolumeScope{VolumeScope: volumeScopeToProto(0, c.Current, volumes)}
	st := status.New(codes.FailedPrecondition, fmt.Sprintf("volume scope version is stale: current version is %d", c.Current))
	if withDetail, err := st.WithDetails(detail); err == nil {
		st = withDetail
	}
	return st.Err()
}

// volumeScopeSaveError maps a repository save error: stale version to
// FAILED_PRECONDITION, invalid list to INVALID_ARGUMENT, anything else to a
// retryable UNAVAILABLE. Nothing was written in any of these cases.
func volumeScopeSaveError(err error) error {
	var conflict *repository.ErrScopeConflict
	if errors.As(err, &conflict) {
		var volumes []*repository.VolumeScopeEntry
		if len(conflict.Snapshot) > 0 {
			if jsonErr := json.Unmarshal(conflict.Snapshot, &volumes); jsonErr != nil {
				volumes = nil
			}
		}
		return volumeScopeConflict(conflict, volumes)
	}
	if errors.Is(err, repository.ErrScopeInvalid) {
		return volumeScopeInvalid(err.Error(), violation("volumes", err.Error()))
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return status.FromContextError(err).Err()
	}
	return status.Errorf(codes.Unavailable, "failed to save volume scope, nothing was written: %v", err)
}

func scopedVolumeFromProto(configID int64, v *pb.ScopedGameConfigVolume) *repository.VolumeScopeEntry {
	e := &repository.VolumeScopeEntry{Volume: &manman.GameConfigVolume{
		VolumeID:      v.VolumeId,
		ConfigID:      configID,
		Name:          v.Name,
		Description:   stringPtr(v.Description),
		ContainerPath: path.Clean(v.ContainerPath),
		HostSubpath:   stringPtr(v.HostSubpath),
		ReadOnly:      v.ReadOnly,
		VolumeType:    v.VolumeType,
	}}
	if b := v.Backup; b != nil {
		e.BackupConfig = &manman.BackupConfig{
			BackupConfigID: b.BackupConfigId,
			VolumeID:       v.VolumeId,
			CadenceMinutes: int(b.CadenceMinutes),
			BackupPath:     b.BackupPath,
			Enabled:        b.Enabled,
		}
		e.PreBackupActionIDs = append([]int64(nil), b.PreBackupActionIds...)
	}
	return e
}

func volumeScopeToProto(configID, version int64, volumes []*repository.VolumeScopeEntry) *pb.GameConfigVolumeScope {
	out := &pb.GameConfigVolumeScope{GameConfigId: configID, Version: version}
	for _, e := range volumes {
		if e == nil || e.Volume == nil {
			continue
		}
		if out.GameConfigId == 0 {
			out.GameConfigId = e.Volume.ConfigID
		}
		v := &pb.ScopedGameConfigVolume{
			VolumeId:      e.Volume.VolumeID,
			Name:          e.Volume.Name,
			VolumeType:    e.Volume.VolumeType,
			ContainerPath: e.Volume.ContainerPath,
			ReadOnly:      e.Volume.ReadOnly,
		}
		if e.Volume.Description != nil {
			v.Description = *e.Volume.Description
		}
		if e.Volume.HostSubpath != nil {
			v.HostSubpath = *e.Volume.HostSubpath
		}
		if c := e.BackupConfig; c != nil {
			v.Backup = &pb.ScopedBackupSchedule{
				BackupConfigId:     c.BackupConfigID,
				CadenceMinutes:     int32(c.CadenceMinutes),
				BackupPath:         c.BackupPath,
				Enabled:            c.Enabled,
				PreBackupActionIds: append([]int64(nil), e.PreBackupActionIDs...),
			}
		}
		out.Volumes = append(out.Volumes, v)
	}
	return out
}

func (h *GameConfigVolumeHandler) CreateGameConfigVolume(ctx context.Context, req *pb.CreateGameConfigVolumeRequest) (*pb.CreateGameConfigVolumeResponse, error) {
	volumeType := req.VolumeType
	if volumeType == "" {
		volumeType = "bind"
	}

	volume := &manman.GameConfigVolume{
		ConfigID:      req.ConfigId,
		Name:          req.Name,
		Description:   stringPtr(req.Description),
		ContainerPath: req.ContainerPath,
		HostSubpath:   stringPtr(req.HostSubpath),
		ReadOnly:      req.ReadOnly,
		VolumeType:    volumeType,
	}

	created, err := h.repo.Create(ctx, volume)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "failed to create game config volume: %v", err)
	}

	return &pb.CreateGameConfigVolumeResponse{
		Volume: gameConfigVolumeToProto(created),
	}, nil
}

func (h *GameConfigVolumeHandler) GetGameConfigVolume(ctx context.Context, req *pb.GetGameConfigVolumeRequest) (*pb.GetGameConfigVolumeResponse, error) {
	volume, err := h.repo.Get(ctx, req.VolumeId)
	if err != nil {
		return nil, status.Errorf(codes.NotFound, "game config volume not found: %v", err)
	}

	return &pb.GetGameConfigVolumeResponse{
		Volume: gameConfigVolumeToProto(volume),
	}, nil
}

func (h *GameConfigVolumeHandler) ListGameConfigVolumes(ctx context.Context, req *pb.ListGameConfigVolumesRequest) (*pb.ListGameConfigVolumesResponse, error) {
	volumes, err := h.repo.ListByGameConfig(ctx, req.ConfigId)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "failed to list game config volumes: %v", err)
	}

	pbVolumes := make([]*pb.GameConfigVolume, len(volumes))
	for i, v := range volumes {
		pbVolumes[i] = gameConfigVolumeToProto(v)
	}

	return &pb.ListGameConfigVolumesResponse{
		Volumes: pbVolumes,
	}, nil
}

func (h *GameConfigVolumeHandler) UpdateGameConfigVolume(ctx context.Context, req *pb.UpdateGameConfigVolumeRequest) (*pb.UpdateGameConfigVolumeResponse, error) {
	volume, err := h.repo.Get(ctx, req.VolumeId)
	if err != nil {
		return nil, status.Errorf(codes.NotFound, "game config volume not found: %v", err)
	}

	volume.Name = req.Name
	volume.Description = stringPtr(req.Description)
	volume.ContainerPath = req.ContainerPath
	volume.HostSubpath = stringPtr(req.HostSubpath)
	volume.ReadOnly = req.ReadOnly
	if req.VolumeType != "" {
		volume.VolumeType = req.VolumeType
	}

	if err := h.repo.Update(ctx, volume); err != nil {
		return nil, status.Errorf(codes.Internal, "failed to update game config volume: %v", err)
	}

	return &pb.UpdateGameConfigVolumeResponse{
		Volume: gameConfigVolumeToProto(volume),
	}, nil
}

func (h *GameConfigVolumeHandler) DeleteGameConfigVolume(ctx context.Context, req *pb.DeleteGameConfigVolumeRequest) (*pb.DeleteGameConfigVolumeResponse, error) {
	if err := h.repo.Delete(ctx, req.VolumeId); err != nil {
		return nil, status.Errorf(codes.Internal, "failed to delete game config volume: %v", err)
	}

	return &pb.DeleteGameConfigVolumeResponse{}, nil
}

func gameConfigVolumeToProto(v *manman.GameConfigVolume) *pb.GameConfigVolume {
	proto := &pb.GameConfigVolume{
		VolumeId:      v.VolumeID,
		ConfigId:      v.ConfigID,
		Name:          v.Name,
		ContainerPath: v.ContainerPath,
		ReadOnly:      v.ReadOnly,
		VolumeType:    v.VolumeType,
	}

	if v.Description != nil {
		proto.Description = *v.Description
	}
	if v.HostSubpath != nil {
		proto.HostSubpath = *v.HostSubpath
	}

	return proto
}
