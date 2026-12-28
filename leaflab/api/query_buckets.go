package main

import "time"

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

// loadZone resolves an IANA zone name; the empty string means UTC.
func loadZone(name string) (*time.Location, error) {
	return nil, nil
}

// bucketBounds returns ascending boundaries b0..bn with b0 <= from and bn >= to.
func bucketBounds(from, to time.Time, width time.Duration, loc *time.Location) []time.Time {
	return nil
}

// chooseWidth returns the smallest width in bucketWidths whose bucket count fits maxPoints.
func chooseWidth(from, to time.Time, maxPoints int, loc *time.Location) (time.Duration, bool) {
	return 0, false
}

// gapBefore reports whether cur is separated from prev by more than the larger of minGap and prevBucketLen.
func gapBefore(prev, cur time.Time, prevBucketLen time.Duration) bool {
	return false
}
