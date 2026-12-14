package main

import (
	"time"

	"github.com/a-h/templ"

	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
	"github.com/whale-net/everything/manmanv2/ui/pages"
)

// Backups runs tab with a failed scheduled run of vanilla on host-01
// selected, mirroring 60-backups.html.
func init() {
	Register(Fixture{
		Key:       "backups",
		Wireframe: "60-backups.html",
		Title:     "Backups",
		Page:      func() templ.Component { return pages.BackupsWorkspacePage(backupsFixtureData()) },
	})
}

// backupsFixtureRuns are the four runs the wireframe lists, newest first.
func backupsFixtureRuns() []*manmanpb.BackupListItem {
	ago := func(d time.Duration) int64 { return fixtureNow.Add(-d).Unix() }
	const mb = 1 << 20
	return []*manmanpb.BackupListItem{
		{Backup: &manmanpb.Backup{BackupId: 905, ServerGameConfigId: 101, VolumeId: 11, BackupConfigId: 7, Status: "failed", TriggerSource: "scheduled", CreatedAt: ago(14 * time.Minute),
			ErrorMessage: "tar: /config/worlds_local: file changed as we read it"},
			ServerGameConfigName: "host-01 / vanilla", GameConfigName: "vanilla", ServerName: "host-01", VolumeName: "world"},
		{Backup: &manmanpb.Backup{BackupId: 906, ServerGameConfigId: 103, VolumeId: 12, BackupConfigId: 8, Status: "running", TriggerSource: "manual", CreatedAt: ago(time.Minute)},
			ServerGameConfigName: "host-03 / modded-plus", GameConfigName: "modded-plus", ServerName: "host-03", VolumeName: "world"},
		{Backup: &manmanpb.Backup{BackupId: 904, ServerGameConfigId: 101, VolumeId: 11, BackupConfigId: 7, Status: "completed", TriggerSource: "scheduled", CreatedAt: ago(time.Hour + 14*time.Minute),
			SizeBytes: 212 * mb, S3Url: "s3://manman-backups/101/world/904.tar.gz"},
			ServerGameConfigName: "host-01 / vanilla", GameConfigName: "vanilla", ServerName: "host-01", VolumeName: "world"},
		{Backup: &manmanpb.Backup{BackupId: 903, ServerGameConfigId: 301, VolumeId: 31, BackupConfigId: 9, Status: "completed", TriggerSource: "scheduled", CreatedAt: ago(6 * time.Hour),
			SizeBytes: 412 * mb, S3Url: "s3://manman-backups/301/savegame/903.tar.gz"},
			ServerGameConfigName: "host-02 / default", GameConfigName: "default", ServerName: "host-02", VolumeName: "savegame"},
	}
}

func backupsFixtureData() pages.BackupsWorkspaceData {
	runs := backupsFixtureRuns()
	return pages.BackupsWorkspaceData{
		Workspace: components.WorkspaceData{
			Layout: components.LayoutData{Title: "Backups", Active: "Backups", User: fixtureUser},
			Active: components.SectionBackups,
			Status: &components.ShellStatus{RunningDeployments: 3, CrashedDeployments: 1, FailedBackupRuns: 1},
		},
		Tab:         pages.BackupsTabRuns,
		FailedToday: 1,
		Runs: pages.BackupRunsFragmentData{
			Items:      runs,
			SelectedID: 905,
			Now:        fixtureNow,
			GameNames:  map[int64]string{11: "Valheim", 12: "Valheim", 31: "Enshrouded"},
		},
		FilterOptions: pages.BackupRunsFilterOptions{
			ServerGameConfigs: []components.SelectOption{
				{Value: "301", Label: "default on host-02"},
				{Value: "103", Label: "modded-plus on host-03"},
				{Value: "101", Label: "vanilla on host-01"},
			},
		},
		BackupNow: []pages.BackupNowOption{
			{ServerGameConfigID: 101, BackupConfigID: 7, Label: "vanilla on host-01"},
			{ServerGameConfigID: 103, BackupConfigID: 8, Label: "modded-plus on host-03"},
			{ServerGameConfigID: 301, BackupConfigID: 9, Label: "default on host-02"},
		},
		Selected: &pages.BackupRunDetailData{
			Backup:               runs[0].Backup,
			GameName:             "Valheim",
			ConfigName:           "vanilla",
			ServerName:           "host-01",
			VolumeName:           "world",
			BackupConfigLabel:    "vanilla / world",
			HasBackupConfig:      true,
			Schedule:             &manmanpb.BackupConfig{BackupConfigId: 7, VolumeId: 11, CadenceMinutes: 60, BackupPath: "/config/worlds_local", Enabled: true},
			ScheduleGameID:       1,
			ScheduleGameConfigID: 11,
			Actions: []*manmanpb.BackupConfigActionItem{
				{ActionId: 1, DisplayOrder: 0, Name: "Save world", CommandTemplate: "save"},
				{ActionId: 2, DisplayOrder: 1, Name: "Broadcast", CommandTemplate: "say Backing up…"},
			},
			LastGood: runs[2].Backup,
			Now:      fixtureNow,
		},
	}
}
