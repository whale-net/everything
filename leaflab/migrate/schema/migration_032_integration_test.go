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

// TestSensorHardwareAddressHistoryMigration verifies migration 032 lets two
// sensors of a board keep one hardware address, and that migrating down leaves
// the address only with the sensor holding its name.
func TestSensorHardwareAddressHistoryMigration(t *testing.T) {
	ctx := context.Background()
	pg := dbtest.NewPostgres(ctx, t, dbtest.Options{Image: timescaleImage})
	db, err := sql.Open("pgx", pg.ConnString)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	runner := migrate.NewRunner(db, schema.Migrations, schema.Dir)
	latest, err := runner.LatestVersion()
	require.NoError(t, err)
	require.NoError(t, runner.Migrate(latest))

	var boardID, typeID int64
	require.NoError(t, db.QueryRow(`INSERT INTO board (device_id) VALUES ('m032') RETURNING board_id`).Scan(&boardID))
	require.NoError(t, db.QueryRow(`
		INSERT INTO sensor_type (name, default_unit) VALUES ('m032_type', 'x')
		RETURNING sensor_type_id`).Scan(&typeID))
	insert := func(name string, holds bool) (int64, error) {
		var id int64
		err := db.QueryRow(`
			INSERT INTO sensor (board_id, sensor_type_id, name, unit, i2c_address, holds_name)
			VALUES ($1, $2, $3, 'x', 35, $4) RETURNING sensor_id`,
			boardID, typeID, name, holds).Scan(&id)
		return id, err
	}
	current, err := insert("current", true)
	require.NoError(t, err)
	displaced, err := insert("displaced", false)
	require.NoError(t, err, "a displaced sensor keeps its address")

	address := func(id int64) (a sql.NullInt32) {
		require.NoError(t, db.QueryRow(`SELECT i2c_address FROM sensor WHERE sensor_id = $1`, id).Scan(&a))
		return a
	}

	require.NoError(t, runner.Migrate(32))
	require.NoError(t, runner.Steps(-1))
	assert.Equal(t, sql.NullInt32{Int32: 35, Valid: true}, address(current))
	assert.False(t, address(displaced).Valid)
	_, err = insert("third", true)
	assert.ErrorContains(t, err, "idx_sensor_hw_address")

	require.NoError(t, runner.Migrate(latest))
	_, err = insert("third", true)
	assert.NoError(t, err)
}
