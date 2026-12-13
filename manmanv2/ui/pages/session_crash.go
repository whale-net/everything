package pages

// ActivityFilterCrashed is the Activity filter chip value that narrows the
// history to crashed sessions.
const ActivityFilterCrashed = "crashed"

// SessionCrashReason derives a human-readable reason for a session's exit
// from its status and exit code. There is no stored crash-reason column, so
// the UI maps well-known exit codes (137 -> killed/out of memory,
// 143 -> terminated, other non-zero -> exited with code N).
func SessionCrashReason(status string, exitCode int32) string {
	// Scaffold: mapping is filled in by the implementation phase.
	_ = status
	_ = exitCode
	return ""
}
