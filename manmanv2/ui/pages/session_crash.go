package pages

import (
	"fmt"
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

// LiveLogs reports whether the Session page tails live logs (running) or
// shows the historical histogram and time ranges.
func (d SessionDetailPageData) LiveLogs() bool {
	return d.Session != nil && d.Session.Status == "running"
}

// sessionExitSummary renders "exit N (reason) after D" for a crashed session,
// or "" when SessionCrashReason has nothing to say.
func sessionExitSummary(s *manmanpb.Session) string {
	reason := SessionCrashReason(s.GetStatus(), s.GetExitCode())
	if reason == "" {
		return ""
	}
	summary := reason
	if s.GetExitCode() != 0 {
		summary = fmt.Sprintf("exit %d (%s)", s.GetExitCode(), reason)
	}
	if s.GetStartedAt() > 0 && s.GetEndedAt() > s.GetStartedAt() {
		summary += " after " + (time.Duration(s.GetEndedAt()-s.GetStartedAt()) * time.Second).String()
	}
	return summary
}

// sessionDeploymentName names the deployment as "config on server".
func sessionDeploymentName(d SessionDetailPageData) string {
	server := d.ServerName
	if server == "" && d.SGC != nil {
		server = fmt.Sprintf("server %d", d.SGC.ServerId)
	}
	if d.GameConfig == nil {
		return server
	}
	return d.GameConfig.Name + " on " + server
}

// sessionLevelPath builds Games > game > config > deployment > session,
// skipping levels that failed to load.
func sessionLevelPath(d SessionDetailPageData) []components.LevelPathItem {
	var items []components.LevelPathItem
	if d.Game != nil {
		items = append(items, components.LevelPathItem{Level: components.LevelGame, Name: d.Game.Name, URL: components.GamePageURL(d.Game.GameId)})
	}
	if d.GameConfig != nil {
		items = append(items, components.LevelPathItem{Level: components.LevelConfig, Name: d.GameConfig.Name, URL: components.ConfigPageURL(d.GameConfig.GameId, d.GameConfig.ConfigId)})
	}
	if d.SGC != nil {
		name := d.ServerName
		if name == "" {
			name = fmt.Sprintf("server %d", d.SGC.ServerId)
		}
		items = append(items, components.LevelPathItem{Level: components.LevelDeployment, Name: name, URL: components.DeploymentPageURL(d.SGC.ServerGameConfigId)})
	}
	label := "Session"
	if d.Session != nil {
		label = fmt.Sprintf("Session %d", d.Session.SessionId)
	}
	return append(items, components.LevelPathItem{Name: label})
}
