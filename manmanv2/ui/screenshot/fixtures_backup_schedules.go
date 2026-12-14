package main

import (
	"time"

	"github.com/a-h/templ"

	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
	"github.com/whale-net/everything/manmanv2/ui/pages"
)

// Backups Schedules tab: four schedules (one off) and Palworld / pvp's
// unscheduled volume, mirroring 61-backup-schedules.html.
func init() {
	Register(Fixture{
		Key:       "backup-schedules",
		Wireframe: "61-backup-schedules.html",
		Title:     "Backups",
		Page:      func() templ.Component { return pages.BackupsWorkspacePage(backupSchedulesFixtureData()) },
	})
}

func backupSchedulesFixtureItems() []*manmanpb.BackupConfigListItem {
	return []*manmanpb.BackupConfigListItem{
		{Config: &manmanpb.BackupConfig{BackupConfigId: 7, VolumeId: 11, CadenceMinutes: 60, BackupPath: "/config/worlds_local", Enabled: true,
			LastBackupAt: fixtureNow.Add(-14 * time.Minute).Unix()},
			VolumeName: "world", GameId: 1, GameName: "Valheim", GameConfigId: 11, GameConfigName: "vanilla"},
		{Config: &manmanpb.BackupConfig{BackupConfigId: 8, VolumeId: 12, CadenceMinutes: 360, Enabled: true,
			LastBackupAt: fixtureNow.Add(-time.Minute).Unix()},
			VolumeName: "world", GameId: 1, GameName: "Valheim", GameConfigId: 12, GameConfigName: "modded-plus"},
		{Config: &manmanpb.BackupConfig{BackupConfigId: 9, VolumeId: 31, CadenceMinutes: 360, Enabled: true,
			LastBackupAt: fixtureNow.Add(-3 * time.Hour).Unix()},
			VolumeName: "savegame", GameId: 3, GameName: "Enshrouded", GameConfigId: 31, GameConfigName: "default"},
		{Config: &manmanpb.BackupConfig{BackupConfigId: 10, VolumeId: 41, CadenceMinutes: 60},
			VolumeName: "data", GameId: 4, GameName: "Minecraft", GameConfigId: 41, GameConfigName: "survival"},
	}
}

func backupSchedulesFixtureData() pages.BackupsWorkspaceData {
	items := backupSchedulesFixtureItems()
	ago := func(d time.Duration) int64 { return fixtureNow.Add(-d).Unix() }
	return pages.BackupsWorkspaceData{
		Workspace: components.WorkspaceData{
			Layout: components.LayoutData{Title: "Backups", Active: "Backups", User: fixtureUser},
			Active: components.SectionBackups,
			Status: &components.ShellStatus{RunningDeployments: 3, CrashedDeployments: 1, FailedBackupRuns: 1},
		},
		Tab:         pages.BackupsTabSchedules,
		FailedToday: 1,
		BackupNow: []pages.BackupNowOption{
			{ServerGameConfigID: 101, BackupConfigID: 7, Label: "vanilla on host-01"},
			{ServerGameConfigID: 103, BackupConfigID: 8, Label: "modded-plus on host-03"},
			{ServerGameConfigID: 301, BackupConfigID: 9, Label: "default on host-02"},
		},
		Schedules: pages.BackupSchedulesData{
			Items: items,
			Rows: []pages.BackupScheduleRow{
				{Item: items[0], PreBackupActions: []string{"save", "say"}, AppliesTo: []string{"host-01", "host-04"},
					LastRun: &manmanpb.Backup{BackupId: 905, BackupConfigId: 7, Status: "failed", CreatedAt: ago(14 * time.Minute)}},
				{Item: items[1], PreBackupActions: []string{"save"}, AppliesTo: []string{"host-03"},
					LastRun: &manmanpb.Backup{BackupId: 906, BackupConfigId: 8, Status: "running", CreatedAt: ago(time.Minute)}},
				{Item: items[2], AppliesTo: []string{"host-02"},
					LastRun: &manmanpb.Backup{BackupId: 903, BackupConfigId: 9, Status: "completed", CreatedAt: ago(3 * time.Hour)}},
				{Item: items[3]},
			},
			ConfigOptions: []components.SelectOption{
				{Value: "31", Label: "Enshrouded / default"},
				{Value: "41", Label: "Minecraft / survival"},
				{Value: "12", Label: "Valheim / modded-plus"},
				{Value: "11", Label: "Valheim / vanilla"},
			},
			Unscheduled: []pages.UnscheduledVolume{
				{GameID: 5, GameName: "Palworld", ConfigID: 51, ConfigName: "pvp", VolumeID: 52, VolumeName: "saves"},
			},
			Now: fixtureNow,
		},
	}
}
