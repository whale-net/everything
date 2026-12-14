package main

import (
	"github.com/a-h/templ"

	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
	"github.com/whale-net/everything/manmanv2/ui/pages"
)

// Game page fixture: the Valheim sample from 15-game.html.
func init() {
	Register(Fixture{
		Key:       "game",
		Wireframe: "15-game.html",
		Title:     "Valheim",
		Page:      func() templ.Component { return pages.GamePage(gameFixtureData()) },
	})
}

func gameFixtureData() pages.GamePageData {
	return pages.GamePageData{
		Layout:  components.LayoutData{Title: "Valheim", Active: "games", User: fixtureUser, Servers: gamesFixtureServers},
		Game:    &manmanpb.Game{GameId: 1, Name: "Valheim", SteamAppId: "896660"},
		IsAdmin: true,
		DefaultEnv: []pages.GameEnvVar{
			{Key: "TZ", Value: "Etc/UTC"},
			{Key: "SERVER_PUBLIC", Value: "false"},
		},
		Configs: []pages.GameConfigRow{
			{ConfigID: 11, Name: "vanilla", Image: "lloesche/valheim-server:latest", DeploymentCount: 2},
			{ConfigID: 12, Name: "modded-plus", Image: "lloesche/valheim-server:latest", DeploymentCount: 1},
		},
	}
}
