//go:build integration

package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/libs/go/grpcauth"
)

// fullHistoryOwnerCtx makes sub the board's owner with the full-history flag
// set, as the upgrade does for an owner with no earlier owner, and returns a
// signed-in context for sub.
func fullHistoryOwnerCtx(t *testing.T, pool *pgxpool.Pool, boardID int64, sub string) context.Context {
	t.Helper()
	openBoardOwnerHistory(t, pool, boardID, seedLeafLabUser(t, pool, sub))
	_, err := pool.Exec(context.Background(),
		`UPDATE board_owner_history SET full_history = TRUE WHERE board_id = $1 AND valid_to IS NULL`, boardID)
	require.NoError(t, err)
	return grpcauth.ContextWithClaims(context.Background(), &grpcauth.Claims{Subject: sub})
}

// A windowed owner's reading history starts at the ownership; a full-history
// owner of the same data sees all of it.
func TestOwnerWindowReadingHistoryClampedToOwnership(t *testing.T) {
	ctx := context.Background()
	repo, pool := newTestRepository(t)
	srv := NewLeafLabAPIServer(repo, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	typeID := seedSensorType(t, pool, "owner-window-temperature")

	windowed := seedBoard(t, pool, "window-windowed")
	openBoardOwnerHistory(t, pool, windowed, seedLeafLabUser(t, pool, "window-windowed-owner"))
	_, err := pool.Exec(ctx, `UPDATE board_owner_history SET valid_from = NOW() - INTERVAL '1 day' WHERE board_id = $1 AND valid_to IS NULL`, windowed)
	require.NoError(t, err)
	full := seedBoard(t, pool, "window-full")
	fullCtx := fullHistoryOwnerCtx(t, pool, full, "window-full-owner")
	windowedCtx := grpcauth.ContextWithClaims(ctx, &grpcauth.Claims{Subject: "window-windowed-owner"})

	windowedSensor := seedSensor(t, pool, windowed, typeID, "probe")
	fullSensor := seedSensor(t, pool, full, typeID, "probe")
	for _, id := range []int64{windowedSensor, fullSensor} {
		seedReading(t, pool, id, time.Now().Add(-48*time.Hour), true)
		seedReading(t, pool, id, time.Now().Add(-time.Minute), true)
	}

	count := func(c context.Context, sensorID int64) int {
		resp, err := srv.GetSensorReadingHistory(c, &pb.GetSensorReadingHistoryRequest{
			SensorId: sensorID,
			From:     timestamppb.New(time.Now().Add(-72 * time.Hour)),
			To:       timestamppb.New(time.Now().Add(time.Hour)),
		})
		require.NoError(t, err)
		return len(resp.Points)
	}
	assert.Equal(t, 1, count(windowedCtx, windowedSensor), "readings before the ownership are absent")
	assert.Equal(t, 2, count(fullCtx, fullSensor), "full-history owner keeps every reading")
}

// Another owner's sensor, board and change read as the same NotFound as an
// unknown id, on every sensor-level read.
func TestOwnerWindowOtherOwnerGetsNotFound(t *testing.T) {
	b := newSubmitBoard(t)
	b.acceptedConfig()
	sensorID := b.sensorNamed("light")
	changeID := b.addSHT3x(0x44, refusalNew("air"))
	seedLeafLabUser(t, b.pool, "window-stranger")
	stranger := boardRegionCallerCtx("window-stranger")
	from, to := timestamppb.New(time.Now().Add(-time.Hour)), timestamppb.New(time.Now().Add(time.Hour))

	_, err := b.srv.GetSensorReadingHistory(stranger, &pb.GetSensorReadingHistoryRequest{SensorId: sensorID, From: from, To: to})
	assert.Equal(t, codes.NotFound, status.Code(err), "reading history")
	_, err = b.srv.GetSensorWiringHistory(stranger, &pb.GetSensorWiringHistoryRequest{SensorId: sensorID})
	assert.Equal(t, codes.NotFound, status.Code(err), "wiring history")
	_, err = b.srv.GetBoardSensorTimeline(stranger, &pb.GetBoardSensorTimelineRequest{BoardId: b.boardID})
	assert.Equal(t, codes.NotFound, status.Code(err), "sensor timeline")
	_, err = b.srv.ListSensorChanges(stranger, &pb.ListSensorChangesRequest{BoardId: b.boardID})
	assert.Equal(t, codes.NotFound, status.Code(err), "list changes")

	_, err = b.srv.GetSensorChange(stranger, &pb.GetSensorChangeRequest{ChangeId: changeID})
	assert.Equal(t, codes.NotFound, status.Code(err), "get change")
	assert.Equal(t, fmt.Sprintf("sensor change %d not found", changeID), status.Convert(err).Message(),
		"another owner's change reads exactly like an unknown id")

	_, err = b.srv.GetSensorChange(b.ctx, &pb.GetSensorChangeRequest{ChangeId: changeID})
	assert.NoError(t, err, "the owner still reads the change")
}
