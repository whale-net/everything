package main

import (
	"time"

	"github.com/a-h/templ"

	"github.com/whale-net/everything/manmanv2/ui/pages"
)

// Deployment page Sessions tab for vanilla on host-01, mirroring
// 32-deployment-sessions.html.
func init() {
	Register(Fixture{
		Key:       "deployment-sessions",
		Wireframe: "32-deployment-sessions.html",
		Title:     "vanilla on host-01",
		Page:      deploymentSessionsFixturePage,
	})
}

func deploymentSessionsFixturePage() templ.Component {
	data := deploymentFixtureData()
	data.Tab = pages.DeploymentTabSessions
	data.Sessions = pages.DeploymentSessions{Rows: deploymentSessionsFixtureRows(), Page: 1, Now: fixtureDay(0, 17, 14)}
	return pages.DeploymentPage(data)
}

// fixtureDay is hour:minute local time, daysAgo days before fixtureNow.
func fixtureDay(daysAgo, hour, minute int) time.Time {
	y, m, d := fixtureNow.AddDate(0, 0, -daysAgo).Date()
	return time.Date(y, m, d, hour, minute, 0, 0, time.Local)
}

// deploymentSessionsFixtureRows are host-01's four sessions, newest first;
// the live one started at 14:02 and the tab's clock reads 17:14.
func deploymentSessionsFixtureRows() []pages.DeploymentSessionRow {
	day := fixtureDay
	return []pages.DeploymentSessionRow{
		{SessionID: 501, Status: "running", Started: day(0, 14, 2)},
		{SessionID: 500, Status: "stopped", Started: day(1, 19, 40), Ended: day(1, 19, 40).Add(5*time.Hour + 2*time.Minute), ExitCode: 143},
		{SessionID: 499, Status: "completed", Started: day(6, 3, 0), Ended: day(6, 3, 2)},
		{SessionID: 498, Status: "crashed", Started: day(11, 8, 12), Ended: day(11, 11, 55), ExitCode: 137},
	}
}
