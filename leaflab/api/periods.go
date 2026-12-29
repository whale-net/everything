package main

import (
	"fmt"
	"time"

	pb "github.com/whale-net/everything/leaflab/api/proto"
)

// resolvePeriod resolves a calendar-aligned period relative to now in loc.
// Boundaries are local midnights built with time.Date so 23h/25h DST days
// preserve their true elapsed duration. Weeks start on Monday.
func resolvePeriod(p pb.CalendarPeriod, now time.Time, loc *time.Location) (from, to time.Time, err error) {
	if loc == nil {
		loc = time.UTC
	}
	local := now.In(loc)
	y, m, d := local.Date()
	todayStart := time.Date(y, m, d, 0, 0, 0, 0, loc)

	switch p {
	case pb.CalendarPeriod_CALENDAR_PERIOD_TODAY:
		return todayStart, time.Date(y, m, d+1, 0, 0, 0, 0, loc), nil
	case pb.CalendarPeriod_CALENDAR_PERIOD_YESTERDAY:
		return time.Date(y, m, d-1, 0, 0, 0, 0, loc), todayStart, nil
	case pb.CalendarPeriod_CALENDAR_PERIOD_THIS_WEEK:
		offset := (int(local.Weekday()) + 6) % 7 // Monday = 0, Sunday = 6
		monday := d - offset
		return time.Date(y, m, monday, 0, 0, 0, 0, loc), time.Date(y, m, monday+7, 0, 0, 0, 0, loc), nil
	case pb.CalendarPeriod_CALENDAR_PERIOD_LAST_WEEK:
		offset := (int(local.Weekday()) + 6) % 7
		monday := d - offset
		return time.Date(y, m, monday-7, 0, 0, 0, 0, loc), time.Date(y, m, monday, 0, 0, 0, 0, loc), nil
	case pb.CalendarPeriod_CALENDAR_PERIOD_THIS_MONTH:
		return time.Date(y, m, 1, 0, 0, 0, 0, loc), time.Date(y, m+1, 1, 0, 0, 0, 0, loc), nil
	case pb.CalendarPeriod_CALENDAR_PERIOD_LAST_MONTH:
		return time.Date(y, m-1, 1, 0, 0, 0, 0, loc), time.Date(y, m, 1, 0, 0, 0, 0, loc), nil
	default:
		return time.Time{}, time.Time{}, fmt.Errorf("unsupported calendar period %v", p)
	}
}
