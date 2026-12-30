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

// migration020ColumnExists reports whether firmware_offer.git_commit is present.
func migration020ColumnExists(t *testing.T, db *sql.DB) bool {
	t.Helper()
	var n int
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM information_schema.columns
		WHERE table_name = 'firmware_offer' AND column_name = 'git_commit'`).Scan(&n))
	return n == 1
}

// TestFirmwareOfferGitCommit proves migration 020 adds a nullable git_commit
// to firmware_offer, leaves offers without a commit valid, and reverses cleanly.
func TestFirmwareOfferGitCommit(t *testing.T) {
	ctx := context.Background()
	pg := dbtest.NewPostgres(ctx, t, dbtest.Options{Image: timescaleImage})
	db, err := sql.Open("pgx", pg.ConnString)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	runner := migrate.NewRunner(db, schema.Migrations, schema.Dir)
	// Absolute target: 020 is the subject, so the test stays valid as later migrations land.
	require.NoError(t, runner.Migrate(20))
	version, dirty, err := runner.Version()
	require.NoError(t, err)
	require.False(t, dirty)
	require.Equal(t, uint(20), version)

	require.True(t, migration020ColumnExists(t, db), "git_commit added by up migration")
	var nullable string
	require.NoError(t, db.QueryRow(`SELECT is_nullable FROM information_schema.columns
		WHERE table_name = 'firmware_offer' AND column_name = 'git_commit'`).Scan(&nullable))
	assert.Equal(t, "YES", nullable, "git_commit is nullable so pre-020 offers stay valid")

	var userID, boardID int64
	require.NoError(t, db.QueryRow(`INSERT INTO leaflab_user (oidc_sub) VALUES ('u020') RETURNING leaflab_user_id`).Scan(&userID))
	require.NoError(t, db.QueryRow(`INSERT INTO board (device_id) VALUES ('dev-020') RETURNING board_id`).Scan(&boardID))

	// Separate channels: one live offer per board+channel.
	offer := `INSERT INTO firmware_offer (board_id, channel, build_number, image_sha256, size_bytes, download_location, queued_by_leaflab_user_id, git_commit)
	          VALUES ($1, $2, 1, 'sha', 10, 'loc', $3, $4)`
	_, err = db.Exec(offer, boardID, "prod", userID, nil)
	require.NoError(t, err, "offer without a commit")
	_, err = db.Exec(offer, boardID, "dev", userID, "deadbeef-dirty")
	require.NoError(t, err, "offer with a commit")

	var stored sql.NullString
	require.NoError(t, db.QueryRow(`SELECT git_commit FROM firmware_offer WHERE channel = 'dev'`).Scan(&stored))
	assert.Equal(t, "deadbeef-dirty", stored.String)

	var missing sql.NullString
	require.NoError(t, db.QueryRow(`SELECT git_commit FROM firmware_offer WHERE channel = 'prod'`).Scan(&missing))
	assert.False(t, missing.Valid, "absent commit stored as NULL")

	// Down removes the column (one hop back, anchored to 019); up restores it.
	require.NoError(t, runner.Steps(-1))
	version, _, err = runner.Version()
	require.NoError(t, err)
	assert.Equal(t, uint(19), version)
	assert.False(t, migration020ColumnExists(t, db), "git_commit dropped by down migration")

	require.NoError(t, runner.Steps(1))
	assert.True(t, migration020ColumnExists(t, db), "git_commit restored by re-applying up")
}
