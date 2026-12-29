package main

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func qbMustZone(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := loadZone(name)
	require.NoError(t, err)
	return loc
}

func qbDiffs(bounds []time.Time) []time.Duration {
	out := make([]time.Duration, 0, len(bounds))
	for i := 1; i < len(bounds); i++ {
		out = append(out, bounds[i].Sub(bounds[i-1]))
	}
	return out
}

func TestQueryBucketsLoadZone(t *testing.T) {
	t.Run("empty name is UTC", func(t *testing.T) {
		loc, err := loadZone("")
		require.NoError(t, err)
		assert.Equal(t, time.UTC, loc)
	})
	t.Run("IANA name loads", func(t *testing.T) {
		loc, err := loadZone("America/New_York")
		require.NoError(t, err)
		assert.Equal(t, "America/New_York", loc.String())
	})
	t.Run("Local is refused", func(t *testing.T) {
		loc, err := loadZone("Local")
		assert.Error(t, err)
		assert.Nil(t, loc)
	})
	t.Run("unknown name is refused", func(t *testing.T) {
		loc, err := loadZone("Not/A_Zone")
		assert.Error(t, err)
		assert.Nil(t, loc)
	})
}

func TestQueryBucketsSubDayBoundsCoverRange(t *testing.T) {
	from := time.Date(2026, time.March, 2, 10, 3, 0, 0, time.UTC)
	to := time.Date(2026, time.March, 2, 11, 7, 0, 0, time.UTC)
	bounds := bucketBounds(from, to, 15*time.Minute, time.UTC)

	want := []time.Time{
		time.Date(2026, time.March, 2, 10, 0, 0, 0, time.UTC),
		time.Date(2026, time.March, 2, 10, 15, 0, 0, time.UTC),
		time.Date(2026, time.March, 2, 10, 30, 0, 0, time.UTC),
		time.Date(2026, time.March, 2, 10, 45, 0, 0, time.UTC),
		time.Date(2026, time.March, 2, 11, 0, 0, 0, time.UTC),
		time.Date(2026, time.March, 2, 11, 15, 0, 0, time.UTC),
	}
	assert.Equal(t, want, bounds)
	assert.False(t, bounds[0].After(from), "first boundary must not be after from")
	assert.False(t, bounds[len(bounds)-1].Before(to), "last boundary must reach to")
}

func TestQueryBucketsSubDayExactEndNoExtraBucket(t *testing.T) {
	from := time.Date(2026, time.March, 2, 10, 0, 0, 0, time.UTC)
	to := time.Date(2026, time.March, 2, 11, 0, 0, 0, time.UTC)
	bounds := bucketBounds(from, to, time.Hour, time.UTC)
	assert.Equal(t, []time.Time{from, to}, bounds)
}

func TestQueryBucketsDSTDayWidths(t *testing.T) {
	ny := qbMustZone(t, "America/New_York")

	t.Run("spring forward day is 23 hours", func(t *testing.T) {
		from := time.Date(2026, time.March, 7, 12, 0, 0, 0, ny)
		to := time.Date(2026, time.March, 10, 0, 0, 0, 0, ny)
		bounds := bucketBounds(from, to, 24*time.Hour, ny)

		want := []time.Time{
			time.Date(2026, time.March, 7, 0, 0, 0, 0, ny),
			time.Date(2026, time.March, 8, 0, 0, 0, 0, ny),
			time.Date(2026, time.March, 9, 0, 0, 0, 0, ny),
			time.Date(2026, time.March, 10, 0, 0, 0, 0, ny),
		}
		assert.Equal(t, want, bounds)
		assert.Equal(t, []time.Duration{24 * time.Hour, 23 * time.Hour, 24 * time.Hour}, qbDiffs(bounds))
	})

	t.Run("fall back day is 25 hours", func(t *testing.T) {
		from := time.Date(2026, time.October, 31, 12, 0, 0, 0, ny)
		to := time.Date(2026, time.November, 2, 0, 0, 0, 0, ny)
		bounds := bucketBounds(from, to, 24*time.Hour, ny)

		want := []time.Time{
			time.Date(2026, time.October, 31, 0, 0, 0, 0, ny),
			time.Date(2026, time.November, 1, 0, 0, 0, 0, ny),
			time.Date(2026, time.November, 2, 0, 0, 0, 0, ny),
		}
		assert.Equal(t, want, bounds)
		assert.Equal(t, []time.Duration{24 * time.Hour, 25 * time.Hour}, qbDiffs(bounds))
	})
}

func TestQueryBucketsDayBoundsMidBucketFromIsCovered(t *testing.T) {
	ny := qbMustZone(t, "America/New_York")
	from := time.Date(2026, time.March, 8, 15, 0, 0, 0, ny)
	to := time.Date(2026, time.March, 8, 16, 0, 0, 0, ny)
	bounds := bucketBounds(from, to, 24*time.Hour, ny)
	require.GreaterOrEqual(t, len(bounds), 2)
	assert.False(t, bounds[0].After(from))
	assert.Equal(t, time.Date(2026, time.March, 8, 0, 0, 0, 0, ny), bounds[0])
	assert.False(t, bounds[len(bounds)-1].Before(to))
}

func TestQueryBucketsMultiDayGroupsAlignToMonday(t *testing.T) {
	// 2026-12-28 is a Monday; 7-day groups must start on Mondays.
	from := time.Date(2026, time.December, 30, 9, 0, 0, 0, time.UTC)
	to := time.Date(2027, time.January, 10, 0, 0, 0, 0, time.UTC)
	bounds := bucketBounds(from, to, 7*24*time.Hour, time.UTC)

	want := []time.Time{
		time.Date(2026, time.December, 28, 0, 0, 0, 0, time.UTC),
		time.Date(2027, time.January, 4, 0, 0, 0, 0, time.UTC),
		time.Date(2027, time.January, 11, 0, 0, 0, 0, time.UTC),
	}
	assert.Equal(t, want, bounds)
	for _, b := range bounds {
		assert.Equal(t, time.Monday, b.Weekday())
	}
}

func TestQueryBucketsCountMatchesBounds(t *testing.T) {
	ny := qbMustZone(t, "America/New_York")
	cases := []struct {
		name  string
		from  time.Time
		to    time.Time
		width time.Duration
		loc   *time.Location
	}{
		{"minute aligned", time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 1, 1, 1, 0, 0, 0, time.UTC), time.Minute, time.UTC},
		{"mid minute", time.Date(2026, 1, 1, 0, 0, 30, 0, time.UTC), time.Date(2026, 1, 1, 0, 1, 30, 0, time.UTC), time.Minute, time.UTC},
		{"hour end exact", time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 1, 1, 3, 0, 0, 0, time.UTC), time.Hour, time.UTC},
		{"empty range", time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), time.Hour, time.UTC},
		{"ny spring day", time.Date(2026, time.March, 7, 12, 0, 0, 0, ny), time.Date(2026, time.March, 10, 0, 0, 0, 0, ny), 24 * time.Hour, ny},
		{"ny fall week", time.Date(2026, time.October, 29, 3, 0, 0, 0, ny), time.Date(2026, time.November, 12, 5, 0, 0, 0, ny), 7 * 24 * time.Hour, ny},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			bounds := bucketBounds(c.from, c.to, c.width, c.loc)
			if len(bounds) == 0 {
				assert.Equal(t, 0, bucketCount(c.from, c.to, c.width, c.loc))
				return
			}
			assert.Equal(t, len(bounds)-1, bucketCount(c.from, c.to, c.width, c.loc))
		})
	}
}

func TestQueryBucketsChooseWidth(t *testing.T) {
	from := time.Date(1970, time.January, 1, 0, 0, 0, 0, time.UTC)

	t.Run("exact fit at smallest width", func(t *testing.T) {
		w, ok := chooseWidth(from, from.Add(time.Hour), 60, time.UTC)
		require.True(t, ok)
		assert.Equal(t, time.Minute, w)
	})
	t.Run("one fewer point steps to next width", func(t *testing.T) {
		w, ok := chooseWidth(from, from.Add(time.Hour), 59, time.UTC)
		require.True(t, ok)
		assert.Equal(t, 5*time.Minute, w)
	})
	t.Run("picks smallest fit for a day", func(t *testing.T) {
		w, ok := chooseWidth(from, from.Add(24*time.Hour), 1000, time.UTC)
		require.True(t, ok)
		assert.Equal(t, 5*time.Minute, w)
	})
	t.Run("false when nothing fits", func(t *testing.T) {
		w, ok := chooseWidth(from, from.Add(1000*24*time.Hour), 1, time.UTC)
		assert.False(t, ok)
		assert.Equal(t, time.Duration(0), w)
	})
	t.Run("false when max points is zero for non-empty range", func(t *testing.T) {
		_, ok := chooseWidth(from, from.Add(time.Nanosecond), 0, time.UTC)
		assert.False(t, ok)
	})
	t.Run("hundred year range does not allocate per bucket", func(t *testing.T) {
		to := from.Add(100 * 365 * 24 * time.Hour)
		w, ok := chooseWidth(from, to, maxMaxPoints, time.UTC)
		require.True(t, ok)
		assert.Equal(t, 28*24*time.Hour, w)
	})
}

func TestQueryBucketsGapBefore(t *testing.T) {
	base := time.Date(2026, time.March, 2, 10, 0, 0, 0, time.UTC)
	cases := []struct {
		name    string
		cur     time.Time
		prevLen time.Duration
		want    bool
	}{
		{"raw exactly at min gap is not a gap", base.Add(5 * time.Minute), 0, false},
		{"raw one second past min gap is a gap", base.Add(5*time.Minute + time.Second), 0, true},
		{"short bucket uses min gap", base.Add(5 * time.Minute), time.Minute, false},
		{"long bucket uses its own length", base.Add(25 * time.Hour), 25 * time.Hour, false},
		{"one second past long bucket is a gap", base.Add(25*time.Hour + time.Second), 25 * time.Hour, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, gapBefore(base, c.cur, c.prevLen))
		})
	}
}

func TestQueryBucketsDSTDayIsNotAGap(t *testing.T) {
	ny := qbMustZone(t, "America/New_York")
	from := time.Date(2026, time.October, 31, 12, 0, 0, 0, ny)
	to := time.Date(2026, time.November, 2, 0, 0, 0, 0, ny)
	bounds := bucketBounds(from, to, 24*time.Hour, ny)
	require.Len(t, bounds, 3)

	// Nov 1 bucket is 25h; the next midnight is exactly one bucket later.
	prevLen := bounds[2].Sub(bounds[1])
	assert.Equal(t, 25*time.Hour, prevLen)
	assert.False(t, gapBefore(bounds[1], bounds[2], prevLen))
}
