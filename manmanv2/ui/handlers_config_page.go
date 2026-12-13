package main

import (
	"context"

	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/pages"
)

// configPageDeployment is one deployment of the config with its host and
// deployment-level env patch values.
type configPageDeployment struct {
	SGC        *manmanpb.ServerGameConfig
	ServerName string
	EnvPatch   map[string]string
}

// buildConfigSettings lists the config's scalar fields (name, image, args,
// entrypoint, ports) with their source and overriding deployments.
func buildConfigSettings(cfg *manmanpb.GameConfig, deps []configPageDeployment) []pages.ConfigSetting {
	return nil
}

// buildConfigEnvSettings lists the config's env vars, badging keys inherited
// from the game's base template as Game default, with overriding deployments.
func buildConfigEnvSettings(cfg *manmanpb.GameConfig, gameDefault map[string]string, deps []configPageDeployment) []pages.ConfigSetting {
	return nil
}

// configPageDeployments loads the config's deployments with their env patches.
func (app *App) configPageDeployments(ctx context.Context, configID int64) ([]configPageDeployment, error) {
	return nil, nil
}

// configFileEntries lists the game's file strategies for the patch editor.
func configFileEntries(strategies []*manmanpb.ConfigurationStrategy) []pages.ConfigFileEntry {
	return nil
}
