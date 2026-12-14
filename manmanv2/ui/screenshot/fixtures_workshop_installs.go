package main

import (
	"github.com/a-h/templ"

	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
	"github.com/whale-net/everything/manmanv2/ui/pages"
)

// Workshop Installs tab for Valheim: modded-plus on host-03 has a failed and
// an installing addon; two vanilla deployments are healthy. Mirrors
// 71-workshop-installs.html.
func init() {
	Register(Fixture{
		Key:       "workshop-installs",
		Wireframe: "71-workshop-installs.html",
		Title:     "Workshop",
		Page:      func() templ.Component { return pages.WorkshopWorkspacePage(workshopInstallsFixtureData()) },
	})
}

func workshopInstallsFixtureData() pages.WorkshopWorkspaceData {
	dep := func(id, configID, serverID int64) *manmanpb.ServerGameConfig {
		return &manmanpb.ServerGameConfig{ServerGameConfigId: id, GameConfigId: configID, ServerId: serverID}
	}
	installed := func(id, sgc, addon int64) *manmanpb.WorkshopInstallation {
		return &manmanpb.WorkshopInstallation{InstallationId: id, SgcId: sgc, AddonId: addon, Status: "installed", InstallationPath: "BepInEx/plugins/"}
	}
	healthy := func(sgc, base int64) []*manmanpb.WorkshopInstallation {
		var out []*manmanpb.WorkshopInstallation
		for i := int64(0); i < 7; i++ {
			out = append(out, installed(base+i, sgc, 11+i))
		}
		return out
	}
	qol := pages.WorkshopInstallSource{LibraryID: 1, Name: "QoL Plugins"}
	return pages.WorkshopWorkspaceData{
		Workspace: components.WorkspaceData{
			Layout: components.LayoutData{Title: "Workshop", Active: "Workshop", User: fixtureUser},
			Active: components.SectionWorkshop,
			Status: &components.ShellStatus{RunningDeployments: 3, CrashedDeployments: 1},
		},
		Tab:            pages.WorkshopTabInstalls,
		FailedInstalls: 1,
		Installs: pages.WorkshopInstallsTabData{
			Games:  workshopFixtureGames(),
			GameID: 1,
			Deployments: []pages.WorkshopDeploymentInstalls{
				{
					Deployment: dep(103, 12, 3), ConfigName: "modded-plus", ServerName: "host-03", GameName: "Valheim",
					Installations: []*manmanpb.WorkshopInstallation{
						{InstallationId: 1, SgcId: 103, AddonId: 13, Status: "failed", ErrorMessage: "steamcmd: timeout after 300s"},
						{InstallationId: 2, SgcId: 103, AddonId: 12, Status: "downloading", ProgressPercent: 62},
						{InstallationId: 3, SgcId: 103, AddonId: 30, Status: "installed", InstallationPath: "BepInEx/plugins/"},
					},
					Sources: map[int64]pages.WorkshopInstallSource{12: qol, 13: qol},
				},
				{Deployment: dep(101, 11, 1), ConfigName: "vanilla", ServerName: "host-01", GameName: "Valheim", Installations: healthy(101, 10)},
				{Deployment: dep(104, 11, 4), ConfigName: "vanilla", ServerName: "host-04", GameName: "Valheim", Installations: healthy(104, 20)},
			},
			AddonNames: map[int64]string{
				11: "BetterUI Reforged", 12: "Craft From Containers", 13: "Plant Everything", 14: "Server Devcommands",
				15: "Equipment and Quickslots", 16: "Better Archery", 17: "Clock", 30: "Valheim Plus",
			},
		},
	}
}
