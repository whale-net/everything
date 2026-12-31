//go:build integration

package main

import (
	"context"
	"fmt"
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
	"github.com/whale-net/everything/libs/go/grpcauth"
)

func TestLocationDashboardPerf(t *testing.T) {
	ctx := grpcauth.ContextWithClaims(context.Background(), &grpcauth.Claims{Subject: "dash-perf-user"})
	pool := newLeafLabTestPool(t)
	repo := NewRepository(pool)
	srv := NewLeafLabAPIServer(repo, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))

	const (
		sensorCount     = 20
		days            = 7
		readingsPerDay  = 24 * 60
		readingsPerSens = days * readingsPerDay // 10,080
		totalRows       = sensorCount * readingsPerSens
		pageSize        = uint32(10)
		runs            = 20
	)

	from := time.Date(2025, 6, 1, 0, 0, 0, 0, time.UTC)
	to := from.Add(days * 24 * time.Hour)
	histStart := from.Add(-24 * time.Hour)

	// 3-level nested region hierarchy: top -> mid (2) -> leaf (4).
	topRegion := insertQueryRegion(t, ctx, pool, "dash-perf-top")
	setRegionParentHistory(t, ctx, pool, topRegion, nil, histStart, nil, false)

	leafRegions := make([]int64, 0, 4)
	for m := 0; m < 2; m++ {
		mid := insertQueryRegion(t, ctx, pool, fmt.Sprintf("dash-perf-mid-%d", m))
		_, err := pool.Exec(ctx, `UPDATE region SET parent_region_id = $1 WHERE region_id = $2`, topRegion, mid)
		require.NoError(t, err)
		setRegionParentHistory(t, ctx, pool, mid, &topRegion, histStart, nil, false)
		for l := 0; l < 2; l++ {
			leaf := insertQueryRegion(t, ctx, pool, fmt.Sprintf("dash-perf-leaf-%d-%d", m, l))
			_, err := pool.Exec(ctx, `UPDATE region SET parent_region_id = $1 WHERE region_id = $2`, mid, leaf)
			require.NoError(t, err)
			setRegionParentHistory(t, ctx, pool, leaf, &mid, histStart, nil, false)
			leafRegions = append(leafRegions, leaf)
		}
	}

	// Spread 20 same-type sensors across the 4 leaf regions (5 per leaf).
	for s := 0; s < sensorCount; s++ {
		regionID := leafRegions[s%len(leafRegions)]
		_, sensorID := insertQuerySensorFixture(
			t, ctx, pool,
			fmt.Sprintf("dash-perf-board-%d", s),
			fmt.Sprintf("dash-perf-temp-%d", s),
			"temperature",
			"degC",
		)
		_, err := pool.Exec(ctx, `UPDATE sensor SET region_id = $1 WHERE sensor_id = $2`, regionID, sensorID)
		require.NoError(t, err, "assign sensor %d to region", s)
		_, err = pool.Exec(ctx, `
			INSERT INTO sensor_region_history (sensor_id, region_id, valid_from)
			VALUES ($1, $2, $3)
		`, sensorID, regionID, histStart)
		require.NoError(t, err, "insert sensor_region_history for sensor %d", s)

		_, err = pool.Exec(ctx, `
			INSERT INTO sensor_reading (sensor_id, region_id, value, valid, uptime_s, recorded_at)
			SELECT $1, $2, 20.0 + ((i + $5) % 100) * 0.1, TRUE, i, $3::timestamptz + (i * interval '60 seconds')
			FROM generate_series(0, $4::int - 1) AS g(i)
		`, sensorID, regionID, from, readingsPerSens, s)
		require.NoError(t, err, "bulk insert readings for sensor %d", s)
	}

	_, err := pool.Exec(ctx, `ANALYZE sensor_reading`)
	require.NoError(t, err, "analyze sensor_reading")

	// The reads are scoped to the caller's boards and regions, so the caller claims the fixtures.
	claimAllSeededForSub(t, pool, "dash-perf-user")
	// The fixture readings predate the claim, so the owner needs full history.
	_, err = pool.Exec(ctx, `UPDATE board_owner_history SET full_history = TRUE WHERE valid_to IS NULL`)
	require.NoError(t, err, "grant full history")

	runDashboardReads := func() (total, pagedDur, avgDur, listDur time.Duration, pages, seriesCount, sensorTotal int) {
		startAll := time.Now()

		// 1. All paged QueryReadings calls until next_page_token == "".
		t0 := time.Now()
		token := ""
		for {
			resp, err := srv.QueryReadings(ctx, &pb.QueryReadingsRequest{
				Filter:    &pb.ReadingFilter{RegionIds: []int64{topRegion}},
				From:      timestamppb.New(from),
				To:        timestamppb.New(to),
				MaxPoints: 2000,
				PageSize:  pageSize,
				PageToken: token,
			})
			require.NoError(t, err, "paged QueryReadings (page %d)", pages+1)
			pages++
			seriesCount += len(resp.Series)
			if resp.NextPageToken == "" {
				break
			}
			token = resp.NextPageToken
		}
		pagedDur = time.Since(t0)

		// 2. Separate unpaged GROUPING_AVERAGE QueryReadings call.
		t0 = time.Now()
		avgResp, err := srv.QueryReadings(ctx, &pb.QueryReadingsRequest{
			Filter:    &pb.ReadingFilter{RegionIds: []int64{topRegion}},
			From:      timestamppb.New(from),
			To:        timestamppb.New(to),
			Grouping:  pb.Grouping_GROUPING_AVERAGE,
			MaxPoints: 2000,
		})
		avgDur = time.Since(t0)
		require.NoError(t, err, "GROUPING_AVERAGE QueryReadings")
		require.Len(t, avgResp.Series, 1)

		// 3. ListSensors for the top location.
		t0 = time.Now()
		sensorsResp, err := srv.ListSensors(ctx, &pb.ListSensorsRequest{
			RegionId: &topRegion,
		})
		listDur = time.Since(t0)
		require.NoError(t, err, "ListSensors")
		sensorTotal = len(sensorsResp.Sensors)

		total = time.Since(startAll)
		return total, pagedDur, avgDur, listDur, pages, seriesCount, sensorTotal
	}

	// Warmup iteration (excluded from latency percentiles).
	_, _, _, _, pages, seriesCount, sensorTotal := runDashboardReads()
	require.Equal(t, sensorCount, seriesCount, "expected all %d sensor series across pages", sensorCount)
	require.Equal(t, sensorCount, sensorTotal, "expected ListSensors to return %d sensors", sensorCount)
	require.Equal(t, 2, pages, "expected 2 pages for 20 sensors with page_size=10")

	totals := make([]time.Duration, runs)
	pagedDurs := make([]time.Duration, runs)
	avgDurs := make([]time.Duration, runs)
	listDurs := make([]time.Duration, runs)
	for i := 0; i < runs; i++ {
		totals[i], pagedDurs[i], avgDurs[i], listDurs[i], _, _, _ = runDashboardReads()
	}

	percentile := func(ds []time.Duration, p float64) time.Duration {
		cp := make([]time.Duration, len(ds))
		copy(cp, ds)
		sort.Slice(cp, func(i, j int) bool { return cp[i] < cp[j] })
		idx := int(math.Ceil(p*float64(len(cp)))) - 1
		if idx < 0 {
			idx = 0
		}
		return cp[idx]
	}

	p50 := percentile(totals, 0.50)
	p95 := percentile(totals, 0.95)
	maxTotal := percentile(totals, 1.00)

	t.Logf("Location dashboard perf (%d rows, %d sensors, %d pages, %d runs): p50=%s p95=%s max=%s",
		totalRows, sensorCount, pages, runs, p50, p95, maxTotal)
	t.Logf("Per-call p95 breakdown: paged_query=%s grouping_average=%s list_sensors=%s",
		percentile(pagedDurs, 0.95), percentile(avgDurs, 0.95), percentile(listDurs, 0.95))

	assert.LessOrEqual(t, p95, 3*time.Second, "location dashboard p95 %s must be <= 3s", p95)
}
