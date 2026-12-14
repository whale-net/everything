package components

import (
	"fmt"
	"time"
)

// AbsoluteTimeLayout is the hover/title format for timestamps.
const AbsoluteTimeLayout = "2 Jan 2006, 15:04 MST"

// relativeCutoff is how old a time can be before RelativeTime shows a date.
const relativeCutoff = 30 * 24 * time.Hour

// RelativeTime renders t relative to now ("14m ago", "1h 14m ago", "in 3h");
// zero t is "Never" and anything older than 30 days falls back to its date.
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
	span := HumanDuration(d)
	if d >= 24*time.Hour {
		span = fmt.Sprintf("%dd", int(d/(24*time.Hour)))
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

// DayTime renders t as a day and clock time: "Today 14:02",
// "Yesterday 19:40", "Dec 3 08:12", or "Dec 3 2025 08:12" in another year.
func DayTime(t, now time.Time) string {
	if t.IsZero() {
		return ""
	}
	t, now = t.Local(), now.Local()
	ty, tm, td := t.Date()
	ny, nm, nd := now.Date()
	yy, ym, yd := now.AddDate(0, 0, -1).Date()
	switch {
	case ty == ny && tm == nm && td == nd:
		return "Today " + t.Format("15:04")
	case ty == yy && tm == ym && td == yd:
		return "Yesterday " + t.Format("15:04")
	case ty == ny:
		return t.Format("Jan 2 15:04")
	default:
		return t.Format("Jan 2 2006 15:04")
	}
}

// AbsoluteTime renders t in server-local time for hover titles; zero is "".
func AbsoluteTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Local().Format(AbsoluteTimeLayout)
}

// HumanDuration renders d as "2h 14m" instead of Go's "2h14m3.4s",
// keeping the two most significant units (truncated, never rounded up).
func HumanDuration(d time.Duration) string {
	if d < 0 {
		d = -d
	}
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d/time.Second))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d/time.Minute))
	case d < 24*time.Hour:
		return joinUnits(int(d/time.Hour), "h", int(d%time.Hour/time.Minute), "m")
	default:
		day := 24 * time.Hour
		return joinUnits(int(d/day), "d", int(d%day/time.Hour), "h")
	}
}

func joinUnits(major int, majorUnit string, minor int, minorUnit string) string {
	if minor == 0 {
		return fmt.Sprintf("%d%s", major, majorUnit)
	}
	return fmt.Sprintf("%d%s %d%s", major, majorUnit, minor, minorUnit)
}

// UnixTime converts a proto unix-seconds timestamp; 0 is the zero time.
func UnixTime(sec int64) time.Time {
	if sec == 0 {
		return time.Time{}
	}
	return time.Unix(sec, 0)
}
