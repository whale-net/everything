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

// TestBoardShareMigrationUpgradeAndNoBackfill upgrades a populated database
// through 044: email_verified defaults to false, board_share starts empty, the
// open-share partial unique index rejects a second open row, and an ended share
// is kept as a new open share becomes possible. Down drops the schema again.
func TestBoardShareMigrationUpgradeAndNoBackfill(t *testing.T) {
	ctx := context.Background()
	pg := dbtest.NewPostgres(ctx, t, dbtest.Options{Image: timescaleImage})
	db, err := sql.Open("pgx", pg.ConnString)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	runner := migrate.NewRunner(db, schema.Migrations, schema.Dir)
	require.NoError(t, runner.Migrate(43))

	insertUser := func(sub string) int64 {
		var id int64
		require.NoError(t, db.QueryRow(`INSERT INTO leaflab_user (oidc_sub) VALUES ($1)
			RETURNING leaflab_user_id`, sub).Scan(&id))
		return id
	}
	insertBoard := func(device string) int64 {
		var id int64
		require.NoError(t, db.QueryRow(`INSERT INTO board (device_id) VALUES ($1)
			RETURNING board_id`, device).Scan(&id))
		return id
	}
	insertHistory := func(board, user int64) int64 {
		var id int64
		require.NoError(t, db.QueryRow(`INSERT INTO board_owner_history (board_id, leaflab_user_id)
			VALUES ($1, $2) RETURNING board_owner_history_id`, board, user).Scan(&id))
		return id
	}
	insertShare := func(board, recipient, history, creator int64) int64 {
		var id int64
		require.NoError(t, db.QueryRow(`INSERT INTO board_share
			(board_id, recipient_leaflab_user_id, board_owner_history_id, created_by_leaflab_user_id)
			VALUES ($1, $2, $3, $4) RETURNING board_share_id`,
			board, recipient, history, creator).Scan(&id))
		return id
	}

	alice := insertUser("share-migration-alice")
	bob := insertUser("share-migration-bob")
	board := insertBoard("share-migration-board")
	history := insertHistory(board, alice)

	require.NoError(t, runner.Migrate(44))

	var aliceVerified bool
	require.NoError(t, db.QueryRow(`SELECT email_verified FROM leaflab_user
		WHERE leaflab_user_id = $1`, alice).Scan(&aliceVerified))
	assert.False(t, aliceVerified, "existing users default to unverified")

	newUser := insertUser("share-migration-new-user")
	var newUserVerified bool
	require.NoError(t, db.QueryRow(`SELECT email_verified FROM leaflab_user
		WHERE leaflab_user_id = $1`, newUser).Scan(&newUserVerified))
	assert.False(t, newUserVerified, "new users default to unverified")
	_, err = db.Exec(`UPDATE leaflab_user SET email_verified = TRUE WHERE leaflab_user_id = $1`, alice)
	require.NoError(t, err)

	var shares int
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM board_share`).Scan(&shares))
	assert.Zero(t, shares, "migration creates no shares; nothing is shared after upgrade")

	first := insertShare(board, bob, history, alice)
	_, err = db.Exec(`INSERT INTO board_share
		(board_id, recipient_leaflab_user_id, board_owner_history_id, created_by_leaflab_user_id)
		VALUES ($1, $2, $3, $4)`, board, bob, history, alice)
	assert.Error(t, err, "a second open share for the same board and recipient is rejected")

	_, err = db.Exec(`UPDATE board_share SET valid_to = NOW() WHERE board_share_id = $1`, first)
	require.NoError(t, err)
	second := insertShare(board, bob, history, alice)
	assert.NotEqual(t, first, second)
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM board_share WHERE board_id = $1`, board).Scan(&shares))
	assert.Equal(t, 2, shares, "ended shares are kept alongside a later open share")
	var open int
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM board_share
		WHERE board_id = $1 AND valid_to IS NULL`, board).Scan(&open))
	assert.Equal(t, 1, open)

	require.NoError(t, runner.Migrate(43))
	var table sql.NullString
	require.NoError(t, db.QueryRow(`SELECT to_regclass('public.board_share')`).Scan(&table))
	assert.False(t, table.Valid, "down drops board_share")
	var cols int
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM information_schema.columns
		WHERE table_name = 'leaflab_user' AND column_name = 'email_verified'`).Scan(&cols))
	assert.Zero(t, cols, "down drops email_verified")
}

// TestBoardShareEndsWithOwnershipPeriod closes ownership periods and checks
// the share trigger sets valid_to in the same transaction, ended shares never
// revive on a later closing, and a rollback leaves the share open.
func TestBoardShareEndsWithOwnershipPeriod(t *testing.T) {
	ctx := context.Background()
	pg := dbtest.NewPostgres(ctx, t, dbtest.Options{Image: timescaleImage})
	db, err := sql.Open("pgx", pg.ConnString)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	runner := migrate.NewRunner(db, schema.Migrations, schema.Dir)
	require.NoError(t, runner.Migrate(43))
	require.NoError(t, runner.Migrate(44))

	insertUser := func(sub string) int64 {
		var id int64
		require.NoError(t, db.QueryRow(`INSERT INTO leaflab_user (oidc_sub) VALUES ($1)
			RETURNING leaflab_user_id`, sub).Scan(&id))
		return id
	}
	insertBoard := func(device string) int64 {
		var id int64
		require.NoError(t, db.QueryRow(`INSERT INTO board (device_id) VALUES ($1)
			RETURNING board_id`, device).Scan(&id))
		return id
	}
	insertHistory := func(board, user int64, from time.Time) int64 {
		var id int64
		require.NoError(t, db.QueryRow(`INSERT INTO board_owner_history (board_id, leaflab_user_id, valid_from)
			VALUES ($1, $2, $3) RETURNING board_owner_history_id`, board, user, from).Scan(&id))
		return id
	}
	insertShare := func(board, recipient, history, creator int64) int64 {
		var id int64
		require.NoError(t, db.QueryRow(`INSERT INTO board_share
			(board_id, recipient_leaflab_user_id, board_owner_history_id, created_by_leaflab_user_id)
			VALUES ($1, $2, $3, $4) RETURNING board_share_id`,
			board, recipient, history, creator).Scan(&id))
		return id
	}

	t0 := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)
	alice := insertUser("share-trigger-alice")
	bob := insertUser("share-trigger-bob")

	// Closing the ownership period ends its open share with the same valid_to.
	board := insertBoard("share-trigger-board")
	history := insertHistory(board, alice, t0)
	share := insertShare(board, bob, history, alice)
	closeAt := t0.Add(24 * time.Hour)
	_, err = db.Exec(`UPDATE board_owner_history SET valid_to = $2
		WHERE board_owner_history_id = $1`, history, closeAt)
	require.NoError(t, err)

	var shareValidTo sql.NullTime
	require.NoError(t, db.QueryRow(`SELECT valid_to FROM board_share
		WHERE board_share_id = $1`, share).Scan(&shareValidTo))
	require.True(t, shareValidTo.Valid, "closing ownership ends the board's open share")
	assert.True(t, shareValidTo.Time.Equal(closeAt), "share ends at the ownership close instant")

	// A later ownership period and its closing never revive the ended share or
	// move its valid_to.
	reopenHistory := insertHistory(board, alice, closeAt)
	closeAgain := closeAt.Add(48 * time.Hour)
	_, err = db.Exec(`UPDATE board_owner_history SET valid_to = $2
		WHERE board_owner_history_id = $1`, reopenHistory, closeAgain)
	require.NoError(t, err)
	require.NoError(t, db.QueryRow(`SELECT valid_to FROM board_share
		WHERE board_share_id = $1`, share).Scan(&shareValidTo))
	require.True(t, shareValidTo.Valid)
	assert.True(t, shareValidTo.Time.Equal(closeAt), "an ended share never revives or moves")

	// The trigger runs inside the closing transaction: rollback leaves the share open.
	rollbackBoard := insertBoard("share-trigger-rollback")
	rollbackHistory := insertHistory(rollbackBoard, alice, t0)
	rollbackShare := insertShare(rollbackBoard, bob, rollbackHistory, alice)
	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	_, err = tx.Exec(`UPDATE board_owner_history SET valid_to = $2
		WHERE board_owner_history_id = $1`, rollbackHistory, closeAt)
	require.NoError(t, err)
	var inTxValidTo sql.NullTime
	require.NoError(t, tx.QueryRow(`SELECT valid_to FROM board_share
		WHERE board_share_id = $1`, rollbackShare).Scan(&inTxValidTo))
	assert.True(t, inTxValidTo.Valid, "share is ended inside the closing transaction")
	require.NoError(t, tx.Rollback())

	var afterRollback sql.NullTime
	require.NoError(t, db.QueryRow(`SELECT valid_to FROM board_share
		WHERE board_share_id = $1`, rollbackShare).Scan(&afterRollback))
	assert.False(t, afterRollback.Valid, "rollback leaves the share open")
}
