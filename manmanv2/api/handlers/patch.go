package handlers

import (
	"context"

	"github.com/whale-net/everything/manmanv2/models"
	"github.com/whale-net/everything/manmanv2/api/repository"
	pb "github.com/whale-net/everything/manmanv2/protos"
	"google.golang.org/grpc/codes"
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
