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
	live := &manmanpb.Session{SessionId: 501, ServerGameConfigId: 101, Status: "running", StartedAt: fixtureNow.Add(-(3*time.Hour + 12*time.Minute)).Unix()}
	data := pages.DeploymentPageData{
		Workspace: components.WorkspaceData{
			Layout: components.LayoutData{Title: "vanilla on host-01", User: fixtureUser},
			Active: components.SectionGames,
		},
		Path: []components.LevelPathItem{
			{Level: components.LevelGame, Name: "Valheim", URL: components.GamePageURL(1)},
			{Level: components.LevelConfig, Name: "vanilla", URL: components.ConfigPageURL(1, 11)},
			{Level: components.LevelDeployment, Name: "host-01", URL: components.DeploymentPageURL(101)},
		},
		SGCID:       101,
		GameID:      1,
		ConfigID:    11,
		ConfigName:  "vanilla",
		ServerName:  "host-01",
		DisplayName: "vanilla on host-01",
		Status:      "running",
		Row: pages.DeploymentRowData{
			ServerGameConfigID: 101,
			DisplayName:        "vanilla (Valheim)",
			SGCStatus:          "active",
			LatestSession:      live,
			LiveSession:        live,
			Actions:            components.ComputeDeploymentActions(live),
		},
		LiveSessionID: 501,
		LiveActions: []pages.DeploymentLiveAction{
			{ActionID: 1, Label: "Save world"},
			{ActionID: 2, Label: "Broadcast message", NeedsInput: true},
			{ActionID: 3, Label: "Reset raids", Confirm: true},
		},
	}
	return pages.DeploymentPage(data)
}
