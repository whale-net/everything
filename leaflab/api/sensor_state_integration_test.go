//go:build integration

// Real-Postgres coverage for the state and last-heard time of listed sensors,
// and for data queries ignoring state.
package main

import (
	"bytes"
	"context"
	"encoding/csv"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/apitoken"
	"github.com/whale-net/everything/leaflab/desiredstate"
	"github.com/whale-net/everything/libs/go/grpcauth"
)

func TestSensorState_ListingsAndExports(t *testing.T) {
	ctx := context.Background()
	repo, pool := newTestRepository(t)
	srv := NewLeafLabAPIServer(repo, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))

	userID := seedLeafLabUser(t, pool, "state-owner")
	authCtx := grpcauth.ContextWithClaims(ctx, &grpcauth.Claims{Subject: "state-owner"})
	boardID := seedBoard(t, pool, "state-board")
	openBoardOwnerHistory(t, pool, boardID, userID)
	// Long offline: state is what the last report said.
	_, err := pool.Exec(ctx, `UPDATE board SET last_seen_at = NOW() - INTERVAL '30 days' WHERE board_id = $1`, boardID)
	require.NoError(t, err)
	// Ownership predates the readings below, so they fall inside the owner's window.
	_, err = pool.Exec(ctx, `UPDATE board_owner_history SET valid_from = NOW() - INTERVAL '3 days' WHERE board_id = $1 AND valid_to IS NULL`, boardID)
	require.NoError(t, err)

	typeID := seedSensorType(t, pool, "temperature")
	silent := seedSensor(t, pool, boardID, typeID, "never-read")
	failing := seedSensor(t, pool, boardID, typeID, "failing")
	missing := seedSensor(t, pool, boardID, typeID, "missing")
	retired := seedSensor(t, pool, boardID, typeID, "retired")

	heard := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	seedReading(t, pool, failing, heard.Add(-time.Hour), true)
	seedReading(t, pool, failing, heard, false)
	seedReading(t, pool, missing, heard, true)
	seedReading(t, pool, retired, heard, true)

	// An absence that has ended no longer counts; an open one does.
	_, err = pool.Exec(ctx, `
		INSERT INTO sensor_report_absence_history (sensor_id, valid_from, valid_to)
		VALUES ($1, NOW() - INTERVAL '2 days', NOW() - INTERVAL '1 day'), ($2, NOW(), NULL)
	`, failing, missing)
	require.NoError(t, err)
	require.NoError(t, desiredstate.Retire(ctx, pool, []int64{retired}))

	type listed struct {
		state pb.SensorState
		heard *timestamppb.Timestamp
	}
	want := map[int64]listed{
		silent:  {state: pb.SensorState_SENSOR_STATE_ACTIVE},
		failing: {state: pb.SensorState_SENSOR_STATE_ACTIVE, heard: timestamppb.New(heard)},
		missing: {state: pb.SensorState_SENSOR_STATE_INACTIVE, heard: timestamppb.New(heard)},
		retired: {state: pb.SensorState_SENSOR_STATE_RETIRED, heard: timestamppb.New(heard)},
	}

	list, err := srv.ListSensors(authCtx, &pb.ListSensorsRequest{BoardId: &boardID})
	require.NoError(t, err)
	got := map[int64]listed{}
	for _, s := range list.Sensors {
		got[s.SensorId] = listed{s.State, s.LastHeard}
	}
	assert.Equal(t, want, got, "ListSensors")

	detail, err := srv.GetBoardDetail(authCtx, &pb.GetBoardDetailRequest{BoardId: boardID})
	require.NoError(t, err)
	got = map[int64]listed{}
	for _, s := range detail.Sensors {
		got[s.SensorId] = listed{s.State, s.LastHeard}
	}
	assert.Equal(t, want, got, "GetBoardDetail")

	// A real read-only token lists the same states, and none of another
	// owner's sensors.
	otherID := seedLeafLabUser(t, pool, "state-other")
	otherBoard := seedBoard(t, pool, "state-other-board")
	openBoardOwnerHistory(t, pool, otherBoard, otherID)
	seedSensor(t, pool, otherBoard, typeID, "not-yours")

	store, err := apitoken.NewStore(ctx, pool)
	require.NoError(t, err)
	raw, _, err := store.MintTokensPage(ctx, "state-owner", "read-only", false)
	require.NoError(t, err)
	listAsToken := func(req *pb.ListSensorsRequest) (any, error) {
		return selectiveUnaryInterceptor(nil, store)(
			metadata.NewIncomingContext(ctx, metadata.Pairs("authorization", "Bearer "+raw)), req,
			&grpc.UnaryServerInfo{FullMethod: "/leaflab.api.v1.LeafLabAPI/ListSensors"},
			func(ctx context.Context, _ any) (any, error) { return srv.ListSensors(ctx, req) })
	}
	resp, err := listAsToken(&pb.ListSensorsRequest{})
	require.NoError(t, err)
	got = map[int64]listed{}
	for _, s := range resp.(*pb.ListSensorsResponse).Sensors {
		got[s.SensorId] = listed{s.State, s.LastHeard}
	}
	assert.Equal(t, want, got, "ListSensors with a read-only token")
	_, err = listAsToken(&pb.ListSensorsRequest{BoardId: &otherBoard})
	assert.Equal(t, codes.PermissionDenied, status.Code(err))

	// Exports include the retired and inactive sensors' readings.
	stream := &integrationExportStream{ctx: authCtx}
	require.NoError(t, srv.ExportReadings(&pb.ExportReadingsRequest{
		Filter: &pb.ReadingFilter{BoardIds: []int64{boardID}},
		From:   timestamppb.New(heard.Add(-24 * time.Hour)),
		To:     timestamppb.New(heard.Add(time.Minute)),
		Format: pb.ExportFormat_EXPORT_FORMAT_CSV,
	}, stream))
	records, err := csv.NewReader(bytes.NewReader(stream.payload())).ReadAll()
	require.NoError(t, err)
	assert.Len(t, records, 5, "header and all four readings")

	queried, err := srv.QueryReadings(authCtx, &pb.QueryReadingsRequest{
		Filter: &pb.ReadingFilter{BoardIds: []int64{boardID}},
		From:   timestamppb.New(heard.Add(-24 * time.Hour)),
		To:     timestamppb.New(heard.Add(time.Minute)),
	})
	require.NoError(t, err)
	series := map[int64]bool{}
	for _, s := range queried.Series {
		series[s.SensorId] = true
	}
	assert.True(t, series[retired], "retired sensor queried")
	assert.True(t, series[missing], "inactive sensor queried")
}
