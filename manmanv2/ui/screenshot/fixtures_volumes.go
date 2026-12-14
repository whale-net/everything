package main

import (
	"github.com/a-h/templ"

	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
	"github.com/whale-net/everything/manmanv2/ui/pages"
)

// Volumes editor for Valheim's vanilla config, mid-edit with world switched
// from Bind to Named, mirroring 22-config-volumes.html.
func init() {
	Register(Fixture{
		Key:       "config-volumes",
		Wireframe: "22-config-volumes.html",
		Title:     "vanilla volumes - Valheim",
		Page:      func() templ.Component { return pages.ConfigVolumesEditorPage(volumesFixtureData()) },
	})
}

func volumesFixtureData() pages.ConfigVolumesEditorData {
	u := components.ConfigVolumesEditorURL(1, 11)
	return pages.ConfigVolumesEditorData{
		Layout:   components.LayoutData{Title: "vanilla volumes - Valheim", Active: "games", User: fixtureUser, Servers: gamesFixtureServers},
		Game:     &manmanpb.Game{GameId: 1, Name: "Valheim"},
		GameID:   1,
		ConfigID: 11,
		Selected: pages.VolumeKeyForID(2),
		Config:   &manmanpb.GameConfig{ConfigId: 11, GameId: 1, Name: "vanilla"},
		Frame: components.EditorFrameData{
			Scope: "config:11:volumes", Version: 9, SaveURL: u, DiscardURL: u,
			State: components.EditorDirty, Changes: 1,
		},
		Volumes: []pages.VolumeEditorRow{
			{VolumeID: 1, Name: "config", VolumeType: "bind", ContainerPath: "/config", HostSubpath: "config",
				SavedName: "config", SavedType: "bind", CadenceMinutes: 60, BackupPath: ".", BackupEnabled: true},
			{VolumeID: 2, Name: "world", Description: "Valheim world saves (.db and .fwl).", VolumeType: "named",
				ContainerPath: "/config/worlds_local", HostSubpath: "world", SavedName: "world", SavedType: "bind",
				NeedsIdentityAck: true, IdentityAck: true,
				HasBackup: true, BackupConfigID: 5, CadenceMinutes: 60, BackupPath: ".", BackupEnabled: true,
				PreBackupActionIDs: []int64{1, 2}},
			{VolumeID: 3, Name: "server-files", Description: "Install target for QoL Plugins.", VolumeType: "named",
				ContainerPath: "/opt/valheim", SavedName: "server-files", SavedType: "named", ReadOnly: true,
				CadenceMinutes: 60, BackupPath: ".", BackupEnabled: true},
		},
		Actions: []pages.VolumeActionChoice{
			{ActionID: 1, Name: "Save world", Command: "save", Source: components.SourceGameDefault},
			{ActionID: 2, Name: "Broadcast message", Command: "say Backing up…", Source: components.SourceConfig},
			{ActionID: 3, Name: "Reset raids", Command: "removeallraids", Source: components.SourceConfig},
		},
	}
}
