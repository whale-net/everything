//go:build integration

package schema_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/leaflab/migrate/schema"
	"github.com/whale-net/everything/libs/go/dbtest"
	"github.com/whale-net/everything/libs/go/migrate"
)

// TestSupportAccessMigrationUpgradeAppendOnly upgrades a populated database
// through the support-access migration: the tables start empty, expiry is
// forced to 60 minutes, the three audit tables refuse UPDATE/DELETE, and down
// removes the schema again.
func TestSupportAccessMigrationUpgradeAppendOnly(t *testing.T) {
	ctx := context.Background()
	pg := dbtest.NewPostgres(ctx, t, dbtest.Options{Image: timescaleImage})
	db, err := sql.Open("pgx", pg.ConnString)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	runner := migrate.NewRunner(db, schema.Migrations, schema.Dir)
	latest, err := runner.LatestVersion()
	require.NoError(t, err)
	require.GreaterOrEqual(t, latest, uint(45))

	// Migrate to the step before support_access, seed existing data, then
	// apply the derived head so no existing request/data changes on upgrade.
	require.NoError(t, runner.Migrate(44))
	for _, tbl := range []string{"support_access", "support_access_end", "support_access_view", "support_trail_opened"} {
		assert.False(t, tableExists(t, db, tbl), "%s exists before migration", tbl)
	}

	var admin, target int64
	require.NoError(t, db.QueryRow(`INSERT INTO leaflab_user (oidc_sub) VALUES ('support-mig-admin')
		RETURNING leaflab_user_id`).Scan(&admin))
	require.NoError(t, db.QueryRow(`INSERT INTO leaflab_user (oidc_sub) VALUES ('support-mig-target')
		RETURNING leaflab_user_id`).Scan(&target))

	require.NoError(t, runner.Migrate(latest))
	for _, tbl := range []string{"support_access", "support_access_end", "support_access_view", "support_trail_opened"} {
		assert.True(t, tableExists(t, db, tbl), "%s exists after migration", tbl)
	}
	var count int
	for _, tbl := range []string{"support_access", "support_access_end", "support_access_view", "support_trail_opened"} {
		require.NoError(t, db.QueryRow(`SELECT count(*) FROM `+tbl).Scan(&count))
		assert.Zero(t, count, "%s has no backfilled rows", tbl)
	}

	t0 := time.Date(2026, 4, 1, 9, 0, 0, 0, time.UTC)
	var accessID int64
	require.NoError(t, db.QueryRow(`
		INSERT INTO support_access
			(admin_leaflab_user_id, target_leaflab_user_id, reason, started_at, expires_at)
		VALUES ($1, $2, 'audit trail', $3, $4)
		RETURNING support_access_id`,
		admin, target, t0, t0.Add(10*time.Minute)).Scan(&accessID))
	var startedAt, expiresAt time.Time
	require.NoError(t, db.QueryRow(`SELECT started_at, expires_at FROM support_access
		WHERE support_access_id = $1`, accessID).Scan(&startedAt, &expiresAt))
	assert.True(t, startedAt.Equal(t0))
	assert.True(t, expiresAt.Equal(t0.Add(60*time.Minute)), "expiry is always start + 60 minutes")

	_, err = db.Exec(`INSERT INTO support_access
		(admin_leaflab_user_id, target_leaflab_user_id, reason, started_at)
		VALUES ($1, $2, '   ', $3)`, admin, target, t0)
	assert.Error(t, err, "empty reason is refused")

	_, err = db.Exec(`UPDATE support_access SET reason = 'changed' WHERE support_access_id = $1`, accessID)
	assert.Error(t, err, "support_access refuses UPDATE")
	_, err = db.Exec(`DELETE FROM support_access WHERE support_access_id = $1`, accessID)
	assert.Error(t, err, "support_access refuses DELETE")

	_, err = db.Exec(`INSERT INTO support_access_end (support_access_id) VALUES ($1)`, accessID)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO support_access_end (support_access_id) VALUES ($1)`, accessID)
	assert.Error(t, err, "an access can only be ended once")
	_, err = db.Exec(`UPDATE support_access_end SET ended_at = NOW() WHERE support_access_id = $1`, accessID)
	assert.Error(t, err, "support_access_end refuses UPDATE")
	_, err = db.Exec(`DELETE FROM support_access_end WHERE support_access_id = $1`, accessID)
	assert.Error(t, err, "support_access_end refuses DELETE")

	_, err = db.Exec(`INSERT INTO support_access_view
		(support_access_id, view_kind, item_id, name) VALUES ($1, 'board', 42, 'Old Name')`, accessID)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO support_access_view
		(support_access_id, view_kind, item_id, name) VALUES ($1, 'board', 42, 'New Name')`, accessID)
	assert.Error(t, err, "repeat view of the same item and kind is unique")
	_, err = db.Exec(`INSERT INTO support_access_view
		(support_access_id, view_kind, item_id, name) VALUES ($1, 'sensor', 42, 'Sensor')`, accessID)
	require.NoError(t, err, "same item id with another kind is allowed")
	_, err = db.Exec(`INSERT INTO support_access_view
		(support_access_id, view_kind, item_id, name) VALUES ($1, 'unknown', 1, 'Bad')`, accessID)
	assert.Error(t, err, "view_kind is limited to board/sensor/location")
	_, err = db.Exec(`UPDATE support_access_view SET name = 'changed' WHERE support_access_id = $1`, accessID)
	assert.Error(t, err, "support_access_view refuses UPDATE")
	_, err = db.Exec(`DELETE FROM support_access_view WHERE support_access_id = $1`, accessID)
	assert.Error(t, err, "support_access_view refuses DELETE")

	_, err = db.Exec(`INSERT INTO support_trail_opened (target_leaflab_user_id, opened_at)
		VALUES ($1, $2)`, target, t0)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO support_trail_opened (target_leaflab_user_id, opened_at)
		VALUES ($1, $2)
		ON CONFLICT (target_leaflab_user_id) DO UPDATE SET opened_at = EXCLUDED.opened_at`,
		target, t0.Add(time.Hour))
	require.NoError(t, err)
	_, err = db.Exec(`DELETE FROM leaflab_user WHERE leaflab_user_id = $1`, target)
	assert.Error(t, err, "deleting a user with support-access rows is restricted")

	var boardRefs int
	require.NoError(t, db.QueryRow(`
		SELECT count(*)
		FROM pg_constraint c
		JOIN pg_class t ON t.oid = c.conrelid
		JOIN pg_class rt ON rt.oid = c.confrelid
		WHERE c.contype = 'f'
		  AND t.relname IN ('support_access', 'support_access_end', 'support_access_view', 'support_trail_opened')
		  AND rt.relname IN ('board', 'region', 'sensor')`).Scan(&boardRefs))
	assert.Zero(t, boardRefs, "no FK from support-access rows to board/location/sensor can cascade them away")

	require.NoError(t, runner.Migrate(44))
	for _, tbl := range []string{"support_access", "support_access_end", "support_access_view", "support_trail_opened"} {
		assert.False(t, tableExists(t, db, tbl), "%s dropped by down migration", tbl)
	}
	require.NoError(t, runner.Migrate(latest))
	for _, tbl := range []string{"support_access", "support_access_end", "support_access_view", "support_trail_opened"} {
		assert.True(t, tableExists(t, db, tbl), "%s restored by up migration", tbl)
	}
}
