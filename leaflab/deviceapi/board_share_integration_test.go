//go:build integration

package main

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/leaflab/enrolment"
)

func boardShareCounts(t *testing.T, pool *pgxpool.Pool, boardID int64) (open, total int) {
	t.Helper()
	require.NoError(t, pool.QueryRow(context.Background(), `
		SELECT count(*) FILTER (WHERE valid_to IS NULL), count(*)
		FROM board_share WHERE board_id = $1`, boardID).Scan(&open, &total))
	return open, total
}

// TestBoardShare_SameOwnerRepairKeepsShares_Integration checks a re-pair code
// and an ordinary re-enrolment by the board's current owner leave the
// ownership period and its open shares untouched.
func TestBoardShare_SameOwnerRepairKeepsShares_Integration(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	h := NewServer(NewPostgresStore(pool), nil, TokenConfig{}).Handler()
	alice := seedUser(t, pool, "share-repair-alice")
	friend := seedUser(t, pool, "share-repair-friend")
	now := time.Now()
	issue := func(kind string, user int64, board *int64) string {
		c, _, err := enrolment.Issue(ctx, pool, kind, user, board, now)
		require.NoError(t, err)
		return c
	}
	seedShare := func(board int64) (historyID, shareID int64) {
		require.NoError(t, pool.QueryRow(ctx, `SELECT board_owner_history_id FROM board_owner_history
			WHERE board_id = $1 AND valid_to IS NULL`, board).Scan(&historyID))
		require.NoError(t, pool.QueryRow(ctx, `INSERT INTO board_share
			(board_id, recipient_leaflab_user_id, board_owner_history_id, created_by_leaflab_user_id)
			VALUES ($1, $2, $3, $4) RETURNING board_share_id`,
			board, friend, historyID, alice).Scan(&shareID))
		return historyID, shareID
	}

	t.Run("re-pair code", func(t *testing.T) {
		board := seedBoard(t, pool, "dev-share-repair", alice)
		historyID, shareID := seedShare(board)
		status, body := post(t, h, "dev-share-repair", issue(enrolment.KindRepair, alice, &board), "repaired-cred")
		require.Equal(t, 200, status, body)

		open, total := boardShareCounts(t, pool, board)
		assert.Equal(t, 1, open, "same-owner repair keeps the share open")
		assert.Equal(t, 1, total)
		var gotHistory int64
		require.NoError(t, pool.QueryRow(ctx, `SELECT board_owner_history_id FROM board_owner_history
			WHERE board_id = $1 AND valid_to IS NULL`, board).Scan(&gotHistory))
		assert.Equal(t, historyID, gotHistory, "repair opens no new ownership period")
		var validTo *time.Time
		require.NoError(t, pool.QueryRow(ctx, `SELECT valid_to FROM board_share
			WHERE board_share_id = $1`, shareID).Scan(&validTo))
		assert.Nil(t, validTo)
	})

	t.Run("ordinary re-enrolment code", func(t *testing.T) {
		board := seedBoard(t, pool, "dev-share-reenrol", alice)
		historyID, shareID := seedShare(board)
		status, body := post(t, h, "dev-share-reenrol", issue(enrolment.KindEnrol, alice, nil), "reenrol-cred")
		require.Equal(t, 200, status, body)

		open, total := boardShareCounts(t, pool, board)
		assert.Equal(t, 1, open, "same-owner re-enrolment keeps the share open")
		assert.Equal(t, 1, total)
		var gotHistory int64
		require.NoError(t, pool.QueryRow(ctx, `SELECT board_owner_history_id FROM board_owner_history
			WHERE board_id = $1 AND valid_to IS NULL`, board).Scan(&gotHistory))
		assert.Equal(t, historyID, gotHistory, "re-enrolment opens no new ownership period")
		var validTo *time.Time
		require.NoError(t, pool.QueryRow(ctx, `SELECT valid_to FROM board_share
			WHERE board_share_id = $1`, shareID).Scan(&validTo))
		assert.Nil(t, validTo)
	})
}
