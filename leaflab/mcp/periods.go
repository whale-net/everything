package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"google.golang.org/grpc"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
)

// UserSettingsClient reads the calling user's persisted settings.
type UserSettingsClient interface {
	GetUserSettings(ctx context.Context, in *leaflabapipb.GetUserSettingsRequest, opts ...grpc.CallOption) (*leaflabapipb.GetUserSettingsResponse, error)
}

// ResolvePeriodZone selects the IANA time zone for a query using the fallback
// chain: explicit requestedZone -> saved GetUserSettings zone -> UTC.
// An invalid explicit requestedZone returns an error.
func ResolvePeriodZone(ctx context.Context, requestedZone string, userSettingsClient UserSettingsClient) (string, *time.Location, error) {
	if z := strings.TrimSpace(requestedZone); z != "" {
		loc, err := time.LoadLocation(z)
		if err != nil {
			return "", nil, fmt.Errorf("invalid time_zone %q: %w", z, err)
		}
		return z, loc, nil
	}
	if userSettingsClient != nil {
		resp, err := userSettingsClient.GetUserSettings(ctx, &leaflabapipb.GetUserSettingsRequest{})
		if err == nil && resp != nil {
			if tz := strings.TrimSpace(resp.GetTimeZone()); tz != "" {
				if loc, err := time.LoadLocation(tz); err == nil {
					return tz, loc, nil
				}
			}
		}
	}
	return "UTC", time.UTC, nil
}

// parseCalendarPeriod maps a string period name to CalendarPeriod.
func parseCalendarPeriod(raw string) (leaflabapipb.CalendarPeriod, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "today":
		return leaflabapipb.CalendarPeriod_CALENDAR_PERIOD_TODAY, nil
	case "yesterday":
		return leaflabapipb.CalendarPeriod_CALENDAR_PERIOD_YESTERDAY, nil
	case "this_week":
		return leaflabapipb.CalendarPeriod_CALENDAR_PERIOD_THIS_WEEK, nil
	case "last_week":
		return leaflabapipb.CalendarPeriod_CALENDAR_PERIOD_LAST_WEEK, nil
	case "this_month":
		return leaflabapipb.CalendarPeriod_CALENDAR_PERIOD_THIS_MONTH, nil
	case "last_month":
		return leaflabapipb.CalendarPeriod_CALENDAR_PERIOD_LAST_MONTH, nil
	default:
		return leaflabapipb.CalendarPeriod_CALENDAR_PERIOD_UNSPECIFIED,
			fmt.Errorf("invalid period %q (expected today, yesterday, this_week, last_week, this_month, or last_month)", raw)
	}
}

// parseTimeRange parses either a named calendar period or an explicit RFC3339
// [from, to) range.
func parseTimeRange(fromStr, toStr, periodStr string) (from, to *time.Time, period leaflabapipb.CalendarPeriod, err error) {
	fromStr = strings.TrimSpace(fromStr)
	toStr = strings.TrimSpace(toStr)
	periodStr = strings.TrimSpace(periodStr)

	if periodStr != "" {
		if fromStr != "" || toStr != "" {
			return nil, nil, leaflabapipb.CalendarPeriod_CALENDAR_PERIOD_UNSPECIFIED,
				fmt.Errorf("specify either period or from/to, not both")
		}
		p, err := parseCalendarPeriod(periodStr)
		if err != nil {
			return nil, nil, leaflabapipb.CalendarPeriod_CALENDAR_PERIOD_UNSPECIFIED, err
		}
		return nil, nil, p, nil
	}

	if fromStr == "" || toStr == "" {
		return nil, nil, leaflabapipb.CalendarPeriod_CALENDAR_PERIOD_UNSPECIFIED,
			fmt.Errorf("either period or both from and to (RFC3339) are required")
	}

	f, err := time.Parse(time.RFC3339, fromStr)
	if err != nil {
		return nil, nil, leaflabapipb.CalendarPeriod_CALENDAR_PERIOD_UNSPECIFIED,
			fmt.Errorf("invalid from timestamp %q: %w", fromStr, err)
	}
	t, err := time.Parse(time.RFC3339, toStr)
	if err != nil {
		return nil, nil, leaflabapipb.CalendarPeriod_CALENDAR_PERIOD_UNSPECIFIED,
			fmt.Errorf("invalid to timestamp %q: %w", toStr, err)
	}
	if !f.Before(t) {
		return nil, nil, leaflabapipb.CalendarPeriod_CALENDAR_PERIOD_UNSPECIFIED,
			fmt.Errorf("from must be before to")
	}
	return &f, &t, leaflabapipb.CalendarPeriod_CALENDAR_PERIOD_UNSPECIFIED, nil
}
