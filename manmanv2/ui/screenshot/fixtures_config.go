package main

import (
	"github.com/a-h/templ"

	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
	"github.com/whale-net/everything/manmanv2/ui/pages"
)

// Config page for Valheim's vanilla config with one unsaved change,
// mirroring 20-config.html.
func init() {
	Register(Fixture{
		Key:       "config",
		Wireframe: "20-config.html",
		Title:     "vanilla - Valheim",
		Page:      func() templ.Component { return pages.ConfigPage(configFixtureData()) },
	})
}

func configFixtureData() pages.ConfigPageData {
	game := &manmanpb.Game{GameId: 1, Name: "Valheim"}
	cfg := &manmanpb.GameConfig{
		ConfigId: 11, GameId: 1, Name: "vanilla", Image: "lloesche/valheim-server:latest",
		ArgsTemplate: "-name midgard -world Midgard -password $SERVER_PASS",
		EnvTemplate:  map[string]string{"SERVER_NAME": "Midgard", "SERVER_PUBLIC": "false", "BACKUPS": "false"},
	}
	host01 := []pages.ConfigOverride{{SGCID: 101, ServerName: "host-01", Value: "true"}}
	return pages.ConfigPageData{
		Layout:  components.LayoutData{Title: "vanilla - Valheim", Active: "games", User: fixtureUser, Servers: gamesFixtureServers},
		Status:  &components.ShellStatus{RunningDeployments: 3, CrashedDeployments: 1},
		Game:    game,
		Config:  cfg,
		IsAdmin: true,
		Settings: pages.ConfigSettings{
			Frame: components.EditorFrameData{
				Scope:      "config:11:settings",
				SaveURL:    pages.ConfigSettingsURL(1, 11),
				DiscardURL: pages.ConfigSettingsURL(1, 11),
				State:      components.EditorDirty,
				Changes:    1,
			},
			Name:  cfg.Name,
			Image: cfg.Image,
			Args:  cfg.ArgsTemplate,
			Env: []pages.ConfigEnvRow{
				{Key: "SERVER_NAME", Value: "Midgard", Source: components.SourceConfig},
				{Key: "SERVER_PUBLIC", Value: "false", Source: components.SourceConfig, Overrides: host01},
				{Key: "BACKUPS", Value: "false", Source: components.SourceConfig},
				{Key: "TZ", Value: "Etc/UTC", Source: components.SourceGameDefault},
			},
		},
		Ports: []pages.ConfigPortRow{
			{ContainerPort: 2456, Protocol: "UDP", Uses: []pages.ConfigPortUse{{SGCID: 101, ServerName: "host-01", HostPort: 2456}}},
		},
		Deployments: []pages.ConfigDeploymentRow{
			{SGCID: 101, ServerName: "host-01", Status: "running", OverrideCount: 2},
			{SGCID: 104, ServerName: "host-04", Status: "stopped"},
		},
		Files: []pages.ConfigFileEntry{{
			StrategyID: 7, Name: "ValheimPlus", TargetPath: "/config/bepinex/valheim_plus.cfg", Format: "ini", FromGameTemplate: true,
			Patches: []pages.ConfigFilePatch{{Content: "[Server] maxPlayers=16"}, {Content: "[Map] shareMapProgression=true"}},
		}},
		Volumes: []pages.ConfigVolumeSummary{
			{Name: "config", VolumeType: "bind", ContainerPath: "/config", PatchTargets: 2},
			{Name: "world", VolumeType: "bind", ContainerPath: "/config/worlds_local", InsideOf: "config", BackupEveryMinutes: 60, PreBackupSteps: 2},
			{Name: "server-files", VolumeType: "named", ContainerPath: "/opt/valheim", ReadOnly: true, Libraries: []pages.ConfigLibraryRef{{ID: 3, Name: "QoL Plugins"}}},
		},
		Mods: []pages.ConfigModSummary{{ConfigLibraryRef: pages.ConfigLibraryRef{ID: 3, Name: "QoL Plugins"}, AddonCount: 7}},
		Actions: []pages.ConfigActionSummary{
			{Label: "Save world", Command: "save", Source: components.SourceGameDefault, PreBackup: 1},
			{Label: "Broadcast message", Command: "say [Midgard] {message}", Source: components.SourceConfig, OverridesGame: true},
			{Label: "Reset raids", Command: "resetevents", Source: components.SourceConfig, Confirms: true},
			{Label: "Enable dev commands", Command: "devcommands", Source: components.SourceGameDefault, Hidden: true},
		},
		Servers: gamesFixtureServers,
	}
}
