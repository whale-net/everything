//go:build integration

package main

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/libs/go/grpcauth"
)

// Owner-only board reads against real Postgres: an owned board is listed with
// its readings, a non-owner and an unknown account get nothing, an unowned
// board is absent, and a reading from before the owner's window is withheld.
func TestBoardReadsOwner_AgainstPostgres(t *testing.T) {
	ctx := context.Background()
	repo, pool := newTestRepository(t)
	srv := NewLeafLabAPIServer(repo, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))

	ownerID := seedLeafLabUser(t, pool, "reads-owner")
	seedLeafLabUser(t, pool, "reads-other")
	mine := seedBoard(t, pool, "reads-mine")
	unowned := seedBoard(t, pool, "reads-unowned")
	openBoardOwnerHistory(t, pool, mine, ownerID)
	_, err := pool.Exec(ctx, `UPDATE board_owner_history SET valid_from = NOW() - INTERVAL '1 day' WHERE board_id = $1 AND valid_to IS NULL`, mine)
	require.NoError(t, err)

	typeID := seedSensorType(t, pool, "owner-only-temperature")
	current := seedSensor(t, pool, mine, typeID, "current")
	old := seedSensor(t, pool, mine, typeID, "old-only")
	seedReading(t, pool, current, time.Now().Add(-time.Minute), true)
	seedReading(t, pool, old, time.Now().Add(-48*time.Hour), true)

	ownerCtx := grpcauth.ContextWithClaims(ctx, &grpcauth.Claims{Subject: "reads-owner"})

	list, err := srv.ListBoardsWithState(ownerCtx, &pb.ListBoardsWithStateRequest{})
	require.NoError(t, err)
	require.Len(t, list.Boards, 1)
	assert.EqualValues(t, mine, list.Boards[0].BoardId)
	assert.Equal(t, pb.ReportingState_REPORTING_STATE_REPORTING, list.Boards[0].ReportingState)

	for _, subject := range []string{"reads-other", "reads-nobody"} {
		c := grpcauth.ContextWithClaims(ctx, &grpcauth.Claims{Subject: subject})
		withState, err := srv.ListBoardsWithState(c, &pb.ListBoardsWithStateRequest{})
		require.NoError(t, err, subject)
		assert.Empty(t, withState.Boards, subject)
		boards, err := srv.ListBoards(c, &pb.ListBoardsRequest{})
		require.NoError(t, err, subject)
		assert.Empty(t, boards.Boards, subject)
		_, err = srv.GetBoardDetail(c, &pb.GetBoardDetailRequest{BoardId: mine})
		assert.Equal(t, codes.NotFound, status.Code(err), subject)
	}

	_, err = srv.GetBoardDetail(ownerCtx, &pb.GetBoardDetailRequest{BoardId: unowned})
	assert.Equal(t, codes.NotFound, status.Code(err), "unowned board")

	detail, err := srv.GetBoardDetail(ownerCtx, &pb.GetBoardDetailRequest{BoardId: mine})
	require.NoError(t, err)
	got := map[int64]pb.ReportingState{}
	for _, s := range detail.Sensors {
		got[s.SensorId] = s.ReportingState
	}
	assert.Equal(t, map[int64]pb.ReportingState{
		current: pb.ReportingState_REPORTING_STATE_REPORTING,
		old:     pb.ReportingState_REPORTING_STATE_NEVER_REPORTED,
	}, got)
}
