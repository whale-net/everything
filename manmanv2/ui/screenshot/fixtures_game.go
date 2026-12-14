package main

import (
	"github.com/a-h/templ"

	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
	"github.com/whale-net/everything/manmanv2/ui/pages"
)

// Game page and game form fixtures: the Valheim sample from 15-game.html.
func init() {
	Register(Fixture{
		Key:       "game",
		Wireframe: "15-game.html",
		Title:     "Valheim",
		Page:      func() templ.Component { return pages.GamePage(gameFixtureData()) },
	})
	Register(Fixture{
		Key:       "game-new",
		Wireframe: "15-game.html",
		Title:     "New game",
		Page: func() templ.Component {
			f := pages.GameFormFromGame(nil)
			f.Workspace = gameFixtureWorkspace("New game")
			f.SteamAppID = "892970"
			f.Genre = "Survival"
			f.Errors = map[string]string{"name": "Name the game."}
			return pages.GameFormPage(f)
		},
	})
	Register(Fixture{
		Key:       "game-edit",
		Wireframe: "15-game.html",
		Title:     "Edit Valheim",
		Page: func() templ.Component {
			f := pages.GameFormFromGame(gameFixtureGame())
			f.Workspace = gameFixtureWorkspace("Edit Valheim")
			return pages.GameFormPage(f)
		},
	})
}

func gameFixtureGame() *manmanpb.Game {
	return &manmanpb.Game{GameId: 1, Name: "Valheim", SteamAppId: "896660",
		Metadata: &manmanpb.GameMetadata{Genre: "Survival", Publisher: "Coffee Stain", Tags: []string{"co-op", "viking"}}}
}

func gameFixtureWorkspace(title string) components.WorkspaceData {
	return components.WorkspaceData{
		Layout: components.LayoutData{Title: title, Active: "games", User: fixtureUser, Servers: gamesFixtureServers},
		Active: components.SectionGames,
		Status: &components.ShellStatus{RunningDeployments: 3, CrashedDeployments: 1, FailedBackupRuns: 1},
	}
}

func gameFixtureData() pages.GamePageData {
	vanilla := components.ConfigPageURL(1, 11)
	return pages.GamePageData{
		Workspace:       gameFixtureWorkspace("Valheim"),
		Game:            gameFixtureGame(),
		IsAdmin:         true,
		Rollup:          pages.TreeRollup{Status: "running", Label: "2 running"},
		Running:         2,
		DeploymentCount: 3,
		Configs: []pages.GameConfigRow{
			{ConfigID: 11, Name: "vanilla", Mods: []string{"QoL Plugins"}, Status: []pages.TreeRollup{
				{Status: "running", Label: "1 running"}, {Status: "stopped", Label: "1 stopped"}}},
			{ConfigID: 12, Name: "modded-plus", Mods: []string{"QoL Plugins"}, Status: []pages.TreeRollup{
				{Status: "running", Label: "1 running"}}},
		},
		Env: pages.GameEnvForm{
			GameID: 1,
			Frame:  components.EditorFrameData{Scope: "game:1:env", SaveURL: pages.GameDefaultEnvURL(1), DiscardURL: pages.GameDefaultEnvURL(1)},
			Rows: []pages.GameEnvRow{
				{Key: "TZ", Value: "Etc/UTC"},
				{Key: "SERVER_PUBLIC", Value: "false", SetBy: []pages.GameConfigLink{{Name: "vanilla", URL: vanilla}}},
			},
		},
		Actions: []pages.GameActionRow{
			{Label: "Save world", Command: "save"},
			{Label: "Broadcast message", Command: "say {message}", OverriddenBy: []string{"vanilla"}},
			{Label: "Enable dev commands", Command: "devcommands", Confirms: true, HiddenBy: []string{"vanilla"}},
		},
		LibraryCount:    4,
		BackupSchedules: 2,
	}
}
