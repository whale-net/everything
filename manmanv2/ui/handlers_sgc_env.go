package main

import (
	"context"
	"fmt"
	"log"
	"sort"
	"strings"

	manman "github.com/whale-net/everything/manmanv2/models"
	manmanpb "github.com/whale-net/everything/manmanv2/protos"
)

// Deployment Environment overrides (root plan #2080, task #2090):
// layered env view + deployment-level override CRUD (FR1/FR2/FR4).
//
// Overrides persist as an ordinary ConfigurationPatch at
// patch_level = server_game_config on the game's env_vars strategy
// (properties format, KEY=VALUE lines) -- written only through the public
// API (NFR3). Removing the last override deletes the patch, which reverts
// the effective value to the GameConfig env template at next session
// start (FR4).

// sgcEnvOverridePatch returns the deployment-level env override patch for
// this SGC, or nil when none exists yet. The game's env_vars strategy
// must exist for overrides to be possible (it is created lazily by
// setDeploymentEnvOverride on the first override, not here).
func (app *App) sgcEnvOverridePatch(ctx context.Context, gameID, sgcID int64) (*manmanpb.ConfigurationPatch, error) {
	strategiesResp, err := app.grpc.GetAPI().ListConfigurationStrategies(ctx, &manmanpb.ListConfigurationStrategiesRequest{
		GameId: gameID,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list configuration strategies: %w", err)
	}

	var envStrategy *manmanpb.ConfigurationStrategy
	for _, s := range strategiesResp.GetStrategies() {
		if s.GetStrategyType() == manman.StrategyTypeEnvVars {
			envStrategy = s
			break
		}
	}
	if envStrategy == nil {
		return nil, nil
	}

	level := manman.PatchLevelServerGameConfig
	patchesResp, err := app.grpc.GetAPI().ListConfigurationPatches(ctx, &manmanpb.ListConfigurationPatchesRequest{
		StrategyId: &envStrategy.StrategyId,
		PatchLevel: &level,
		EntityId:   &sgcID,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list env override patches: %w", err)
	}

	var found *manmanpb.ConfigurationPatch
	for _, p := range patchesResp.GetPatches() {
		if found == nil {
			found = p
		} else {
			log.Printf("Warning: multiple env override patches on sgc %d (patch %d ignored)", sgcID, p.PatchId)
		}
	}
	return found, nil
}

// parsePropertiesContent parses properties-format patch content
// (KEY=VALUE lines, blank lines and # comments skipped) into a map.
// Invalid lines are tolerated on read: the layered view still renders the
// well-formed variables, and session-start rendering (task #2089) fails
// legibly if the content is actually broken.
func parsePropertiesContent(content string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		key = strings.TrimSpace(key)
		if !ok || key == "" {
			continue
		}
		out[key] = strings.TrimSpace(value)
	}
	return out
}

// serializePropertiesContent renders an override map as properties-format
// patch content with keys in sorted order (deterministic patch content).
func serializePropertiesContent(overrides map[string]string) string {
	keys := make([]string, 0, len(overrides))
	for k := range overrides {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	lines := make([]string, 0, len(keys))
	for _, k := range keys {
		lines = append(lines, k+"="+overrides[k])
	}
	return strings.Join(lines, "\n")
}

// validateEnvOverrideKey rejects keys that cannot be represented as
// properties content or would break the KEY=VALUE format.
func validateEnvOverrideKey(key string) error {
	if key == "" {
		return fmt.Errorf("variable name is required")
	}
	if strings.ContainsAny(key, "=\n\r#") || strings.Contains(key, " ") {
		return fmt.Errorf("variable name %q must not contain '=', whitespace, or newlines", key)
	}
	return nil
}

// validateEnvOverrideValue rejects values that would break the
// KEY=VALUE line format.
func validateEnvOverrideValue(value string) error {
	if strings.ContainsAny(value, "\n\r") {
		return fmt.Errorf("override value must not contain newlines")
	}
	return nil
}

// setDeploymentEnvOverride writes key=value into the deployment-level env
// override patch, creating the patch (and the game's env_vars strategy) on
// first use.
func (app *App) setDeploymentEnvOverride(ctx context.Context, gameID, sgcID int64, key, value string) error {
	envPatch, err := app.sgcEnvOverridePatch(ctx, gameID, sgcID)
	if err != nil {
		return err
	}
	overrides := map[string]string{}
	if envPatch != nil {
		overrides = parsePropertiesContent(envPatch.GetPatchContent())
	}
	overrides[key] = value
	content := serializePropertiesContent(overrides)

	if envPatch != nil {
		_, err = app.grpc.GetAPI().UpdateConfigurationPatch(ctx, &manmanpb.UpdateConfigurationPatchRequest{
			PatchId:      envPatch.PatchId,
			PatchContent: content,
			PatchFormat:  manman.PatchFormatProperties,
			PatchOrder:   envPatch.PatchOrder,
		})
		if err != nil {
			return fmt.Errorf("update env override patch %d: %w", envPatch.PatchId, err)
		}
		return nil
	}
	strategy, err := app.ensureEnvVarsStrategy(ctx, gameID)
	if err != nil {
		return err
	}
	_, err = app.grpc.GetAPI().CreateConfigurationPatch(ctx, &manmanpb.CreateConfigurationPatchRequest{
		StrategyId:   strategy.StrategyId,
		PatchLevel:   manman.PatchLevelServerGameConfig,
		EntityId:     sgcID,
		PatchContent: content,
		PatchFormat:  manman.PatchFormatProperties,
		PatchOrder:   0,
	})
	if err != nil {
		return fmt.Errorf("create env override patch: %w", err)
	}
	return nil
}

// removeDeploymentEnvOverride drops key from the deployment-level env
// override patch, deleting the patch when it becomes empty.
func (app *App) removeDeploymentEnvOverride(ctx context.Context, gameID, sgcID int64, key string) error {
	envPatch, err := app.sgcEnvOverridePatch(ctx, gameID, sgcID)
	if err != nil {
		return err
	}
	if envPatch == nil {
		return nil
	}
	overrides := parsePropertiesContent(envPatch.GetPatchContent())
	delete(overrides, key)
	if len(overrides) == 0 {
		if _, err := app.grpc.GetAPI().DeleteConfigurationPatch(ctx, &manmanpb.DeleteConfigurationPatchRequest{
			PatchId: envPatch.PatchId,
		}); err != nil {
			return fmt.Errorf("delete env override patch %d: %w", envPatch.PatchId, err)
		}
		return nil
	}
	if _, err := app.grpc.GetAPI().UpdateConfigurationPatch(ctx, &manmanpb.UpdateConfigurationPatchRequest{
		PatchId:      envPatch.PatchId,
		PatchContent: serializePropertiesContent(overrides),
		PatchFormat:  manman.PatchFormatProperties,
		PatchOrder:   envPatch.PatchOrder,
	}); err != nil {
		return fmt.Errorf("update env override patch %d: %w", envPatch.PatchId, err)
	}
	return nil
}

// ensureEnvVarsStrategy returns the game's env_vars strategy, creating it
// if the game has none (first override on a game without one).
func (app *App) ensureEnvVarsStrategy(ctx context.Context, gameID int64) (*manmanpb.ConfigurationStrategy, error) {
	strategiesResp, err := app.grpc.GetAPI().ListConfigurationStrategies(ctx, &manmanpb.ListConfigurationStrategiesRequest{
		GameId: gameID,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list configuration strategies: %w", err)
	}
	for _, s := range strategiesResp.GetStrategies() {
		if s.GetStrategyType() == manman.StrategyTypeEnvVars {
			return s, nil
		}
	}

	createResp, err := app.grpc.GetAPI().CreateConfigurationStrategy(ctx, &manmanpb.CreateConfigurationStrategyRequest{
		GameId:       gameID,
		Name:         "Environment Variables",
		Description:  "Deployment-level environment variable overrides",
		StrategyType: manman.StrategyTypeEnvVars,
		ApplyOrder:   0,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create env_vars strategy: %w", err)
	}
	return createResp.GetStrategy(), nil
}

// fetchSGC fetches one ServerGameConfig by id.
func (app *App) fetchSGC(ctx context.Context, sgcID int64) (*manmanpb.ServerGameConfig, error) {
	resp, err := app.grpc.GetAPI().GetServerGameConfig(ctx, &manmanpb.GetServerGameConfigRequest{
		ServerGameConfigId: sgcID,
	})
	if err != nil {
		return nil, err
	}
	return resp.GetConfig(), nil
}

// fetchGameConfig fetches one GameConfig by id.
func (app *App) fetchGameConfig(ctx context.Context, configID int64) (*manmanpb.GameConfig, error) {
	resp, err := app.grpc.GetAPI().GetGameConfig(ctx, &manmanpb.GetGameConfigRequest{
		ConfigId: configID,
	})
	if err != nil {
		return nil, err
	}
	return resp.GetConfig(), nil
}

// applyDeploymentEnvDraft writes a saved Settings draft's env overrides one
// key at a time through setDeploymentEnvOverride/removeDeploymentEnvOverride:
// only keys whose value changed, was added or was reverted are written.
func (app *App) applyDeploymentEnvDraft(ctx context.Context, gameID, sgcID int64, saved, draft map[string]string) error {
	keys := make([]string, 0, len(saved)+len(draft))
	seen := map[string]bool{}
	for _, m := range []map[string]string{saved, draft} {
		for k := range m {
			if !seen[k] {
				seen[k] = true
				keys = append(keys, k)
			}
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		dv, inDraft := draft[k]
		sv, inSaved := saved[k]
		switch {
		case !inDraft:
			if err := app.removeDeploymentEnvOverride(ctx, gameID, sgcID, k); err != nil {
				return fmt.Errorf("revert %s: %w", k, err)
			}
		case !inSaved || sv != dv:
			if err := app.setDeploymentEnvOverride(ctx, gameID, sgcID, k, dv); err != nil {
				return fmt.Errorf("override %s: %w", k, err)
			}
		}
	}
	return nil
}
