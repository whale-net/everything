package main

import (
	"time"

	"github.com/a-h/templ"

	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
	"github.com/whale-net/everything/manmanv2/ui/pages"
)

// Deployment page Overview tab for vanilla on host-01, mirroring 30-deployment.html.
func init() {
	Register(Fixture{
		Key:       "deployment",
		Wireframe: "30-deployment.html",
		Title:     "vanilla on host-01",
		Page:      deploymentFixturePage,
	})
}

func deploymentFixturePage() templ.Component {
	data := deploymentFixtureData()
	data.Overview = deploymentFixtureOverview()
	return pages.DeploymentPage(data)
}

// deploymentFixtureLive is host-01's running session, up for 3h 12m.
func deploymentFixtureLive() *manmanpb.Session {
	return &manmanpb.Session{SessionId: 501, ServerGameConfigId: 101, Status: "running", StartedAt: fixtureNow.Add(-(3*time.Hour + 12*time.Minute)).Unix()}
}

func deploymentFixtureOverview() pages.DeploymentOverview {
	ago := func(d time.Duration) time.Time { return fixtureNow.Add(-d) }
	day := func(daysAgo, hour, minute int) time.Time {
		y, m, d := fixtureNow.AddDate(0, 0, -daysAgo).Date()
		return time.Date(y, m, d, hour, minute, 0, 0, time.Local)
	}
	return pages.DeploymentOverview{
		LiveSessionID: 501,
		ConsoleLines: []pages.DeploymentConsoleLine{
			{Time: "14:02:09", Message: "Loading world Midgard", Level: "info"},
			{Time: "14:02:11", Message: "Game server connected", Level: "info"},
			{Time: "14:05:43", Message: "New connection", Level: "info"},
			{Time: "14:21:17", Message: "New connection", Level: "info"},
			{Time: "15:40:02", Message: "World saved (1.2s)", Level: "info"},
			{Time: "16:02:55", Message: "Connection closed", Level: "info"},
			{Time: "17:13:09", Message: "New connection", Level: "info"},
		},
		Commands: []pages.DeploymentCommand{
			{ActionID: 1, Label: "Save world", Description: "Writes the world to disk now. Also runs before each backup.", CommandTemplate: "save", Source: components.SourceGameDefault},
			{ActionID: 2, Label: "Broadcast message", Description: "Shows a message to everyone online.", CommandTemplate: "say [Midgard] {{.message}}", Source: components.SourceConfig, Open: true,
				Inputs: []pages.DeploymentCommandInput{{Kind: "text", Field: components.Field{Label: "Message", Name: "message", ID: "command-2-message", Value: "Restarting in 5 minutes", Required: true}}}},
			{ActionID: 3, Label: "Reset raids", Description: "Clears queued raid events for everyone.", CommandTemplate: "resetraids", Source: components.SourceConfig, Confirm: true},
		},
		CommandsEditURL: components.ConfigActionsEditorURL(1, 11),
		Backups: []pages.DeploymentBackupRow{
			{BackupID: 903, Status: "failed", At: ago(14 * time.Minute)},
			{BackupID: 902, Status: "completed", At: ago(time.Hour + 14*time.Minute), SizeBytes: 212 << 20},
			{BackupID: 901, Status: "completed", At: ago(2*time.Hour + 14*time.Minute), SizeBytes: 209 << 20},
		},
		BackupOptions: []pages.DeploymentBackupOption{{BackupConfigID: 1, Label: "worlds"}},
		Sessions: []pages.DeploymentSessionRow{
			{SessionID: 501, Status: "running", Started: day(0, 14, 2)},
			{SessionID: 500, Status: "stopped", Started: day(1, 19, 40)},
			{SessionID: 499, Status: "crashed", Started: day(11, 8, 12), ExitCode: 137},
		},
		Now: fixtureNow,
	}
}

// deploymentFixtureData is vanilla on host-01's header, rail and tab badge,
// shared by every Deployment page tab fixture.
func deploymentFixtureData() pages.DeploymentPageData {
	live := deploymentFixtureLive()
	path := []components.LevelPathItem{
		{Level: components.LevelGame, Name: "Valheim", URL: components.GamePageURL(1)},
		{Level: components.LevelConfig, Name: "vanilla", URL: components.ConfigPageURL(1, 11)},
		{Level: components.LevelDeployment, Name: "host-01"},
	}
	return pages.DeploymentPageData{
		Workspace: components.WorkspaceData{
			Layout: components.LayoutData{Title: "vanilla on host-01", User: fixtureUser},
			Active: components.SectionGames,
		},
		Path:          path,
		SGCID:         101,
		GameID:        1,
		ConfigID:      11,
		ConfigName:    "vanilla",
		ServerName:    "host-01",
		DisplayName:   "vanilla on host-01",
		Tab:           pages.DeploymentTabOverview,
		OverrideCount: 2,
		Header: components.DeploymentHeaderData{
			SGCID:   101,
			Path:    path,
			Name:    "vanilla on host-01",
			Latest:  live,
			Connect: components.BuildConnectAddressView("203.0.113.7", []*manmanpb.PortBinding{{ContainerPort: 2456, HostPort: 2456, Protocol: "UDP"}}),
		},
		Rail: components.DeploymentRailData{
			Status:       "running",
			ServerName:   "host-01",
			ServerURL:    components.ServersURL(1),
			ServerStatus: "online",
			ConfigName:   "vanilla",
			ConfigURL:    components.ConfigPageURL(1, 11),
			LiveSession:  live,
			LastBackup:   &components.RailBackup{Status: "failed", At: fixtureNow.Add(-14 * time.Minute), URL: pages.BackupRunSelectURL(903)},
			Mods:         &components.RailMods{Installed: 7, URL: components.WorkshopInstallsURL(1, 101)},
			Links:        components.DeploymentQuickLinks(101, 1, 1, 11),
			User:         fixtureUser,
			Now:          fixtureNow,
		},
	}
}
