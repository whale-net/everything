package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/whale-net/everything/manmanv2/api/repository"
	hostconfig "github.com/whale-net/everything/manmanv2/host/config"
	"github.com/whale-net/everything/manmanv2/models"
	pb "github.com/whale-net/everything/manmanv2/protos"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// ConfigurationPatchHandler handles ConfigurationPatch-related RPCs
type ConfigurationPatchHandler struct {
	repo repository.ConfigurationPatchRepository
}

func NewConfigurationPatchHandler(repo repository.ConfigurationPatchRepository) *ConfigurationPatchHandler {
	return &ConfigurationPatchHandler{repo: repo}
}

func (h *ConfigurationPatchHandler) CreateConfigurationPatch(ctx context.Context, req *pb.CreateConfigurationPatchRequest) (*pb.CreateConfigurationPatchResponse, error) {
	patch := &manman.ConfigurationPatch{
		StrategyID:   req.StrategyId,
		PatchLevel:   req.PatchLevel,
		EntityID:     req.EntityId,
		PatchContent: stringPtr(req.PatchContent),
		PatchFormat:  req.PatchFormat,
		PatchOrder:   int(req.PatchOrder),
		VolumeID:     normalizeVolumeID(req.VolumeId),
		PathOverride: normalizePathOverride(req.PathOverride),
	}

	if err := h.validatePatchTargets(ctx, patch); err != nil {
		return nil, err
	}

	patch, err := h.repo.Create(ctx, patch)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "failed to create configuration patch: %v", err)
	}

	return &pb.CreateConfigurationPatchResponse{
		Patch: patchToProto(patch),
	}, nil
}

func (h *ConfigurationPatchHandler) UpdateConfigurationPatch(ctx context.Context, req *pb.UpdateConfigurationPatchRequest) (*pb.UpdateConfigurationPatchResponse, error) {
	patch, err := h.repo.Get(ctx, req.PatchId)
	if err != nil {
		return nil, status.Errorf(codes.NotFound, "configuration patch not found: %v", err)
	}

	patch.PatchContent = stringPtr(req.PatchContent)
	patch.PatchFormat = req.PatchFormat
	patch.PatchOrder = int(req.PatchOrder)
	// Unset fields keep the current target; set-to-zero/empty clears it.
	if req.VolumeId != nil {
		patch.VolumeID = normalizeVolumeID(req.VolumeId)
	}
	if req.PathOverride != nil {
		patch.PathOverride = normalizePathOverride(req.PathOverride)
	}

	if err := h.validatePatchTargets(ctx, patch); err != nil {
		return nil, err
	}

	if err := h.repo.Update(ctx, patch); err != nil {
		return nil, status.Errorf(codes.Internal, "failed to update configuration patch: %v", err)
	}

	return &pb.UpdateConfigurationPatchResponse{
		Patch: patchToProto(patch),
	}, nil
}

func (h *ConfigurationPatchHandler) DeleteConfigurationPatch(ctx context.Context, req *pb.DeleteConfigurationPatchRequest) (*pb.DeleteConfigurationPatchResponse, error) {
	if err := h.repo.Delete(ctx, req.PatchId); err != nil {
		return nil, status.Errorf(codes.Internal, "failed to delete configuration patch: %v", err)
	}

	return &pb.DeleteConfigurationPatchResponse{}, nil
}

func (h *ConfigurationPatchHandler) ListConfigurationPatches(ctx context.Context, req *pb.ListConfigurationPatchesRequest) (*pb.ListConfigurationPatchesResponse, error) {
	var strategyID *int64
	var patchLevel *string
	var entityID *int64

	if req.StrategyId != nil {
		strategyID = req.StrategyId
	}
	if req.PatchLevel != nil {
		patchLevel = req.PatchLevel
	}
	if req.EntityId != nil {
		entityID = req.EntityId
	}

	patches, err := h.repo.List(ctx, strategyID, patchLevel, entityID)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "failed to list configuration patches: %v", err)
	}

	pbPatches := make([]*pb.ConfigurationPatch, len(patches))
	for i, p := range patches {
		pbPatches[i] = patchToProto(p)
	}

	return &pb.ListConfigurationPatchesResponse{
		Patches: pbPatches,
	}, nil
}

func patchToProto(p *manman.ConfigurationPatch) *pb.ConfigurationPatch {
	// Saved-at timestamps (task #2096, FR3): surface the persisted
	// created_at/updated_at so clients (the UI pending-override hint)
	// can tell whether a session start's command build happened after
	// the latest saved edit. A zero time (patch not built from a DB row)
	// maps to 0 = unknown, so clients fail closed to "no hint".
	var createdAt, updatedAt int64
	if !p.CreatedAt.IsZero() {
		createdAt = p.CreatedAt.Unix()
	}
	if !p.UpdatedAt.IsZero() {
		updatedAt = p.UpdatedAt.Unix()
	}
	proto := &pb.ConfigurationPatch{
		PatchId:     p.PatchID,
		StrategyId:  p.StrategyID,
		PatchLevel:  p.PatchLevel,
		EntityId:    p.EntityID,
		PatchFormat: p.PatchFormat,
		PatchOrder:  int32(p.PatchOrder),
		CreatedAt:   createdAt,
		UpdatedAt:   updatedAt,
	}

	if p.PatchContent != nil {
		proto.PatchContent = *p.PatchContent
	}
	if p.VolumeID != nil {
		proto.VolumeId = *p.VolumeID
	}
	if p.PathOverride != nil {
		proto.PathOverride = *p.PathOverride
	}

	return proto
}

// validatePatchTargets rejects a write that would leave patches for the same
// file (strategy) at the same level/entity with differing volume_id or
// path_override. candidate is the patch as it would be persisted.
func (h *ConfigurationPatchHandler) validatePatchTargets(ctx context.Context, candidate *manman.ConfigurationPatch) error {
	siblings, err := h.repo.ListByStrategyAndEntity(ctx, candidate.StrategyID, candidate.PatchLevel, candidate.EntityID)
	if err != nil {
		return status.Errorf(codes.Internal, "failed to load sibling patches: %v", err)
	}
	for _, s := range siblings {
		if candidate.PatchID != 0 && s.PatchID == candidate.PatchID {
			continue
		}
		if !int64PtrEqual(s.VolumeID, candidate.VolumeID) || !stringPtrEqual(s.PathOverride, candidate.PathOverride) {
			return status.Errorf(codes.InvalidArgument,
				"patch target (volume_id, path_override) conflicts with patch %d for the same file at %s level; all patches for one file at one level must share a target",
				s.PatchID, candidate.PatchLevel)
		}
	}
	return nil
}

// normalizeVolumeID maps an unset or zero volume id to nil (strategy default).
func normalizeVolumeID(v *int64) *int64 {
	if v == nil || *v == 0 {
		return nil
	}
	id := *v
	return &id
}

// normalizePathOverride maps an unset or empty path override to nil (strategy default).
func normalizePathOverride(v *string) *string {
	if v == nil || *v == "" {
		return nil
	}
	p := *v
	return &p
}

func int64PtrEqual(a, b *int64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func stringPtrEqual(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// callerIdentityHeader is the gRPC metadata key naming who made a request;
// scope saves record it as the version's saved_by.
const callerIdentityHeader = "x-manman-actor"

// ConfigurationPatchScopeHandler loads and atomically saves all patches of one
// file (strategy) at one level.
type ConfigurationPatchScopeHandler struct {
	scopes     repository.PatchScopeRepository
	strategies repository.ConfigurationStrategyRepository
}

func NewConfigurationPatchScopeHandler(scopes repository.PatchScopeRepository, strategies repository.ConfigurationStrategyRepository) *ConfigurationPatchScopeHandler {
	return &ConfigurationPatchScopeHandler{scopes: scopes, strategies: strategies}
}

func (h *ConfigurationPatchScopeHandler) GetConfigurationPatchScope(ctx context.Context, req *pb.GetConfigurationPatchScopeRequest) (*pb.GetConfigurationPatchScopeResponse, error) {
	key, err := patchScopeKey(req.StrategyId, req.Level, req.EntityId)
	if err != nil {
		return nil, err
	}
	scope, err := h.scopes.LoadPatchScope(ctx, key)
	if err != nil {
		return nil, status.Errorf(codes.Unavailable, "failed to load patch scope: %v", err)
	}
	return &pb.GetConfigurationPatchScopeResponse{Scope: patchScopeToProto(scope)}, nil
}

// SaveConfigurationPatchScope validates the whole list before any write, then
// saves it in one transaction against req.ExpectedVersion.
func (h *ConfigurationPatchScopeHandler) SaveConfigurationPatchScope(ctx context.Context, req *pb.SaveConfigurationPatchScopeRequest) (*pb.SaveConfigurationPatchScopeResponse, error) {
	key, err := patchScopeKey(req.StrategyId, req.Level, req.EntityId)
	if err != nil {
		return nil, err
	}
	if req.ExpectedVersion < 0 {
		return nil, status.Error(codes.InvalidArgument, "expected_version must not be negative")
	}
	strategy, err := h.strategies.Get(ctx, req.StrategyId)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, status.Errorf(codes.NotFound, "configuration strategy %d not found", req.StrategyId)
		}
		return nil, status.Errorf(codes.Unavailable, "failed to load configuration strategy: %v", err)
	}
	warnings, err := validatePatchScope(strategy, req.Patches)
	if err != nil {
		return nil, err
	}

	patches := make([]*manman.ConfigurationPatch, 0, len(req.Patches))
	for _, p := range req.Patches {
		patches = append(patches, scopedPatchFromProto(key, p))
	}
	meta := repository.ScopeSaveMeta{ExpectedVersion: req.ExpectedVersion, SavedBy: callerIdentity(ctx)}
	saved, err := h.scopes.SavePatchScope(ctx, key, patches, meta)
	if err != nil {
		return nil, scopeSaveError(key, err)
	}
	return &pb.SaveConfigurationPatchScopeResponse{Scope: patchScopeToProto(saved), Warnings: warnings}, nil
}

// patchScopeKey validates a scope's identifying fields.
func patchScopeKey(strategyID int64, level string, entityID int64) (repository.PatchScopeKey, error) {
	if strategyID <= 0 {
		return repository.PatchScopeKey{}, status.Error(codes.InvalidArgument, "strategy_id is required")
	}
	if level != manman.PatchLevelGameConfig && level != manman.PatchLevelServerGameConfig {
		return repository.PatchScopeKey{}, status.Errorf(codes.InvalidArgument, "level must be %q or %q", manman.PatchLevelGameConfig, manman.PatchLevelServerGameConfig)
	}
	if entityID <= 0 {
		return repository.PatchScopeKey{}, status.Error(codes.InvalidArgument, "entity_id is required")
	}
	return repository.PatchScopeKey{StrategyID: strategyID, PatchLevel: level, EntityID: entityID}, nil
}

// validatePatchScope checks every enabled patch parses for the strategy and
// that all patches share one target. Returns non-blocking warnings, or an
// INVALID_ARGUMENT status carrying a BadRequest detail.
func validatePatchScope(strategy *manman.ConfigurationStrategy, patches []*pb.ScopedConfigurationPatch) ([]string, error) {
	var violations []*errdetails.BadRequest_FieldViolation
	var warnings []string
	base := ""
	if strategy.BaseTemplate != nil {
		base = *strategy.BaseTemplate
	}

	var firstTarget *pb.ScopedConfigurationPatch
	for i, p := range patches {
		if p == nil {
			violations = append(violations, &errdetails.BadRequest_FieldViolation{
				Field: fmt.Sprintf("patches[%d]", i), Description: "patch is empty",
			})
			continue
		}
		if !p.Disabled {
			format := p.PatchFormat
			if format == "" {
				format = defaultPatchFormatForStrategyType(strategy.StrategyType)
			}
			w, err := hostconfig.ValidatePatch(strategy.StrategyType, format, p.PatchContent, base)
			if err != nil {
				violations = append(violations, &errdetails.BadRequest_FieldViolation{
					Field: fmt.Sprintf("patches[%d].patch_content", i), Description: err.Error(),
				})
			}
			for _, msg := range w {
				warnings = append(warnings, fmt.Sprintf("patches[%d]: %s", i, msg))
			}
		}

		// Patches without a target follow the others; those with one must agree.
		if p.VolumeId == 0 && p.PathOverride == "" {
			continue
		}
		if firstTarget == nil {
			firstTarget = p
			continue
		}
		if p.VolumeId != firstTarget.VolumeId {
			violations = append(violations, &errdetails.BadRequest_FieldViolation{
				Field: fmt.Sprintf("patches[%d].volume_id", i), Description: "patches of one file must target the same volume",
			})
		}
		if p.PathOverride != firstTarget.PathOverride {
			violations = append(violations, &errdetails.BadRequest_FieldViolation{
				Field: fmt.Sprintf("patches[%d].path_override", i), Description: "patches of one file must target the same path",
			})
		}
	}

	if len(violations) == 0 {
		return warnings, nil
	}
	st, err := status.New(codes.InvalidArgument, "patch scope is invalid").
		WithDetails(&errdetails.BadRequest{FieldViolations: violations})
	if err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "patch scope is invalid: %s", violations[0].Description)
	}
	return nil, st.Err()
}

// scopeSaveError maps a repository save error to a gRPC status: a stale
// version is FAILED_PRECONDITION with a ScopeConflict detail, invalid input is
// INVALID_ARGUMENT, anything else is UNAVAILABLE (retryable, nothing written).
func scopeSaveError(key repository.PatchScopeKey, err error) error {
	var conflict *repository.ErrScopeConflict
	switch {
	case errors.As(err, &conflict):
		detail := &pb.ScopeConflict{
			CurrentVersion: conflict.Current,
			SavedBy:        conflict.SavedBy,
		}
		if !conflict.SavedAt.IsZero() {
			detail.SavedAt = conflict.SavedAt.Unix()
		}
		var current []*manman.ConfigurationPatch
		if len(conflict.Snapshot) > 0 && json.Unmarshal(conflict.Snapshot, &current) == nil {
			detail.CurrentContent = &pb.ScopeConflict_PatchScope{PatchScope: patchScopeToProto(&repository.PatchScope{
				Key: key, Version: conflict.Current, Patches: current,
			})}
		}
		st, derr := status.New(codes.FailedPrecondition, "patch scope was changed by someone else").WithDetails(detail)
		if derr != nil {
			return status.Error(codes.FailedPrecondition, err.Error())
		}
		return st.Err()
	case errors.Is(err, repository.ErrScopeInvalid):
		return status.Error(codes.InvalidArgument, err.Error())
	case errors.Is(err, context.Canceled):
		return status.Error(codes.Canceled, err.Error())
	case errors.Is(err, context.DeadlineExceeded):
		return status.Error(codes.DeadlineExceeded, err.Error())
	default:
		return status.Errorf(codes.Unavailable, "failed to save scope: %v", err)
	}
}

// callerIdentity returns the request's callerIdentityHeader value, or "" when
// absent (the repository then attributes the save to "system").
func callerIdentity(ctx context.Context) string {
	md, ok := metadata.FromIncomingContext(ctx)
	if !ok {
		return ""
	}
	if v := md.Get(callerIdentityHeader); len(v) > 0 {
		return v[0]
	}
	return ""
}

func patchScopeToProto(s *repository.PatchScope) *pb.ConfigurationPatchScope {
	if s == nil {
		return nil
	}
	out := &pb.ConfigurationPatchScope{
		StrategyId: s.Key.StrategyID,
		Level:      s.Key.PatchLevel,
		EntityId:   s.Key.EntityID,
		Version:    s.Version,
		Patches:    make([]*pb.ScopedConfigurationPatch, 0, len(s.Patches)),
	}
	for _, p := range s.Patches {
		sp := &pb.ScopedConfigurationPatch{
			PatchId:     p.PatchID,
			PatchFormat: p.PatchFormat,
			PatchOrder:  int32(p.PatchOrder),
			Disabled:    p.Disabled,
		}
		if p.PatchContent != nil {
			sp.PatchContent = *p.PatchContent
		}
		if p.Label != nil {
			sp.Label = *p.Label
		}
		if p.VolumeID != nil {
			sp.VolumeId = *p.VolumeID
		}
		if p.PathOverride != nil {
			sp.PathOverride = *p.PathOverride
		}
		out.Patches = append(out.Patches, sp)
	}
	return out
}

// scopedPatchFromProto keeps patch content verbatim; an empty label, volume or
// path override means unset.
func scopedPatchFromProto(key repository.PatchScopeKey, p *pb.ScopedConfigurationPatch) *manman.ConfigurationPatch {
	content := p.PatchContent
	volumeID := p.VolumeId
	pathOverride := p.PathOverride
	return &manman.ConfigurationPatch{
		PatchID:      p.PatchId,
		StrategyID:   key.StrategyID,
		PatchLevel:   key.PatchLevel,
		EntityID:     key.EntityID,
		PatchContent: &content,
		PatchFormat:  p.PatchFormat,
		VolumeID:     normalizeVolumeID(&volumeID),
		PathOverride: normalizePathOverride(&pathOverride),
		PatchOrder:   int(p.PatchOrder),
		Label:        stringPtr(p.Label),
		Disabled:     p.Disabled,
	}
}

func (s *APIServer) GetConfigurationPatchScope(ctx context.Context, req *pb.GetConfigurationPatchScopeRequest) (*pb.GetConfigurationPatchScopeResponse, error) {
	if s.repo == nil {
		return nil, status.Error(codes.Unimplemented, "GetConfigurationPatchScope not implemented")
	}
	return NewConfigurationPatchScopeHandler(s.repo.PatchScopes, s.repo.ConfigurationStrategies).GetConfigurationPatchScope(ctx, req)
}

func (s *APIServer) SaveConfigurationPatchScope(ctx context.Context, req *pb.SaveConfigurationPatchScopeRequest) (*pb.SaveConfigurationPatchScopeResponse, error) {
	if s.repo == nil {
		return nil, status.Error(codes.Unimplemented, "SaveConfigurationPatchScope not implemented")
	}
	return NewConfigurationPatchScopeHandler(s.repo.PatchScopes, s.repo.ConfigurationStrategies).SaveConfigurationPatchScope(ctx, req)
}
