//go:build integration

package main

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/libs/go/grpcauth"
)

// needsApprovalSeedReport inserts a report; nil values are not reported.
func needsApprovalSeedReport(t *testing.T, pool *pgxpool.Pool, board int64, at time.Time, target, marker, mark any) {
	t.Helper()
	_, err := pool.Exec(context.Background(), `INSERT INTO board_firmware_report
		(board_id, reported_at, hardware_target, trust_anchor_marker, anti_rollback_mark, login_kind)
		VALUES ($1, $2, $3, $4, $5, 'own')`, board, at, target, marker, mark)
	require.NoError(t, err)
}

func TestListLatestFirmwareReports_Integration(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	repo := NewRepository(pool)

	full := migration016SeedBoard(t, pool, "latest-full")
	tied := migration016SeedBoard(t, pool, "latest-tied")
	bare := migration016SeedBoard(t, pool, "latest-bare")
	silent := migration016SeedBoard(t, pool, "latest-silent")
	unasked := migration016SeedBoard(t, pool, "latest-unasked")

	now := time.Now()
	// The newest by time is inserted first, so id order cannot pass for it.
	needsApprovalSeedReport(t, pool, full, now, "esp32", "newest", 4)
	needsApprovalSeedReport(t, pool, full, now.Add(-time.Hour), "esp32", "older", 3)
	needsApprovalSeedReport(t, pool, tied, now, "esp32", "tie-first", 1)
	needsApprovalSeedReport(t, pool, tied, now, "esp32c3", "tie-second", 2)
	needsApprovalSeedReport(t, pool, bare, now, nil, nil, nil)
	needsApprovalSeedReport(t, pool, unasked, now, "esp32", "other", 1)

	got, err := repo.ListLatestFirmwareReports(ctx, []int64{full, tied, bare, silent})
	require.NoError(t, err)
	require.Len(t, got, 3)
	assert.Equal(t, "newest", *got[full].TrustAnchorMarker)
	assert.EqualValues(t, 4, *got[full].AntiRollbackMark)
	assert.Equal(t, "tie-second", *got[tied].TrustAnchorMarker)
	assert.Equal(t, "esp32c3", *got[tied].HardwareTarget)
	assert.Nil(t, got[bare].TrustAnchorMarker)
	assert.Nil(t, got[bare].HardwareTarget)

	// The batched read and the single-board read return the same row.
	for _, board := range []int64{full, tied, bare} {
		one, found, err := repo.GetLatestFirmwareReport(ctx, board)
		require.NoError(t, err)
		require.True(t, found)
		assert.Equal(t, one, got[board])
	}

	got, err = repo.ListLatestFirmwareReports(ctx, []int64{})
	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestListFirmwareApprovalsInEffect_Integration(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	repo := NewRepository(pool)

	owner := migration016SeedUser(t, pool, "effect-owner")
	release := releaseTestInsert(t, repo, 3, "esp32")
	seed := func(board int64, state string) {
		_, err := pool.Exec(ctx, `INSERT INTO firmware_release_approval
			(board_id, firmware_release_id, approved_by_leaflab_user_id, state) VALUES ($1, $2, $3, $4)`,
			board, release.ReleaseID, owner, state)
		require.NoError(t, err)
	}
	board := map[string]int64{}
	for _, state := range []string{"pending", "installed", "cancelled", "superseded", "unasked"} {
		board[state] = migration016SeedBoard(t, pool, "effect-"+state)
		_, err := pool.Exec(ctx, `INSERT INTO board_owner_history (board_id, leaflab_user_id) VALUES ($1, $2)`, board[state], owner)
		require.NoError(t, err)
		if state == "unasked" {
			seed(board[state], "pending")
		} else {
			seed(board[state], state)
		}
	}

	rows, err := repo.ListFirmwareApprovalsInEffect(ctx,
		[]int64{board["pending"], board["installed"], board["cancelled"], board["superseded"]})
	require.NoError(t, err)
	got := map[int64]string{}
	for _, r := range rows {
		assert.Equal(t, release.ReleaseID, r.ReleaseID)
		assert.Equal(t, owner, r.ApprovedBy)
		got[r.BoardID] = r.State
	}
	assert.Len(t, rows, 2)
	assert.Equal(t, map[int64]string{board["pending"]: "pending", board["installed"]: "installed"}, got)

	rows, err = repo.ListFirmwareApprovalsInEffect(ctx, []int64{})
	require.NoError(t, err)
	assert.Empty(t, rows)
}

// The notice on the board list and board page against the real schema.
func TestNeedsFirmwareApproval_Integration(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	repo := NewRepository(pool)
	srv := NewLeafLabAPIServer(repo, &approveNudges{}, (&fwrelLog{}).logger())

	owner := migration016SeedUser(t, pool, "notice-owner")
	migration016SeedUser(t, pool, "notice-other")
	board := migration016SeedBoard(t, pool, "notice-board")
	_, err := pool.Exec(ctx, `INSERT INTO board_owner_history (board_id, leaflab_user_id) VALUES ($1, $2)`, board, owner)
	require.NoError(t, err)
	needsApprovalSeedReport(t, pool, board, time.Now(), "esp32", "marker-old", 2)

	publish := func(build int64, target, marker string) FirmwareReleaseRow {
		in := releaseTestInput(build, target)
		in.TrustAnchorMarker = marker
		row, err := repo.InsertFirmwareRelease(ctx, in)
		require.NoError(t, err)
		releaseTestPromote(t, repo, row)
		return row
	}
	listed := func(subject string) bool {
		resp, err := srv.ListBoardsWithState(fwrelCtx(grpcauth.Claims{Subject: subject}), &pb.ListBoardsWithStateRequest{})
		require.NoError(t, err)
		for _, b := range resp.GetBoards() {
			if b.GetBoardId() == board {
				return b.GetNeedsFirmwareApproval()
			}
		}
		t.Fatalf("board %d not listed", board)
		return false
	}
	owned := fwrelCtx(grpcauth.Claims{Subject: "notice-owner"})
	offered := func() int64 {
		resp, err := srv.GetBoardFirmwareStatus(owned, &pb.GetBoardFirmwareStatusRequest{BoardId: board})
		require.NoError(t, err)
		release := resp.GetApprovalNeededRelease()
		assert.Equal(t, release != nil, listed("notice-owner"), "list and board page disagree")
		return release.GetBuildNumber()
	}

	publish(3, "esp32", "marker-old")
	publish(4, "esp32c3", "marker-new")
	assert.Zero(t, offered(), "matching marker or other hardware")

	first := publish(5, "esp32", "marker-new")
	assert.EqualValues(t, 5, offered())
	otherResp, err := srv.ListBoardsWithState(fwrelCtx(grpcauth.Claims{Subject: "notice-other"}), &pb.ListBoardsWithStateRequest{})
	require.NoError(t, err)
	assert.Empty(t, otherResp.GetBoards(), "a non-owner is not listed the board")

	second := publish(6, "esp32", "marker-new")
	assert.EqualValues(t, 6, offered())
	require.NoError(t, repo.WithdrawFirmwareRelease(ctx, second.ReleaseID, "op", "bad"))
	assert.EqualValues(t, 5, offered())

	_, err = srv.ApproveRelease(owned, &pb.ApproveReleaseRequest{BoardId: board, ReleaseId: first.ReleaseID})
	require.NoError(t, err)
	assert.Zero(t, offered(), "pending approval")
	_, err = pool.Exec(ctx, `UPDATE firmware_release_approval SET state = 'installed' WHERE board_id = $1`, board)
	require.NoError(t, err)
	assert.Zero(t, offered(), "installed approval")

	require.NoError(t, repo.WithdrawFirmwareRelease(ctx, first.ReleaseID, "op", "bad"))
	assert.Zero(t, offered(), "every mismatching release withdrawn")

	publish(7, "esp32", "marker-new")
	require.True(t, listed("notice-owner"))
	// A release lookup that fails in the database still lists the board.
	_, err = pool.Exec(ctx, `ALTER TABLE firmware_release RENAME TO firmware_release_gone`)
	require.NoError(t, err)
	assert.False(t, listed("notice-owner"))
}
