package pages

import (
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/whale-net/everything/libs/go/htmxauth"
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

// sessionPageNow anchors session page fixtures: Dec 14 2026 17:14 local.
var sessionPageNow = time.Date(2026, 12, 14, 17, 14, 0, 0, time.Local)

// sessionPageFixture is session 42 of "Survival on Alpha" (deployment 55,
// host 10), started Dec 3 08:12 and, unless running, ended 3h 43m later.
func sessionPageFixture(status string, exitCode int32) SessionDetailPageData {
	started := time.Date(2026, 12, 3, 8, 12, 0, 0, time.Local)
	s := &manmanpb.Session{SessionId: 42, ServerGameConfigId: 55, Status: status, ExitCode: exitCode, StartedAt: started.Unix()}
	if status != "running" {
		s.EndedAt = started.Add(3*time.Hour + 43*time.Minute).Unix()
	}
	logs := SessionLogsView{SessionID: 42, Level: SessionLogAll, SessionStart: s.StartedAt}
	logs.Start, logs.End = SessionLogWindow(s, sessionPageNow)
	logs.Lines = []SessionLogLine{
		ParseSessionLogLine("[2026-12-03T11:51:40Z] [stdout] [Warn] Memory usage 7.6 GB of 8 GB"),
		ParseSessionLogLine("[2026-12-03T11:54:58Z] [stderr] [Error] Out of memory in ZoneSystem"),
		ParseSessionLogLine("[2026-12-03T11:55:01Z] [stdout] Container killed"),
	}
	return SessionDetailPageData{
		Layout:     components.LayoutData{Title: "Session"},
		Session:    s,
		SGC:        &manmanpb.ServerGameConfig{ServerGameConfigId: 55, ServerId: 10, GameConfigId: 900},
		GameConfig: &manmanpb.GameConfig{ConfigId: 900, GameId: 9000, Name: "Survival"},
		Game:       &manmanpb.Game{GameId: 9000, Name: "Minecraft"},
		ServerName: "Alpha",
		Rail:       &components.DeploymentRailData{Status: status, ServerName: "Alpha", ConfigName: "Survival"},
		Logs:       logs,
		Now:        sessionPageNow,
	}
}

func adminUser() *htmxauth.UserInfo {
	return &htmxauth.UserInfo{Name: "Ada", Roles: []string{"server-manager"}}
}
func viewerUser() *htmxauth.UserInfo {
	return &htmxauth.UserInfo{Name: "Vic", Roles: []string{"viewer"}}
}

func TestSessionTitle(t *testing.T) {
	started := time.Date(2026, 12, 3, 8, 12, 0, 0, time.Local)
	cases := []struct {
		name string
		s    *manmanpb.Session
		want string
	}{
		{"start day and time", &manmanpb.Session{SessionId: 42, StartedAt: started.Unix()}, "Session, Dec 3 08:12"},
		{"today", &manmanpb.Session{SessionId: 42, StartedAt: sessionPageNow.Add(-3 * time.Hour).Unix()}, "Session, Today 14:14"},
		{"not started", &manmanpb.Session{SessionId: 42}, "Session, not started yet"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := SessionTitle(tc.s, sessionPageNow); got != tc.want {
				t.Errorf("SessionTitle = %q, want %q", got, tc.want)
			}
		})
	}
}

// The title and level path name the session by its start time, never its id.
func TestSessionDetail_TitleAndPathHaveNoRawID(t *testing.T) {
	body := renderPage(t, SessionDetail(sessionPageFixture("crashed", 137)))
	if !strings.Contains(body, `<h1 class="text-2xl font-semibold">Session, Dec 3 08:12</h1>`) {
		t.Errorf("missing readable title, got: %s", body)
	}
	if strings.Contains(body, "Session 42") {
		t.Errorf("page still shows the raw session id")
	}
	path := body[strings.Index(body, `aria-label="Level path"`):strings.Index(body, "</nav>")]
	for _, want := range []string{"Minecraft", "Survival", "Alpha", `href="` + DeploymentTabURL(55, DeploymentTabSessions) + `"`, "Dec 3 08:12"} {
		if !strings.Contains(path, want) {
			t.Errorf("level path missing %q: %s", want, path)
		}
	}
}

func TestSessionDetail_RendersDeploymentRail(t *testing.T) {
	data := sessionPageFixture("stopped", 0)
	if body := renderPage(t, SessionDetail(data)); !strings.Contains(body, "data-deployment-rail") {
		t.Errorf("session page should render the shared deployment rail")
	}
	data.Rail = nil
	if body := renderPage(t, SessionDetail(data)); strings.Contains(body, "data-deployment-rail") {
		t.Errorf("no rail expected when the deployment did not load")
	}
}

func TestSessionHeaderSummary(t *testing.T) {
	started := sessionPageNow.Add(-(3*time.Hour + 12*time.Minute)).Unix()
	cases := []struct {
		name string
		s    *manmanpb.Session
		want string
	}{
		{"crash with exit code", &manmanpb.Session{Status: "crashed", ExitCode: 137, StartedAt: 1000, EndedAt: 1000 + 3*3600 + 43*60}, "exit 137 after 3h 43m"},
		{"crash without exit code", &manmanpb.Session{Status: "crashed", StartedAt: 1000, EndedAt: 1060}, "crashed after 1m"},
		{"stopped", &manmanpb.Session{Status: "stopped", StartedAt: 1000, EndedAt: 1000 + 5*3600 + 2*60}, "ran for 5h 2m"},
		{"running", &manmanpb.Session{Status: "running", StartedAt: started}, "up for 3h 12m"},
		{"pending", &manmanpb.Session{Status: "pending"}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := sessionHeaderSummary(tc.s, sessionPageNow); got != tc.want {
				t.Errorf("sessionHeaderSummary = %q, want %q", got, tc.want)
			}
		})
	}
}

// Times render through the MP1 helpers: day-time with the absolute time on
// hover, never raw unix seconds.
func TestSessionDetail_TimesUseHelpers(t *testing.T) {
	data := sessionPageFixture("crashed", 137)
	body := renderPage(t, SessionDetail(data))
	ended := components.UnixTime(data.Session.EndedAt)
	if !strings.Contains(body, `title="`+components.AbsoluteTime(ended)+`">Dec 3 11:55</time>`) {
		t.Errorf("ended time should be a DayTime with absolute hover, got: %s", body)
	}
	if strings.Contains(body, fmt.Sprint(data.Session.StartedAt)) && !strings.Contains(body, "start="+fmt.Sprint(data.Session.StartedAt)) {
		t.Errorf("raw unix seconds leaked into the page")
	}
	if !strings.Contains(body, "exit 137 after 3h 43m") {
		t.Errorf("header summary should use HumanDuration")
	}
}

func crashNotice(t *testing.T, body string) string {
	t.Helper()
	i := strings.Index(body, "data-crash-notice")
	if i < 0 {
		return ""
	}
	return body[i : i+strings.Index(body[i:], "</div>")]
}

// A crash gets one generic next step linking the deployment, and the host
// only for roles that can open Servers.
func TestSessionDetail_CrashNotice(t *testing.T) {
	admin := sessionPageFixture("crashed", 137)
	admin.Layout.User = adminUser()
	notice := crashNotice(t, renderPage(t, SessionDetail(admin)))
	if notice == "" {
		t.Fatal("crashed session should show the crash notice")
	}
	if !strings.Contains(notice, `href="`+components.DeploymentPageURL(55)+`" class="link" data-crash-deployment`) {
		t.Errorf("notice should link the deployment: %s", notice)
	}
	if !strings.Contains(notice, `href="`+components.ServersURL(10)+`" class="link" data-crash-host>Alpha</a>`) {
		t.Errorf("admin notice should link the host: %s", notice)
	}
	for _, causeWord := range []string{"memory", "killed", "137"} {
		if strings.Contains(strings.ToLower(notice), causeWord) {
			t.Errorf("notice must stay generic, found %q: %s", causeWord, notice)
		}
	}

	viewer := sessionPageFixture("crashed", 137)
	viewer.Layout.User = viewerUser()
	notice = crashNotice(t, renderPage(t, SessionDetail(viewer)))
	if strings.Contains(notice, "data-crash-host") || strings.Contains(notice, components.ServersURL(10)) {
		t.Errorf("viewer notice must not link the host: %s", notice)
	}
	if !strings.Contains(notice, "data-crash-deployment") {
		t.Errorf("viewer notice should still link the deployment: %s", notice)
	}

	for _, status := range []string{"stopped", "running", "completed"} {
		if crashNotice(t, renderPage(t, SessionDetail(sessionPageFixture(status, 0)))) != "" {
			t.Errorf("%s session should not show a crash notice", status)
		}
	}
}

// The page observes only: no Stop, game actions, console input or addon ids.
func TestSessionDetail_NoActionControlsOrAddonIDs(t *testing.T) {
	for _, status := range []string{"running", "crashed"} {
		data := sessionPageFixture(status, 0)
		data.Layout.User = adminUser()
		body := renderPage(t, SessionDetail(data))
		for _, unwanted := range []string{"/stop", "/actions/execute", "/stdin", "stdin-form", "Addon ID", "/workshop/addon", `method="POST"`, "hx-post"} {
			if strings.Contains(body, unwanted) {
				t.Errorf("%s session page should not contain %q", status, unwanted)
			}
		}
	}
}

func TestSessionDetail_LogControls(t *testing.T) {
	data := sessionPageFixture("crashed", 137)
	data.Logs.Level = SessionLogWarnings
	data.Logs.Query = "memory"
	data.Logs.Lines = FilterSessionLogLines(data.Logs.Lines, data.Logs.Level, data.Logs.Query)
	body := strings.ReplaceAll(renderPage(t, SessionDetail(data)), "&amp;", "&")
	start, end := data.Logs.Start, data.Logs.End

	for _, want := range []string{
		// Level chips keep the search and range; the active one is marked.
		`href="` + SessionLogsURL(42, SessionLogAll, "memory", start, end) + `" data-log-level="all">All</a>`,
		`href="` + SessionLogsURL(42, SessionLogErrors, "memory", start, end) + `" data-log-level="errors">Errors</a>`,
		`class="btn btn-sm join-item btn-active" href="` + SessionLogsURL(42, SessionLogWarnings, "memory", start, end) + `" aria-current="true"`,
		// Search keeps the level and range.
		`<input type="search" name="q" value="memory"`,
		`<input type="hidden" name="level" value="warnings">`,
		fmt.Sprintf(`<input type="hidden" name="start" value="%d">`, start),
		// Download and earlier.
		`href="/sessions/42/logs/download" class="btn btn-sm btn-ghost ml-auto" download data-log-download`,
		`href="` + SessionLogsURL(42, SessionLogWarnings, "memory", start-1800, end) + `" class="btn btn-sm btn-ghost" data-log-earlier`,
		// The warning line, toned.
		`<div class="text-warning" data-log-line>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("log controls missing %s", want)
		}
	}
	if strings.Contains(body, "Container killed") {
		t.Errorf("filtered-out line rendered")
	}
	if !strings.Contains(body, `<div class="text-error" data-log-line>`) {
		t.Errorf("warnings filter should keep error lines")
	}

	data.Logs.Lines = nil
	if body := renderPage(t, SessionDetail(data)); !strings.Contains(body, "No lines match these filters in this range.") {
		t.Errorf("empty filtered range should say so")
	}

	// The range already starts at the session start: nothing earlier.
	data.Logs.Start = data.Logs.SessionStart
	if body := renderPage(t, SessionDetail(data)); strings.Contains(body, "data-log-earlier") {
		t.Errorf("Load earlier shown with nothing earlier")
	}
}

func TestSessionDetail_LiveTailOnlyWhileRunning(t *testing.T) {
	body := renderPage(t, SessionDetail(sessionPageFixture("running", 0)))
	for _, want := range []string{`data-log-mode="live"`, `data-stream-url="/sessions/42/logs/stream"`} {
		if !strings.Contains(body, want) {
			t.Errorf("running session page missing %q", want)
		}
	}
	body = renderPage(t, SessionDetail(sessionPageFixture("crashed", 137)))
	if strings.Contains(body, "data-stream-url") || strings.Contains(body, `data-log-mode="live"`) {
		t.Errorf("ended session should not tail live logs")
	}
}

func TestParseSessionLogLine(t *testing.T) {
	ts := time.Date(2026, 12, 3, 11, 54, 58, 0, time.UTC)
	got := ParseSessionLogLine("[" + ts.Format(time.RFC3339) + "] [stderr] [Error] Out of memory")
	want := SessionLogLine{Time: ts.Local().Format("15:04:05"), Source: "stderr", Message: "[Error] Out of memory", Level: LogLevelError}
	if got != want {
		t.Errorf("ParseSessionLogLine = %+v, want %+v", got, want)
	}
	if got := ParseSessionLogLine("plain line with WARNING inside"); got.Message != "plain line with WARNING inside" || got.Time != "" || got.Level != LogLevelWarning {
		t.Errorf("unstructured line = %+v", got)
	}
	if got := ParseSessionLogLine("[not-a-time] [stdout] hi"); got.Message != "[not-a-time] [stdout] hi" {
		t.Errorf("bad timestamp should keep the raw line, got %+v", got)
	}
	if got := ParseSessionLogLine("Warnings: none; errors: none").Level; got != LogLevelInfo {
		t.Errorf("plural words are not levels, got %q", got)
	}
}

func TestFilterSessionLogLines(t *testing.T) {
	lines := []SessionLogLine{
		{Time: "10:00:00", Message: "World saved", Level: LogLevelInfo},
		{Time: "10:01:00", Message: "[Warn] Memory high", Level: LogLevelWarning},
		{Time: "10:02:00", Message: "[Error] Out of memory", Level: LogLevelError},
	}
	msgs := func(ls []SessionLogLine) []string {
		var out []string
		for _, l := range ls {
			out = append(out, l.Message)
		}
		return out
	}
	cases := []struct {
		level, query string
		want         []string
	}{
		{"", "", []string{"World saved", "[Warn] Memory high", "[Error] Out of memory"}},
		{"bogus", "", []string{"World saved", "[Warn] Memory high", "[Error] Out of memory"}},
		{SessionLogWarnings, "", []string{"[Warn] Memory high", "[Error] Out of memory"}},
		{SessionLogErrors, "", []string{"[Error] Out of memory"}},
		{SessionLogAll, "MEMORY", []string{"[Warn] Memory high", "[Error] Out of memory"}},
		{SessionLogAll, "10:00", []string{"World saved"}},
		{SessionLogErrors, "saved", nil},
	}
	for _, tc := range cases {
		if got := msgs(FilterSessionLogLines(lines, tc.level, tc.query)); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("FilterSessionLogLines(%q, %q) = %v, want %v", tc.level, tc.query, got, tc.want)
		}
	}
}

func TestSessionLogWindow(t *testing.T) {
	ended := &manmanpb.Session{StartedAt: 1000, EndedAt: 1000 + 7200}
	if s, e := SessionLogWindow(ended, sessionPageNow); s != 1000+7200-1800 || e != 1000+7200 {
		t.Errorf("ended window = %d..%d", s, e)
	}
	short := &manmanpb.Session{StartedAt: 1000, EndedAt: 1600}
	if s, e := SessionLogWindow(short, sessionPageNow); s != 1000 || e != 1600 {
		t.Errorf("short window should clamp to the start, got %d..%d", s, e)
	}
	live := &manmanpb.Session{StartedAt: 1000}
	if _, e := SessionLogWindow(live, sessionPageNow); e != sessionPageNow.Unix() {
		t.Errorf("live window should end now, got %d", e)
	}
}

func TestBuildSessionLogHistogram(t *testing.T) {
	data := sessionPageFixture("crashed", 137)
	v := data.Logs
	v.Level = SessionLogErrors
	start := data.Session.StartedAt
	var buckets []*manmanpb.HistogramBucket
	for i := 0; i < 45; i++ {
		buckets = append(buckets, &manmanpb.HistogramBucket{Timestamp: start + int64(i)*300, StdoutLines: 10})
	}
	buckets[1].StderrLines = 2   // merged with bucket 0: 22 lines, 2 stderr
	buckets[44].StderrLines = 90 // alone in the last bar: stderr-heavy

	h := BuildSessionLogHistogram(v, data.Session, buckets, "5m", sessionPageNow)
	if len(h.Bars) != 23 {
		t.Fatalf("45 buckets should merge into 23 bars, got %d", len(h.Bars))
	}
	first, last := h.Bars[0], h.Bars[len(h.Bars)-1]
	if first.Lines != 22 || first.Tone != "warning" {
		t.Errorf("first bar = %+v, want 22 lines, warning", first)
	}
	if last.Lines != 100 || last.Tone != "error" || last.Height != 10 {
		t.Errorf("last bar = %+v, want 100 lines, error, full height", last)
	}
	if h.Bars[2].Tone != "" || h.Bars[2].Height != 2 {
		t.Errorf("quiet bar = %+v, want neutral, height 2", h.Bars[2])
	}
	if want := SessionLogsURL(42, SessionLogErrors, "", start, start+600); first.LoadURL != want {
		t.Errorf("first bar link = %q, want %q", first.LoadURL, want)
	}
	if h.StartLabel != "08:12" || h.EndLabel != "11:55 exit" {
		t.Errorf("labels = %q .. %q", h.StartLabel, h.EndLabel)
	}
	if got := BuildSessionLogHistogram(v, data.Session, nil, "5m", sessionPageNow); len(got.Bars) != 0 {
		t.Errorf("no buckets should give no bars")
	}

	data.Logs.Histogram = h
	body := renderPage(t, SessionDetail(data))
	if got := strings.Count(body, "data-log-bar"); got != 23 {
		t.Errorf("rendered %d bars, want 23", got)
	}
	if !strings.Contains(body, `class="block w-full rounded-t h-16 bg-error"`) {
		t.Errorf("stderr-heavy bar should render full-height error")
	}
}

func TestGranularitySeconds(t *testing.T) {
	for g, want := range map[string]int64{"1m": 60, "5m": 300, "1h": 3600, "1d": 86400, "90s": 90, "": 60, "junk": 60} {
		if got := granularitySeconds(g); got != want {
			t.Errorf("granularitySeconds(%q) = %d, want %d", g, got, want)
		}
	}
}

// The session page styles its logs with theme classes only, so it follows
// light, night and oled.
func TestSessionDetail_NoHandWrittenColours(t *testing.T) {
	data := sessionPageFixture("running", 0)
	data.Logs.Histogram = BuildSessionLogHistogram(data.Logs, data.Session, []*manmanpb.HistogramBucket{{Timestamp: data.Session.StartedAt, StdoutLines: 3, StderrLines: 1}}, "1m", sessionPageNow)
	body := renderPage(t, SessionDetail(data))
	if strings.Contains(body, "<style") || strings.Contains(body, "<canvas") {
		t.Errorf("session page carries an inline stylesheet or canvas")
	}
	if hex := regexp.MustCompile(`#[0-9a-fA-F]{6}\b`).FindString(body); hex != "" {
		t.Errorf("session page has a hard-coded colour %s", hex)
	}
}
