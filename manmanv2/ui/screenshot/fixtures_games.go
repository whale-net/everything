package main

import (
	"github.com/a-h/templ"

	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
	"github.com/whale-net/everything/manmanv2/ui/pages"
)

// Games tree with host-01 (Valheim / vanilla) selected, mirroring 10-fleet.html.
func init() {
	Register(Fixture{
		Key:       "games",
		Wireframe: "10-fleet.html",
		Title:     "Games",
		Page:      gamesFixturePage,
	})
}

func gamesFixturePage() templ.Component {
	now := fixtureNow.Unix()
	servers := []*manmanpb.Server{
		{ServerId: 1, Name: "host-01", Status: "online", HostPublicAddress: "203.0.113.10"},
		{ServerId: 2, Name: "host-02", Status: "online", HostPublicAddress: "203.0.113.20"},
		{ServerId: 3, Name: "host-03", Status: "online"},
		{ServerId: 4, Name: "host-04", Status: "offline"},
	}
	dep := func(id, serverID, configID int64, session *manmanpb.Session, ports ...*manmanpb.PortBinding) pages.TreeDeploymentRow {
		d := &manmanpb.ServerGameConfig{ServerGameConfigId: id, ServerId: serverID, GameConfigId: configID, PortBindings: ports, Status: "active"}
		server := servers[serverID-1]
		return pages.TreeDeploymentRow{
			Deployment: d,
			Server:     server,
			Latest:     session,
			Status:     pages.TreeDeploymentStatus(session),
			Actions:    components.ComputeDeploymentActions(session),
			Connect:    components.BuildConnectAddressView(server.GetHostPublicAddress(), ports),
		}
	}
	session := func(id, sgc int64, status string, startedAgo int64) *manmanpb.Session {
		s := &manmanpb.Session{SessionId: id, ServerGameConfigId: sgc, Status: status, StartedAt: now - startedAgo}
		if status == "crashed" || status == "stopped" {
			s.EndedAt = now - startedAgo/2
			if status == "crashed" {
				s.ExitCode = 137
			}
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
						dep(101, 1, 11, session(1001, 101, "running", 3600), udp(2456), udp(2457)),
						dep(102, 4, 11, session(1002, 102, "stopped", 3*86400)),
					},
					Backups: []pages.TreeBackupOption{{BackupConfigID: 1, Label: "worlds"}},
				},
				{
					Config:      &manmanpb.GameConfig{ConfigId: 12, GameId: 1, Name: "modded-plus", Image: "lloesche/valheim-server:latest"},
					Deployments: []pages.TreeDeploymentRow{dep(103, 3, 12, session(1003, 103, "running", 7200))},
				},
			},
		},
		{
			Game: &manmanpb.Game{GameId: 2, Name: "Enshrouded"},
			Configs: []pages.TreeConfigRow{{
				Config:      &manmanpb.GameConfig{ConfigId: 21, GameId: 2, Name: "default", Image: "sknnr/enshrouded-dedicated-server:latest"},
				Deployments: []pages.TreeDeploymentRow{dep(201, 2, 21, session(2001, 201, "crashed", 1440))},
			}},
		},
		{
			Game: &manmanpb.Game{GameId: 3, Name: "Palworld"},
			Configs: []pages.TreeConfigRow{{
				Config:      &manmanpb.GameConfig{ConfigId: 31, GameId: 3, Name: "pvp", Image: "thijsvanloef/palworld-server-docker:latest"},
				Deployments: []pages.TreeDeploymentRow{dep(301, 1, 31, session(3001, 301, "starting", 40))},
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
				Deployments: []pages.TreeDeploymentRow{dep(501, 3, 51, session(5001, 501, "stopped", 5*86400))},
			}},
		},
	}
	pages.SortGamesTree(games)

	sel := pages.TreeSelection{Kind: components.LevelDeployment, ID: 101}
	q := pages.ResolveQuickLook(games, sel)
	q.Servers = servers
	return pages.GamesTreePage(pages.GamesTreeData{
		Workspace: components.WorkspaceData{
			Layout: components.LayoutData{
				Title:   "Games",
				Active:  "games",
				User:    fixtureUser,
				Servers: servers,
			},
			Active: components.SectionGames,
		},
		Games:     games,
		Selection: sel,
		QuickLook: q,
	})
}
