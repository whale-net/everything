//go:build integration

package main

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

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

// The firmware reads of a windowed owner against the real schema: a report,
// approval or dev-offer commit dated before the current ownership is not shown,
// and a full-history ownership keeps it.
func TestFirmwareOwnershipWindow_Integration(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	repo := NewRepository(pool)
	srv := NewLeafLabAPIServer(repo, &approveNudges{}, (&fwrelLog{}).logger())

	previous := migration016SeedUser(t, pool, "window-previous")
	current := migration016SeedUser(t, pool, "window-current")
	windowed := migration016SeedBoard(t, pool, "window-windowed")
	full := migration016SeedBoard(t, pool, "window-full")
	now := time.Now()
	ownedFrom := now.Add(-24 * time.Hour)
	before := ownedFrom.Add(-time.Hour)

	_, err := pool.Exec(ctx, `INSERT INTO board_owner_history (board_id, leaflab_user_id, valid_from, valid_to)
		VALUES ($1, $2, $3, $4)`, windowed, previous, now.Add(-72*time.Hour), ownedFrom)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO board_owner_history (board_id, leaflab_user_id, valid_from)
		VALUES ($1, $2, $3)`, windowed, current, ownedFrom)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO board_owner_history (board_id, leaflab_user_id, valid_from, full_history)
		VALUES ($1, $2, $3, TRUE)`, full, current, ownedFrom)
	require.NoError(t, err)

	report := func(boardID int64, at time.Time) {
		t.Helper()
		_, err := pool.Exec(ctx, `INSERT INTO board_firmware_report (board_id, reported_at, hardware_target, anti_rollback_mark, login_kind)
			VALUES ($1, $2, 'esp32', 2, 'own')`, boardID, at)
		require.NoError(t, err)
	}
	approval := func(boardID, releaseID, by int64, at time.Time, state string) {
		t.Helper()
		_, err := pool.Exec(ctx, `INSERT INTO firmware_release_approval
			(board_id, firmware_release_id, approved_by_leaflab_user_id, approved_at, state, state_changed_at)
			VALUES ($1, $2, $3, $4, $5, $4)`, boardID, releaseID, by, at, state)
		require.NoError(t, err)
	}

	old := releaseTestInsert(t, repo, 3, "esp32")
	first := releaseTestInsert(t, repo, 5, "esp32")

	owner := fwrelCtx(grpcauth.Claims{Subject: "window-current"})
	stranger := fwrelCtx(grpcauth.Claims{Subject: "window-previous"})

	// Only a report from before the ownership: never reported, approval refused.
	report(windowed, before)
	resp, err := srv.GetBoardFirmwareStatus(owner, &pb.GetBoardFirmwareStatusRequest{BoardId: windowed})
	require.NoError(t, err)
	assert.False(t, resp.GetReported(), "a report from before the ownership")
	_, err = srv.ApproveRelease(owner, &pb.ApproveReleaseRequest{BoardId: windowed, ReleaseId: first.ReleaseID})
	assert.ErrorContains(t, err, "not yet reported")

	// The previous owner's approval of build 3 is hidden; a fresh report unlocks approval.
	approval(windowed, old.ReleaseID, previous, before, "installed")
	report(windowed, now)
	_, err = srv.ApproveRelease(owner, &pb.ApproveReleaseRequest{BoardId: windowed, ReleaseId: first.ReleaseID})
	require.NoError(t, err)
	history, err := srv.GetBoardFirmwareHistory(owner, &pb.GetBoardFirmwareHistoryRequest{BoardId: windowed})
	require.NoError(t, err)
	byBuild := map[int64]*pb.BoardFirmwareHistoryEntry{}
	for _, e := range history.GetReleases() {
		byBuild[e.GetRelease().GetBuildNumber()] = e
	}
	require.Contains(t, byBuild, int64(3))
	assert.Equal(t, pb.FirmwareApprovalState(0), byBuild[3].GetApprovalState(), "previous owner's approval")
	assert.Equal(t, pb.FirmwareApprovalState_FIRMWARE_APPROVAL_STATE_PENDING, byBuild[5].GetApprovalState())

	pending, err := srv.GetBoardFirmwareStatus(owner, &pb.GetBoardFirmwareStatusRequest{BoardId: windowed})
	require.NoError(t, err)
	assert.Equal(t, first.BuildNumber, pending.GetPendingRelease().GetBuildNumber(), "the current owner's pending approval")

	// Another user, and the previous owner, read the board as unknown.
	_, err = srv.GetBoardFirmwareStatus(stranger, &pb.GetBoardFirmwareStatusRequest{BoardId: windowed})
	assert.Equal(t, codes.NotFound, status.Code(err))

	// Dev-offer commits: the previous owner's offer is hidden, the current owner's shows.
	_, err = pool.Exec(ctx, `INSERT INTO firmware_offer (board_id, channel, build_number, image_sha256, size_bytes,
		download_location, queued_by_leaflab_user_id, queued_at, superseded_at, git_commit)
		VALUES ($1, 'dev', 77, 'aa', 1, 'dev.ota', $2, $3, $3, 'previous-commit')`, windowed, previous, before)
	require.NoError(t, err)
	commit := func(boardID, build int64) string {
		t.Helper()
		got, err := repo.GetDevOfferCommit(ctx, boardID, build)
		require.NoError(t, err)
		return got
	}
	assert.Empty(t, commit(windowed, 77), "the previous owner's offer")
	_, err = repo.QueueDevOffer(ctx, windowed, current, DevOfferInput{Build: 78, SHA256: devCommitSHA, Size: 1, Location: "loc", GitCommit: "current-commit"})
	require.NoError(t, err)
	assert.Equal(t, "current-commit", commit(windowed, 78))

	// A full-history owner keeps the report, approval and commit from before the ownership.
	report(full, before)
	_, err = pool.Exec(ctx, `INSERT INTO firmware_offer (board_id, channel, build_number, image_sha256, size_bytes,
		download_location, queued_by_leaflab_user_id, queued_at, superseded_at, git_commit)
		VALUES ($1, 'dev', 77, 'aa', 1, 'dev.ota', $2, $3, $3, 'full-commit')`, full, current, before)
	require.NoError(t, err)
	approval(full, old.ReleaseID, current, before, "installed")
	fullOwner := fwrelCtx(grpcauth.Claims{Subject: "window-current"})
	fullStatus, err := srv.GetBoardFirmwareStatus(fullOwner, &pb.GetBoardFirmwareStatusRequest{BoardId: full})
	require.NoError(t, err)
	assert.True(t, fullStatus.GetReported(), "full history keeps the old report")
	assert.Equal(t, "full-commit", commit(full, 77), "full history keeps the old commit")
	installed, err := repo.ListFirmwareApprovalsInEffect(ctx, []int64{full})
	require.NoError(t, err)
	assert.Len(t, installed, 1, "full history keeps the old approval")
}
