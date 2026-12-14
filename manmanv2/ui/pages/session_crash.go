package pages

import (
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
)

// ActivityFilterCrashed is the Activity filter chip value that narrows the
// history to crashed sessions.
const ActivityFilterCrashed = "crashed"

// Well-known container exit codes: 128 + signal number.
const (
	exitCodeSIGKILL int32 = 137
	exitCodeSIGTERM int32 = 143
)

// SessionCrashReason derives a human-readable reason for a session's exit
// from its status and exit code; there is no stored crash-reason column.
// Only crashed sessions get a reason; any other status returns "".
func SessionCrashReason(status string, exitCode int32) string {
	if !strings.EqualFold(strings.TrimSpace(status), ActivityFilterCrashed) {
		return ""
	}
	switch {
	case exitCode == exitCodeSIGKILL:
		return "killed, out of memory"
	case exitCode == exitCodeSIGTERM:
		return "terminated"
	case exitCode != 0:
		return fmt.Sprintf("exited with code %d", exitCode)
	default:
		return "crashed without an exit code"
	}
}

// LiveLogs reports whether the Session page tails live logs (running) on
// top of the loaded range.
func (d SessionDetailPageData) LiveLogs() bool {
	return d.Session != nil && d.Session.Status == "running"
}

// Crashed reports whether the session crashed.
func (d SessionDetailPageData) Crashed() bool {
	return d.Session != nil && SessionCrashReason(d.Session.GetStatus(), d.Session.GetExitCode()) != ""
}

func (d SessionDetailPageData) now() time.Time {
	if d.Now.IsZero() {
		return time.Now()
	}
	return d.Now
}

// SessionTitle names a session by when it started: "Session, Dec 3 08:12".
func SessionTitle(s *manmanpb.Session, now time.Time) string {
	if s.GetStartedAt() == 0 {
		return "Session, not started yet"
	}
	return "Session, " + components.DayTime(components.UnixTime(s.GetStartedAt()), now)
}

// sessionRanFor is how long the session ran, up to now while it is live;
// 0 when it never started.
func sessionRanFor(s *manmanpb.Session, now time.Time) time.Duration {
	if s.GetStartedAt() == 0 {
		return 0
	}
	end := now
	if s.GetEndedAt() > s.GetStartedAt() {
		end = components.UnixTime(s.GetEndedAt())
	}
	return end.Sub(components.UnixTime(s.GetStartedAt()))
}

// sessionHeaderSummary is the header's one-line run summary: "exit 137
// after 3h 43m" for a crash, "ran for 5h 2m" once ended, "up for 3h 12m"
// while running.
func sessionHeaderSummary(s *manmanpb.Session, now time.Time) string {
	ran := sessionRanFor(s, now)
	switch {
	case SessionCrashReason(s.GetStatus(), s.GetExitCode()) != "":
		out := "crashed"
		if s.GetExitCode() != 0 {
			out = fmt.Sprintf("exit %d", s.GetExitCode())
		}
		if ran > 0 {
			out += " after " + components.HumanDuration(ran)
		}
		return out
	case s.GetEndedAt() > 0 && ran > 0:
		return "ran for " + components.HumanDuration(ran)
	case s.GetStatus() == "running" && ran > 0:
		return "up for " + components.HumanDuration(ran)
	}
	return ""
}

// sessionDeploymentName names the deployment as "config on server".
func sessionDeploymentName(d SessionDetailPageData) string {
	server := sessionServerName(d)
	if d.GameConfig == nil {
		return server
	}
	return d.GameConfig.Name + " on " + server
}

func sessionServerName(d SessionDetailPageData) string {
	if d.ServerName != "" {
		return d.ServerName
	}
	if d.SGC != nil {
		return fmt.Sprintf("server %d", d.SGC.ServerId)
	}
	return "its server"
}

// sessionHostURL is the session's host on the Servers page, "" for roles
// that cannot open Servers.
func sessionHostURL(d SessionDetailPageData) string {
	if d.SGC == nil || !components.HasAdminRole(d.Layout.User) {
		return ""
	}
	return components.ServersURL(d.SGC.ServerId)
}

// sessionLevelPath builds Games > game > config > deployment > Sessions >
// start time, skipping levels that failed to load.
func sessionLevelPath(d SessionDetailPageData) []components.LevelPathItem {
	var items []components.LevelPathItem
	if d.Game != nil {
		items = append(items, components.LevelPathItem{Level: components.LevelGame, Name: d.Game.Name, URL: components.GamePageURL(d.Game.GameId)})
	}
	if d.GameConfig != nil {
		items = append(items, components.LevelPathItem{Level: components.LevelConfig, Name: d.GameConfig.Name, URL: components.ConfigPageURL(d.GameConfig.GameId, d.GameConfig.ConfigId)})
	}
	if d.SGC != nil {
		items = append(items,
			components.LevelPathItem{Level: components.LevelDeployment, Name: sessionServerName(d), URL: components.DeploymentPageURL(d.SGC.ServerGameConfigId)},
			components.LevelPathItem{Name: "Sessions", URL: DeploymentTabURL(d.SGC.ServerGameConfigId, DeploymentTabSessions)},
		)
	}
	return append(items, components.LevelPathItem{Name: strings.TrimPrefix(SessionTitle(d.Session, d.now()), "Session, ")})
}

// Session log level filters.
const (
	SessionLogAll      = "all"
	SessionLogWarnings = "warnings"
	SessionLogErrors   = "errors"
)

// Session log line levels.
const (
	LogLevelInfo    = "info"
	LogLevelWarning = "warning"
	LogLevelError   = "error"
)

// NormalizeSessionLogLevel maps a level query value onto a known filter,
// defaulting to all.
func NormalizeSessionLogLevel(level string) string {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case SessionLogWarnings:
		return SessionLogWarnings
	case SessionLogErrors:
		return SessionLogErrors
	}
	return SessionLogAll
}

// SessionLogLine is one log line as shown: clock time, source and message.
type SessionLogLine struct {
	Time    string
	Source  string
	Message string
	Level   string
}

// Text is the line as displayed and downloaded.
func (l SessionLogLine) Text() string {
	if l.Time == "" {
		return l.Message
	}
	return l.Time + " " + l.Message
}

// archivedLogLine matches the log archive's "[RFC3339] [source] message".
var archivedLogLine = regexp.MustCompile(`^\[([^\]]+)\] \[([^\]]+)\] ?(.*)$`)

var (
	errorWords   = regexp.MustCompile(`(?i)\b(error|fatal|panic|exception|critical)\b`)
	warningWords = regexp.MustCompile(`(?i)\b(warn|warning)\b`)
)

// sessionLogLevel classifies a message by its wording.
func sessionLogLevel(message string) string {
	switch {
	case errorWords.MatchString(message):
		return LogLevelError
	case warningWords.MatchString(message):
		return LogLevelWarning
	}
	return LogLevelInfo
}

// ParseSessionLogLine splits an archived line into time, source and message;
// a line in any other shape is kept whole as the message.
func ParseSessionLogLine(raw string) SessionLogLine {
	line := SessionLogLine{Message: raw}
	if m := archivedLogLine.FindStringSubmatch(raw); m != nil {
		if t, err := time.Parse(time.RFC3339, m[1]); err == nil {
			line = SessionLogLine{Time: t.Local().Format("15:04:05"), Source: m[2], Message: m[3]}
		}
	}
	line.Level = sessionLogLevel(line.Message)
	return line
}

// SessionLogLinesFromBatches splits historical log batches into lines,
// oldest batch first.
func SessionLogLinesFromBatches(batches []*manmanpb.HistoricalLogBatch) []SessionLogLine {
	sorted := append([]*manmanpb.HistoricalLogBatch(nil), batches...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].GetMinuteTimestamp() < sorted[j].GetMinuteTimestamp() })
	var out []SessionLogLine
	for _, b := range sorted {
		for _, raw := range strings.Split(b.GetContent(), "\n") {
			if raw = strings.TrimRight(raw, "\r "); raw != "" {
				out = append(out, ParseSessionLogLine(raw))
			}
		}
	}
	return out
}

// FilterSessionLogLines keeps lines at or above level ("warnings" keeps
// warnings and errors) whose text contains query, case-insensitively.
func FilterSessionLogLines(lines []SessionLogLine, level, query string) []SessionLogLine {
	level = NormalizeSessionLogLevel(level)
	q := strings.ToLower(strings.TrimSpace(query))
	var out []SessionLogLine
	for _, l := range lines {
		switch level {
		case SessionLogErrors:
			if l.Level != LogLevelError {
				continue
			}
		case SessionLogWarnings:
			if l.Level == LogLevelInfo {
				continue
			}
		}
		if q != "" && !strings.Contains(strings.ToLower(l.Text()), q) {
			continue
		}
		out = append(out, l)
	}
	return out
}

// SessionLogWindowSize is how much log the page loads at a time.
const SessionLogWindowSize = 30 * time.Minute

// SessionLogMaxLines caps the lines shown; the newest are kept.
const SessionLogMaxLines = 2000

// SessionLogWindow is the default range: the session's last 30 minutes,
// up to now while it is live.
func SessionLogWindow(s *manmanpb.Session, now time.Time) (start, end int64) {
	end = s.GetEndedAt()
	if end == 0 {
		end = now.Unix()
	}
	start = end - int64(SessionLogWindowSize/time.Second)
	if s.GetStartedAt() > 0 && start < s.GetStartedAt() {
		start = s.GetStartedAt()
	}
	return start, end
}

// SessionLogsView is the Logs card: the loaded range, filters, histogram
// and the matching lines.
type SessionLogsView struct {
	SessionID int64
	Level     string
	Query     string
	// Start and End bound the loaded range (unix seconds).
	Start, End int64
	// SessionStart is the earliest time "Load earlier" can reach.
	SessionStart int64
	Lines        []SessionLogLine
	// Truncated is true when older matching lines were dropped.
	Truncated bool
	// Err is a plain-language load failure; "" when logs loaded.
	Err       string
	Histogram components.LogHistogramData
}

// HasEarlier reports whether log before the loaded range exists.
func (v SessionLogsView) HasEarlier() bool {
	return v.Start > v.SessionStart
}

// EarlierURL extends the loaded range back by one window.
func (v SessionLogsView) EarlierURL() string {
	start := v.Start - int64(SessionLogWindowSize/time.Second)
	if start < v.SessionStart {
		start = v.SessionStart
	}
	return SessionLogsURL(v.SessionID, v.Level, v.Query, start, v.End)
}

// LevelURL is the page filtered to level, keeping the search and range.
func (v SessionLogsView) LevelURL(level string) string {
	return SessionLogsURL(v.SessionID, level, v.Query, v.Start, v.End)
}

// SessionLogsURL is the Session page with log filters and range; empty or
// default values are left out.
func SessionLogsURL(sessionID int64, level, query string, start, end int64) string {
	q := url.Values{}
	if l := NormalizeSessionLogLevel(level); l != SessionLogAll {
		q.Set("level", l)
	}
	if query = strings.TrimSpace(query); query != "" {
		q.Set("q", query)
	}
	if start > 0 {
		q.Set("start", strconv.FormatInt(start, 10))
	}
	if end > 0 {
		q.Set("end", strconv.FormatInt(end, 10))
	}
	u := components.SessionURL(sessionID)
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	return u + "#logs"
}

// SessionLogsDownloadURL downloads the session's whole log as text.
func SessionLogsDownloadURL(sessionID int64) string {
	return components.SessionURL(sessionID) + "/logs/download"
}

// SessionLogsStreamURL is the session's live log SSE stream.
func SessionLogsStreamURL(sessionID int64) string {
	return components.SessionURL(sessionID) + "/logs/stream"
}

// SessionLogLineClass tones a log line by level.
func SessionLogLineClass(level string) string {
	switch level {
	case LogLevelError:
		return "text-error"
	case LogLevelWarning:
		return "text-warning"
	}
	return ""
}

// sessionHistogramMaxBars bounds the histogram's bar count.
const sessionHistogramMaxBars = 24

// granularitySeconds converts a histogram granularity ("1m", "5m", "1h",
// "1d" or "<n>s") to seconds, defaulting to a minute.
func granularitySeconds(g string) int64 {
	switch g {
	case "1m":
		return 60
	case "5m":
		return 300
	case "1h":
		return 3600
	case "1d":
		return 86400
	}
	if n, err := strconv.ParseInt(strings.TrimSuffix(g, "s"), 10, 64); err == nil && strings.HasSuffix(g, "s") && n > 0 {
		return n
	}
	return 60
}

// BuildSessionLogHistogram merges histogram buckets into at most 24 bars;
// each bar loads its own range with the current filters. A bar with stderr
// lines is warning-toned, error-toned when stderr is at least half of it.
func BuildSessionLogHistogram(v SessionLogsView, s *manmanpb.Session, buckets []*manmanpb.HistogramBucket, granularity string, now time.Time) components.LogHistogramData {
	data := components.LogHistogramData{}
	if len(buckets) == 0 {
		return data
	}
	sorted := append([]*manmanpb.HistogramBucket(nil), buckets...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].GetTimestamp() < sorted[j].GetTimestamp() })
	step := int64(granularitySeconds(granularity))
	group := (len(sorted) + sessionHistogramMaxBars - 1) / sessionHistogramMaxBars

	type bar struct {
		start, end    int64
		total, stderr int
	}
	var bars []bar
	most := 0
	for i := 0; i < len(sorted); i += group {
		chunk := sorted[i:min(i+group, len(sorted))]
		b := bar{start: chunk[0].GetTimestamp(), end: chunk[len(chunk)-1].GetTimestamp() + step}
		for _, c := range chunk {
			b.total += int(c.GetStdoutLines() + c.GetStderrLines() + c.GetHostLines())
			b.stderr += int(c.GetStderrLines())
		}
		most = max(most, b.total)
		bars = append(bars, b)
	}

	multiDay := bars[len(bars)-1].end-bars[0].start > 86400
	label := func(sec int64) string {
		t := components.UnixTime(sec)
		if multiDay {
			return components.DayTime(t, now)
		}
		return t.Local().Format("15:04")
	}
	for _, b := range bars {
		h := 0
		if b.total > 0 && most > 0 {
			h = max(1, (b.total*10+most-1)/most)
		}
		tone := ""
		if b.stderr > 0 {
			tone = "warning"
			if b.stderr*2 >= b.total {
				tone = "error"
			}
		}
		data.Bars = append(data.Bars, components.LogHistogramBar{
			Lines:   b.total,
			Tone:    tone,
			Height:  h,
			Title:   fmt.Sprintf("%s to %s, %d lines", label(b.start), label(b.end), b.total),
			LoadURL: SessionLogsURL(v.SessionID, v.Level, v.Query, b.start, b.end),
		})
	}
	data.StartLabel = label(bars[0].start)
	data.MidLabel = label(bars[len(bars)/2].start)
	endAt := bars[len(bars)-1].end
	if s.GetEndedAt() > 0 {
		endAt = s.GetEndedAt()
	}
	data.EndLabel = label(endAt)
	if SessionCrashReason(s.GetStatus(), s.GetExitCode()) != "" {
		data.EndLabel += " exit"
	}
	return data
}
