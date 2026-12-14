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
	ago := func(d time.Duration) int64 { return fixtureNow.Add(-d).Unix() }
	node := func(lib *manmanpb.WorkshopLibrary, n int, children ...pages.WorkshopLibraryNode) pages.WorkshopLibraryNode {
		return pages.WorkshopLibraryNode{Library: lib, AddonCount: n, Children: children}
	}
	cfg := func(id int64, name string) pages.WorkshopConfigRef {
		return pages.WorkshopConfigRef{GameID: 1, ConfigID: id, Name: name}
	}
	return pages.WorkshopWorkspaceData{
		Workspace: components.WorkspaceData{
			Layout: components.LayoutData{Title: "Workshop", Active: "Workshop", User: fixtureUser},
			Active: components.SectionWorkshop,
			Status: &components.ShellStatus{RunningDeployments: 3, CrashedDeployments: 1},
		},
		Tab:            pages.WorkshopTabLibraries,
		FailedInstalls: 1,
		Libraries: pages.WorkshopPageData{
			Games:  workshopFixtureGames(),
			GameID: 1,
			Tree: []pages.WorkshopLibraryNode{
				node(libraries[0], 7, node(libraries[1], 3)),
				node(libraries[2], 12),
				node(libraries[3], 2),
			},
			Selected: &pages.WorkshopLibraryView{
				Library: libraries[0],
				Addons: []pages.WorkshopAddonRow{
					{Addon: addons[0], Installed: 3},
					{Addon: addons[1], Installed: 2, Installing: 1},
					{Addon: addons[2], Installed: 2, Failed: 1},
					{Addon: addons[3], Installed: 3},
				},
				Includes:    libraries[1:2],
				Includable:  libraries[2:],
				Attached:    []pages.WorkshopConfigRef{cfg(11, "vanilla"), cfg(12, "modded-plus")},
				Attachable:  []pages.WorkshopConfigRef{cfg(13, "hardcore")},
				Deployments: 3,
			},
			Add: pages.WorkshopAddState{
				Tab: pages.WorkshopAddSearch,
				Search: pages.WorkshopSearchResultsData{
					GameID: 1, LibraryID: 1, Query: "map pin", Now: fixtureNow,
					Addons: []*manmanpb.WorkshopAddon{
						{AddonId: 21, GameId: 1, Name: "Better Map Pins", FileSizeBytes: 225280, LastUpdated: ago(7 * 24 * time.Hour)},
						{AddonId: 22, GameId: 1, Name: "Pin Sharing Collection", IsCollection: true, LastUpdated: ago(30 * time.Hour)},
					},
				},
			},
			Now: fixtureNow,
		},
	}
}
