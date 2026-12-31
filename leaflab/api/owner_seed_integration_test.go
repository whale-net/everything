//go:build integration

// Shared owner seeding for integration tests across the api targets.

package main

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
)

// claimAllSeededForSub makes the user with oidcSub the owner of every region
// and board that has no owner yet, and of nothing else. Tests call it after
// seeding and before a read, so the read sees the fixtures as owned.
func claimAllSeededForSub(t *testing.T, pool *pgxpool.Pool, oidcSub string) {
	t.Helper()
	ctx := context.Background()
	_, err := pool.Exec(ctx, `
		INSERT INTO leaflab_user (oidc_sub)
		SELECT $1 WHERE NOT EXISTS (SELECT 1 FROM leaflab_user WHERE oidc_sub = $1)`, oidcSub)
	require.NoError(t, err, "seed leaflab_user %s", oidcSub)
	var ownerID int64
	require.NoError(t, pool.QueryRow(ctx,
		`SELECT leaflab_user_id FROM leaflab_user WHERE oidc_sub = $1`, oidcSub).Scan(&ownerID))
	_, err = pool.Exec(ctx,
		`UPDATE region SET owner_leaflab_user_id = $1 WHERE owner_leaflab_user_id IS NULL`, ownerID)
	require.NoError(t, err, "claim unowned regions for %s", oidcSub)
	_, err = pool.Exec(ctx, `
		INSERT INTO board_owner_history (board_id, leaflab_user_id)
		SELECT b.board_id, $1 FROM board b
		WHERE NOT EXISTS (
			SELECT 1 FROM board_owner_history h
			WHERE h.board_id = b.board_id AND h.valid_to IS NULL)`, ownerID)
	require.NoError(t, err, "claim unowned boards for %s", oidcSub)
}
