//go:build integration

package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/whale-net/everything/leaflab/api/proto"
)

func insertQuerySensorFixture(t *testing.T, ctx context.Context, pool *pgxpool.Pool, deviceID, sensorName, sensorTypeName, unit string) (boardID, sensorID int64) {
	t.Helper()

	err := pool.QueryRow(ctx, `
		INSERT INTO board (device_id) VALUES ($1)
		ON CONFLICT (device_id) DO UPDATE SET device_id = EXCLUDED.device_id
		RETURNING board_id
	`, deviceID).Scan(&boardID)
	require.NoError(t, err, "insert board fixture")

	var sensorTypeID int64
	err = pool.QueryRow(ctx, `
		INSERT INTO sensor_type (name, default_unit) VALUES ($1, $2)
		ON CONFLICT (name) DO UPDATE SET name = EXCLUDED.name
		RETURNING sensor_type_id
	`, sensorTypeName, unit).Scan(&sensorTypeID)
	require.NoError(t, err, "insert sensor_type fixture")

	err = pool.QueryRow(ctx, `
		INSERT INTO sensor (board_id, sensor_type_id, name, unit)
		VALUES ($1, $2, $3, $4)
		RETURNING sensor_id
	`, boardID, sensorTypeID, sensorName, unit).Scan(&sensorID)
	require.NoError(t, err, "insert sensor fixture")
	return boardID, sensorID
}

func insertQueryReading(t *testing.T, ctx context.Context, pool *pgxpool.Pool, sensorID int64, recordedAt time.Time, value float64, valid bool) {
	t.Helper()
	_, err := pool.Exec(ctx, `
		INSERT INTO sensor_reading (sensor_id, recorded_at, value, valid, uptime_s)
		VALUES ($1, $2, $3, $4, 0)
	`, sensorID, recordedAt, value, valid)
	require.NoError(t, err, "insert sensor_reading fixture")
}

func TestQuerySensors_CurrentNameFallbackAndUnknownOmitted(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	repo := NewRepository(pool)

	boardID, renamedID := insertQuerySensorFixture(t, ctx, pool, "qr-board-1", "raw-name-1", "temperature", "degC")
	_, err := pool.Exec(ctx, `
		INSERT INTO sensor_name_history (sensor_id, name, valid_from, valid_to)
		VALUES ($1, 'old-name', NOW() - INTERVAL '2 days', NOW() - INTERVAL '1 day'),
		       ($1, 'current-name', NOW() - INTERVAL '1 day', NULL)
	`, renamedID)
	require.NoError(t, err)

	_, fallbackID := insertQuerySensorFixture(t, ctx, pool, "qr-board-1", "raw-fallback", "humidity", "pct")

	empty, err := repo.QuerySensors(ctx, nil)
	require.NoError(t, err)
	assert.Empty(t, empty)

	got, err := repo.QuerySensors(ctx, []int64{fallbackID, 999999, renamedID})
	require.NoError(t, err)
	require.Len(t, got, 2)

	assert.Equal(t, querySensor{
		SensorID:   renamedID,
		BoardID:    boardID,
		BoardName:  "qr-board-1",
		Name:       "current-name",
		SensorType: "temperature",
		Unit:       "degC",
	}, got[0])
	assert.Equal(t, querySensor{
		SensorID:   fallbackID,
		BoardID:    boardID,
		BoardName:  "qr-board-1",
		Name:       "raw-fallback",
		SensorType: "humidity",
		Unit:       "pct",
	}, got[1])
}

func TestQueryRepository_RangeBoundsInvalidAndLimit(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	repo := NewRepository(pool)

	_, sensorID := insertQuerySensorFixture(t, ctx, pool, "qr-board-2", "temp-1", "temperature", "degC")

	from := time.Date(2026, 1, 10, 0, 0, 0, 0, time.UTC)
	to := from.Add(3 * time.Hour)

	// Outside range: before from and exactly at to (end exclusive).
	insertQueryReading(t, ctx, pool, sensorID, from.Add(-time.Second), 99.0, true)
	insertQueryReading(t, ctx, pool, sensorID, to, 88.0, true)
	insertQueryReading(t, ctx, pool, sensorID, to, 77.0, false)

	// Inside range: start inclusive, plus invalid readings.
	insertQueryReading(t, ctx, pool, sensorID, from, 20.0, true)
	insertQueryReading(t, ctx, pool, sensorID, from.Add(10*time.Minute), 22.0, true)
	insertQueryReading(t, ctx, pool, sensorID, from.Add(20*time.Minute), -999.0, false)
	insertQueryReading(t, ctx, pool, sensorID, from.Add(30*time.Minute), 24.0, true)
	insertQueryReading(t, ctx, pool, sensorID, from.Add(40*time.Minute), 999.0, false)

	// CountValidReadings respects limit and range bounds.
	capped, err := repo.CountValidReadings(ctx, sensorID, from, to, 2)
	require.NoError(t, err)
	assert.Equal(t, 2, capped)

	uncapped, err := repo.CountValidReadings(ctx, sensorID, from, to, 10)
	require.NoError(t, err)
	assert.Equal(t, 3, uncapped)

	// CountInvalidReadings excludes the invalid reading at `to`.
	invalidCount, err := repo.CountInvalidReadings(ctx, sensorID, from, to)
	require.NoError(t, err)
	assert.Equal(t, uint32(2), invalidCount)

	// RawReadings returns valid readings only in ascending order.
	raw, err := repo.RawReadings(ctx, sensorID, from, to)
	require.NoError(t, err)
	require.Len(t, raw, 3)
	assert.True(t, raw[0].RecordedAt.Equal(from))
	assert.Equal(t, 20.0, raw[0].Value)
	assert.Equal(t, 22.0, raw[1].Value)
	assert.Equal(t, 24.0, raw[2].Value)
}

func TestBucketReadings_EmptyAbsentAndSpikePreserved(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	repo := NewRepository(pool)

	_, sensorID := insertQuerySensorFixture(t, ctx, pool, "qr-board-3", "temp-spike", "temperature", "degC")

	from := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	b1 := from.Add(time.Hour)
	b2 := from.Add(2 * time.Hour)
	to := from.Add(3 * time.Hour)
	bounds := []time.Time{from, b1, b2, to}

	// Bucket 0 [from, b1): steady values plus one high spike and one invalid outlier.
	insertQueryReading(t, ctx, pool, sensorID, from, 10.0, true)
	insertQueryReading(t, ctx, pool, sensorID, from.Add(15*time.Minute), 10.0, true)
	insertQueryReading(t, ctx, pool, sensorID, from.Add(30*time.Minute), 40.0, true)
	insertQueryReading(t, ctx, pool, sensorID, from.Add(45*time.Minute), 1000.0, false)

	// Bucket 1 [b1, b2): only invalid reading -> must produce NO bucket row.
	insertQueryReading(t, ctx, pool, sensorID, b1.Add(10*time.Minute), 5.0, false)

	// Bucket 2 [b2, to): single low spike.
	insertQueryReading(t, ctx, pool, sensorID, b2.Add(5*time.Minute), -3.5, true)

	// Reading exactly at `to` is excluded.
	insertQueryReading(t, ctx, pool, sensorID, to, 123.0, true)

	got, err := repo.BucketReadings(ctx, sensorID, from, to, bounds)
	require.NoError(t, err)
	require.Len(t, got, 2)

	assert.Equal(t, 0, got[0].Index)
	assert.InDelta(t, 20.0, got[0].Avg, 1e-9)
	assert.Equal(t, 10.0, got[0].Min)
	assert.True(t, got[0].MinTime.Equal(from))
	assert.Equal(t, 40.0, got[0].Max)
	assert.True(t, got[0].MaxTime.Equal(from.Add(30*time.Minute)))
	assert.Equal(t, uint32(3), got[0].Count)

	assert.Equal(t, 2, got[1].Index)
	assert.InDelta(t, -3.5, got[1].Avg, 1e-9)
	assert.Equal(t, -3.5, got[1].Min)
	assert.True(t, got[1].MinTime.Equal(b2.Add(5*time.Minute)))
	assert.Equal(t, -3.5, got[1].Max)
	assert.True(t, got[1].MaxTime.Equal(b2.Add(5*time.Minute)))
	assert.Equal(t, uint32(1), got[1].Count)
}

func TestQueryReadings_HistoricalUnitAndTypeChanges(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	repo := NewRepository(pool)
	srv := NewLeafLabAPIServer(repo, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))

	from := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	mid := from.Add(30 * time.Minute)
	to := from.Add(time.Hour)

	// Sensor 1: unit changed mid-range (degC -> degF) -> 2 series.
	_, unitSensorID := insertQuerySensorFixture(t, ctx, pool, "qr-hist-1", "temp-unit", "temperature", "degF")
	var tempTypeID int64
	require.NoError(t, pool.QueryRow(ctx, `SELECT sensor_type_id FROM sensor_type WHERE name = 'temperature'`).Scan(&tempTypeID))
	_, err := pool.Exec(ctx, `DELETE FROM sensor_measure_history WHERE sensor_id = $1`, unitSensorID)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO sensor_measure_history (sensor_id, sensor_type_id, unit, valid_from, valid_to)
		VALUES ($1, $2, 'degC', '-infinity', $3),
		       ($1, $2, 'degF', $3, NULL)
	`, unitSensorID, tempTypeID, mid)
	require.NoError(t, err)
	insertQueryReading(t, ctx, pool, unitSensorID, from.Add(5*time.Minute), 20.0, true)
	insertQueryReading(t, ctx, pool, unitSensorID, from.Add(15*time.Minute), 21.0, true)
	insertQueryReading(t, ctx, pool, unitSensorID, from.Add(10*time.Minute), -99.0, false)
	insertQueryReading(t, ctx, pool, unitSensorID, mid.Add(5*time.Minute), 70.0, true)

	// Sensor 2: type changed mid-range (temperature -> humidity) -> 2 series.
	_, typeSensorID := insertQuerySensorFixture(t, ctx, pool, "qr-hist-1", "repurposed", "humidity", "%RH")
	var humTypeID int64
	require.NoError(t, pool.QueryRow(ctx, `SELECT sensor_type_id FROM sensor_type WHERE name = 'humidity'`).Scan(&humTypeID))
	_, err = pool.Exec(ctx, `DELETE FROM sensor_measure_history WHERE sensor_id = $1`, typeSensorID)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO sensor_measure_history (sensor_id, sensor_type_id, unit, valid_from, valid_to)
		VALUES ($1, $2, 'C', '-infinity', $4),
		       ($1, $3, '%RH', $4, NULL)
	`, typeSensorID, tempTypeID, humTypeID, mid)
	require.NoError(t, err)
	insertQueryReading(t, ctx, pool, typeSensorID, from.Add(5*time.Minute), 22.0, true)
	insertQueryReading(t, ctx, pool, typeSensorID, mid.Add(5*time.Minute), 50.0, true)

	// Sensor 3: mere respelling (C -> degC) -> stays 1 series.
	_, respellID := insertQuerySensorFixture(t, ctx, pool, "qr-hist-1", "temp-respell", "temperature", "degC")
	_, err = pool.Exec(ctx, `DELETE FROM sensor_measure_history WHERE sensor_id = $1`, respellID)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO sensor_measure_history (sensor_id, sensor_type_id, unit, valid_from, valid_to)
		VALUES ($1, $2, 'C', '-infinity', $3),
		       ($1, $2, 'degC', $3, NULL)
	`, respellID, tempTypeID, mid)
	require.NoError(t, err)
	insertQueryReading(t, ctx, pool, respellID, from.Add(5*time.Minute), 18.0, true)
	insertQueryReading(t, ctx, pool, respellID, mid.Add(5*time.Minute), 22.0, true)

	resp, err := srv.QueryReadings(ctx, &pb.QueryReadingsRequest{
		Filter: &pb.ReadingFilter{SensorIds: []int64{unitSensorID, typeSensorID, respellID}},
		From:   timestamppb.New(from),
		To:     timestamppb.New(to),
	})
	require.NoError(t, err)
	require.Len(t, resp.Series, 5)
	assert.Equal(t, uint32(1), resp.ExcludedInvalidCount)

	// Sensor 1: degC then degF
	assert.Equal(t, unitSensorID, resp.Series[0].SensorId)
	assert.Equal(t, "temperature", resp.Series[0].SensorType)
	assert.Equal(t, "degC", resp.Series[0].Unit)
	assert.Equal(t, uint32(1), resp.Series[0].ExcludedInvalidCount)
	require.Len(t, resp.Series[0].Points, 2)
	assert.Equal(t, 20.0, resp.Series[0].Points[0].Average)
	assert.Equal(t, 21.0, resp.Series[0].Points[1].Average)

	assert.Equal(t, unitSensorID, resp.Series[1].SensorId)
	assert.Equal(t, "temperature", resp.Series[1].SensorType)
	assert.Equal(t, "degF", resp.Series[1].Unit)
	assert.Equal(t, uint32(0), resp.Series[1].ExcludedInvalidCount)
	require.Len(t, resp.Series[1].Points, 1)
	assert.Equal(t, 70.0, resp.Series[1].Points[0].Average)

	// Sensor 2: temperature/degC then humidity/pct
	assert.Equal(t, typeSensorID, resp.Series[2].SensorId)
	assert.Equal(t, "temperature", resp.Series[2].SensorType)
	assert.Equal(t, "degC", resp.Series[2].Unit)
	require.Len(t, resp.Series[2].Points, 1)
	assert.Equal(t, 22.0, resp.Series[2].Points[0].Average)

	assert.Equal(t, typeSensorID, resp.Series[3].SensorId)
	assert.Equal(t, "humidity", resp.Series[3].SensorType)
	assert.Equal(t, "pct", resp.Series[3].Unit)
	require.Len(t, resp.Series[3].Points, 1)
	assert.Equal(t, 50.0, resp.Series[3].Points[0].Average)

	// Sensor 3: merged into ONE degC series
	assert.Equal(t, respellID, resp.Series[4].SensorId)
	assert.Equal(t, "temperature", resp.Series[4].SensorType)
	assert.Equal(t, "degC", resp.Series[4].Unit)
	require.Len(t, resp.Series[4].Points, 2)
	assert.Equal(t, 18.0, resp.Series[4].Points[0].Average)
	assert.Equal(t, 22.0, resp.Series[4].Points[1].Average)

	// Bucketed mode across the respelling boundary still produces one merged bucket.
	bresp, err := srv.QueryReadings(ctx, &pb.QueryReadingsRequest{
		Filter:      &pb.ReadingFilter{SensorIds: []int64{respellID}},
		From:        timestamppb.New(from),
		To:          timestamppb.New(to),
		BucketWidth: durationpb.New(time.Hour),
	})
	require.NoError(t, err)
	require.Len(t, bresp.Series, 1)
	require.Len(t, bresp.Series[0].Points, 1)
	assert.InDelta(t, 20.0, bresp.Series[0].Points[0].Average, 1e-9)
	assert.Equal(t, 18.0, bresp.Series[0].Points[0].Min)
	assert.Equal(t, 22.0, bresp.Series[0].Points[0].Max)
	assert.Equal(t, uint32(2), bresp.Series[0].Points[0].Count)
}

func insertQueryRegion(t *testing.T, ctx context.Context, pool *pgxpool.Pool, name string) int64 {
	t.Helper()
	var regionID int64
	err := pool.QueryRow(ctx, `INSERT INTO region (name) VALUES ($1) RETURNING region_id`, name).Scan(&regionID)
	require.NoError(t, err, "insert region fixture")
	return regionID
}

func setRegionParentHistory(t *testing.T, ctx context.Context, pool *pgxpool.Pool, regionID int64, parentID *int64, validFrom time.Time, validTo *time.Time, inferred bool) {
	t.Helper()
	_, err := pool.Exec(ctx, `
		INSERT INTO region_parent_history (region_id, parent_region_id, valid_from, valid_to, inferred)
		VALUES ($1, $2, $3, $4, $5)
	`, regionID, parentID, validFrom, validTo, inferred)
	require.NoError(t, err, "insert region_parent_history fixture")
}

func clearRegionParentHistory(t *testing.T, ctx context.Context, pool *pgxpool.Pool, regionID int64) {
	t.Helper()
	_, err := pool.Exec(ctx, `DELETE FROM region_parent_history WHERE region_id = $1`, regionID)
	require.NoError(t, err, "clear region_parent_history fixture")
}

func insertQueryReadingInRegion(t *testing.T, ctx context.Context, pool *pgxpool.Pool, sensorID int64, regionID *int64, recordedAt time.Time, value float64, valid bool) {
	t.Helper()
	_, err := pool.Exec(ctx, `
		INSERT INTO sensor_reading (sensor_id, region_id, recorded_at, value, valid, uptime_s)
		VALUES ($1, $2, $3, $4, $5, 0)
	`, sensorID, regionID, recordedAt, value, valid)
	require.NoError(t, err, "insert sensor_reading with region fixture")
}

func TestQueryReadings_SensorMovedMidRange(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	repo := NewRepository(pool)
	srv := NewLeafLabAPIServer(repo, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))

	from := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)
	mid := from.Add(30 * time.Minute)
	to := from.Add(time.Hour)

	rA := insertQueryRegion(t, ctx, pool, "move-region-A")
	rB := insertQueryRegion(t, ctx, pool, "move-region-B")
	_, sID := insertQuerySensorFixture(t, ctx, pool, "qr-move-board", "moved-temp", "temperature", "degC")
	// Set current sensor region to B; readings in A must still appear when querying A.
	_, err := pool.Exec(ctx, `UPDATE sensor SET region_id = $1 WHERE sensor_id = $2`, rB, sID)
	require.NoError(t, err)

	insertQueryReadingInRegion(t, ctx, pool, sID, &rA, from.Add(5*time.Minute), 10.0, true)
	insertQueryReadingInRegion(t, ctx, pool, sID, &rA, from.Add(10*time.Minute), -99.0, false)
	insertQueryReadingInRegion(t, ctx, pool, sID, &rB, mid.Add(5*time.Minute), 20.0, true)
	insertQueryReadingInRegion(t, ctx, pool, sID, &rB, mid.Add(10*time.Minute), 25.0, true)
	insertQueryReadingInRegion(t, ctx, pool, sID, &rB, mid.Add(15*time.Minute), 999.0, false)

	respA, err := srv.QueryReadings(ctx, &pb.QueryReadingsRequest{
		Filter: &pb.ReadingFilter{RegionIds: []int64{rA}},
		From:   timestamppb.New(from),
		To:     timestamppb.New(to),
	})
	require.NoError(t, err)
	assert.False(t, respA.PlacementInferred)
	assert.Equal(t, uint32(1), respA.ExcludedInvalidCount)
	require.Len(t, respA.Series, 1)
	assert.Equal(t, sID, respA.Series[0].SensorId)
	require.Len(t, respA.Series[0].Points, 1)
	assert.Equal(t, 10.0, respA.Series[0].Points[0].Average)

	respB, err := srv.QueryReadings(ctx, &pb.QueryReadingsRequest{
		Filter: &pb.ReadingFilter{RegionIds: []int64{rB}},
		From:   timestamppb.New(from),
		To:     timestamppb.New(to),
	})
	require.NoError(t, err)
	assert.False(t, respB.PlacementInferred)
	assert.Equal(t, uint32(1), respB.ExcludedInvalidCount)
	require.Len(t, respB.Series, 1)
	require.Len(t, respB.Series[0].Points, 2)
	assert.Equal(t, 20.0, respB.Series[0].Points[0].Average)
	assert.Equal(t, 25.0, respB.Series[0].Points[1].Average)

	// Bucketed query on region A must exclude region B readings.
	bRespA, err := srv.QueryReadings(ctx, &pb.QueryReadingsRequest{
		Filter:      &pb.ReadingFilter{RegionIds: []int64{rA}},
		From:        timestamppb.New(from),
		To:          timestamppb.New(to),
		BucketWidth: durationpb.New(time.Hour),
	})
	require.NoError(t, err)
	require.Len(t, bRespA.Series, 1)
	require.Len(t, bRespA.Series[0].Points, 1)
	assert.Equal(t, 10.0, bRespA.Series[0].Points[0].Average)
	assert.Equal(t, uint32(1), bRespA.Series[0].Points[0].Count)
}

func TestQueryReadings_ReparentedLocationAndBoardRegionIgnored(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	repo := NewRepository(pool)
	srv := NewLeafLabAPIServer(repo, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))

	from := time.Date(2026, 4, 2, 0, 0, 0, 0, time.UTC)
	mid := from.Add(30 * time.Minute)
	to := from.Add(time.Hour)

	parentOld := insertQueryRegion(t, ctx, pool, "reparent-old")
	parentNew := insertQueryRegion(t, ctx, pool, "reparent-new")
	child := insertQueryRegion(t, ctx, pool, "reparent-child")
	boardOnlyRegion := insertQueryRegion(t, ctx, pool, "board-only-region")

	clearRegionParentHistory(t, ctx, pool, child)
	setRegionParentHistory(t, ctx, pool, child, &parentOld, from.Add(-time.Hour), &mid, false)
	setRegionParentHistory(t, ctx, pool, child, &parentNew, mid, nil, false)

	boardID, sID := insertQuerySensorFixture(t, ctx, pool, "qr-reparent-board", "child-temp", "temperature", "degC")
	_, err := pool.Exec(ctx, `UPDATE board SET region_id = $1 WHERE board_id = $2`, boardOnlyRegion, boardID)
	require.NoError(t, err)

	insertQueryReadingInRegion(t, ctx, pool, sID, &child, from.Add(10*time.Minute), 15.0, true)
	insertQueryReadingInRegion(t, ctx, pool, sID, &child, mid.Add(10*time.Minute), 30.0, true)

	// Old parent sees only the reading before re-parenting.
	oldResp, err := srv.QueryReadings(ctx, &pb.QueryReadingsRequest{
		Filter: &pb.ReadingFilter{RegionIds: []int64{parentOld}},
		From:   timestamppb.New(from),
		To:     timestamppb.New(to),
	})
	require.NoError(t, err)
	assert.False(t, oldResp.PlacementInferred)
	require.Len(t, oldResp.Series, 1)
	require.Len(t, oldResp.Series[0].Points, 1)
	assert.Equal(t, 15.0, oldResp.Series[0].Points[0].Average)

	// New parent sees only the reading after re-parenting.
	newResp, err := srv.QueryReadings(ctx, &pb.QueryReadingsRequest{
		Filter: &pb.ReadingFilter{RegionIds: []int64{parentNew}},
		From:   timestamppb.New(from),
		To:     timestamppb.New(to),
	})
	require.NoError(t, err)
	assert.False(t, newResp.PlacementInferred)
	require.Len(t, newResp.Series, 1)
	require.Len(t, newResp.Series[0].Points, 1)
	assert.Equal(t, 30.0, newResp.Series[0].Points[0].Average)

	// Board's recorded region selects nothing.
	boardRegionResp, err := srv.QueryReadings(ctx, &pb.QueryReadingsRequest{
		Filter: &pb.ReadingFilter{RegionIds: []int64{boardOnlyRegion}},
		From:   timestamppb.New(from),
		To:     timestamppb.New(to),
	})
	require.NoError(t, err)
	assert.Empty(t, boardRegionResp.Series)
	assert.False(t, boardRegionResp.PlacementInferred)
}

func TestQueryReadings_AndAcrossFilterKindsAndHistoricalType(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	repo := NewRepository(pool)
	srv := NewLeafLabAPIServer(repo, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))

	from := time.Date(2026, 4, 3, 0, 0, 0, 0, time.UTC)
	mid := from.Add(30 * time.Minute)
	to := from.Add(time.Hour)

	r1 := insertQueryRegion(t, ctx, pool, "and-r1")
	r2 := insertQueryRegion(t, ctx, pool, "and-r2")

	// b1s1: board 1, was temperature in [from, mid) and humidity in [mid, to).
	b1, b1s1 := insertQuerySensorFixture(t, ctx, pool, "qr-and-b1", "b1-repurposed", "humidity", "pct")
	var tempTypeID, humTypeID int64
	require.NoError(t, pool.QueryRow(ctx, `SELECT sensor_type_id FROM sensor_type WHERE name = 'temperature'`).Scan(&tempTypeID))
	require.NoError(t, pool.QueryRow(ctx, `SELECT sensor_type_id FROM sensor_type WHERE name = 'humidity'`).Scan(&humTypeID))
	_, err := pool.Exec(ctx, `DELETE FROM sensor_measure_history WHERE sensor_id = $1`, b1s1)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO sensor_measure_history (sensor_id, sensor_type_id, unit, valid_from, valid_to)
		VALUES ($1, $2, 'degC', '-infinity', $4),
		       ($1, $3, 'pct', $4, NULL)
	`, b1s1, tempTypeID, humTypeID, mid)
	require.NoError(t, err)
	insertQueryReadingInRegion(t, ctx, pool, b1s1, &r1, from.Add(5*time.Minute), 21.0, true)
	insertQueryReadingInRegion(t, ctx, pool, b1s1, &r1, mid.Add(5*time.Minute), 55.0, true)

	// b2s2: board 2, temperature in r1 (should be excluded by board_ids=[b1]).
	_, b2s2 := insertQuerySensorFixture(t, ctx, pool, "qr-and-b2", "b2-temp", "temperature", "degC")
	insertQueryReadingInRegion(t, ctx, pool, b2s2, &r1, from.Add(5*time.Minute), 25.0, true)

	// b1s3: board 1, temperature in r2 (should be excluded by region_ids=[r1]).
	_, b1s3 := insertQuerySensorFixture(t, ctx, pool, "qr-and-b1", "b1-temp-r2", "temperature", "degC")
	insertQueryReadingInRegion(t, ctx, pool, b1s3, &r2, from.Add(5*time.Minute), 19.0, true)

	// Filter: region r1 AND board b1 AND type temperature -> only b1s1's [from, mid) reading.
	resp, err := srv.QueryReadings(ctx, &pb.QueryReadingsRequest{
		Filter: &pb.ReadingFilter{
			RegionIds:   []int64{r1},
			BoardIds:    []int64{b1},
			SensorTypes: []string{"temperature"},
		},
		From: timestamppb.New(from),
		To:   timestamppb.New(to),
	})
	require.NoError(t, err)
	require.Len(t, resp.Series, 1)
	assert.Equal(t, b1s1, resp.Series[0].SensorId)
	assert.Equal(t, "temperature", resp.Series[0].SensorType)
	assert.Equal(t, "degC", resp.Series[0].Unit)
	require.Len(t, resp.Series[0].Points, 1)
	assert.Equal(t, 21.0, resp.Series[0].Points[0].Average)

	// OR within region_ids=[r1, r2] AND board_ids=[b1] AND sensor_types=[temperature] -> b1s1 + b1s3.
	orResp, err := srv.QueryReadings(ctx, &pb.QueryReadingsRequest{
		Filter: &pb.ReadingFilter{
			RegionIds:   []int64{r1, r2},
			BoardIds:    []int64{b1},
			SensorTypes: []string{"temperature"},
		},
		From: timestamppb.New(from),
		To:   timestamppb.New(to),
	})
	require.NoError(t, err)
	require.Len(t, orResp.Series, 2)
	assert.Equal(t, b1s1, orResp.Series[0].SensorId)
	assert.Equal(t, b1s3, orResp.Series[1].SensorId)
}

func TestQueryReadings_NestedThreeDeepAndPlacementInferred(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	repo := NewRepository(pool)
	srv := NewLeafLabAPIServer(repo, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))

	from := time.Date(2026, 4, 4, 0, 0, 0, 0, time.UTC)
	mid := from.Add(30 * time.Minute)
	to := from.Add(time.Hour)

	gp := insertQueryRegion(t, ctx, pool, "deep-gp")
	parent := insertQueryRegion(t, ctx, pool, "deep-parent")
	child := insertQueryRegion(t, ctx, pool, "deep-child")

	// parent -> gp is inferred before mid, exact after mid.
	clearRegionParentHistory(t, ctx, pool, parent)
	setRegionParentHistory(t, ctx, pool, parent, &gp, from.Add(-time.Hour), &mid, true)
	setRegionParentHistory(t, ctx, pool, parent, &gp, mid, nil, false)

	// child -> parent is exact for the whole range.
	clearRegionParentHistory(t, ctx, pool, child)
	setRegionParentHistory(t, ctx, pool, child, &parent, from.Add(-time.Hour), nil, false)

	_, sID := insertQuerySensorFixture(t, ctx, pool, "qr-deep-board", "deep-temp", "temperature", "degC")
	// Reading only in the exact half (after mid): placement_inferred must be FALSE.
	insertQueryReadingInRegion(t, ctx, pool, sID, &child, mid.Add(10*time.Minute), 24.0, true)

	exactResp, err := srv.QueryReadings(ctx, &pb.QueryReadingsRequest{
		Filter: &pb.ReadingFilter{RegionIds: []int64{gp}},
		From:   timestamppb.New(from),
		To:     timestamppb.New(to),
	})
	require.NoError(t, err)
	assert.False(t, exactResp.PlacementInferred)
	require.Len(t, exactResp.Series, 1)
	require.Len(t, exactResp.Series[0].Points, 1)
	assert.Equal(t, 24.0, exactResp.Series[0].Points[0].Average)

	// Add a reading in the inferred half (before mid): gp now relies on the inferred row.
	insertQueryReadingInRegion(t, ctx, pool, sID, &child, from.Add(10*time.Minute), 18.0, true)

	inferredResp, err := srv.QueryReadings(ctx, &pb.QueryReadingsRequest{
		Filter: &pb.ReadingFilter{RegionIds: []int64{gp}},
		From:   timestamppb.New(from),
		To:     timestamppb.New(to),
	})
	require.NoError(t, err)
	assert.True(t, inferredResp.PlacementInferred)
	require.Len(t, inferredResp.Series, 1)
	require.Len(t, inferredResp.Series[0].Points, 2)

	// Querying parent directly does NOT traverse the inferred parent->gp link -> FALSE.
	parentResp, err := srv.QueryReadings(ctx, &pb.QueryReadingsRequest{
		Filter: &pb.ReadingFilter{RegionIds: []int64{parent}},
		From:   timestamppb.New(from),
		To:     timestamppb.New(to),
	})
	require.NoError(t, err)
	assert.False(t, parentResp.PlacementInferred)
	require.Len(t, parentResp.Series, 1)
	require.Len(t, parentResp.Series[0].Points, 2)

	// Querying both gp and child provides an exact anchor for child -> FALSE.
	bothResp, err := srv.QueryReadings(ctx, &pb.QueryReadingsRequest{
		Filter: &pb.ReadingFilter{RegionIds: []int64{gp, child}},
		From:   timestamppb.New(from),
		To:     timestamppb.New(to),
	})
	require.NoError(t, err)
	assert.False(t, bothResp.PlacementInferred)
	require.Len(t, bothResp.Series, 1)
	require.Len(t, bothResp.Series[0].Points, 2)
}

func TestQueryReadings_GroupingAverageAndExtremes(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	repo := NewRepository(pool)
	srv := NewLeafLabAPIServer(repo, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))

	from := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	to := from.Add(3 * time.Hour)

	_, s1 := insertQuerySensorFixture(t, ctx, pool, "qr-avg-b1", "dense-temp", "temperature", "degC")
	_, s2 := insertQuerySensorFixture(t, ctx, pool, "qr-avg-b2", "sparse-temp", "temperature", "C")

	// Bucket 0 [00:00, 01:00): s1 has 10 readings of 10.0; s2 has 1 reading of 20.0.
	// Equal-weight average of sensor means = (10 + 20) / 2 = 15.0 (NOT (100+20)/11).
	for i := 0; i < 10; i++ {
		insertQueryReading(t, ctx, pool, s1, from.Add(time.Duration(i)*time.Minute), 10.0, true)
	}
	s2MaxTime := from.Add(25 * time.Minute)
	insertQueryReading(t, ctx, pool, s2, s2MaxTime, 20.0, true)

	// Bucket 1 [01:00, 02:00): empty -> no point.
	// Bucket 2 [02:00, 03:00): only s1 reading -> sensor_count = 1.
	b2Time := from.Add(2*time.Hour + 10*time.Minute)
	insertQueryReading(t, ctx, pool, s1, b2Time, 30.0, true)

	resp, err := srv.QueryReadings(ctx, &pb.QueryReadingsRequest{
		Filter:      &pb.ReadingFilter{SensorIds: []int64{s1, s2}},
		From:        timestamppb.New(from),
		To:          timestamppb.New(to),
		BucketWidth: durationpb.New(time.Hour),
		Grouping:    pb.Grouping_GROUPING_AVERAGE,
	})
	require.NoError(t, err)
	assert.False(t, resp.KeptApart)
	require.Len(t, resp.Series, 1)

	series := resp.Series[0]
	assert.Equal(t, "temperature average (degC)", series.Label)
	assert.Equal(t, int64(0), series.SensorId)
	assert.Equal(t, int64(0), series.BoardId)
	assert.Equal(t, "temperature", series.SensorType)
	assert.Equal(t, "degC", series.Unit)
	require.Len(t, series.Points, 2)

	p0 := series.Points[0]
	assert.InDelta(t, 15.0, p0.Average, 1e-9)
	assert.Equal(t, 10.0, p0.Min)
	assert.True(t, p0.MinTime.AsTime().Equal(from))
	assert.Equal(t, s1, p0.MinSensorId)
	assert.Equal(t, "dense-temp", p0.MinSensorLabel)
	assert.Equal(t, 20.0, p0.Max)
	assert.True(t, p0.MaxTime.AsTime().Equal(s2MaxTime))
	assert.Equal(t, s2, p0.MaxSensorId)
	assert.Equal(t, "sparse-temp", p0.MaxSensorLabel)
	assert.Equal(t, uint32(11), p0.Count)
	assert.Equal(t, uint32(2), p0.SensorCount)

	p1 := series.Points[1]
	assert.True(t, p1.Time.AsTime().Equal(from.Add(2*time.Hour)))
	assert.True(t, p1.GapBefore)
	assert.InDelta(t, 30.0, p1.Average, 1e-9)
	assert.Equal(t, uint32(1), p1.Count)
	assert.Equal(t, uint32(1), p1.SensorCount)
	assert.Equal(t, s1, p1.MinSensorId)
	assert.Equal(t, "dense-temp", p1.MinSensorLabel)
	assert.True(t, p1.MinTime.AsTime().Equal(b2Time))
}

func TestQueryReadings_GroupingAverage_IncompatibleAndUnknownUnitsKeptApart(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	repo := NewRepository(pool)
	srv := NewLeafLabAPIServer(repo, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))

	from := time.Date(2026, 5, 2, 0, 0, 0, 0, time.UTC)
	to := from.Add(time.Hour)

	_, sC := insertQuerySensorFixture(t, ctx, pool, "qr-apart-b1", "temp-c", "temperature", "degC")
	_, sF := insertQuerySensorFixture(t, ctx, pool, "qr-apart-b1", "temp-f", "temperature", "degF")
	_, sU1 := insertQuerySensorFixture(t, ctx, pool, "qr-apart-b1", "temp-u1", "temperature", "flurb")
	_, sU2 := insertQuerySensorFixture(t, ctx, pool, "qr-apart-b1", "temp-u2", "temperature", "flurb")

	insertQueryReading(t, ctx, pool, sC, from.Add(5*time.Minute), 20.0, true)
	insertQueryReading(t, ctx, pool, sF, from.Add(5*time.Minute), 68.0, true)
	insertQueryReading(t, ctx, pool, sU1, from.Add(5*time.Minute), 1.0, true)
	insertQueryReading(t, ctx, pool, sU2, from.Add(5*time.Minute), 2.0, true)

	resp, err := srv.QueryReadings(ctx, &pb.QueryReadingsRequest{
		Filter:   &pb.ReadingFilter{SensorIds: []int64{sC, sF, sU1, sU2}},
		From:     timestamppb.New(from),
		To:       timestamppb.New(to),
		Grouping: pb.Grouping_GROUPING_AVERAGE,
	})
	require.NoError(t, err)
	assert.True(t, resp.KeptApart)
	require.Len(t, resp.Series, 4)

	assert.Equal(t, "temperature average (degC)", resp.Series[0].Label)
	assert.Equal(t, "temperature average (degF)", resp.Series[1].Label)
	assert.Equal(t, "temperature average (flurb)", resp.Series[2].Label)
	assert.Equal(t, "temperature average (flurb)", resp.Series[3].Label)
}

func TestQueryReadings_WholePeriod_SkewedFixtureAndEmpty(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	repo := NewRepository(pool)
	srv := NewLeafLabAPIServer(repo, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))

	from := time.Date(2026, 5, 3, 0, 0, 0, 0, time.UTC)
	to := from.Add(2 * time.Hour)

	_, sID := insertQuerySensorFixture(t, ctx, pool, "qr-wp-b1", "skewed-temp", "temperature", "degC")
	_, emptyID := insertQuerySensorFixture(t, ctx, pool, "qr-wp-b1", "empty-temp", "temperature", "degC")

	// Hour 0: 1 reading of 100.0
	maxTime := from.Add(10 * time.Minute)
	insertQueryReading(t, ctx, pool, sID, maxTime, 100.0, true)
	// Hour 1: 9 readings of 10.0
	minTime := from.Add(time.Hour + 5*time.Minute)
	for i := 0; i < 9; i++ {
		insertQueryReading(t, ctx, pool, sID, minTime.Add(time.Duration(i)*time.Minute), 10.0, true)
	}

	// Whole-period average of readings = (100 + 9*10) / 10 = 19.0
	// (Mean of 1h buckets would be (100 + 10) / 2 = 55.0.)
	resp, err := srv.QueryReadings(ctx, &pb.QueryReadingsRequest{
		Filter:      &pb.ReadingFilter{SensorIds: []int64{sID}},
		From:        timestamppb.New(from),
		To:          timestamppb.New(to),
		WholePeriod: true,
	})
	require.NoError(t, err)
	assert.Nil(t, resp.BucketWidth)
	require.Len(t, resp.Series, 1)
	require.Len(t, resp.Series[0].Points, 1)
	pt := resp.Series[0].Points[0]
	assert.True(t, pt.Time.AsTime().Equal(from))
	assert.InDelta(t, 19.0, pt.Average, 1e-9)
	assert.Greater(t, 55.0-pt.Average, 1.0)
	assert.Equal(t, 10.0, pt.Min)
	assert.True(t, pt.MinTime.AsTime().Equal(minTime))
	assert.Equal(t, sID, pt.MinSensorId)
	assert.Equal(t, "skewed-temp", pt.MinSensorLabel)
	assert.Equal(t, 100.0, pt.Max)
	assert.True(t, pt.MaxTime.AsTime().Equal(maxTime))
	assert.Equal(t, sID, pt.MaxSensorId)
	assert.Equal(t, "skewed-temp", pt.MaxSensorLabel)
	assert.Equal(t, uint32(10), pt.Count)

	// Empty sensor with whole_period returns no points, never a zero.
	emptyResp, err := srv.QueryReadings(ctx, &pb.QueryReadingsRequest{
		Filter:      &pb.ReadingFilter{SensorIds: []int64{emptyID}},
		From:        timestamppb.New(from),
		To:          timestamppb.New(to),
		WholePeriod: true,
	})
	require.NoError(t, err)
	require.Len(t, emptyResp.Series, 1)
	assert.Empty(t, emptyResp.Series[0].Points)

	// Empty sensor with GROUPING_AVERAGE returns no series, never a zero.
	emptyAvgResp, err := srv.QueryReadings(ctx, &pb.QueryReadingsRequest{
		Filter:      &pb.ReadingFilter{SensorIds: []int64{emptyID}},
		From:        timestamppb.New(from),
		To:          timestamppb.New(to),
		Grouping:    pb.Grouping_GROUPING_AVERAGE,
		WholePeriod: true,
	})
	require.NoError(t, err)
	assert.False(t, emptyAvgResp.KeptApart)
	assert.Empty(t, emptyAvgResp.Series)
}

func TestQueryReadings_SeriesIdentityAndReadingLocations(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	repo := NewRepository(pool)
	srv := NewLeafLabAPIServer(repo, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))

	from := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	to := from.Add(2 * time.Hour)

	rRoot := insertQueryRegion(t, ctx, pool, "loc-root")
	rB := insertQueryRegion(t, ctx, pool, "loc-B")
	rA := insertQueryRegion(t, ctx, pool, "loc-A")
	_, err := pool.Exec(ctx, `UPDATE region SET parent_region_id = $1 WHERE region_id = $2`, rRoot, rA)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `UPDATE region SET parent_region_id = $1 WHERE region_id = $2`, rRoot, rB)
	require.NoError(t, err)

	bID, sMoved := insertQuerySensorFixture(t, ctx, pool, "qr-loc-board", "moved-probe", "temperature", "degC")
	_, sUnplaced := insertQuerySensorFixture(t, ctx, pool, "qr-loc-board", "unplaced-probe", "temperature", "degC")
	_, err = pool.Exec(ctx, `UPDATE board SET name = $1 WHERE board_id = $2`, "Bench Board", bID)
	require.NoError(t, err)
	// Current placement is rB, but earlier readings were taken in rA.
	_, err = pool.Exec(ctx, `UPDATE sensor SET region_id = $1 WHERE sensor_id = $2`, rB, sMoved)
	require.NoError(t, err)

	insertQueryReadingInRegion(t, ctx, pool, sMoved, &rA, from.Add(10*time.Minute), 18.0, true)
	insertQueryReadingInRegion(t, ctx, pool, sMoved, &rB, from.Add(70*time.Minute), 22.0, true)
	insertQueryReadingInRegion(t, ctx, pool, sUnplaced, nil, from.Add(15*time.Minute), 19.0, true)

	// Query filtered to rA only: moved sensor must retain rA's path (not current rB).
	respA, err := srv.QueryReadings(ctx, &pb.QueryReadingsRequest{
		Filter: &pb.ReadingFilter{RegionIds: []int64{rA}},
		From:   timestamppb.New(from),
		To:     timestamppb.New(to),
	})
	require.NoError(t, err)
	require.Len(t, respA.Series, 1)
	assert.Equal(t, "moved-probe", respA.Series[0].SensorName)
	assert.Equal(t, "Bench Board", respA.Series[0].BoardName)
	assert.Equal(t, []string{"loc-root / loc-A"}, respA.Series[0].LocationPaths)

	// Unfiltered query over full range: moved sensor lists both distinct paths sorted; unplaced is empty.
	respAll, err := srv.QueryReadings(ctx, &pb.QueryReadingsRequest{
		Filter: &pb.ReadingFilter{SensorIds: []int64{sMoved, sUnplaced}},
		From:   timestamppb.New(from),
		To:     timestamppb.New(to),
	})
	require.NoError(t, err)
	require.Len(t, respAll.Series, 2)
	byID := map[int64]*pb.ReadingSeries{}
	for _, s := range respAll.Series {
		byID[s.SensorId] = s
	}
	assert.Equal(t, []string{"loc-root / loc-A", "loc-root / loc-B"}, byID[sMoved].LocationPaths)
	assert.Empty(t, byID[sUnplaced].LocationPaths)
}

func TestQueryReadings_SeriesPaging_IntegrationOverMaxSeries(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	repo := NewRepository(pool)
	srv := NewLeafLabAPIServer(repo, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))

	from := time.Date(2026, 6, 2, 0, 0, 0, 0, time.UTC)
	to := from.Add(time.Hour)
	total := maxSeries + 5

	var bID int64
	for i := 1; i <= total; i++ {
		id, sID := insertQuerySensorFixture(t, ctx, pool, "qr-page-board", fmt.Sprintf("p-%03d", i), "temperature", "degC")
		bID = id
		insertQueryReading(t, ctx, pool, sID, from.Add(time.Minute), float64(i), true)
	}

	// Unpaged request > maxSeries must still fail.
	_, err := srv.QueryReadings(ctx, &pb.QueryReadingsRequest{
		Filter: &pb.ReadingFilter{BoardIds: []int64{bID}},
		From:   timestamppb.New(from),
		To:     timestamppb.New(to),
	})
	require.Error(t, err)
	assert.Equal(t, codes.InvalidArgument, status.Code(err))

	// Paged walk returns every sensor exactly once.
	seen := make(map[int64]bool, total)
	token := ""
	for {
		resp, err := srv.QueryReadings(ctx, &pb.QueryReadingsRequest{
			Filter:    &pb.ReadingFilter{BoardIds: []int64{bID}},
			From:      timestamppb.New(from),
			To:        timestamppb.New(to),
			PageSize:  40,
			PageToken: token,
		})
		require.NoError(t, err)
		assert.Equal(t, uint32(total), resp.TotalSeriesCount)
		for _, s := range resp.Series {
			assert.False(t, seen[s.SensorId])
			seen[s.SensorId] = true
		}
		if resp.NextPageToken == "" {
			break
		}
		token = resp.NextPageToken
	}
	assert.Len(t, seen, total)
}
