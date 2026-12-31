//go:build integration

package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/libs/go/grpcauth"
)

// The board page's approvable and pending releases against the real schema.
func TestGetBoardFirmwareStatusReleases_Integration(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	repo := NewRepository(pool)
	srv := NewLeafLabAPIServer(repo, &approveNudges{}, (&fwrelLog{}).logger())

	owner := migration016SeedUser(t, pool, "status-owner")
	board := migration016SeedBoard(t, pool, "status-board")
	_, err := pool.Exec(ctx, `INSERT INTO board_owner_history (board_id, leaflab_user_id) VALUES ($1, $2)`, board, owner)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO board_firmware_report (board_id, hardware_target, anti_rollback_mark, login_kind)
		VALUES ($1, 'esp32', 4, 'own')`, board)
	require.NoError(t, err)

	releaseTestInsert(t, repo, 4, "esp32")
	first := releaseTestInsert(t, repo, 5, "esp32")
	releaseTestInsert(t, repo, 6, "esp32c3")
	gone := releaseTestInsert(t, repo, 7, "esp32")
	releaseTestInsert(t, repo, 8, "esp32")
	require.NoError(t, repo.WithdrawFirmwareRelease(ctx, gone.ReleaseID, "op", "bad"))

	owned := fwrelCtx(grpcauth.Claims{Subject: "status-owner"})
	read := func() *pb.GetBoardFirmwareStatusResponse {
		resp, err := srv.GetBoardFirmwareStatus(owned, &pb.GetBoardFirmwareStatusRequest{BoardId: board})
		require.NoError(t, err)
		return resp
	}
	resp := read()
	assert.Equal(t, []int64{8, 5}, []int64{
		resp.GetApprovableReleases()[0].GetBuildNumber(), resp.GetApprovableReleases()[1].GetBuildNumber()})
	assert.Len(t, resp.GetApprovableReleases(), 2)
	assert.Nil(t, resp.GetPendingRelease())

	// A withdrawn release was still published; another target's build never was.
	running := func(build int64) bool {
		_, err := pool.Exec(ctx, `UPDATE board_firmware_report SET running_build = $2 WHERE board_id = $1`, board, build)
		require.NoError(t, err)
		return read().GetDevBuild()
	}
	assert.False(t, running(7), "withdrawn release")
	assert.True(t, running(6), "release for other hardware")

	_, err = srv.ApproveRelease(owned, &pb.ApproveReleaseRequest{BoardId: board, ReleaseId: first.ReleaseID})
	require.NoError(t, err)
	assert.Equal(t, first.ReleaseID, read().GetPendingRelease().GetReleaseId())

	// Withdrawing the pending release cancels its approval.
	require.NoError(t, repo.WithdrawFirmwareRelease(ctx, first.ReleaseID, "op", "bad"))
	resp = read()
	assert.Nil(t, resp.GetPendingRelease())
	require.Len(t, resp.GetApprovableReleases(), 1)
	assert.EqualValues(t, 8, resp.GetApprovableReleases()[0].GetBuildNumber())
}
