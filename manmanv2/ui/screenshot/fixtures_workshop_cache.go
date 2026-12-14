package main

import (
	"time"

	"github.com/a-h/templ"

	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
	"github.com/whale-net/everything/manmanv2/ui/pages"
)

// Workshop Host cache tab for BetterUI Reforged: the current content version
// verified 3h ago on three hosts, plus an older version never checked.
// Mirrors 72-workshop-cache.html, scoped to one addon's cache entries.
func init() {
	Register(Fixture{
		Key:       "workshop-cache",
		Wireframe: "72-workshop-cache.html",
		Title:     "Workshop",
		Page:      func() templ.Component { return pages.WorkshopWorkspacePage(workshopCacheFixtureData()) },
	})
}

func workshopCacheFixtureEntries() []*manmanpb.WorkshopCacheEntry {
	ago := func(d time.Duration) int64 { return fixtureNow.Add(-d).Unix() }
	const day = 24 * time.Hour
	host := func(id int64, name string, seen time.Duration) *manmanpb.WorkshopCacheHost {
		return &manmanpb.WorkshopCacheHost{ServerId: id, ServerName: name, LastSeenAt: ago(seen)}
	}
	return []*manmanpb.WorkshopCacheEntry{
		{
			CacheEntryId: 3, WorkshopId: "2938285337", ContentVersion: "sha256:9f3c1a7e52b0", SizeBytes: 4404019,
			CreatedAt: ago(2 * day), LastVerifiedAt: ago(3 * time.Hour),
			Hosts: []*manmanpb.WorkshopCacheHost{host(1, "host-01", time.Hour), host(3, "host-03", time.Hour), host(4, "host-04", 2*time.Hour)},
		},
		{
			CacheEntryId: 2, WorkshopId: "2938285337", ContentVersion: "sha256:41d07be93c6f", SizeBytes: 4194304,
			CreatedAt: ago(9 * day),
			Hosts:     []*manmanpb.WorkshopCacheHost{host(1, "host-01", 9*day), host(4, "host-04", 9*day)},
		},
		{
			CacheEntryId: 1, WorkshopId: "2938285337", ContentVersion: "sha256:c27e8805d1a4", SizeBytes: 4089446,
			CreatedAt: ago(40 * day), LastVerifiedAt: ago(12 * day),
		},
	}
}

func workshopCacheFixtureData() pages.WorkshopWorkspaceData {
	return pages.WorkshopWorkspaceData{
		Workspace: components.WorkspaceData{
			Layout: components.LayoutData{Title: "Workshop", Active: "Workshop", User: fixtureUser},
			Active: components.SectionWorkshop,
			Status: &components.ShellStatus{RunningDeployments: 3, CrashedDeployments: 1},
		},
		Tab:            pages.WorkshopTabCache,
		FailedInstalls: 1,
		Cache: pages.WorkshopCacheTabData{
			Addons:          workshopFixtureAddons(),
			SelectedAddonID: 11,
			Entries:         workshopCacheFixtureEntries(),
			Now:             fixtureNow,
		},
	}
}
