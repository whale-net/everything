package main

import (
	"time"

	"github.com/a-h/templ"

	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
	"github.com/whale-net/everything/manmanv2/ui/pages"
)

// Workshop Libraries tab for Valheim with QoL Plugins selected, mirroring
// 70-workshop.html.
func init() {
	Register(Fixture{
		Key:       "workshop",
		Wireframe: "70-workshop.html",
		Title:     "Workshop",
		Page:      func() templ.Component { return pages.WorkshopWorkspacePage(workshopFixtureData()) },
	})
}

func workshopFixtureGames() []*manmanpb.Game {
	return []*manmanpb.Game{{GameId: 1, Name: "Valheim"}, {GameId: 2, Name: "Satisfactory"}}
}

func workshopFixtureLibraries() []*manmanpb.WorkshopLibrary {
	return []*manmanpb.WorkshopLibrary{
		{LibraryId: 1, GameId: 1, Name: "QoL Plugins"},
		{LibraryId: 2, GameId: 1, Name: "UI tweaks"},
		{LibraryId: 3, GameId: 1, Name: "Building"},
		{LibraryId: 4, GameId: 1, Name: "Server admin"},
	}
}

// workshopFixtureAddons are QoL Plugins' addons as the wireframe lists them.
func workshopFixtureAddons() []*manmanpb.WorkshopAddon {
	ago := func(d time.Duration) int64 { return fixtureNow.Add(-d).Unix() }
	const day = 24 * time.Hour
	return []*manmanpb.WorkshopAddon{
		{AddonId: 11, GameId: 1, WorkshopId: "2938285337", Name: "BetterUI Reforged", FileSizeBytes: 4404019, LastUpdated: ago(3 * day)},
		{AddonId: 12, GameId: 1, WorkshopId: "2944190145", Name: "Craft From Containers", FileSizeBytes: 184320, LastUpdated: ago(14 * day)},
		{AddonId: 13, GameId: 1, WorkshopId: "2901377722", Name: "Plant Everything", FileSizeBytes: 98304, LastUpdated: ago(150 * day)},
		{AddonId: 14, GameId: 1, WorkshopId: "2876154403", Name: "Server Devcommands", FileSizeBytes: 40960, LastUpdated: ago(365 * day), IsDeprecated: true},
	}
}

func workshopFixtureData() pages.WorkshopWorkspaceData {
	libraries := workshopFixtureLibraries()
	addons := workshopFixtureAddons()
	panels := make([]pages.WorkshopLibraryPanelData, 0, len(libraries))
	for _, lib := range libraries {
		p := pages.WorkshopLibraryPanelData{Library: lib, GameName: "Valheim"}
		if lib.LibraryId == 1 {
			p.Addons = addons
			p.ChildLibraries = libraries[1:2]
		}
		panels = append(panels, p)
	}
	return pages.WorkshopWorkspaceData{
		Workspace: components.WorkspaceData{
			Layout: components.LayoutData{Title: "Workshop", Active: "Workshop", User: fixtureUser},
			Active: components.SectionWorkshop,
			Status: &components.ShellStatus{RunningDeployments: 3, CrashedDeployments: 1},
		},
		Tab: pages.WorkshopTabLibraries,
		Libraries: pages.WorkshopPageData{
			Games:         workshopFixtureGames(),
			Libraries:     libraries,
			Addons:        addons,
			LibraryPanels: panels,
		},
	}
}
