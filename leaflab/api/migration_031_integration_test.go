//go:build integration

// Migration 031 up and down against a board that already has sensors.
package main

import (
	"context"
	"database/sql"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/leaflab/migrate/schema"
	"github.com/whale-net/everything/libs/go/dbtest"
	"github.com/whale-net/everything/libs/go/migrate"
)

func TestMigration031_UpDownPreservesSensors(t *testing.T) {
	ctx := context.Background()
	db := dbtest.NewPostgres(ctx, t, dbtest.Options{Image: leaflabTimescaleImage})
	sqlDB, err := sql.Open("pgx", db.ConnString)
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	runner := migrate.NewRunner(sqlDB, schema.Migrations, schema.Dir)
	require.NoError(t, runner.Migrate(30))

	boardID := seedBoard(t, db.Pool, "migration-031")
	insert := `
		INSERT INTO sensor (board_id, sensor_type_id, name, unit)
		VALUES ($1, (SELECT sensor_type_id FROM sensor_type WHERE name = 'temperature'), 'probe', 'C')
		RETURNING sensor_id`
	var first, second int64
	require.NoError(t, db.Pool.QueryRow(ctx, insert, boardID).Scan(&first))

	require.NoError(t, runner.Migrate(31))
	var holds bool
	require.NoError(t, db.Pool.QueryRow(ctx, `SELECT holds_name FROM sensor WHERE sensor_id = $1`, first).Scan(&holds))
	assert.True(t, holds, "existing sensors keep their names")

	require.Error(t, db.Pool.QueryRow(ctx, insert, boardID).Scan(&second), "two holders of one name")
	_, err = db.Pool.Exec(ctx, `UPDATE sensor SET holds_name = FALSE WHERE sensor_id = $1`, first)
	require.NoError(t, err)
	require.NoError(t, db.Pool.QueryRow(ctx, insert, boardID).Scan(&second), "a displaced name is free")

	require.NoError(t, runner.Steps(-1))
	var distinct int
	require.NoError(t, db.Pool.QueryRow(ctx,
		`SELECT COUNT(DISTINCT name) FROM sensor WHERE board_id = $1`, boardID).Scan(&distinct))
	assert.Equal(t, 2, distinct)

	require.NoError(t, runner.Up())
	latest, err := runner.LatestVersion()
	require.NoError(t, err)
	version, dirty, err := runner.Version()
	require.NoError(t, err)
	assert.False(t, dirty)
	assert.Equal(t, latest, version)
}
