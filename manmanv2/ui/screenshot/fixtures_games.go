package main

import (
	"time"

	"github.com/a-h/templ"

	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
	"github.com/whale-net/everything/manmanv2/ui/pages"
)

// Games tree fixtures, one per selection state in wireframes 10-13. They
// share the sample fleet from 10-fleet.html.
func init() {
	for _, f := range []struct {
		key, wireframe string
		sel            pages.TreeSelection
	}{
		{"games", "10-fleet.html", pages.TreeSelection{Kind: components.LevelDeployment, ID: 101}},
		{"games-config", "11-fleet-config.html", pages.TreeSelection{Kind: components.LevelConfig, ID: 11}},
		{"games-paired", "12-fleet-paired.html", pages.TreeSelection{Kind: components.LevelDeployment, ID: 201}},
		{"games-none", "13-fleet-none.html", pages.TreeSelection{}},
		{"games-game", "14-fleet-game.html", pages.TreeSelection{Kind: components.LevelGame, ID: 1}},
	} {
		sel := f.sel
		Register(Fixture{
			Key:       f.key,
			Wireframe: f.wireframe,
			Title:     "Games",
			Page:      func() templ.Component { return pages.GamesTreePage(gamesFixtureData(sel)) },
		})
	}
}

var gamesFixtureServers = []*manmanpb.Server{
	{ServerId: 1, Name: "host-01", Status: "online", HostPublicAddress: "203.0.113.7"},
	{ServerId: 2, Name: "host-02", Status: "online", HostPublicAddress: "203.0.113.8"},
	{ServerId: 3, Name: "host-03", Status: "online", HostPublicAddress: "203.0.113.9"},
	{ServerId: 4, Name: "host-04", Status: "online", HostPublicAddress: "203.0.113.10"},
	{ServerId: 5, Name: "host-05", Status: "offline"},
}

// gamesFixtureData is the 10-fleet sample fleet with sel selected.
func gamesFixtureData(sel pages.TreeSelection) pages.GamesTreeData {
	now := fixtureNow.Unix()
	servers := gamesFixtureServers
	dep := func(id, serverID, configID int64, session *manmanpb.Session, overrides int, ports ...*manmanpb.PortBinding) pages.TreeDeploymentRow {
		d := &manmanpb.ServerGameConfig{ServerGameConfigId: id, ServerId: serverID, GameConfigId: configID, PortBindings: ports, Status: "active"}
		server := servers[serverID-1]
		return pages.TreeDeploymentRow{
			Deployment:    d,
			Server:        server,
			Latest:        session,
			Status:        pages.TreeDeploymentStatus(session),
			Actions:       components.ComputeDeploymentActions(session),
			Connect:       components.BuildConnectAddressView(server.GetHostPublicAddress(), ports),
			OverrideCount: overrides,
		}
	}
	// session started startedAgo seconds ago and, unless live, ended endedAgo ago.
	session := func(id, sgc int64, status string, startedAgo, endedAgo int64, exit int32) *manmanpb.Session {
		s := &manmanpb.Session{SessionId: id, ServerGameConfigId: sgc, Status: status, StartedAt: now - startedAgo, ExitCode: exit}
		if endedAgo > 0 {
			s.EndedAt = now - endedAgo
		}
		return s
	}
	udp := func(port int32) *manmanpb.PortBinding {
		return &manmanpb.PortBinding{ContainerPort: port, HostPort: port, Protocol: "UDP"}
	}

	games := []pages.TreeGameRow{
		{
			Game: &manmanpb.Game{GameId: 1, Name: "Valheim"},
			Configs: []pages.TreeConfigRow{
				{
					Config: &manmanpb.GameConfig{ConfigId: 11, GameId: 1, Name: "vanilla", Image: "lloesche/valheim-server:latest"},
					Deployments: []pages.TreeDeploymentRow{
						dep(101, 1, 11, session(1001, 101, "running", 3*3600+12*60, 0, 0), 2, udp(2456)),
						dep(102, 4, 11, session(1002, 102, "stopped", 4*86400, 3*86400, 0), 0),
					},
					Backups: []pages.TreeBackupOption{{BackupConfigID: 1, Label: "worlds"}},
				},
				{
					Config:      &manmanpb.GameConfig{ConfigId: 12, GameId: 1, Name: "modded-plus", Image: "lloesche/valheim-server:latest"},
					Deployments: []pages.TreeDeploymentRow{dep(103, 3, 12, session(1003, 103, "running", 7200, 0, 0), 0, udp(2456))},
				},
			},
		},
		{
			Game: &manmanpb.Game{GameId: 2, Name: "Enshrouded"},
			Configs: []pages.TreeConfigRow{{
				Config:      &manmanpb.GameConfig{ConfigId: 21, GameId: 2, Name: "default", Image: "sknnr/enshrouded-dedicated-server:latest"},
				Deployments: []pages.TreeDeploymentRow{dep(201, 2, 21, session(2001, 201, "crashed", 2*3600+16*60, 12*60, 137), 0, udp(15636))},
			}},
		},
		{
			Game: &manmanpb.Game{GameId: 3, Name: "Palworld"},
			Configs: []pages.TreeConfigRow{{
				Config:      &manmanpb.GameConfig{ConfigId: 31, GameId: 3, Name: "pvp", Image: "thijsvanloef/palworld-server-docker:latest"},
				Deployments: []pages.TreeDeploymentRow{dep(301, 1, 31, session(3001, 301, "starting", 40, 0, 0), 0, udp(8211))},
			}},
		},
		{
			Game:    &manmanpb.Game{GameId: 4, Name: "Minecraft"},
			Configs: []pages.TreeConfigRow{{Config: &manmanpb.GameConfig{ConfigId: 41, GameId: 4, Name: "survival", Image: "itzg/minecraft-server:latest"}}},
		},
		{
			Game: &manmanpb.Game{GameId: 5, Name: "Satisfactory"},
			Configs: []pages.TreeConfigRow{{
				Config:      &manmanpb.GameConfig{ConfigId: 51, GameId: 5, Name: "default", Image: "wolveix/satisfactory-server:latest"},
				Deployments: []pages.TreeDeploymentRow{dep(501, 3, 51, session(5001, 501, "stopped", 6*86400, 5*86400, 0), 0)},
			}},
		},
	}
	pages.SortGamesTree(games)

	q := pages.ResolveQuickLook(games, sel)
	q.Servers = servers
	q.Now = fixtureNow
	q.Fleet = pages.QuickLookFleet{Running: 3, Attention: 1, ServersOnline: 4, ServersTotal: 5}
	q.Detail = quickLookFixtureDetail(sel)
	return pages.GamesTreeData{
		Workspace: components.WorkspaceData{
			Layout: components.LayoutData{
				Title:   "Games",
				Active:  "games",
				User:    fixtureUser,
				Servers: servers,
			},
			Active: components.SectionGames,
			Status: &components.ShellStatus{RunningDeployments: 2, CrashedDeployments: 1},
		},
		Games:      games,
		Counts:     pages.CountGamesTree(games),
		TotalGames: len(games),
		Selection:  sel,
		QuickLook:  q,
	}
}

// quickLookFixtureDetail is the pane detail from wireframes 10-14 for the
// selected row.
func quickLookFixtureDetail(sel pages.TreeSelection) pages.QuickLookDetail {
	ago := func(d time.Duration) time.Time { return fixtureNow.Add(-d) }
	saveWorld := pages.DeploymentCommand{ActionID: 1, Label: "Save world", Description: "Writes the world to disk now.", CommandTemplate: "save", Source: components.SourceGameDefault}
	broadcast := pages.DeploymentCommand{ActionID: 2, Label: "Broadcast message", Description: "Asks for a message.", CommandTemplate: "say {{.message}}", Source: components.SourceConfig,
		Inputs: []pages.DeploymentCommandInput{{Kind: "text", Field: components.Field{Label: "Message", Name: "message", ID: "command-2-message", Required: true}}}}
	var d pages.QuickLookDetail
	switch {
	case sel.Kind == components.LevelGame && sel.ID == 1:
		d.Game = pages.QuickLookGameDetail{DefaultEnvCount: 2, CommandCount: 3, LibraryCount: 4}
	case (sel.Kind == components.LevelConfig && sel.ID == 11) || (sel.Kind == components.LevelDeployment && sel.ID == 101):
		d.Config = pages.QuickLookConfigDetail{
			Args:           "-name midgard -world Midgard -password $SERVER_PASS",
			ContainerPorts: "2456-2458/udp",
			EnvCount:       6,
			Volumes:        []pages.QuickLookVolume{{Name: "world", BackupEveryMinutes: 60}, {Name: "config"}, {Name: "install"}},
			GameCommands:   2,
			OwnCommands:    1,
			HiddenCommands: 1,
			Libraries:      []pages.QuickLookLibrary{{ID: 7, Name: "QoL Plugins", AddonCount: 7}},
			OverrideKeys:   map[int64][]string{101: {"SERVER_PUBLIC", "its host port"}},
		}
		d.Deployment = pages.QuickLookDeploymentDetail{
			Password:      "midgard-42",
			LiveSessionID: 1001,
			Console: []pages.DeploymentConsoleLine{
				{Time: "14:02:11", Message: "Game server connected", Level: "info"},
				{Time: "15:40:02", Message: "World saved (1.2s)", Level: "info"},
				{Time: "17:13:09", Message: "New connection", Level: "info"},
			},
			LastBackup: &pages.DeploymentBackupRow{BackupID: 903, Status: "failed", At: ago(14 * time.Minute)},
			Commands: []pages.DeploymentCommand{saveWorld, broadcast,
				{ActionID: 3, Label: "Reset raids", Description: "Clears queued raid events.", CommandTemplate: "resetraids", Source: components.SourceConfig, Confirm: true}},
			CommandsEditURL: components.ConfigActionsEditorURL(1, 11),
			Differs: []pages.QuickLookDiff{
				{Label: "SERVER_PUBLIC", Value: "true", Source: components.SourceDeploymentOverride},
				{Label: "Host port", Value: "2456/udp", Source: components.SourceDeploymentOverride},
			},
		}
	case sel.Kind == components.LevelDeployment && sel.ID == 201:
		d.Config = pages.QuickLookConfigDetail{
			ContainerPorts: "15636-15637/udp",
			EnvCount:       4,
			Volumes:        []pages.QuickLookVolume{{Name: "savegame", BackupEveryMinutes: 120}, {Name: "install"}},
		}
		saveWorld.Source = components.SourceGameDefault
		broadcast.Source = components.SourceGameDefault
		d.Deployment = pages.QuickLookDeploymentDetail{
			LastLog:         "[Session] saving world... Killed",
			LastBackup:      &pages.DeploymentBackupRow{BackupID: 812, Status: "completed", At: ago(2 * time.Hour)},
			Commands:        []pages.DeploymentCommand{saveWorld, broadcast},
			CommandsEditURL: components.ConfigActionsEditorURL(2, 21),
		}
	}
	return d
}
