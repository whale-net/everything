package main

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pb "github.com/whale-net/everything/leaflab/api/proto"
)

func TestResolvePeriod_AllPeriods(t *testing.T) {
	// Wednesday, 2026-05-13 15:30:00 UTC
	now := time.Date(2026, time.May, 13, 15, 30, 0, 0, time.UTC)

	cases := []struct {
		name     string
		period   pb.CalendarPeriod
		wantFrom time.Time
		wantTo   time.Time
	}{
		{
			name:     "today",
			period:   pb.CalendarPeriod_CALENDAR_PERIOD_TODAY,
			wantFrom: time.Date(2026, time.May, 13, 0, 0, 0, 0, time.UTC),
			wantTo:   time.Date(2026, time.May, 14, 0, 0, 0, 0, time.UTC),
		},
		{
			name:     "yesterday",
			period:   pb.CalendarPeriod_CALENDAR_PERIOD_YESTERDAY,
			wantFrom: time.Date(2026, time.May, 12, 0, 0, 0, 0, time.UTC),
			wantTo:   time.Date(2026, time.May, 13, 0, 0, 0, 0, time.UTC),
		},
		{
			name:     "this week (Mon-Mon)",
			period:   pb.CalendarPeriod_CALENDAR_PERIOD_THIS_WEEK,
			wantFrom: time.Date(2026, time.May, 11, 0, 0, 0, 0, time.UTC),
			wantTo:   time.Date(2026, time.May, 18, 0, 0, 0, 0, time.UTC),
		},
		{
			name:     "last week (Mon-Mon)",
			period:   pb.CalendarPeriod_CALENDAR_PERIOD_LAST_WEEK,
			wantFrom: time.Date(2026, time.May, 4, 0, 0, 0, 0, time.UTC),
			wantTo:   time.Date(2026, time.May, 11, 0, 0, 0, 0, time.UTC),
		},
		{
			name:     "this month",
			period:   pb.CalendarPeriod_CALENDAR_PERIOD_THIS_MONTH,
			wantFrom: time.Date(2026, time.May, 1, 0, 0, 0, 0, time.UTC),
			wantTo:   time.Date(2026, time.June, 1, 0, 0, 0, 0, time.UTC),
		},
		{
			name:     "last month",
			period:   pb.CalendarPeriod_CALENDAR_PERIOD_LAST_MONTH,
			wantFrom: time.Date(2026, time.April, 1, 0, 0, 0, 0, time.UTC),
			wantTo:   time.Date(2026, time.May, 1, 0, 0, 0, 0, time.UTC),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			from, to, err := resolvePeriod(tc.period, now, time.UTC)
			require.NoError(t, err)
			assert.True(t, from.Equal(tc.wantFrom), "from: got %v want %v", from, tc.wantFrom)
			assert.True(t, to.Equal(tc.wantTo), "to: got %v want %v", to, tc.wantTo)
		})
	}
}

func TestResolvePeriod_SundayWeekStartMonday(t *testing.T) {
	// Sunday 2026-05-17 belongs to the week starting Monday 2026-05-11.
	now := time.Date(2026, time.May, 17, 23, 59, 0, 0, time.UTC)
	from, to, err := resolvePeriod(pb.CalendarPeriod_CALENDAR_PERIOD_THIS_WEEK, now, time.UTC)
	require.NoError(t, err)
	assert.True(t, from.Equal(time.Date(2026, time.May, 11, 0, 0, 0, 0, time.UTC)))
	assert.True(t, to.Equal(time.Date(2026, time.May, 18, 0, 0, 0, 0, time.UTC)))
}

func TestResolvePeriod_DSTDays_AmericaNewYork(t *testing.T) {
	loc, err := time.LoadLocation("America/New_York")
	require.NoError(t, err)

	// Spring-forward: 2026-03-08 is 23 hours long in America/New_York.
	springNow := time.Date(2026, time.March, 8, 12, 0, 0, 0, loc)
	from, to, err := resolvePeriod(pb.CalendarPeriod_CALENDAR_PERIOD_TODAY, springNow, loc)
	require.NoError(t, err)
	assert.True(t, from.Equal(time.Date(2026, time.March, 8, 0, 0, 0, 0, loc)))
	assert.True(t, to.Equal(time.Date(2026, time.March, 9, 0, 0, 0, 0, loc)))
	assert.Equal(t, 23*time.Hour, to.Sub(from))

	// Fall-back: 2026-11-01 is 25 hours long in America/New_York.
	fallNow := time.Date(2026, time.November, 1, 12, 0, 0, 0, loc)
	from, to, err = resolvePeriod(pb.CalendarPeriod_CALENDAR_PERIOD_TODAY, fallNow, loc)
	require.NoError(t, err)
	assert.True(t, from.Equal(time.Date(2026, time.November, 1, 0, 0, 0, 0, loc)))
	assert.True(t, to.Equal(time.Date(2026, time.November, 2, 0, 0, 0, 0, loc)))
	assert.Equal(t, 25*time.Hour, to.Sub(from))
}

func TestResolvePeriod_UnspecifiedErrors(t *testing.T) {
	_, _, err := resolvePeriod(pb.CalendarPeriod_CALENDAR_PERIOD_UNSPECIFIED, time.Now(), time.UTC)
	require.Error(t, err)
}
