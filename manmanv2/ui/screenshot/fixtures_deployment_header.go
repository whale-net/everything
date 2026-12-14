package main

import (
	"context"
	"io"
	"time"

	"github.com/a-h/templ"

	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
)

// Shared deployment header in each state plus the rail, against 30-deployment.html.
func init() {
	Register(Fixture{
		Key:       "deployment-header",
		Wireframe: "30-deployment.html",
		Title:     "Deployment header",
		Page:      deploymentHeaderFixturePage,
	})
}

func deploymentHeaderFixturePage() templ.Component {
	path := []components.LevelPathItem{
		{Level: components.LevelGame, Name: "Valheim", URL: components.GamePageURL(1)},
		{Level: components.LevelConfig, Name: "vanilla", URL: components.ConfigPageURL(1, 11)},
		{Level: components.LevelDeployment, Name: "host-01"},
	}
	live := &manmanpb.Session{SessionId: 501, Status: "running", StartedAt: fixtureNow.Add(-(3*time.Hour + 12*time.Minute)).Unix()}
	connect := components.BuildConnectAddressView("203.0.113.7", []*manmanpb.PortBinding{{ContainerPort: 2456, HostPort: 2456, Protocol: "UDP"}})
	header := func(id int64, latest *manmanpb.Session, password string) components.DeploymentHeaderData {
		return components.DeploymentHeaderData{SGCID: id, Path: path, Name: "vanilla on host-01", Latest: latest, Connect: connect, Password: password}
	}
	rail := components.DeploymentRailData{
		Status:       "running",
		ServerName:   "host-01",
		ServerURL:    components.ServersURL(1),
		ServerStatus: "online",
		ConfigName:   "vanilla",
		ConfigURL:    components.ConfigPageURL(1, 11),
		LiveSession:  live,
		LastBackup:   &components.RailBackup{Status: "failed", At: fixtureNow.Add(-14 * time.Minute), URL: components.BackupsURL()},
		Links:        components.DeploymentQuickLinks(101, 1, 1, 11),
		User:         fixtureUser,
		Now:          fixtureNow,
	}
	return deploymentHeaderFixture(
		[]components.DeploymentHeaderData{
			header(101, live, "midgard42"),
			header(102, &manmanpb.Session{Status: "stopped"}, ""),
			header(103, nil, ""),
		},
		rail,
	)
}

// deploymentHeaderFixture stacks the running header above its rail, then
// the stopped and never-deployed headers.
func deploymentHeaderFixture(headers []components.DeploymentHeaderData, rail components.DeploymentRailData) templ.Component {
	body := templ.ComponentFunc(func(ctx context.Context, w io.Writer) error {
		for i, h := range headers {
			if err := components.DeploymentHeader(h).Render(ctx, w); err != nil {
				return err
			}
			if i == 0 {
				if _, err := io.WriteString(w, `<div class="grid gap-6 lg:grid-cols-[minmax(0,1fr)_20rem] mb-8"><section class="card bg-base-100 border border-base-300 min-h-48"></section>`); err != nil {
					return err
				}
				if err := components.DeploymentRail(rail).Render(ctx, w); err != nil {
					return err
				}
				if _, err := io.WriteString(w, `</div>`); err != nil {
					return err
				}
			}
		}
		return nil
	})
	layout := components.WorkspaceLayout(components.WorkspaceData{
		Layout: components.LayoutData{Title: "Deployment", User: fixtureUser},
		Active: components.SectionGames,
	})
	return templ.ComponentFunc(func(ctx context.Context, w io.Writer) error {
		return layout.Render(templ.WithChildren(ctx, body), w)
	})
}
