//go:build integration

package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFirmwareOffer_SupersedeAndReport_Integration(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	user := migration016SeedUser(t, pool, "fw-user")
	board := migration016SeedBoard(t, pool, "dev-fw")
	repo := NewRepository(pool)

	in := DevOfferInput{Build: 1, SHA256: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", Size: 10, Location: "a"}
	_, err := repo.QueueDevOffer(ctx, board, user, in)
	require.NoError(t, err)
	in.Build, in.Location = 2, "b"
	_, err = repo.QueueDevOffer(ctx, board, user, in)
	require.NoError(t, err)

	var open, total int
	var build int64
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE superseded_at IS NULL), count(*) FROM firmware_offer WHERE board_id=$1`, board).Scan(&open, &total))
	require.NoError(t, pool.QueryRow(ctx, `SELECT build_number FROM firmware_offer WHERE board_id=$1 AND superseded_at IS NULL`, board).Scan(&build))
	assert.Equal(t, 1, open)
	assert.Equal(t, 2, total)
	assert.EqualValues(t, 2, build)

	_, found, err := repo.GetLatestFirmwareReport(ctx, board)
	require.NoError(t, err)
	assert.False(t, found)
	_, err = pool.Exec(ctx, `INSERT INTO board_firmware_report (board_id, running_build, dev_ota, last_update_result, last_update_reason, login_kind, reported_at) VALUES ($1,5,false,'applied','ok','shared', NOW() - interval '1 hour'), ($1,7,true,'rolled_back','boot fail','own', NOW())`, board)
	require.NoError(t, err)
	row, found, err := repo.GetLatestFirmwareReport(ctx, board)
	require.NoError(t, err)
	require.True(t, found)
	assert.EqualValues(t, 7, *row.RunningBuild)
	assert.True(t, row.DevOTA)
	assert.Equal(t, "own", row.LoginKind)
	assert.Equal(t, "boot fail", *row.LastUpdateReason)
}
