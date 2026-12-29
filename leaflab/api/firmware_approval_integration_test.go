//go:build integration

package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/libs/go/grpcauth"
)

type approveNudges struct{ keys []string }

func (n *approveNudges) Publish(_ context.Context, _, routingKey string, _ interface{}) error {
	n.keys = append(n.keys, routingKey)
	return nil
}

// ApproveRelease against the real schema: the report it judges by, the refusals,
// and what a new approval supersedes.
func TestApproveRelease_Integration(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	repo := NewRepository(pool)
	pub := &approveNudges{}
	srv := NewLeafLabAPIServer(repo, pub, (&fwrelLog{}).logger())

	owner := migration016SeedUser(t, pool, "approve-owner")
	admin := migration016SeedUser(t, pool, "approve-admin")
	_, err := pool.Exec(ctx, `INSERT INTO leaflab_user_role (leaflab_user_id, role) VALUES ($1, 'admin')`, admin)
	require.NoError(t, err)
	board := migration016SeedBoard(t, pool, "approve-board")
	_, err = pool.Exec(ctx, `INSERT INTO board_owner_history (board_id, leaflab_user_id) VALUES ($1, $2)`, board, owner)
	require.NoError(t, err)

	older := releaseTestInsert(t, repo, 3, "esp32")
	first := releaseTestInsert(t, repo, 5, "esp32")
	other := releaseTestInsert(t, repo, 6, "esp32c3")
	second := releaseTestInsert(t, repo, 7, "esp32")

	try := func(subject string, releaseID int64) error {
		_, err := srv.ApproveRelease(fwrelCtx(grpcauth.Claims{Subject: subject}),
			&pb.ApproveReleaseRequest{BoardId: board, ReleaseId: releaseID})
		return err
	}
	report := func(target any, mark any) {
		_, err := pool.Exec(ctx, `INSERT INTO board_firmware_report (board_id, hardware_target, anti_rollback_mark, login_kind)
			VALUES ($1, $2, $3, 'own')`, board, target, mark)
		require.NoError(t, err)
	}
	count := func(query string) (n int) {
		require.NoError(t, pool.QueryRow(ctx, query, board).Scan(&n))
		return n
	}

	assert.ErrorContains(t, try("approve-owner", first.ReleaseID), "not yet reported")
	report("esp32", 3)
	for _, subject := range []string{"approve-admin", "nobody"} {
		assert.Equal(t, codes.PermissionDenied, status.Code(try(subject, first.ReleaseID)), subject)
	}
	assert.ErrorContains(t, try("approve-owner", older.ReleaseID), "anti-rollback mark 3")
	assert.ErrorContains(t, try("approve-owner", other.ReleaseID), "hardware target")
	assert.Zero(t, count(`SELECT count(*) FROM firmware_release_approval WHERE board_id = $1`))
	assert.Empty(t, pub.keys)

	_, err = pool.Exec(ctx, `INSERT INTO firmware_offer (board_id, channel, build_number, image_sha256, size_bytes,
		download_location, queued_by_leaflab_user_id) VALUES ($1, 'dev', 100, 'aa', 1, 'dev.ota', $2)`, board, owner)
	require.NoError(t, err)
	require.NoError(t, try("approve-owner", first.ReleaseID))
	require.NoError(t, try("approve-owner", second.ReleaseID))
	assert.Zero(t, count(`SELECT count(*) FROM firmware_offer WHERE board_id = $1 AND superseded_at IS NULL`))
	assert.Equal(t, 1, count(`SELECT count(*) FROM firmware_release_approval WHERE board_id = $1 AND state = 'superseded'`))
	var pending int64
	require.NoError(t, pool.QueryRow(ctx, `SELECT firmware_release_id FROM firmware_release_approval
		WHERE board_id = $1 AND state = 'pending'`, board).Scan(&pending))
	assert.Equal(t, second.ReleaseID, pending)
	assert.Equal(t, []string{"leaflab.approve-board.command", "leaflab.approve-board.command"}, pub.keys)

	// The latest report decides; a mark of zero is stored as NULL.
	report("esp32", 7)
	assert.ErrorContains(t, try("approve-owner", second.ReleaseID), "anti-rollback mark 7")
	report("esp32", nil)
	require.NoError(t, try("approve-owner", older.ReleaseID))

	require.NoError(t, repo.WithdrawFirmwareRelease(ctx, first.ReleaseID, "op", "bad"))
	assert.ErrorContains(t, try("approve-owner", first.ReleaseID), "withdrawn")
}
