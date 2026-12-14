package pages

import (
	"regexp"
	"strings"
	"testing"
	"time"

	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
)

func TestSessionCrashReason(t *testing.T) {
	cases := []struct {
		name     string
		status   string
		exitCode int32
		want     string
	}{
		{"sigkill is out of memory", "crashed", 137, "killed, out of memory"},
		{"sigterm is terminated", "crashed", 143, "terminated"},
		{"other non-zero exit", "crashed", 1, "exited with code 1"},
		{"negative exit", "crashed", -1, "exited with code -1"},
		{"zero exit", "crashed", 0, "crashed without an exit code"},
		{"status is case and space insensitive", "  Crashed ", 137, "killed, out of memory"},
		{"stopped has no reason", "stopped", 137, ""},
		{"completed has no reason", "completed", 0, ""},
		{"running has no reason", "running", 0, ""},
		{"empty status has no reason", "", 1, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := SessionCrashReason(tc.status, tc.exitCode); got != tc.want {
				t.Errorf("SessionCrashReason(%q, %d) = %q, want %q", tc.status, tc.exitCode, got, tc.want)
			}
		})
	}
}

func TestActivityHistoryTable_CrashedRowShowsExitCodeAndReason(t *testing.T) {
	rows := []ActivityHistoryRow{
		{SessionID: 7, TerminalStatus: "crashed", ExitCode: 137, CrashReason: SessionCrashReason("crashed", 137), StartTime: time.Now(), DeploymentID: 55, ConfigName: "Survival", ServerName: "Alpha"},
		{SessionID: 8, TerminalStatus: "stopped", ExitCode: 0, CrashReason: SessionCrashReason("stopped", 0), StartTime: time.Now(), DeploymentID: 55, ConfigName: "Survival", ServerName: "Alpha"},
	}
	body := renderPage(t, ActivityHistoryTable(ActivityPageData{History: rows}))

	if !strings.Contains(body, `data-exit-code="137"`) || !strings.Contains(body, "exit 137") {
		t.Errorf("expected crashed row to render exit code 137, got body: %s", body)
	}
	if !strings.Contains(body, "killed, out of memory") {
		t.Errorf("expected crashed row to render its reason, got body: %s", body)
	}
	if got := strings.Count(body, "data-crash-reason"); got != 1 {
		t.Errorf("expected exactly 1 crash reason (the stopped row has none), got %d", got)
	}
}

func TestActivity_CrashedChipRendered(t *testing.T) {
	data := activityFixtureData()
	data.FilterStatus = ActivityFilterCrashed
	body := renderPage(t, Activity(components.LayoutData{Title: "Activity"}, data))
	want := `class="btn btn-sm join-item btn-active" href="/activity?status=crashed" aria-current="true" data-status-chip="crashed">Crashed<`
	if !strings.Contains(body, want) {
		t.Errorf("expected an active Crashed chip linking to status=crashed, got body: %s", body)
	}
}

func sessionPageFixture(status string, exitCode int32) SessionDetailPageData {
	now := time.Now()
	s := &manmanpb.Session{SessionId: 42, ServerGameConfigId: 55, Status: status, ExitCode: exitCode, StartedAt: now.Add(-time.Hour).Unix()}
	if status != "running" {
		s.EndedAt = now.Unix()
	}
	return SessionDetailPageData{
		Layout:     components.LayoutData{Title: "Session"},
		Session:    s,
		SGC:        &manmanpb.ServerGameConfig{ServerGameConfigId: 55, ServerId: 10, GameConfigId: 900},
		GameConfig: &manmanpb.GameConfig{ConfigId: 900, GameId: 9000, Name: "Survival"},
		Game:       &manmanpb.Game{GameId: 9000, Name: "Minecraft"},
		ServerName: "Alpha",
		Actions:    []*manmanpb.ActionDefinition{{ActionId: 3, Label: "Save World"}},
	}
}

func TestSessionDetail_LiveMode(t *testing.T) {
	data := sessionPageFixture("running", 0)
	body := renderPage(t, SessionDetail(data))

	for _, want := range []string{
		`data-log-mode="live"`,
		`id="log-output"`,
		"/logs/stream",
		"/api/sessions/",
		`id="stdin-form"`,
		`/sessions/42/actions/execute`,
		"Save World",
		components.DeploymentPageURL(55),
	} {
		if !strings.Contains(body, want) {
			t.Errorf("live session page missing %q", want)
		}
	}
	for _, unwanted := range []string{`data-log-mode="historical"`, `id="log-histogram"`, "data-crash-summary"} {
		if strings.Contains(body, unwanted) {
			t.Errorf("live session page unexpectedly contains %q", unwanted)
		}
	}
}

func TestSessionDetail_HistoricalModeWithHistogram(t *testing.T) {
	data := sessionPageFixture("crashed", 143)
	body := renderPage(t, SessionDetail(data))

	for _, want := range []string{
		`data-log-mode="historical"`,
		`id="log-histogram"`,
		`id="load-logs-btn"`,
		"data-crash-summary",
		"exit 143 (terminated)",
		components.DeploymentPageURL(55),
		"Survival on Alpha",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("historical session page missing %q", want)
		}
	}
	for _, unwanted := range []string{`data-log-mode="live"`, `id="log-output"`, `id="stdin-form"`} {
		if strings.Contains(body, unwanted) {
			t.Errorf("historical session page unexpectedly contains %q", unwanted)
		}
	}
}

// The session page styles its log viewer with theme classes only, so it
// follows light, night and oled.
func TestSessionDetail_NoHandWrittenColours(t *testing.T) {
	body := renderPage(t, SessionDetail(sessionPageFixture("running", 0)))
	if strings.Contains(body, "log-viewer-container {") || strings.Contains(body, ".log-stderr") {
		t.Errorf("session page still carries the inline log stylesheet")
	}
	if hex := regexp.MustCompile(`#[0-9a-fA-F]{6}\b`).FindString(body); hex != "" {
		t.Errorf("session page has a hard-coded colour %s", hex)
	}
	if !strings.Contains(body, `class="`+LogViewerContainerClass+`"`) {
		t.Errorf("log viewer should use theme classes")
	}
}
