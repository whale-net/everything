//go:build integration

package schema_test

import (
	"context"
	"database/sql"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/leaflab/migrate/schema"
	"github.com/whale-net/everything/libs/go/dbtest"
	"github.com/whale-net/everything/libs/go/migrate"
)

// TestSensorChangeMigrations upgrades a database with wiring history through
// migrations 035-037 and back: only the current period gets an address.
func TestSensorChangeMigrations(t *testing.T) {
	ctx := context.Background()
	pg := dbtest.NewPostgres(ctx, t, dbtest.Options{Image: timescaleImage})
	db, err := sql.Open("pgx", pg.ConnString)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	runner := migrate.NewRunner(db, schema.Migrations, schema.Dir)
	require.NoError(t, runner.Migrate(34))

	var sensorID int64
	require.NoError(t, db.QueryRow(`
		WITH b AS (INSERT INTO board (device_id) VALUES ('m035') RETURNING board_id),
		     st AS (INSERT INTO sensor_type (name, default_unit) VALUES ('m035_type', 'x') RETURNING sensor_type_id)
		INSERT INTO sensor (board_id, sensor_type_id, name, unit, i2c_address)
		SELECT board_id, sensor_type_id, 's', 'x', 35 FROM b, st
		RETURNING sensor_id`).Scan(&sensorID))
	_, err = db.Exec(`
		INSERT INTO sensor_hw_history (sensor_id, valid_from, valid_to)
		VALUES ($1, NOW() - INTERVAL '2 days', NOW() - INTERVAL '1 day'),
		       ($1, NOW() - INTERVAL '1 day', NULL)`, sensorID)
	require.NoError(t, err)

	latest, err := runner.LatestVersion()
	require.NoError(t, err)
	require.NoError(t, runner.Migrate(latest))

	var current, closed sql.NullInt32
	require.NoError(t, db.QueryRow(`SELECT i2c_address FROM sensor_hw_history WHERE sensor_id = $1 AND valid_to IS NULL`, sensorID).Scan(&current))
	require.NoError(t, db.QueryRow(`SELECT i2c_address FROM sensor_hw_history WHERE sensor_id = $1 AND valid_to IS NOT NULL`, sensorID).Scan(&closed))
	assert.Equal(t, sql.NullInt32{Int32: 35, Valid: true}, current)
	assert.False(t, closed.Valid)

	require.NoError(t, runner.Migrate(34))
	require.NoError(t, runner.Migrate(latest))
}
