//go:build integration

package main

import (
	"context"
	"io"
	"log/slog"
	"math"
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/whale-net/everything/leaflab/api/proto"
)

func TestQueryReadings_YearPerf(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	repo := NewRepository(pool)
	srv := NewLeafLabAPIServer(repo, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))

	_, sensorID := insertQuerySensorFixture(t, ctx, pool, "perf-board-1", "perf-temp", "temperature", "degC")

	const totalRows = 365 * 24 * 60 // 525,600: one reading per minute for a year
	from := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	to := from.Add(365 * 24 * time.Hour)

	_, err := pool.Exec(ctx, `
		INSERT INTO sensor_reading (sensor_id, value, valid, uptime_s, recorded_at)
		SELECT $1, 20.0 + (i % 100) * 0.1, TRUE, i, $2::timestamptz + (i * interval '60 seconds')
		FROM generate_series(0, $3::int - 1) AS s(i)
	`, sensorID, from, totalRows)
	require.NoError(t, err, "bulk insert year of readings")

	_, err = pool.Exec(ctx, `ANALYZE sensor_reading`)
	require.NoError(t, err, "analyze sensor_reading")

	req := &pb.QueryReadingsRequest{
		Filter:    &pb.ReadingFilter{SensorIds: []int64{sensorID}},
		From:      timestamppb.New(from),
		To:        timestamppb.New(to),
		MaxPoints: 2000,
	}

	ownedCtx := ownedFixturesCtx(t, pool)
	const runs = 20
	durations := make([]time.Duration, runs)
	var lastResp *pb.QueryReadingsResponse
	for i := 0; i < runs; i++ {
		start := time.Now()
		resp, err := srv.QueryReadings(ownedCtx, req)
		durations[i] = time.Since(start)
		require.NoError(t, err, "QueryReadings run %d", i+1)
		lastResp = resp
	}

	require.Len(t, lastResp.Series, 1)
	require.NotNil(t, lastResp.BucketWidth)
	width := lastResp.BucketWidth.AsDuration()
	pts := lastResp.Series[0].Points
	require.NotEmpty(t, pts)
	assert.LessOrEqual(t, len(pts), 2000)

	// First and last buckets must cover the whole year [from, to).
	assert.True(t, pts[0].Time.AsTime().Equal(from),
		"first point %v should start at %v", pts[0].Time.AsTime(), from)
	wantLastStart := to.Add(-width)
	assert.True(t, pts[len(pts)-1].Time.AsTime().Equal(wantLastStart),
		"last point %v should start at %v (covering through %v)", pts[len(pts)-1].Time.AsTime(), wantLastStart, to)

	var totalCount uint64
	for _, pt := range pts {
		totalCount += uint64(pt.Count)
	}
	assert.Equal(t, uint64(totalRows), totalCount)

	sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })
	p95Idx := int(math.Ceil(0.95*float64(len(durations)))) - 1
	p95 := durations[p95Idx]

	t.Logf("QueryReadings year perf: p95=%s min=%s max=%s points=%d bucket_width=%s rows=%d",
		p95, durations[0], durations[len(durations)-1], len(pts), width, totalRows)

	assert.Less(t, p95, 2*time.Second, "p95 %s must be under 2s", p95)
}
