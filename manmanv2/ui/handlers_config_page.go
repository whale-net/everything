package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strings"

	"github.com/whale-net/everything/libs/go/htmxauth"
	manman "github.com/whale-net/everything/manmanv2/models"
	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
	"github.com/whale-net/everything/manmanv2/ui/pages"
)

// configPageDeployment is one deployment of the config with its host and
// deployment-level env patch values.
type configPageDeployment struct {
	SGC        *manmanpb.ServerGameConfig
	ServerName string
	EnvPatch   map[string]string
}

// renderConfigPage renders the M10 Config page for /games/{gid}/configs/{cid}.
func (app *App) renderConfigPage(w http.ResponseWriter, r *http.Request, gameID, configID int64) {
	ctx := r.Context()
	user := htmxauth.GetUser(ctx)

	game, err := app.grpc.GetGame(ctx, gameID)
	if err != nil {
		log.Printf("Error fetching game %d: %v", gameID, err)
		http.Error(w, "Game not found", http.StatusNotFound)
		return
	}
	cfg, err := app.grpc.GetGameConfig(ctx, configID)
	if err != nil {
		log.Printf("Error fetching config %d: %v", configID, err)
		http.Error(w, "Config not found", http.StatusNotFound)
		return
	}

	var strategies []*manmanpb.ConfigurationStrategy
	if resp, err := app.grpc.ListConfigurationStrategies(ctx, &manmanpb.ListConfigurationStrategiesRequest{GameId: gameID}); err != nil {
		log.Printf("Warning: failed to list configuration strategies for game %d: %v", gameID, err)
	} else {
		strategies = resp.GetStrategies()
	}
	envStrategy := findEnvStrategy(strategies)
	var gameDefault map[string]string
	if envStrategy != nil {
		gameDefault = parsePropertiesContent(envStrategy.GetBaseTemplate())
	}

	servers, err := app.grpc.ListServers(ctx)
	if err != nil {
		log.Printf("Warning: failed to list servers: %v", err)
		servers = nil
	}

	deps, err := app.configPageDeployments(ctx, configID, envStrategy, servers)
	if err != nil {
		log.Printf("Warning: failed to load deployments for config %d: %v", configID, err)
		deps = nil
	}

	layoutData, err := app.buildTemplLayoutData(r, cfg.GetName()+" - "+game.GetName(), "Games", user, nil)
	if err != nil {
		log.Printf("Error building layout data: %v", err)
		http.Error(w, "Failed to build layout", http.StatusInternalServerError)
		return
	}

	data := pages.ConfigPageData{
		Layout:      layoutData,
		Game:        game,
		Config:      cfg,
		IsAdmin:     components.HasAdminRole(user),
		Settings:    buildConfigSettings(cfg, deps),
		EnvVars:     buildConfigEnvSettings(cfg, gameDefault, deps),
		Deployments: buildConfigDeploymentRows(deps),
		Files:       configFileEntries(strategies),
		Servers:     servers,
		DeployError: strings.TrimSpace(r.URL.Query().Get("deploy_error")),
	}
	RenderTempl(w, r, cfg.GetName()+" - "+game.GetName(), pages.ConfigPage(data))
}

func findEnvStrategy(strategies []*manmanpb.ConfigurationStrategy) *manmanpb.ConfigurationStrategy {
	for _, s := range strategies {
		if s.GetStrategyType() == manman.StrategyTypeEnvVars {
			return s
		}
	}
	return nil
}

// configPageDeployments loads the config's deployments with their host names
// and deployment-level env patches, sorted by host name.
func (app *App) configPageDeployments(ctx context.Context, configID int64, envStrategy *manmanpb.ConfigurationStrategy, servers []*manmanpb.Server) ([]configPageDeployment, error) {
	all, err := app.grpc.ListServerGameConfigs(ctx, 0)
	if err != nil {
		return nil, fmt.Errorf("failed to list deployments: %w", err)
	}
	serverNames := make(map[int64]string, len(servers))
	for _, s := range servers {
		serverNames[s.GetServerId()] = s.GetName()
	}

	var deps []configPageDeployment
	for _, sgc := range all {
		if sgc.GetGameConfigId() != configID {
			continue
		}
		d := configPageDeployment{SGC: sgc, ServerName: serverNames[sgc.GetServerId()]}
		if d.ServerName == "" {
			d.ServerName = fmt.Sprintf("server %d", sgc.GetServerId())
		}
		if envStrategy != nil {
			patch, err := app.sgcEnvPatchForStrategy(ctx, envStrategy.GetStrategyId(), sgc.GetServerGameConfigId())
			if err != nil {
				log.Printf("Warning: failed to read env overrides for deployment %d: %v", sgc.GetServerGameConfigId(), err)
			} else {
				d.EnvPatch = patch
			}
		}
		deps = append(deps, d)
	}
	sort.SliceStable(deps, func(i, j int) bool {
		if deps[i].ServerName != deps[j].ServerName {
			return deps[i].ServerName < deps[j].ServerName
		}
		return deps[i].SGC.GetServerGameConfigId() < deps[j].SGC.GetServerGameConfigId()
	})
	return deps, nil
}

// sgcEnvPatchForStrategy merges every deployment-level env patch of one
// deployment into a single KEY=VALUE map, later patches winning.
func (app *App) sgcEnvPatchForStrategy(ctx context.Context, strategyID, sgcID int64) (map[string]string, error) {
	level := manman.PatchLevelServerGameConfig
	resp, err := app.grpc.GetAPI().ListConfigurationPatches(ctx, &manmanpb.ListConfigurationPatchesRequest{
		StrategyId: &strategyID,
		PatchLevel: &level,
		EntityId:   &sgcID,
	})
	if err != nil {
		return nil, err
	}
	patches := resp.GetPatches()
	sort.SliceStable(patches, func(i, j int) bool { return patches[i].GetPatchOrder() < patches[j].GetPatchOrder() })
	out := map[string]string{}
	for _, p := range patches {
		for k, v := range parsePropertiesContent(p.GetPatchContent()) {
			out[k] = v
		}
	}
	return out, nil
}

// buildConfigSettings lists the config's scalar fields (name, image, args,
// entrypoint, ports) with their source and overriding deployments. Ports
// are mapped per deployment, so each deployment's bindings are its override.
func buildConfigSettings(cfg *manmanpb.GameConfig, deps []configPageDeployment) []pages.ConfigSetting {
	settings := []pages.ConfigSetting{
		{Key: "Name", Value: cfg.GetName(), Source: components.SourceConfig},
		{Key: "Image", Value: cfg.GetImage(), Source: components.SourceConfig},
		{Key: "Args", Value: cfg.GetArgsTemplate(), Source: components.SourceConfig},
		{Key: "Entrypoint", Value: strings.Join(cfg.GetEntrypoint(), " "), Source: components.SourceConfig},
		{Key: "Command", Value: strings.Join(cfg.GetCommand(), " "), Source: components.SourceConfig},
	}

	ports := pages.ConfigSetting{Key: "Ports", Source: components.SourceConfig}
	containerPorts := map[string]bool{}
	for _, d := range deps {
		bindings := d.SGC.GetPortBindings()
		if len(bindings) == 0 {
			continue
		}
		mapped := make([]string, 0, len(bindings))
		for _, b := range bindings {
			containerPorts[fmt.Sprintf("%d/%s", b.GetContainerPort(), portProtocol(b))] = true
			mapped = append(mapped, fmt.Sprintf("%d->%d/%s", b.GetHostPort(), b.GetContainerPort(), portProtocol(b)))
		}
		ports.Overrides = append(ports.Overrides, pages.ConfigOverride{
			SGCID:      d.SGC.GetServerGameConfigId(),
			ServerName: d.ServerName,
			Value:      strings.Join(mapped, ", "),
		})
	}
	ports.Value = strings.Join(sortedKeys(containerPorts), ", ")
	return append(settings, ports)
}

func portProtocol(b *manmanpb.PortBinding) string {
	if b.GetProtocol() == "" {
		return "TCP"
	}
	return strings.ToUpper(b.GetProtocol())
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// buildConfigEnvSettings lists the config's env vars, badging keys inherited
// from the game's base template as Game default, with overriding deployments.
func buildConfigEnvSettings(cfg *manmanpb.GameConfig, gameDefault map[string]string, deps []configPageDeployment) []pages.ConfigSetting {
	keys := map[string]bool{}
	for k := range gameDefault {
		keys[k] = true
	}
	for k := range cfg.GetEnvTemplate() {
		keys[k] = true
	}

	out := make([]pages.ConfigSetting, 0, len(keys))
	for _, k := range sortedKeys(keys) {
		s := pages.ConfigSetting{Key: k}
		if v, ok := cfg.GetEnvTemplate()[k]; ok {
			s.Value, s.Source = v, components.SourceConfig
		} else {
			s.Value, s.Source = gameDefault[k], components.SourceGameDefault
		}
		for _, d := range deps {
			if v, ok := d.EnvPatch[k]; ok {
				s.Overrides = append(s.Overrides, pages.ConfigOverride{
					SGCID:      d.SGC.GetServerGameConfigId(),
					ServerName: d.ServerName,
					Value:      v,
				})
			}
		}
		out = append(out, s)
	}
	return out
}

// buildConfigDeploymentRows lists the config's deployments with the number
// of env vars each overrides.
func buildConfigDeploymentRows(deps []configPageDeployment) []pages.ConfigDeploymentRow {
	rows := make([]pages.ConfigDeploymentRow, 0, len(deps))
	for _, d := range deps {
		rows = append(rows, pages.ConfigDeploymentRow{
			SGCID:         d.SGC.GetServerGameConfigId(),
			ServerName:    d.ServerName,
			Status:        d.SGC.GetStatus(),
			OverrideCount: len(d.EnvPatch),
		})
	}
	return rows
}

// configFileEntries lists the game's file strategies for the patch editor,
// in apply order.
func configFileEntries(strategies []*manmanpb.ConfigurationStrategy) []pages.ConfigFileEntry {
	sorted := append([]*manmanpb.ConfigurationStrategy(nil), strategies...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].GetApplyOrder() < sorted[j].GetApplyOrder() })
	var out []pages.ConfigFileEntry
	for _, s := range sorted {
		if !strings.HasPrefix(s.GetStrategyType(), "file_") {
			continue
		}
		out = append(out, pages.ConfigFileEntry{
			StrategyID: s.GetStrategyId(),
			Name:       s.GetName(),
			TargetPath: s.GetTargetPath(),
			Format:     strings.TrimPrefix(s.GetStrategyType(), "file_"),
		})
	}
	return out
}
