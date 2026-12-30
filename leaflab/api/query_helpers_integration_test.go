//go:build integration

package main

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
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
