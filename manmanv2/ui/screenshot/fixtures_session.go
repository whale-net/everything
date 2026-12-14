package main

import (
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
	return pages.SessionDetailPageData{
		Layout:     components.LayoutData{Title: "Session", Active: "Activity", User: fixtureUser},
		Session:    &manmanpb.Session{SessionId: 498, ServerGameConfigId: 101, Status: "crashed", StartedAt: started.Unix(), EndedAt: ended.Unix(), ExitCode: 137},
		SGC:        &manmanpb.ServerGameConfig{ServerGameConfigId: 101, ServerId: 1, GameConfigId: 11},
		GameConfig: &manmanpb.GameConfig{ConfigId: 11, GameId: 1, Name: "vanilla", Image: "lloesche/valheim-server"},
		Game:       &manmanpb.Game{GameId: 1, Name: "Valheim"},
		ServerName: "host-01",
	}
}
