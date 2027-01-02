package main

import (
	"fmt"
	"time"
)

// bucketWidths is the fixed set of bucket widths chooseWidth picks from, smallest first.
var bucketWidths = []time.Duration{
	time.Minute,
	5 * time.Minute,
	15 * time.Minute,
	30 * time.Minute,
	time.Hour,
	3 * time.Hour,
	6 * time.Hour,
	12 * time.Hour,
	24 * time.Hour,
	7 * 24 * time.Hour,
	28 * 24 * time.Hour,
	91 * 24 * time.Hour,
	364 * 24 * time.Hour,
}

const (
	defaultMaxPoints = 1000
	maxMaxPoints     = 5000
	maxSeries        = 100
	minGap           = 5 * time.Minute
)

const day = 24 * time.Hour

// epochMonday anchors multi-day buckets so weeks start on a Monday.
var epochMonday = time.Date(1970, time.January, 5, 0, 0, 0, 0, time.UTC)

// loadZone resolves an IANA zone name; the empty string means UTC.
func loadZone(name string) (*time.Location, error) {
	if name == "" {
		return time.UTC, nil
	}
	if name == "Local" {
		return nil, fmt.Errorf("time zone %q is not allowed; use an IANA name", name)
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, fmt.Errorf("unknown time zone %q: %w", name, err)
	}
	return loc, nil
}

// bucketBounds returns ascending boundaries b0..bn with b0 <= from and bn >= to.
func bucketBounds(from, to time.Time, width time.Duration, loc *time.Location) []time.Time {
	n := bucketCount(from, to, width, loc)
	bounds := make([]time.Time, 0, n+1)
	if width < day {
		b0 := subDayStart(from, width)
		for i := 0; i <= n; i++ {
			bounds = append(bounds, b0.Add(time.Duration(i)*width))
		}
		return bounds
	}
	startIdx := dayStartIndex(from, loc, width)
	step := int64(width / day)
	for i := 0; i <= n; i++ {
		bounds = append(bounds, localDayStart(startIdx+int64(i)*step, loc))
	}
	return bounds
}

// windowBounds clips [from, to) to a location grant's window (M17-05): the
// part of a requested range the caller may read from a shared location. ok is
// false when none of the range falls inside the window. A nil or unlimited
// limit clips nothing.
func windowBounds(from, to time.Time, limit *ReadingLimit) (time.Time, time.Time, bool) {
	if !limit.Limited() {
		return from, to, from.Before(to)
	}
	if !limit.From.IsZero() && limit.From.After(from) {
		from = limit.From
	}
	if limit.To != nil && limit.To.Before(to) {
		to = *limit.To
	}
	return from, to, from.Before(to)
}

// chooseWidth returns the smallest width in bucketWidths whose bucket count fits maxPoints.
func chooseWidth(from, to time.Time, maxPoints int, loc *time.Location) (time.Duration, bool) {
	for _, w := range bucketWidths {
		if bucketCount(from, to, w, loc) <= maxPoints {
			return w, true
		}
	}
	return 0, false
}

// gapBefore reports whether cur is separated from prev by more than the larger of minGap and prevBucketLen.
func gapBefore(prev, cur time.Time, prevBucketLen time.Duration) bool {
	limit := minGap
	if prevBucketLen > limit {
		limit = prevBucketLen
	}
	return cur.Sub(prev) > limit
}

// bucketCount returns the number of buckets bucketBounds would produce, without building them.
func bucketCount(from, to time.Time, width time.Duration, loc *time.Location) int {
	if width < day {
		b0 := subDayStart(from, width)
		diff := to.Sub(b0)
		if diff <= 0 {
			return 0
		}
		return int((diff + width - 1) / width)
	}
	startIdx := dayStartIndex(from, loc, width)
	step := int64(width / day)
	toIdx := calendarDayIndex(to.In(loc))
	if toIdx < startIdx {
		return 0
	}
	k := (toIdx - startIdx) / step
	if localDayStart(startIdx+k*step, loc).Before(to) {
		k++
	}
	return int(k)
}

// subDayStart floors t to a multiple of width since the Unix epoch.
func subDayStart(t time.Time, width time.Duration) time.Time {
	w := int64(width / time.Second)
	sec := floorDiv(t.Unix(), w) * w
	return time.Unix(sec, 0).UTC()
}

// dayStartIndex returns the calendar-day index of the first day of the N-day group containing t.
func dayStartIndex(t time.Time, loc *time.Location, width time.Duration) int64 {
	step := int64(width / day)
	return floorDiv(calendarDayIndex(t.In(loc)), step) * step
}

// calendarDayIndex counts local calendar days from epochMonday, ignoring DST.
func calendarDayIndex(t time.Time) int64 {
	y, m, d := t.Date()
	midnight := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	return int64(midnight.Sub(epochMonday) / day)
}

// localDayStart returns local midnight of the calendar day at idx.
func localDayStart(idx int64, loc *time.Location) time.Time {
	y, m, d := epochMonday.Add(time.Duration(idx) * day).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, loc)
}

func floorDiv(a, b int64) int64 {
	q := a / b
	if (a%b != 0) && ((a < 0) != (b < 0)) {
		q--
	}
	return q
}
