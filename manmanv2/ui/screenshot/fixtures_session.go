package main

import (
	"fmt"
	"time"

	"github.com/a-h/templ"

	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
	"github.com/whale-net/everything/manmanv2/ui/pages"
)

// Session page for a crash of vanilla on host-01, mirroring 41-session.html.
func init() {
	Register(Fixture{
		Key:       "session",
		Wireframe: "41-session.html",
		Title:     "Session, Dec 3 08:12",
		Page:      sessionFixturePage,
	})
}

func sessionFixturePage() templ.Component {
	return pages.SessionDetail(sessionFixtureData())
}

// sessionFixtureData is session 498: started 08:12 eleven days ago, killed
// out of memory at 11:55 (exit 137).
func sessionFixtureData() pages.SessionDetailPageData {
	started := fixtureDay(11, 8, 12)
	ended := fixtureDay(11, 11, 55)
	session := &manmanpb.Session{SessionId: 498, ServerGameConfigId: 101, Status: "crashed", StartedAt: started.Unix(), EndedAt: ended.Unix(), ExitCode: 137}
	logs := pages.SessionLogsView{SessionID: 498, Level: pages.SessionLogAll, Start: ended.Add(-30 * time.Minute).Unix(), End: ended.Unix(), SessionStart: started.Unix()}
	at := func(h, m, sec int) time.Time { return fixtureDay(11, h, m).Add(time.Duration(sec) * time.Second) }
	logs.Lines = []pages.SessionLogLine{
		pages.ParseSessionLogLine(sessionFixtureLogLine(at(11, 48, 2), "World saved (1.4s)")),
		pages.ParseSessionLogLine(sessionFixtureLogLine(at(11, 51, 40), "[Warn] Memory usage 7.6 GB of 8 GB")),
		pages.ParseSessionLogLine(sessionFixtureLogLine(at(11, 53, 12), "[Warn] Memory usage 7.9 GB of 8 GB")),
		pages.ParseSessionLogLine(sessionFixtureLogLine(at(11, 54, 58), "[Error] Out of memory in ZoneSystem")),
		pages.ParseSessionLogLine(sessionFixtureLogLine(at(11, 55, 1), "Container killed (exit 137, OOMKilled)")),
	}
	logs.Histogram = pages.BuildSessionLogHistogram(logs, session, sessionFixtureBuckets(started), "5m", fixtureNow)
	return pages.SessionDetailPageData{
		Layout:     components.LayoutData{Title: "Session", Active: "Activity", User: fixtureUser},
		Now:        fixtureNow,
		Logs:       logs,
		Rail:       sessionFixtureRail(),
		Session:    session,
		SGC:        &manmanpb.ServerGameConfig{ServerGameConfigId: 101, ServerId: 1, GameConfigId: 11},
		GameConfig: &manmanpb.GameConfig{ConfigId: 11, GameId: 1, Name: "vanilla", Image: "lloesche/valheim-server"},
		Game:       &manmanpb.Game{GameId: 1, Name: "Valheim"},
		ServerName: "host-01",
	}
}

// sessionFixtureLogLine is an archived log line at t.
func sessionFixtureLogLine(t time.Time, msg string) string {
	return fmt.Sprintf("[%s] [stdout] %s", t.UTC().Format(time.RFC3339), msg)
}

// sessionFixtureBuckets are 5-minute log volumes over 08:12-11:55, quiet
// until stderr climbs in the last quarter hour.
func sessionFixtureBuckets(started time.Time) []*manmanpb.HistogramBucket {
	var out []*manmanpb.HistogramBucket
	for i := 0; i < 45; i++ {
		b := &manmanpb.HistogramBucket{Timestamp: started.Add(time.Duration(i) * 5 * time.Minute).Unix(), StdoutLines: int32(20 + (i*7)%15)}
		switch {
		case i == 44:
			b.StdoutLines, b.StderrLines = 30, 160
		case i == 43:
			b.StderrLines = 60
		case i == 42:
			b.StderrLines = 20
		}
		out = append(out, b)
	}
	return out
}

// sessionFixtureRail is vanilla on host-01's rail now that it has crashed.
func sessionFixtureRail() *components.DeploymentRailData {
	return &components.DeploymentRailData{
		Status:       "crashed",
		ServerName:   "host-01",
		ServerURL:    components.ServersURL(1),
		ServerStatus: "online",
		ConfigName:   "vanilla",
		ConfigURL:    components.ConfigPageURL(1, 11),
		LastBackup:   &components.RailBackup{Status: "completed", At: fixtureNow.Add(-2 * time.Hour), URL: pages.BackupRunSelectURL(902)},
		Links:        components.DeploymentQuickLinks(101, 1, 1, 11),
		User:         fixtureUser,
		Now:          fixtureNow,
	}
}
