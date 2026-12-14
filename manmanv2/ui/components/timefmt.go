package components

import (
	"fmt"
	"time"
)

// AbsoluteTimeLayout is the hover/title format for timestamps.
const AbsoluteTimeLayout = "2 Jan 2006, 15:04 MST"

// relativeCutoff is how old a time can be before RelativeTime shows a date.
const relativeCutoff = 30 * 24 * time.Hour

// RelativeTime renders t relative to now ("5 min ago", "in 3 h"); zero t is
// "Never" and anything older than 30 days falls back to its date.
func RelativeTime(t, now time.Time) string {
	if t.IsZero() {
		return "Never"
	}
	d := now.Sub(t)
	future := d < 0
	if future {
		d = -d
	}
	if d < time.Minute {
		return "just now"
	}
	if !future && d >= relativeCutoff {
		return t.Local().Format("2 Jan 2006")
	}
	var span string
	switch {
	case d < time.Hour:
		span = fmt.Sprintf("%d min", int(d/time.Minute))
	case d < 24*time.Hour:
		span = fmt.Sprintf("%d h", int(d/time.Hour))
	default:
		span = fmt.Sprintf("%d d", int(d/(24*time.Hour)))
	}
	if future {
		return "in " + span
	}
	return span + " ago"
}

// RelativeTimeShort is RelativeTime in compact units for dense rows:
// "12m ago", "3h ago", "3d ago". Zero is "Never"; older than 30 days is a date.
func RelativeTimeShort(t, now time.Time) string {
	if t.IsZero() {
		return "Never"
	}
	d := now.Sub(t)
	future := d < 0
	if future {
		d = -d
	}
	if d < time.Minute {
		return "just now"
	}
	if !future && d >= relativeCutoff {
		return t.Local().Format("2 Jan 2006")
	}
	var span string
	switch {
	case d < time.Hour:
		span = fmt.Sprintf("%dm", int(d/time.Minute))
	case d < 24*time.Hour:
		span = fmt.Sprintf("%dh", int(d/time.Hour))
	default:
		span = fmt.Sprintf("%dd", int(d/(24*time.Hour)))
	}
	if future {
		return "in " + span
	}
	return span + " ago"
}

// AbsoluteTime renders t in server-local time for hover titles; zero is "".
func AbsoluteTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Local().Format(AbsoluteTimeLayout)
}

// HumanDuration renders d as "2 h 14 min" instead of Go's "2h14m3.4s",
// keeping the two most significant units (truncated, never rounded up).
func HumanDuration(d time.Duration) string {
	if d < 0 {
		d = -d
	}
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%d s", int(d/time.Second))
	case d < time.Hour:
		return fmt.Sprintf("%d min", int(d/time.Minute))
	case d < 24*time.Hour:
		return joinUnits(int(d/time.Hour), "h", int(d%time.Hour/time.Minute), "min")
	default:
		day := 24 * time.Hour
		return joinUnits(int(d/day), "d", int(d%day/time.Hour), "h")
	}
}

func joinUnits(major int, majorUnit string, minor int, minorUnit string) string {
	if minor == 0 {
		return fmt.Sprintf("%d %s", major, majorUnit)
	}
	return fmt.Sprintf("%d %s %d %s", major, majorUnit, minor, minorUnit)
}

// UnixTime converts a proto unix-seconds timestamp; 0 is the zero time.
func UnixTime(sec int64) time.Time {
	if sec == 0 {
		return time.Time{}
	}
	return time.Unix(sec, 0)
}
