package main

import (
	"github.com/a-h/templ"

	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
	"github.com/whale-net/everything/manmanv2/ui/pages"
)

// Config page for Valheim's vanilla config, mirroring 20-config.html.
func init() {
	Register(Fixture{
		Key:       "config",
		Wireframe: "20-config.html",
		Title:     "vanilla - Valheim",
		Page:      configFixturePage,
	})
}

func configFixturePage() templ.Component {
	game := &manmanpb.Game{GameId: 1, Name: "Valheim"}
	cfg := &manmanpb.GameConfig{
		ConfigId: 11, GameId: 1, Name: "vanilla", Image: "lloesche/valheim-server:latest",
		ArgsTemplate: "-name midgard -world Midgard -password $SERVER_PASS",
		EnvTemplate:  map[string]string{"SERVER_NAME": "Midgard", "SERVER_PUBLIC": "false", "BACKUPS": "false"},
	}
	return pages.ConfigPage(pages.ConfigPageData{
		Layout:  components.LayoutData{Title: "vanilla - Valheim", Active: "games", User: fixtureUser},
		Game:    game,
		Config:  cfg,
		IsAdmin: true,
		Settings: []pages.ConfigSetting{
			{Key: "Name", Value: "vanilla", Source: components.SourceConfig},
			{Key: "Image", Value: cfg.Image, Source: components.SourceConfig},
			{Key: "Args", Value: cfg.ArgsTemplate, Source: components.SourceConfig},
			{Key: "Ports", Value: "2456/UDP", Source: components.SourceConfig, Overrides: []pages.ConfigOverride{{SGCID: 101, ServerName: "host-01", Value: "2456->2456/UDP"}}},
		},
		EnvVars: []pages.ConfigSetting{
			{Key: "SERVER_NAME", Value: "Midgard", Source: components.SourceConfig},
			{Key: "SERVER_PUBLIC", Value: "false", Source: components.SourceConfig, Overrides: []pages.ConfigOverride{{SGCID: 101, ServerName: "host-01", Value: "true"}}},
			{Key: "BACKUPS", Value: "false", Source: components.SourceConfig},
			{Key: "TZ", Value: "Etc/UTC", Source: components.SourceGameDefault},
		},
		Deployments: []pages.ConfigDeploymentRow{
			{SGCID: 101, ServerName: "host-01", Status: "running", OverrideCount: 2},
			{SGCID: 104, ServerName: "host-04", Status: "stopped"},
		},
		Files:   []pages.ConfigFileEntry{{StrategyID: 7, Name: "ValheimPlus", TargetPath: "/config/bepinex/valheim_plus.cfg", Format: "ini"}},
		Servers: gamesFixtureServers,
	})
}
