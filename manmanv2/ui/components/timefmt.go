package components

import "time"

// RelativeTime renders t relative to now ("5 min ago"); zero t is "Never".
func RelativeTime(t, now time.Time) string {
	return ""
}

// AbsoluteTime renders t in server-local time for hover titles.
func AbsoluteTime(t time.Time) string {
	return ""
}

// HumanDuration renders d as "2 h 14 min" instead of Go's "2h14m3.4s".
func HumanDuration(d time.Duration) string {
	return ""
}

// UnixTime converts a proto unix-seconds timestamp; 0 is the zero time.
func UnixTime(sec int64) time.Time {
	return time.Time{}
}
