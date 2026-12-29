//go:build integration

package schema_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/leaflab/migrate/schema"
	"github.com/whale-net/everything/libs/go/dbtest"
	"github.com/whale-net/everything/libs/go/migrate"
)

const migration026Sha = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

const migration026Insert = `INSERT INTO firmware_release (build_number, hardware_target,
	trust_anchor_marker, signing_key_slot, image_sha256, payload_size_bytes, payload_sha256,
	git_commit, object_key, registry_artifact_id)
	VALUES ($1, 'esp32', 'marker', 0, $2, 10, $2, 'abc', $3, $4) RETURNING firmware_release_id`

// migration026Objects counts the tables and guard function the migration owns.
func migration026Objects(t *testing.T, db *sql.DB) int {
	t.Helper()
	var n int
	require.NoError(t, db.QueryRow(`SELECT
		(SELECT count(*) FROM information_schema.tables
			WHERE table_name IN ('firmware_release', 'firmware_release_approval')) +
		(SELECT count(*) FROM pg_proc WHERE proname = 'firmware_release_guard')`).Scan(&n))
	return n
}

// migration026Code returns the SQLSTATE of a failed statement.
func migration026Code(t *testing.T, err error) string {
	t.Helper()
	require.Error(t, err)
	var pgErr *pgconn.PgError
	require.True(t, errors.As(err, &pgErr), "not a postgres error: %v", err)
	return pgErr.Code
}

// TestFirmwareReleaseSchema covers migration 026 up and down, release row
// immutability, value checks and the one-pending-approval index.
func TestFirmwareReleaseSchema(t *testing.T) {
	ctx := context.Background()
	pg := dbtest.NewPostgres(ctx, t, dbtest.Options{Image: timescaleImage})
	db, err := sql.Open("pgx", pg.ConnString)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	runner := migrate.NewRunner(db, schema.Migrations, schema.Dir)
	require.NoError(t, runner.Migrate(25))
	require.Zero(t, migration026Objects(t, db))
	require.NoError(t, runner.Migrate(26))
	require.Equal(t, 3, migration026Objects(t, db))

	var releaseID, otherID int64
	require.NoError(t, db.QueryRow(migration026Insert, 1, migration026Sha, "fw/1", "a1").Scan(&releaseID))
	require.NoError(t, db.QueryRow(migration026Insert, 2, migration026Sha, "fw/2", "a2").Scan(&otherID))

	// Every column outside the withdrawal is frozen.
	for _, set := range []string{
		"firmware_release_id = firmware_release_id + 100",
		"build_number = 99",
		"hardware_target = 'other'",
		"trust_anchor_marker = 'other'",
		"signing_key_slot = 1",
		"image_sha256 = repeat('a', 64)",
		"payload_size_bytes = 11",
		"payload_sha256 = repeat('a', 64)",
		"git_commit = 'other'",
		"object_key = 'other'",
		"registry_artifact_id = 'other'",
		"published_at = published_at + interval '1 day'",
	} {
		_, err := db.Exec(`UPDATE firmware_release SET `+set+` WHERE firmware_release_id = $1`, releaseID)
		assert.Equal(t, "23001", migration026Code(t, err), set)
		// Smuggling the change alongside a withdrawal is refused too.
		_, err = db.Exec(`UPDATE firmware_release SET `+set+`, withdrawn_at = NOW(),
			withdrawn_by = 'op', withdraw_reason = 'bad' WHERE firmware_release_id = $1`, releaseID)
		assert.Equal(t, "23001", migration026Code(t, err), "with withdrawal: "+set)
	}
	_, err = db.Exec(`DELETE FROM firmware_release WHERE firmware_release_id = $1`, releaseID)
	assert.Equal(t, "23001", migration026Code(t, err))

	// Withdrawal columns go together, and only once.
	_, err = db.Exec(`UPDATE firmware_release SET withdrawn_at = NOW() WHERE firmware_release_id = $1`, releaseID)
	assert.Equal(t, "23514", migration026Code(t, err))
	_, err = db.Exec(`UPDATE firmware_release SET withdrawn_at = NOW(), withdrawn_by = 'op',
		withdraw_reason = 'bad' WHERE firmware_release_id = $1`, releaseID)
	require.NoError(t, err)
	for _, set := range []string{
		"withdrawn_at = NULL, withdrawn_by = NULL, withdraw_reason = NULL",
		"withdraw_reason = 'rewritten'",
	} {
		_, err = db.Exec(`UPDATE firmware_release SET `+set+` WHERE firmware_release_id = $1`, releaseID)
		assert.Equal(t, "23001", migration026Code(t, err), set)
	}

	// Value checks.
	_, err = db.Exec(migration026Insert, 2, migration026Sha, "fw/3", "a3")
	assert.Equal(t, "23505", migration026Code(t, err), "duplicate build")
	_, err = db.Exec(migration026Insert, 3, migration026Sha, "fw/3", "a2")
	assert.Equal(t, "23505", migration026Code(t, err), "duplicate artifact")
	_, err = db.Exec(migration026Insert, 0, migration026Sha, "fw/3", "a3")
	assert.Equal(t, "23514", migration026Code(t, err), "zero build")
	_, err = db.Exec(migration026Insert, 3, "nothex", "fw/3", "a3")
	assert.Equal(t, "23514", migration026Code(t, err), "bad digest")
	_, err = db.Exec(migration026Insert, 3, migration026Sha, "https://bucket/fw?X-Amz-Expires=900", "a3")
	assert.Equal(t, "23514", migration026Code(t, err), "URL as object key")

	// At most one pending approval per board; history rows are unrestricted.
	var boardID, userID int64
	require.NoError(t, db.QueryRow(`INSERT INTO board (device_id) VALUES ('dev-026') RETURNING board_id`).Scan(&boardID))
	require.NoError(t, db.QueryRow(`INSERT INTO leaflab_user (oidc_sub) VALUES ('u-026') RETURNING leaflab_user_id`).Scan(&userID))
	approve := func(release int64, state string) error {
		_, err := db.Exec(`INSERT INTO firmware_release_approval
			(board_id, firmware_release_id, approved_by_leaflab_user_id, state)
			VALUES ($1, $2, $3, $4)`, boardID, release, userID, state)
		return err
	}
	require.NoError(t, approve(otherID, "superseded"))
	require.NoError(t, approve(otherID, "superseded"))
	require.NoError(t, approve(otherID, "pending"))
	assert.Equal(t, "23505", migration026Code(t, approve(releaseID, "pending")))
	assert.Equal(t, "23514", migration026Code(t, approve(releaseID, "bogus")))

	// Down removes everything it created, even with data present; up restores it.
	require.NoError(t, runner.Steps(-1))
	require.Zero(t, migration026Objects(t, db))
	require.NoError(t, runner.Steps(1))
	require.Equal(t, 3, migration026Objects(t, db))

	require.NoError(t, runner.Up())
	latest, err := runner.LatestVersion()
	require.NoError(t, err)
	version, dirty, err := runner.Version()
	require.NoError(t, err)
	assert.False(t, dirty)
	assert.Equal(t, latest, version)
}
