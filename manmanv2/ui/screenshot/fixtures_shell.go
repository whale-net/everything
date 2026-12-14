package main

import (
	"context"
	"io"

	"github.com/a-h/templ"

	"github.com/whale-net/everything/manmanv2/ui/components"
)

// Workspace shell: top bar jump box, fleet counts and sidebar badges,
// compared against the header in 10-fleet.html.
func init() {
	Register(Fixture{
		Key:       "shell",
		Wireframe: "10-fleet.html",
		Title:     "Shell",
		Page:      shellFixturePage,
	})
}

func shellFixturePage() templ.Component {
	status := &components.ShellStatus{
		RunningDeployments: 3,
		CrashedDeployments: 1,
		CrashedSessions:    2,
		FailedBackupRuns:   1,
		OfflineHosts:       1,
		ShowServers:        true,
	}
	results := components.JumpResults("val", []components.JumpResult{
		{Kind: components.JumpGame, Name: "Valheim", URL: components.GamePageURL(2)},
		{Kind: components.JumpConfig, Name: "vanilla", Context: "Valheim", URL: components.ConfigPageURL(2, 10)},
		{Kind: components.JumpDeployment, Name: "vanilla on host-01", Context: "Valheim", URL: components.DeploymentPageURL(100)},
	})
	body := templ.ComponentFunc(func(ctx context.Context, w io.Writer) error {
		if _, err := io.WriteString(w, `<div class="card bg-base-100 max-w-md"><div class="card-body gap-2"><p class="text-sm text-base-content/70">Jump results for "val"</p>`); err != nil {
			return err
		}
		if err := results.Render(ctx, w); err != nil {
			return err
		}
		_, err := io.WriteString(w, `</div></div>`)
		return err
	})
	return templ.ComponentFunc(func(ctx context.Context, w io.Writer) error {
		return components.WorkspaceLayout(components.WorkspaceData{
			Layout: components.LayoutData{Title: "Shell", Active: "games", User: fixtureUser},
			Active: components.SectionGames,
			Status: status,
		}).Render(templ.WithChildren(ctx, body), w)
	})
}
