//go:build integration

package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUserTimeZone_RoundTrip(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	repo := NewRepository(pool)

	var userID int64
	err := pool.QueryRow(ctx, `
		INSERT INTO leaflab_user (oidc_sub, preferred_username)
		VALUES ('tz-test-sub', 'tzuser')
		RETURNING leaflab_user_id
	`).Scan(&userID)
	require.NoError(t, err)

	// Starts NULL -> "".
	var raw *string
	require.NoError(t, pool.QueryRow(ctx, `SELECT time_zone FROM leaflab_user WHERE leaflab_user_id = $1`, userID).Scan(&raw))
	assert.Nil(t, raw)

	got, err := repo.GetUserTimeZone(ctx, userID)
	require.NoError(t, err)
	assert.Equal(t, "", got)

	// Set stores non-NULL text.
	require.NoError(t, repo.SetUserTimeZone(ctx, userID, "America/New_York"))
	require.NoError(t, pool.QueryRow(ctx, `SELECT time_zone FROM leaflab_user WHERE leaflab_user_id = $1`, userID).Scan(&raw))
	require.NotNil(t, raw)
	assert.Equal(t, "America/New_York", *raw)

	got, err = repo.GetUserTimeZone(ctx, userID)
	require.NoError(t, err)
	assert.Equal(t, "America/New_York", got)

	// Clear writes NULL -> "".
	require.NoError(t, repo.SetUserTimeZone(ctx, userID, ""))
	require.NoError(t, pool.QueryRow(ctx, `SELECT time_zone FROM leaflab_user WHERE leaflab_user_id = $1`, userID).Scan(&raw))
	assert.Nil(t, raw)

	got, err = repo.GetUserTimeZone(ctx, userID)
	require.NoError(t, err)
	assert.Equal(t, "", got)
}
