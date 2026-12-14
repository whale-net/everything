package main

import (
	"time"

	"github.com/a-h/templ"

	"github.com/whale-net/everything/manmanv2/ui/components"
	"github.com/whale-net/everything/manmanv2/ui/pages"
)

// Activity page across the fleet, mirroring 40-activity.html.
func init() {
	Register(Fixture{
		Key:       "activity",
		Wireframe: "40-activity.html",
		Title:     "Activity",
		Page:      activityFixturePage,
	})
}

func activityFixturePage() templ.Component {
	layout := components.LayoutData{Title: "Activity", Active: "Activity", User: fixtureUser}
	return pages.Activity(layout, activityFixtureData())
}

// activityFixtureData is three live sessions and four past ones across
// Valheim, Palworld, Enshrouded and Satisfactory.
func activityFixtureData() pages.ActivityPageData {
	day := fixtureDay
	return pages.ActivityPageData{
		GameOptions: []pages.ActivityGameOption{{ID: 3, Name: "Enshrouded"}, {ID: 2, Name: "Palworld"}, {ID: 4, Name: "Satisfactory"}, {ID: 1, Name: "Valheim"}},
		Live: []pages.ActivityLiveRow{
			{GameID: 1, GameName: "Valheim", ConfigName: "vanilla", ServerID: 1, ServerName: "host-01", DeploymentID: 101, SessionID: 501, Status: "running", Uptime: 3*time.Hour + 12*time.Minute},
			{GameID: 1, GameName: "Valheim", ConfigName: "modded-plus", ServerID: 3, ServerName: "host-03", DeploymentID: 103, SessionID: 502, Status: "running", Uptime: 28 * time.Hour},
			{GameID: 2, GameName: "Palworld", ConfigName: "pvp", ServerID: 1, ServerName: "host-01", DeploymentID: 201, SessionID: 503, Status: "starting", Uptime: 40 * time.Second},
		},
		History: []pages.ActivityHistoryRow{
			{GameID: 3, GameName: "Enshrouded", ConfigName: "default", ServerID: 2, ServerName: "host-02", DeploymentID: 301, SessionID: 490, TerminalStatus: "crashed", StartTime: day(0, 9, 14), Duration: 2*time.Hour + 41*time.Minute, ExitCode: 137, CrashReason: pages.SessionCrashReason("crashed", 137)},
			{GameID: 1, GameName: "Valheim", ConfigName: "vanilla", ServerID: 4, ServerName: "host-04", DeploymentID: 104, SessionID: 489, TerminalStatus: "stopped", StartTime: day(4, 19, 40), Duration: 5*time.Hour + 2*time.Minute},
			{GameID: 4, GameName: "Satisfactory", ConfigName: "default", ServerID: 3, ServerName: "host-03", DeploymentID: 401, SessionID: 488, TerminalStatus: "stopped", StartTime: day(5, 18, 0), Duration: 6*time.Hour + 30*time.Minute},
			{GameID: 1, GameName: "Valheim", ConfigName: "vanilla", ServerID: 1, ServerName: "host-01", DeploymentID: 101, SessionID: 487, TerminalStatus: "completed", StartTime: day(6, 3, 0), Duration: 2 * time.Minute},
		},
	}
}
