package pages

import (
	"fmt"
	"strings"
	"testing"
	"time"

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

// backupsRunsFixtureNow anchors the run pane tests' relative times.
var backupsRunsFixtureNow = time.Date(2026, 3, 10, 12, 0, 0, 0, time.Local)

// failedRunDetail is a failed scheduled run of vanilla on host-01 whose
// volume last backed up cleanly an hour earlier.
func failedRunDetail() *BackupRunDetailData {
	now := backupsRunsFixtureNow
	return &BackupRunDetailData{
		Backup: &manmanpb.Backup{BackupId: 905, ServerGameConfigId: 101, VolumeId: 11, BackupConfigId: 7, Status: "failed", TriggerSource: "scheduled",
			CreatedAt: now.Add(-14 * time.Minute).Unix(), ErrorMessage: "tar: /config/worlds_local: file changed as we read it"},
		GameName: "Valheim", ConfigName: "vanilla", ServerName: "host-01", VolumeName: "world",
		HasBackupConfig:      true,
		Schedule:             &manmanpb.BackupConfig{BackupConfigId: 7, CadenceMinutes: 60, BackupPath: "/config/worlds_local"},
		ScheduleGameID:       1,
		ScheduleGameConfigID: 11,
		Actions: []*manmanpb.BackupConfigActionItem{
			{ActionId: 1, Name: "Save world", CommandTemplate: "save"},
			{ActionId: 2, Name: "Broadcast", CommandTemplate: "say Backing up"},
		},
		LastGood: &manmanpb.Backup{BackupId: 904, Status: "completed", S3Url: "s3://b/904.tar.gz", SizeBytes: 212 << 20, CreatedAt: now.Add(-74 * time.Minute).Unix()},
		CloseURL: "/backups?status=failed",
		Now:      now,
	}
}

// backupRunRowHTML is the <tr> of the run with the given id.
func backupRunRowHTML(t *testing.T, body string, id int64) string {
	t.Helper()
	marker := fmt.Sprintf(`data-backup-run="%d"`, id)
	i := strings.Index(body, marker)
	if i == -1 {
		t.Fatalf("no row for run %d in: %s", id, body)
	}
	start := strings.LastIndex(body[:i], "<tr")
	end := strings.Index(body[i:], "</tr>")
	return body[start : i+end]
}

func TestBackupsWorkspacePage_RunsGridRowsAndNoDelete(t *testing.T) {
	data := backupsWorkspaceFixture()
	data.Runs.Items = append(data.Runs.Items, &manmanpb.BackupListItem{
		Backup:         &manmanpb.Backup{BackupId: 3, VolumeId: 11, Status: "running", TriggerSource: "manual"},
		GameConfigName: "modded-plus", ServerName: "host-03", VolumeName: "world",
	})
	data.Runs.GameNames = map[int64]string{11: "Valheim"}
	data.Runs.Filter = BackupRunsFilterValues{Status: "running"}
	body := renderPage(t, BackupsWorkspacePage(data))

	if !strings.Contains(body, `<table class="table table-sm table-pin-rows" data-backup-runs-grid>`) {
		t.Errorf("expected the runs grid to pin its header row, got: %s", body)
	}
	for _, want := range []string{"<th>Trigger</th>", "<th>When</th>", `<span class="badge badge-sm badge-ghost">Manual</span>`, `<span class="badge badge-sm badge-ghost">Scheduled</span>`} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in the runs grid, got: %s", want, body)
		}
	}
	running := backupRunRowHTML(t, body, 3)
	if !strings.Contains(running, `<span class="badge badge-sm badge-soft badge-warning">Running</span>`) {
		t.Errorf("expected a running run in warning colour, got row: %s", running)
	}
	if !strings.Contains(running, `<span class="text-base-content/70">Valheim /</span> modded-plus on host-03`) {
		t.Errorf("expected the row to read \"Valheim / modded-plus on host-03\", got row: %s", running)
	}
	if !strings.Contains(running, `href="/backups?run=3&amp;status=running"`) {
		t.Errorf("expected the row link to open the run and keep the filter, got row: %s", running)
	}
	if !strings.Contains(running, ">None yet<") {
		t.Errorf("expected a running run's size to read None yet, got row: %s", running)
	}
	if !strings.Contains(backupRunRowHTML(t, body, 2), `<span class="badge badge-sm badge-soft badge-error">Failed</span>`) {
		t.Errorf("expected a failed run in error colour")
	}
	for _, unwanted := range []string{"/delete", ">Delete<", "hx-confirm"} {
		if strings.Contains(body, unwanted) {
			t.Errorf("expected no row delete (%q), got: %s", unwanted, body)
		}
	}
	if strings.Contains(body, "data-backup-run-detail-pane") || strings.Contains(body, "aria-current=\"true\" data-backup-run") {
		t.Errorf("expected no pane and no highlighted row when no run is selected")
	}
	if strings.Contains(body, "data-backup-schedules") {
		t.Errorf("expected the runs tab not to render the schedules panel")
	}
}

func TestBackupsWorkspacePage_SelectedRowIsHighlighted(t *testing.T) {
	data := backupsWorkspaceFixture()
	data.Runs.SelectedID = 2
	data.Selected = failedRunDetail()
	body := renderPage(t, BackupsWorkspacePage(data))

	if row := backupRunRowHTML(t, body, 2); !strings.Contains(row, `class="hover bg-primary/10"`) || !strings.Contains(row, `aria-current="true"`) {
		t.Errorf("expected the open run's row highlighted, got row: %s", row)
	}
	if row := backupRunRowHTML(t, body, 1); strings.Contains(row, "bg-primary/10") || strings.Contains(row, "aria-current") {
		t.Errorf("expected other rows not highlighted, got row: %s", row)
	}
}

func TestBackupsWorkspacePage_FilterBarDeploymentSelectAndJoinedChips(t *testing.T) {
	data := backupsWorkspaceFixture()
	data.Runs.Filter = BackupRunsFilterValues{ServerGameConfigID: "101", Status: "failed"}
	data.FilterOptions = BackupRunsFilterOptions{ServerGameConfigs: []components.SelectOption{
		{Value: "301", Label: "default on host-02"},
		{Value: "101", Label: "vanilla on host-01"},
	}}
	body := renderPage(t, BackupsWorkspacePage(data))

	for _, want := range []string{
		`<select id="backup-runs-filter-sgc" name="server_game_config_id" class="select select-sm w-48" onchange="this.form.submit()">`,
		`<option value="">All deployments</option>`,
		`<option value="101" selected>vanilla on host-01</option>`,
		`<input type="hidden" name="status" value="failed">`,
		`<div class="join" role="group" aria-label="Filter runs by status">`,
		`href="/backups?server_game_config_id=101" data-status-chip="">All</a>`,
		`href="/backups?server_game_config_id=101&amp;status=failed" aria-current="true" data-status-chip="failed">Failed</a>`,
		`href="/backups?server_game_config_id=101&amp;status=running" data-status-chip="running">Running</a>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in the filter bar, got: %s", want, body)
		}
	}
	for _, unwanted := range []string{"backup-runs-filter-volume", "backup-runs-filter-config", "backup-runs-filter-status"} {
		if strings.Contains(body, unwanted) {
			t.Errorf("expected only the deployment select, found %q", unwanted)
		}
	}
}

func TestBackupsWorkspacePage_FailedTodayBadge(t *testing.T) {
	data := backupsWorkspaceFixture()
	data.FailedToday = 2
	body := renderPage(t, BackupsWorkspacePage(data))
	if !strings.Contains(body, `<a href="/backups?status=failed" class="badge badge-soft badge-error" data-failed-today>2 failed today</a>`) {
		t.Errorf("expected a failed-today badge linking to failed runs, got: %s", body)
	}

	data.FailedToday = 0
	if body := renderPage(t, BackupsWorkspacePage(data)); strings.Contains(body, "data-failed-today") {
		t.Errorf("expected no failed-today badge when nothing failed today")
	}
}

func TestBackupsWorkspacePage_BackUpNowMenuPostsWithPendingIndicator(t *testing.T) {
	data := backupsWorkspaceFixture()
	data.BackupNow = []BackupNowOption{
		{ServerGameConfigID: 101, BackupConfigID: 7, Label: "vanilla on host-01"},
		{ServerGameConfigID: 301, BackupConfigID: 9, Label: "default on host-02"},
	}
	body := renderPage(t, BackupsWorkspacePage(data))

	for _, want := range []string{
		`<summary class="btn btn-primary">Back up now</summary>`,
		`<li class="menu-title">Pick a deployment</li>`,
		`hx-post="/backups/trigger" hx-target="#backup-runs-panel" hx-swap="innerHTML" hx-indicator="#backup-runs-pending"`,
		`<input type="hidden" name="server_game_config_id" value="101"> <input type="hidden" name="backup_config_id" value="7"> <input type="hidden" name="from" value="runs"> <button type="submit" class="w-full text-left">vanilla on host-01</button>`,
		`<input type="hidden" name="server_game_config_id" value="301"> <input type="hidden" name="backup_config_id" value="9">`,
		`id="backup-runs-pending" class="htmx-indicator`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in the Back up now menu, got: %s", want, body)
		}
	}

	data.BackupNow = nil
	body = renderPage(t, BackupsWorkspacePage(data))
	if !strings.Contains(body, `<button type="button" class="btn btn-primary" disabled title="No deployment has a backup schedule" data-backup-trigger>Back up now</button>`) {
		t.Errorf("expected Back up now disabled with a reason when nothing is scheduled, got: %s", body)
	}
}

func TestBackupRunDetailPane_FailedRunTitleContextErrorRetryAndClose(t *testing.T) {
	body := renderPage(t, BackupRunDetailPane(*failedRunDetail()))

	for _, want := range []string{
		`data-backup-run-context>Valheim / vanilla on host-01 / world</div>`,
		">Backup, 14m ago</h2>",
		`<span class="badge badge-sm badge-soft badge-error">Failed</span>`,
		`<a href="/backups?status=failed" class="btn btn-sm btn-ghost btn-square ml-auto" aria-label="Close" data-backup-run-close>`,
		`<div role="alert" class="alert alert-soft alert-error text-sm font-mono whitespace-pre-wrap break-words" data-backup-run-error>tar: /config/worlds_local: file changed as we read it</div>`,
		`hx-post="/backups/trigger" hx-target="#backup-runs-panel" hx-swap="innerHTML" hx-indicator="#backup-run-retry-pending" data-backup-retry>`,
		`<input type="hidden" name="server_game_config_id" value="101"> <input type="hidden" name="backup_config_id" value="7"> <input type="hidden" name="from" value="runs"> <button type="submit" class="btn btn-sm btn-soft btn-success">Retry now</button>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in the failed run pane, got: %s", want, body)
		}
	}
}

func TestBackupRunDetailPane_ScheduleSnapshotCommandsAndLastGood(t *testing.T) {
	body := renderPage(t, BackupRunDetailPane(*failedRunDetail()))

	for _, want := range []string{
		`<a href="` + components.ConfigVolumesEditorURL(1, 11) + `" class="btn btn-sm btn-ghost" data-backup-edit-schedule>Edit schedule in config</a>`,
		`<a href="/deployments/101" class="link">vanilla on host-01</a>`,
		"<dd>Scheduled, every 1h</dd>",
		`<dd class="font-mono break-all">/config/worlds_local</dd>`,
		`<dd class="text-base-content/70" data-backup-snapshot>Not uploaded -- this run failed before completing.</dd>`,
		`1. Save world <span class="font-mono text-base-content/70">save</span>`,
		`2. Broadcast <span class="font-mono text-base-content/70">say Backing up</span>`,
		"Last good backup: 1h 14m ago, 212 MB",
		`<a href="/backups/runs/904/download" class="btn btn-sm btn-ghost" data-backup-download>Download</a>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in the run pane, got: %s", want, body)
		}
	}
	// The failed run itself has nothing to download; only the last good one does.
	if strings.Contains(body, "/backups/runs/905/download") {
		t.Errorf("expected no download of the failed run, got: %s", body)
	}
}

func TestBackupRunDetailPane_NoRestoreCopyOrWipe(t *testing.T) {
	for name, data := range map[string]BackupRunDetailData{
		"failed":    *failedRunDetail(),
		"completed": {Backup: &manmanpb.Backup{BackupId: 1, Status: "completed", S3Url: "s3://b/1.tar.gz", SizeBytes: 1 << 20}},
	} {
		body := strings.ToLower(renderPage(t, BackupRunDetailPane(data)))
		for _, unwanted := range []string{"restore", "copy", "wipe", `data-unsupported`} {
			if strings.Contains(body, unwanted) {
				t.Errorf("%s pane: expected no %q control, got: %s", name, unwanted, body)
			}
		}
	}
}

func TestBackupRunDetailPane_ManualRunWithoutScheduleHasNoRetryOrEditSchedule(t *testing.T) {
	data := BackupRunDetailData{Backup: &manmanpb.Backup{BackupId: 3, ServerGameConfigId: 101, Status: "failed", TriggerSource: "manual"}}
	body := renderPage(t, BackupRunDetailPane(data))
	for _, unwanted := range []string{"data-backup-retry", "data-backup-edit-schedule"} {
		if strings.Contains(body, unwanted) {
			t.Errorf("expected no %s for a run with no schedule, got: %s", unwanted, body)
		}
	}
	for _, want := range []string{"<dd>Manual, no schedule</dd>", "None -- manual backup with no schedule.", "The run failed without an error message.", "Last good backup: none"} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q, got: %s", want, body)
		}
	}
}

func TestBackupsWorkspacePage_CompletedRunDownloadsItsSnapshot(t *testing.T) {
	data := backupsWorkspaceFixture()
	data.Selected = &BackupRunDetailData{Backup: &manmanpb.Backup{
		BackupId: 1, Status: "completed", S3Url: "s3://b/run-1.tar.gz", SizeBytes: 1024,
	}}
	body := renderPage(t, BackupsWorkspacePage(data))

	for _, want := range []string{"data-backup-run-detail-pane", `data-backup-snapshot>s3://b/run-1.tar.gz</dd>`, "<dt class=\"text-base-content/70\">Size</dt>"} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in detail pane, got: %s", want, body)
		}
	}
	if !strings.Contains(body, `<a href="/backups/runs/1/download" class="btn btn-sm btn-ghost" data-backup-download>Download</a>`) {
		t.Errorf("expected an enabled Download link for a completed run, got: %s", body)
	}
	if strings.Contains(body, "data-backup-last-good") || strings.Contains(body, "data-backup-retry") {
		t.Errorf("expected a completed run to show neither last good backup nor Retry, got: %s", body)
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

func TestBackupRunWhen_RecentRelativeOlderByDay(t *testing.T) {
	now := backupsRunsFixtureNow
	cases := []struct {
		ago  time.Duration
		want string
	}{
		{14 * time.Minute, "14m ago"},
		{74 * time.Minute, "1h 14m ago"},
		{3 * time.Hour, "Today 09:00"},
		{14 * time.Hour, "Yesterday 22:00"},
	}
	for _, tc := range cases {
		if got := backupRunWhen(now.Add(-tc.ago).Unix(), now); got != tc.want {
			t.Errorf("backupRunWhen(%v ago) = %q, want %q", tc.ago, got, tc.want)
		}
	}
	if got := backupRunWhen(0, now); got != "Never" {
		t.Errorf("backupRunWhen(0) = %q, want Never", got)
	}
}

func TestBackupsWorkspacePage_SchedulesTabLinksViaVolumesEditorHelper(t *testing.T) {
	data := backupsWorkspaceFixture()
	data.Tab = BackupsTabSchedules
	data.Schedules = BackupSchedulesData{Rows: []BackupScheduleRow{
		{Item: &manmanpb.BackupConfigListItem{Config: &manmanpb.BackupConfig{BackupConfigId: 1, VolumeId: 70, CadenceMinutes: 120, Enabled: true}, VolumeName: "World", GameId: 7, GameConfigId: 42, GameName: "Valheim", GameConfigName: "Survival"}},
		{Item: &manmanpb.BackupConfigListItem{Config: &manmanpb.BackupConfig{BackupConfigId: 2, VolumeId: 80, CadenceMinutes: 30}, VolumeName: "Saves", GameId: 8, GameConfigId: 43, GameName: "Rust", GameConfigName: "Vanilla"}},
	}}
	body := renderPage(t, BackupsWorkspacePage(data))

	for _, want := range []string{
		`href="` + ConfigVolumeEditorURL(7, 42, 70) + `"`,
		`href="` + ConfigVolumeEditorURL(8, 43, 80) + `"`,
		">2h<", ">Off<", "Valheim /", ">Survival<", "data-backup-trigger",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in schedules tab, got: %s", want, body)
		}
	}
	if n := strings.Count(body, "data-backup-schedule-row="); n != 2 {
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

func TestBackupScheduleCadence(t *testing.T) {
	cases := []struct {
		cfg  *manmanpb.BackupConfig
		want string
	}{
		{&manmanpb.BackupConfig{CadenceMinutes: 30, Enabled: true}, "30m"},
		{&manmanpb.BackupConfig{CadenceMinutes: 60, Enabled: true}, "60m"},
		{&manmanpb.BackupConfig{CadenceMinutes: 90, Enabled: true}, "90m"},
		{&manmanpb.BackupConfig{CadenceMinutes: 120, Enabled: true}, "2h"},
		{&manmanpb.BackupConfig{CadenceMinutes: 360, Enabled: true}, "6h"},
		{&manmanpb.BackupConfig{CadenceMinutes: 360}, "Off"},
		{nil, "Off"},
	}
	for _, tc := range cases {
		if got := BackupScheduleCadence(tc.cfg); got != tc.want {
			t.Errorf("BackupScheduleCadence(%+v) = %q, want %q", tc.cfg, got, tc.want)
		}
	}
}

// A run still in flight shows only its badge; a finished one adds its age.
func TestBackupSchedulesTab_LastRunBadge(t *testing.T) {
	now := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	item := &manmanpb.BackupConfigListItem{Config: &manmanpb.BackupConfig{BackupConfigId: 1, VolumeId: 2, Enabled: true, CadenceMinutes: 60}, GameName: "Valheim", GameConfigName: "vanilla", GameId: 3, GameConfigId: 4}
	data := BackupSchedulesData{Now: now, Rows: []BackupScheduleRow{
		{Item: item, LastRun: &manmanpb.Backup{BackupId: 7, Status: "running", CreatedAt: now.Add(-time.Minute).Unix()}},
	}}
	body := renderPage(t, BackupSchedulesTab(data))
	if !strings.Contains(body, `<span class="badge badge-sm badge-soft badge-warning">Running</span>`) || strings.Contains(body, "1m ago") {
		t.Errorf("expected a bare Running badge, got: %s", body)
	}
	data.Rows[0].LastRun = &manmanpb.Backup{BackupId: 7, Status: "completed", CreatedAt: now.Add(-3 * time.Hour).Unix()}
	body = renderPage(t, BackupSchedulesTab(data))
	if !strings.Contains(body, `href="/backups?run=7"`) || !strings.Contains(body, ">Completed</span>") || !strings.Contains(body, ">3h ago</span>") {
		t.Errorf("expected a Completed badge with its age linking to the run, got: %s", body)
	}
}
