//go:build integration

package main

import (
	"context"
	"log/slog"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/libs/go/grpcauth"
)

func releaseBoardExec(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	_, err := pool.Exec(context.Background(), sql, args...)
	require.NoError(t, err)
}

func releaseBoardCount(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) int {
	t.Helper()
	var n int
	require.NoError(t, pool.QueryRow(context.Background(), sql, args...).Scan(&n))
	return n
}

// releaseBoardSeed makes a board owned by owner with a credential and an open
// dev offer.
func releaseBoardSeed(t *testing.T, pool *pgxpool.Pool, device string, owner int64) int64 {
	t.Helper()
	board := migration016SeedBoard(t, pool, device)
	releaseBoardExec(t, pool, `INSERT INTO board_owner_history (board_id, leaflab_user_id) VALUES ($1, $2)`, board, owner)
	releaseBoardExec(t, pool, `INSERT INTO device_credential (board_id, credential_hash) VALUES ($1, 'hash')`, board)
	releaseBoardExec(t, pool, `INSERT INTO firmware_offer (board_id, channel, build_number, image_sha256, size_bytes, download_location, queued_by_leaflab_user_id)
		VALUES ($1, 'dev', 1, 'aa', 1, 'loc', $2)`, board, owner)
	return board
}

const (
	releaseBoardOpenOwner = `SELECT count(*) FROM board_owner_history WHERE board_id = $1 AND valid_to IS NULL`
	releaseBoardOpenCred  = `SELECT count(*) FROM device_credential WHERE board_id = $1 AND valid_to IS NULL`
	releaseBoardOpenOffer = `SELECT count(*) FROM firmware_offer WHERE board_id = $1 AND superseded_at IS NULL`
)

func TestReleaseBoard_Integration(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	repo := NewRepository(pool)
	srv := NewLeafLabAPIServer(repo, nil, slog.Default())
	alice := migration016SeedUser(t, pool, "release-alice")
	migration016SeedUser(t, pool, "release-bob")
	admin := migration016SeedUser(t, pool, "release-admin")
	releaseBoardExec(t, pool, `INSERT INTO leaflab_user_role (leaflab_user_id, role) VALUES ($1, 'admin')`, admin)
	rel := releaseTestInsert(t, repo, 1, "esp32")

	board := releaseBoardSeed(t, pool, "release-dev", alice)
	approval, err := repo.InsertFirmwareApproval(ctx, board, rel.ReleaseID, alice)
	require.NoError(t, err)
	// InsertFirmwareApproval superseded the seeded dev offer; queue another.
	releaseBoardExec(t, pool, `UPDATE firmware_offer SET superseded_at = NULL WHERE board_id = $1`, board)

	release := func(sub string, id int64) error {
		_, err := srv.ReleaseBoard(fwrelCtx(grpcauth.Claims{Subject: sub}), &pb.ReleaseBoardRequest{BoardId: id})
		return err
	}
	// Non-owners, admins included, change nothing.
	for _, sub := range []string{"release-bob", "release-admin"} {
		assert.Equal(t, codes.PermissionDenied, status.Code(release(sub, board)), sub)
	}
	assert.Equal(t, codes.NotFound, status.Code(release("release-alice", 999999)))
	assert.Equal(t, 1, releaseBoardCount(t, pool, releaseBoardOpenOwner, board))
	assert.Equal(t, 1, releaseBoardCount(t, pool, releaseBoardOpenCred, board))
	assert.Equal(t, 1, releaseBoardCount(t, pool, releaseBoardOpenOffer, board))
	assert.Equal(t, "pending", releaseTestState(t, pool, approval.ApprovalID))

	require.NoError(t, release("release-alice", board))
	assert.Equal(t, 0, releaseBoardCount(t, pool, releaseBoardOpenOwner, board))
	assert.Equal(t, 1, releaseBoardCount(t, pool, `SELECT count(*) FROM board_owner_history WHERE board_id = $1 AND valid_to IS NOT NULL`, board))
	assert.Equal(t, 0, releaseBoardCount(t, pool, releaseBoardOpenCred, board))
	assert.Equal(t, 0, releaseBoardCount(t, pool, releaseBoardOpenOffer, board))
	assert.Equal(t, "cancelled", releaseTestState(t, pool, approval.ApprovalID))

	assert.Equal(t, codes.PermissionDenied, status.Code(release("release-alice", board)), "already released")
	// An approval authorized before the release cannot land after it.
	_, err = repo.InsertFirmwareApproval(ctx, board, rel.ReleaseID, alice)
	assert.ErrorIs(t, err, ErrNotBoardOwner)
}

func TestHandover_CancelsPendingApproval_Integration(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	repo := NewRepository(pool)
	alice := migration016SeedUser(t, pool, "handover-alice")
	bob := migration016SeedUser(t, pool, "handover-bob")
	rel := releaseTestInsert(t, repo, 1, "esp32")
	own := func(board, user int64) {
		releaseBoardExec(t, pool, `INSERT INTO board_owner_history (board_id, leaflab_user_id) VALUES ($1, $2)`, board, user)
	}

	// Each path takes the board from alice to bob and back.
	paths := map[string]func(board int64){
		"reassign": func(board int64) {
			require.NoError(t, repo.ReassignBoardOwner(ctx, board, bob))
			require.NoError(t, repo.ReassignBoardOwner(ctx, board, alice))
		},
		"clear": func(board int64) {
			require.NoError(t, repo.ClearBoardOwner(ctx, board))
			own(board, bob)
			require.NoError(t, repo.ClearBoardOwner(ctx, board))
			own(board, alice)
		},
		"release": func(board int64) {
			require.NoError(t, repo.ReleaseBoard(ctx, board, alice))
			own(board, bob)
			require.NoError(t, repo.ReleaseBoard(ctx, board, bob))
			own(board, alice)
		},
	}
	for name, handOver := range paths {
		t.Run(name, func(t *testing.T) {
			board := releaseBoardSeed(t, pool, "handover-"+name, alice)
			approval, err := repo.InsertFirmwareApproval(ctx, board, rel.ReleaseID, alice)
			require.NoError(t, err)
			releaseBoardExec(t, pool, `INSERT INTO sensor_desired_change (board_id, target_key, field, value)
				VALUES ($1, 'sensor:1', 'name', '{"name":"stale"}'::jsonb)`, board)

			handOver(board)

			assert.Equal(t, "cancelled", releaseTestState(t, pool, approval.ApprovalID))
			assert.Equal(t, 0, releaseBoardCount(t, pool,
				`SELECT count(*) FROM sensor_desired_change WHERE board_id = $1 AND valid_to IS NULL`, board))
			_, pending, err := repo.GetPendingFirmwareApproval(ctx, board)
			require.NoError(t, err)
			assert.False(t, pending)
			assert.Equal(t, 0, releaseBoardCount(t, pool, releaseBoardOpenOffer, board))

			// The earlier period's approval is not shown as the current one's.
			history, err := repo.ListBoardFirmwareHistory(ctx, board, "esp32")
			require.NoError(t, err)
			require.Len(t, history, 1)
			assert.Nil(t, history[0].ApprovalState)
		})
	}
}
