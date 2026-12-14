package handlers

import (
	"context"
	"fmt"
	"path"
	"strings"

	"github.com/whale-net/everything/manmanv2/models"
	"github.com/whale-net/everything/manmanv2/api/repository"
	pb "github.com/whale-net/everything/manmanv2/protos"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// ConfigurationStrategyHandler handles ConfigurationStrategy-related RPCs
type ConfigurationStrategyHandler struct {
	repo repository.ConfigurationStrategyRepository
}

func NewConfigurationStrategyHandler(repo repository.ConfigurationStrategyRepository) *ConfigurationStrategyHandler {
	return &ConfigurationStrategyHandler{repo: repo}
}

func (h *ConfigurationStrategyHandler) CreateConfigurationStrategy(ctx context.Context, req *pb.CreateConfigurationStrategyRequest) (*pb.CreateConfigurationStrategyResponse, error) {
	strategy := &manman.ConfigurationStrategy{
		GameID:        req.GameId,
		Name:          req.Name,
		Description:   stringPtr(req.Description),
		StrategyType:  req.StrategyType,
		TargetPath:    stringPtr(req.TargetPath),
		BaseTemplate:  stringPtr(req.BaseTemplate),
		RenderOptions: mapToJSONB(req.RenderOptions),
		ApplyOrder:    int(req.ApplyOrder),
	}

	strategy, err := h.repo.Create(ctx, strategy)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "failed to create configuration strategy: %v", err)
	}

	return &pb.CreateConfigurationStrategyResponse{
		Strategy: strategyToProto(strategy),
	}, nil
}

func (h *ConfigurationStrategyHandler) ListConfigurationStrategies(ctx context.Context, req *pb.ListConfigurationStrategiesRequest) (*pb.ListConfigurationStrategiesResponse, error) {
	strategies, err := h.repo.ListByGame(ctx, req.GameId)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "failed to list configuration strategies: %v", err)
	}

	pbStrategies := make([]*pb.ConfigurationStrategy, len(strategies))
	for i, s := range strategies {
		pbStrategies[i] = strategyToProto(s)
	}

	return &pb.ListConfigurationStrategiesResponse{
		Strategies: pbStrategies,
	}, nil
}

func (h *ConfigurationStrategyHandler) UpdateConfigurationStrategy(ctx context.Context, req *pb.UpdateConfigurationStrategyRequest) (*pb.UpdateConfigurationStrategyResponse, error) {
	strategy, err := h.repo.Get(ctx, req.StrategyId)
	if err != nil {
		return nil, status.Errorf(codes.NotFound, "configuration strategy not found: %v", err)
	}

	// Apply field paths
	if len(req.UpdatePaths) == 0 {
		if req.Name != "" {
			strategy.Name = req.Name
		}
		if req.Description != "" {
			strategy.Description = stringPtr(req.Description)
		}
		if req.StrategyType != "" {
			strategy.StrategyType = req.StrategyType
		}
		if req.TargetPath != "" {
			strategy.TargetPath = stringPtr(req.TargetPath)
		}
		if req.BaseTemplate != "" {
			strategy.BaseTemplate = stringPtr(req.BaseTemplate)
		}
		if req.RenderOptions != nil {
			strategy.RenderOptions = mapToJSONB(req.RenderOptions)
		}
		if req.ApplyOrder != 0 {
			strategy.ApplyOrder = int(req.ApplyOrder)
		}
	} else {
		for _, path := range req.UpdatePaths {
			switch path {
			case "name":
				strategy.Name = req.Name
			case "description":
				strategy.Description = stringPtr(req.Description)
			case "strategy_type":
				strategy.StrategyType = req.StrategyType
			case "target_path":
				strategy.TargetPath = stringPtr(req.TargetPath)
			case "base_template":
				strategy.BaseTemplate = stringPtr(req.BaseTemplate)
			case "render_options":
				strategy.RenderOptions = mapToJSONB(req.RenderOptions)
			case "apply_order":
				strategy.ApplyOrder = int(req.ApplyOrder)
			}
		}
	}

	if err := h.repo.Update(ctx, strategy); err != nil {
		return nil, status.Errorf(codes.Internal, "failed to update configuration strategy: %v", err)
	}

	return &pb.UpdateConfigurationStrategyResponse{
		Strategy: strategyToProto(strategy),
	}, nil
}

func (h *ConfigurationStrategyHandler) DeleteConfigurationStrategy(ctx context.Context, req *pb.DeleteConfigurationStrategyRequest) (*pb.DeleteConfigurationStrategyResponse, error) {
	if err := h.repo.Delete(ctx, req.StrategyId); err != nil {
		return nil, status.Errorf(codes.Internal, "failed to delete configuration strategy: %v", err)
	}

	return &pb.DeleteConfigurationStrategyResponse{}, nil
}

func (h *ConfigurationStrategyHandler) GetSessionConfiguration(ctx context.Context, req *pb.GetSessionConfigurationRequest, fullRepo *repository.Repository) (*pb.GetSessionConfigurationResponse, error) {
	// Get session to find game/config IDs
	session, err := fullRepo.Sessions.Get(ctx, req.SessionId)
	if err != nil {
		return nil, status.Errorf(codes.NotFound, "session not found: %v", err)
	}

	// Get SGC to find game_config_id and server_id
	sgc, err := fullRepo.ServerGameConfigs.Get(ctx, session.SGCID)
	if err != nil {
		return nil, status.Errorf(codes.NotFound, "server game config not found: %v", err)
	}

	// Get game config to find game_id
	gc, err := fullRepo.GameConfigs.Get(ctx, sgc.GameConfigID)
	if err != nil {
		return nil, status.Errorf(codes.NotFound, "game config not found: %v", err)
	}

	// Fetch all strategies for this game
	strategies, err := h.repo.ListByGame(ctx, gc.GameID)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "failed to fetch strategies: %v", err)
	}

	// Render each strategy
	var renderedConfigs []*pb.RenderedConfiguration
	for _, strategy := range strategies {
		// Skip volume strategies - host-manager handles those separately
		if strategy.StrategyType == manman.StrategyTypeVolume {
			continue
		}

		rendered := &pb.RenderedConfiguration{
			StrategyName:    strategy.Name,
			StrategyType:    strategy.StrategyType,
			RenderedContent: "",
			BaseContent:     "",
		}

		if strategy.TargetPath != nil {
			rendered.TargetPath = *strategy.TargetPath
		}

		// Set base content (may be empty for merge mode)
		if strategy.BaseTemplate != nil {
			rendered.BaseContent = *strategy.BaseTemplate
		}

		// Cascade patches: GameConfig → ServerGameConfig
		// 1. Get all game_config level patches (ordered by patch_order ASC, patch_id ASC)
		gcPatches, err := fullRepo.ConfigurationPatches.ListByStrategyAndEntity(ctx, strategy.StrategyID, "game_config", gc.ConfigID)
		if err != nil {
			gcPatches = nil
		}

		// 2. Get all server_game_config level patches (override game_config)
		sgcPatches, err := fullRepo.ConfigurationPatches.ListByStrategyAndEntity(ctx, strategy.StrategyID, "server_game_config", sgc.SGCID)
		if err != nil {
			sgcPatches = nil
		}

		gcPatches, sgcPatches = enabledPatches(gcPatches), enabledPatches(sgcPatches)

		// Concatenate all patches in cascade order: GC patches first, then SGC patches
		// Each group is already ordered by patch_order; SGC patches override GC patches
		allPatches := append(gcPatches, sgcPatches...)
		patchContent := joinPatchContents(allPatches)

		// Set rendered content to the cascaded patches
		// Host-manager will merge this with existing file if base is empty (merge mode)
		rendered.RenderedContent = patchContent
		rendered.Patches = buildPatchLayers(gcPatches, sgcPatches)
		rendered.OrderedPatches = true

		target, err := resolvePatchTarget(ctx, strategy, gcPatches, sgcPatches, fullRepo.GameConfigVolumes)
		if err != nil {
			return nil, status.Errorf(codes.FailedPrecondition, "strategy %q: %v", strategy.Name, err)
		}
		rendered.Target = target

		// The most specific patch (last in cascade order) determines how rendered_content
		// should be interpreted; fall back to the strategy type's natural default format.
		rendered.PatchFormat = defaultPatchFormatForStrategyType(strategy.StrategyType)
		for _, p := range allPatches {
			if p.PatchFormat != "" {
				rendered.PatchFormat = p.PatchFormat
			}
		}

		renderedConfigs = append(renderedConfigs, rendered)
	}

	return &pb.GetSessionConfigurationResponse{
		Configurations:     renderedConfigs,
		GameId:             gc.GameID,
		GameConfigId:       gc.ConfigID,
		ServerGameConfigId: sgc.SGCID,
	}, nil
}

func (h *ConfigurationStrategyHandler) PreviewConfiguration(ctx context.Context, req *pb.PreviewConfigurationRequest, fullRepo *repository.Repository) (*pb.PreviewConfigurationResponse, error) {
	// Get session configuration (same as GetSessionConfiguration for now)
	sessionResp, err := h.GetSessionConfiguration(ctx, &pb.GetSessionConfigurationRequest{
		SessionId: req.SessionId,
	}, fullRepo)
	if err != nil {
		return nil, err
	}

	// TODO: Apply parameter overrides from req.ParameterOverrides

	return &pb.PreviewConfigurationResponse{
		Configurations: sessionResp.Configurations,
	}, nil
}

func strategyToProto(s *manman.ConfigurationStrategy) *pb.ConfigurationStrategy {
	proto := &pb.ConfigurationStrategy{
		StrategyId:    s.StrategyID,
		GameId:        s.GameID,
		Name:          s.Name,
		StrategyType:  s.StrategyType,
		RenderOptions: jsonbToMap(s.RenderOptions),
		ApplyOrder:    int32(s.ApplyOrder),
	}

	if s.Description != nil {
		proto.Description = *s.Description
	}
	if s.TargetPath != nil {
		proto.TargetPath = *s.TargetPath
	}
	if s.BaseTemplate != nil {
		proto.BaseTemplate = *s.BaseTemplate
	}

	return proto
}

// defaultPatchFormatForStrategyType returns the natural patch_format for a strategy
// type when no patch explicitly sets one.
func defaultPatchFormatForStrategyType(strategyType string) string {
	switch strategyType {
	case manman.StrategyTypeFileJSON:
		return manman.PatchFormatJSONMergePatch
	case manman.StrategyTypeFileYAML:
		return manman.PatchFormatYAMLMerge
	case manman.StrategyTypeFileProperties, manman.StrategyTypeEnvVars, manman.StrategyTypeCLIArgs:
		return manman.PatchFormatProperties
	default:
		return manman.PatchFormatTemplate
	}
}

// enabledPatches drops disabled patches, which are kept but never rendered.
func enabledPatches(patches []*manman.ConfigurationPatch) []*manman.ConfigurationPatch {
	out := patches[:0:0]
	for _, p := range patches {
		if !p.Disabled {
			out = append(out, p)
		}
	}
	return out
}

// joinPatchContents concatenates non-nil patch contents with newline separators.
func joinPatchContents(patches []*manman.ConfigurationPatch) string {
	var parts []string
	for _, p := range patches {
		if p.PatchContent != nil && *p.PatchContent != "" {
			parts = append(parts, *p.PatchContent)
		}
	}
	result := ""
	for i, part := range parts {
		if i > 0 {
			result += "\n"
		}
		result += part
	}
	return result
}

// buildPatchLayers lists every non-empty patch in apply order: config-level
// patches then deployment-level patches, each already sorted by patch_order.
func buildPatchLayers(gcPatches, sgcPatches []*manman.ConfigurationPatch) []*pb.PatchLayer {
	var layers []*pb.PatchLayer
	add := func(level string, patches []*manman.ConfigurationPatch) {
		for _, p := range patches {
			if p.PatchContent == nil || *p.PatchContent == "" {
				continue
			}
			layer := &pb.PatchLayer{
				Level:        level,
				PatchContent: *p.PatchContent,
				PatchFormat:  p.PatchFormat,
				PatchOrder:   int32(p.PatchOrder),
			}
			if p.VolumeID != nil {
				layer.VolumeId = *p.VolumeID
			}
			if p.PathOverride != nil {
				layer.PathOverride = *p.PathOverride
			}
			layers = append(layers, layer)
		}
	}
	add(manman.PatchLevelGameConfig, gcPatches)
	add(manman.PatchLevelServerGameConfig, sgcPatches)
	return layers
}

// levelTarget returns the volume and path override a level's patches set.
// Saves reject conflicting targets within a level, so the first set value wins.
func levelTarget(patches []*manman.ConfigurationPatch) (volumeID int64, pathOverride string, ok bool) {
	for _, p := range patches {
		if p.VolumeID != nil && *p.VolumeID != 0 && volumeID == 0 {
			volumeID = *p.VolumeID
			ok = true
		}
		if p.PathOverride != nil && *p.PathOverride != "" && pathOverride == "" {
			pathOverride = *p.PathOverride
			ok = true
		}
	}
	return volumeID, pathOverride, ok
}

// resolvePatchTarget picks the file's destination: the deployment level's
// target if any deployment patch sets one, else the config level's, else the
// strategy's own target path.
func resolvePatchTarget(ctx context.Context, strategy *manman.ConfigurationStrategy, gcPatches, sgcPatches []*manman.ConfigurationPatch, volumes repository.GameConfigVolumeRepository) (*pb.PatchTarget, error) {
	strategyPath := ""
	if strategy.TargetPath != nil {
		strategyPath = *strategy.TargetPath
	}

	volumeID, pathOverride, ok := levelTarget(sgcPatches)
	if !ok {
		volumeID, pathOverride, _ = levelTarget(gcPatches)
	}

	target := &pb.PatchTarget{}
	if volumeID == 0 {
		rel := pathOverride
		if rel == "" {
			rel = strategyPath
		}
		rel = strings.TrimPrefix(path.Clean("/"+rel), "/")
		if rel == "" {
			return nil, nil
		}
		target.RelativePath = rel
		target.ContainerPath = "/" + rel
		return target, nil
	}

	if volumes == nil {
		return nil, fmt.Errorf("patch target volume %d cannot be resolved: no volume repository", volumeID)
	}
	vol, err := volumes.Get(ctx, volumeID)
	if err != nil {
		return nil, fmt.Errorf("patch target volume %d: %w", volumeID, err)
	}

	rel := pathOverride
	if rel == "" {
		// Default to the strategy path inside the volume when it lies under the
		// volume's mount point, else just its file name.
		mount := path.Clean("/" + vol.ContainerPath)
		sp := path.Clean("/" + strategyPath)
		if strings.HasPrefix(sp, strings.TrimSuffix(mount, "/")+"/") {
			rel = strings.TrimPrefix(sp, strings.TrimSuffix(mount, "/")+"/")
		} else if strategyPath != "" {
			rel = path.Base(sp)
		}
	}
	rel = strings.TrimPrefix(path.Clean("/"+rel), "/")
	if rel == "" {
		return nil, fmt.Errorf("patch target volume %q has no file path: set a path override or a strategy target path", vol.Name)
	}

	target.VolumeId = vol.VolumeID
	target.VolumeName = vol.Name
	target.VolumeType = vol.VolumeType
	if target.VolumeType == "" {
		target.VolumeType = "bind"
	}
	target.VolumeContainerPath = vol.ContainerPath
	if vol.HostSubpath != nil {
		target.VolumeHostSubpath = *vol.HostSubpath
	}
	target.RelativePath = rel
	target.ContainerPath = path.Join("/", vol.ContainerPath, rel)
	return target, nil
}
