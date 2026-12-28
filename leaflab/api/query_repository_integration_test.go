//go:build integration

package main

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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
		Name:       "current-name",
		SensorType: "temperature",
		Unit:       "degC",
	}, got[0])
	assert.Equal(t, querySensor{
		SensorID:   fallbackID,
		BoardID:    boardID,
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
	assert.Equal(t, 40.0, got[0].Max)
	assert.Equal(t, uint32(3), got[0].Count)

	assert.Equal(t, 2, got[1].Index)
	assert.InDelta(t, -3.5, got[1].Avg, 1e-9)
	assert.Equal(t, -3.5, got[1].Min)
	assert.Equal(t, -3.5, got[1].Max)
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
