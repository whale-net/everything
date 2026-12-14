package pages

import (
	"strings"
	"testing"

	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
)

func backupsWorkspaceFixture() BackupsWorkspaceData {
	return BackupsWorkspaceData{
		Workspace: components.WorkspaceData{Active: components.SectionBackups},
		Runs: BackupRunsFragmentData{Items: []*manmanpb.BackupListItem{
			{Backup: &manmanpb.Backup{BackupId: 1, Status: "completed", TriggerSource: "manual"}, ServerGameConfigName: "Alpha", VolumeName: "World"},
			{Backup: &manmanpb.Backup{BackupId: 2, Status: "failed", TriggerSource: "scheduled"}, ServerGameConfigName: "Beta", VolumeName: "Saves"},
		}},
	}
}

func TestBackupsWorkspacePage_RunsTabRendersStatusBadgesAndRowSelect(t *testing.T) {
	body := renderPage(t, BackupsWorkspacePage(backupsWorkspaceFixture()))

	for _, want := range []string{"badge-success", "badge-error", ">completed<", ">failed<",
		`hx-get="/backups/runs/1"`, `href="/backups?run=1"`, `hx-target="#backup-run-detail-slot"`,
		"data-backup-trigger", "Back up now"} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in runs tab, got: %s", want, body)
		}
	}
	if strings.Contains(body, "data-backup-run-detail-pane") {
		t.Errorf("expected no detail pane when no run is selected")
	}
	if strings.Contains(body, "data-backup-schedules") {
		t.Errorf("expected the runs tab not to render the schedules panel")
	}
}

func TestBackupsWorkspacePage_SelectedRunRendersDetailPaneWithUnsupportedControls(t *testing.T) {
	data := backupsWorkspaceFixture()
	data.Selected = &BackupRunDetailData{Backup: &manmanpb.Backup{
		BackupId: 1, Status: "completed", S3Url: "s3://b/run-1.tar.gz", SizeBytes: 1024,
	}}
	body := renderPage(t, BackupsWorkspacePage(data))

	for _, want := range []string{"data-backup-run-detail-pane", "Run #1", "s3://b/run-1.tar.gz"} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in detail pane, got: %s", want, body)
		}
	}
	if n := strings.Count(body, `data-unsupported="true"`); n != 1 {
		t.Errorf("expected restore as the only UnsupportedControl, got %d", n)
	}
	if !strings.Contains(body, `<a href="/backups/runs/1/download" class="btn btn-sm btn-ghost" data-backup-download>Download</a>`) {
		t.Errorf("expected an enabled Download link for a completed run, got: %s", body)
	}
	if strings.Contains(body, "/restore") {
		t.Errorf("expected no enabled restore control in detail pane, got: %s", body)
	}
}

func TestBackupsWorkspacePage_RunWithoutSnapshotDisablesDownloadWithReason(t *testing.T) {
	data := backupsWorkspaceFixture()
	data.Selected = &BackupRunDetailData{Backup: &manmanpb.Backup{BackupId: 2, Status: "running"}}
	body := renderPage(t, BackupsWorkspacePage(data))

	if strings.Contains(body, "/backups/runs/2/download") {
		t.Errorf("expected no download link for a running run, got: %s", body)
	}
	if !strings.Contains(body, `disabled aria-disabled="true" title="Not yet available -- this run is still in progress." data-backup-download>Download</button>`) {
		t.Errorf("expected Download disabled with its reason, got: %s", body)
	}
}

func TestBackupsWorkspacePage_SchedulesTabLinksViaVolumesEditorHelper(t *testing.T) {
	data := backupsWorkspaceFixture()
	data.Tab = BackupsTabSchedules
	data.Schedules = BackupSchedulesData{Items: []*manmanpb.BackupConfigListItem{
		{Config: &manmanpb.BackupConfig{CadenceMinutes: 120, Enabled: true}, VolumeName: "World", GameId: 7, GameConfigId: 42, GameName: "Valheim", GameConfigName: "Survival"},
		{Config: &manmanpb.BackupConfig{CadenceMinutes: 30}, VolumeName: "Saves", GameId: 8, GameConfigId: 43, GameName: "Rust", GameConfigName: "Vanilla"},
	}}
	body := renderPage(t, BackupsWorkspacePage(data))

	for _, want := range []string{
		`href="` + components.ConfigVolumesEditorURL(7, 42) + `"`,
		`href="` + components.ConfigVolumesEditorURL(8, 43) + `"`,
		"Every 2h", "Every 30m", ">active<", ">disabled<", "Valheim / Survival", "data-backup-trigger",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in schedules tab, got: %s", want, body)
		}
	}
	if n := strings.Count(body, "data-backup-schedule-row"); n != 2 {
		t.Errorf("expected 2 schedule rows, got %d", n)
	}
	if strings.Contains(body, `id="backup-runs-panel"`) {
		t.Errorf("expected the schedules tab not to render the runs list")
	}
}

func TestBackupSchedulesTab_EmptyAndErrorStates(t *testing.T) {
	if body := renderPage(t, BackupSchedulesTab(BackupSchedulesData{})); !strings.Contains(body, "No backup schedules") {
		t.Errorf("expected empty state, got: %s", body)
	}
	body := renderPage(t, BackupSchedulesTab(BackupSchedulesData{Err: "Failed to load schedules."}))
	if !strings.Contains(body, "Failed to load schedules.") || strings.Contains(body, "<table") {
		t.Errorf("expected inline error without table, got: %s", body)
	}
}
