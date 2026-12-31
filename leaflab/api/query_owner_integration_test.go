//go:build integration

package main

import (
	"context"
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

// insertQueryOwnerUser seeds a leaflab_user and returns its id.
func insertQueryOwnerUser(t *testing.T, pool *pgxpool.Pool, sub string) int64 {
	t.Helper()
	var id int64
	require.NoError(t, pool.QueryRow(context.Background(),
		`INSERT INTO leaflab_user (oidc_sub) VALUES ($1) RETURNING leaflab_user_id`, sub).Scan(&id))
	return id
}

// openQueryOwnership opens board ownership for userID from validFrom; fullHistory
// skips the window.
func openQueryOwnership(t *testing.T, pool *pgxpool.Pool, boardID, userID int64, validFrom time.Time, fullHistory bool) {
	t.Helper()
	_, err := pool.Exec(context.Background(), `
		INSERT INTO board_owner_history (board_id, leaflab_user_id, valid_from, full_history)
		VALUES ($1, $2, $3, $4)`, boardID, userID, validFrom, fullHistory)
	require.NoError(t, err, "open board ownership")
}

// setQueryRegionOwner makes userID the owner of regionID.
func setQueryRegionOwner(t *testing.T, pool *pgxpool.Pool, regionID, userID int64) {
	t.Helper()
	_, err := pool.Exec(context.Background(),
		`UPDATE region SET owner_leaflab_user_id = $2 WHERE region_id = $1`, regionID, userID)
	require.NoError(t, err, "set region owner")
}

func signedInAs(sub string) context.Context {
	return grpcauth.ContextWithClaims(context.Background(), &grpcauth.Claims{Subject: sub})
}

// Each owner sees only their own sensors, boards and regions through every filter kind.
func TestQueryOwner_OtherOwnersFiltersNotFound_AgainstPostgres(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	srv := NewLeafLabAPIServer(NewRepository(pool), nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	from := time.Date(2025, 6, 1, 0, 0, 0, 0, time.UTC)
	to := from.Add(time.Hour)

	userA := insertQueryOwnerUser(t, pool, "qo-owner-a")
	userB := insertQueryOwnerUser(t, pool, "qo-owner-b")
	boardA, sensorA := insertQuerySensorFixture(t, ctx, pool, "qo-board-a", "qo-a-temp", "temperature", "degC")
	boardB, sensorB := insertQuerySensorFixture(t, ctx, pool, "qo-board-b", "qo-b-hum", "humidity", "%RH")
	openQueryOwnership(t, pool, boardA, userA, from.Add(-time.Hour*24*365), true)
	openQueryOwnership(t, pool, boardB, userB, from.Add(-time.Hour*24*365), true)
	regionA := insertQueryRegion(t, ctx, pool, "qo-region-a")
	regionB := insertQueryRegion(t, ctx, pool, "qo-region-b")
	setQueryRegionOwner(t, pool, regionA, userA)
	setQueryRegionOwner(t, pool, regionB, userB)
	insertQueryReading(t, ctx, pool, sensorA, from.Add(time.Minute), 1, true)
	insertQueryReading(t, ctx, pool, sensorB, from.Add(time.Minute), 2, true)

	asA := signedInAs("qo-owner-a")
	for _, tc := range []struct {
		name   string
		filter *pb.ReadingFilter
		want   string
	}{
		{"other sensor", &pb.ReadingFilter{SensorIds: []int64{sensorB}}, "not found"},
		{"own and other sensor", &pb.ReadingFilter{SensorIds: []int64{sensorA, sensorB}}, "not found"},
		{"other board", &pb.ReadingFilter{BoardIds: []int64{boardB}}, "not found"},
		{"other region", &pb.ReadingFilter{RegionIds: []int64{regionB}}, "not found"},
		{"type only the other owner has", &pb.ReadingFilter{SensorTypes: []string{"humidity"}}, "not found"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := srv.QueryReadings(asA, &pb.QueryReadingsRequest{
				Filter: tc.filter, From: timestamppb.New(from), To: timestamppb.New(to),
			})
			require.Error(t, err)
			assert.Nil(t, resp)
			assert.Equal(t, codes.NotFound, status.Code(err))
		})
	}

	resp, err := srv.QueryReadings(asA, &pb.QueryReadingsRequest{
		Filter: &pb.ReadingFilter{SensorTypes: []string{"temperature"}},
		From:   timestamppb.New(from), To: timestamppb.New(to),
	})
	require.NoError(t, err)
	require.Len(t, resp.GetSeries(), 1)
	assert.Equal(t, sensorA, resp.GetSeries()[0].GetSensorId())
}

// A windowed owner's raw readings start at the ownership, not at the earlier data.
func TestQueryOwner_HistoryWindowAgainstPostgres(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	srv := NewLeafLabAPIServer(NewRepository(pool), nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	from := time.Date(2025, 6, 1, 0, 0, 0, 0, time.UTC)
	to := from.Add(time.Hour)
	windowStart := from.Add(30 * time.Minute)

	user := insertQueryOwnerUser(t, pool, "qo-window-owner")
	board, sensor := insertQuerySensorFixture(t, ctx, pool, "qo-window-board", "qo-window-temp", "temperature", "degC")
	openQueryOwnership(t, pool, board, user, windowStart, false)
	insertQueryReading(t, ctx, pool, sensor, from.Add(10*time.Minute), 1, true)
	insertQueryReading(t, ctx, pool, sensor, from.Add(40*time.Minute), 2, true)

	resp, err := srv.QueryReadings(signedInAs("qo-window-owner"), &pb.QueryReadingsRequest{
		Filter: &pb.ReadingFilter{SensorIds: []int64{sensor}},
		From:   timestamppb.New(from), To: timestamppb.New(to),
	})
	require.NoError(t, err)
	require.Len(t, resp.GetSeries(), 1)
	points := resp.GetSeries()[0].GetPoints()
	require.Len(t, points, 1)
	assert.EqualValues(t, 2, points[0].GetAverage())
}

// Mine > Theirs > Mine: a filter on the top Mine region reads neither the Theirs
// region nor the Mine region beneath it, and the Theirs region cannot be named.
func TestQueryOwner_RegionWalkStopsAtOtherOwner_AgainstPostgres(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	srv := NewLeafLabAPIServer(NewRepository(pool), nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	from := time.Date(2025, 6, 1, 0, 0, 0, 0, time.UTC)
	to := from.Add(time.Hour)
	histStart := from.Add(-24 * time.Hour)

	userA := insertQueryOwnerUser(t, pool, "qo-walk-a")
	userB := insertQueryOwnerUser(t, pool, "qo-walk-b")
	board, sensor := insertQuerySensorFixture(t, ctx, pool, "qo-walk-board", "qo-walk-temp", "temperature", "degC")
	openQueryOwnership(t, pool, board, userA, histStart, true)

	top := insertQueryRegion(t, ctx, pool, "qo-walk-mine-top")
	mid := insertQueryRegion(t, ctx, pool, "qo-walk-theirs-mid")
	leaf := insertQueryRegion(t, ctx, pool, "qo-walk-mine-leaf")
	setQueryRegionOwner(t, pool, top, userA)
	setQueryRegionOwner(t, pool, mid, userB)
	setQueryRegionOwner(t, pool, leaf, userA)
	setRegionParentHistory(t, ctx, pool, top, nil, histStart, nil, false)
	setRegionParentHistory(t, ctx, pool, mid, &top, histStart, nil, false)
	setRegionParentHistory(t, ctx, pool, leaf, &mid, histStart, nil, false)

	insertQueryReadingInRegion(t, ctx, pool, sensor, &top, from.Add(time.Minute), 1, true)
	insertQueryReadingInRegion(t, ctx, pool, sensor, &leaf, from.Add(2*time.Minute), 2, true)

	asA := signedInAs("qo-walk-a")
	resp, err := srv.QueryReadings(asA, &pb.QueryReadingsRequest{
		Filter: &pb.ReadingFilter{RegionIds: []int64{top}},
		From:   timestamppb.New(from), To: timestamppb.New(to),
	})
	require.NoError(t, err)
	require.Len(t, resp.GetSeries(), 1)
	points := resp.GetSeries()[0].GetPoints()
	require.Len(t, points, 1)
	assert.EqualValues(t, 1, points[0].GetAverage())

	_, err = srv.QueryReadings(asA, &pb.QueryReadingsRequest{
		Filter: &pb.ReadingFilter{RegionIds: []int64{mid}},
		From:   timestamppb.New(from), To: timestamppb.New(to),
	})
	assert.Equal(t, codes.NotFound, status.Code(err))
}

// A series' location paths name only the caller's own regions.
func TestQueryOwner_LocationPathsOnlyOwnRegions_AgainstPostgres(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	srv := NewLeafLabAPIServer(NewRepository(pool), nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	from := time.Date(2025, 6, 1, 0, 0, 0, 0, time.UTC)
	to := from.Add(time.Hour)

	userA := insertQueryOwnerUser(t, pool, "qo-path-a")
	userB := insertQueryOwnerUser(t, pool, "qo-path-b")
	board, sensor := insertQuerySensorFixture(t, ctx, pool, "qo-path-board", "qo-path-temp", "temperature", "degC")
	openQueryOwnership(t, pool, board, userA, from.Add(-time.Hour*24*365), true)

	mine := insertQueryRegion(t, ctx, pool, "qo-path-mine")
	theirs := insertQueryRegion(t, ctx, pool, "qo-path-theirs")
	setQueryRegionOwner(t, pool, mine, userA)
	setQueryRegionOwner(t, pool, theirs, userB)
	insertQueryReadingInRegion(t, ctx, pool, sensor, &mine, from.Add(time.Minute), 1, true)
	insertQueryReadingInRegion(t, ctx, pool, sensor, &theirs, from.Add(2*time.Minute), 2, true)

	resp, err := srv.QueryReadings(signedInAs("qo-path-a"), &pb.QueryReadingsRequest{
		Filter: &pb.ReadingFilter{SensorIds: []int64{sensor}},
		From:   timestamppb.New(from), To: timestamppb.New(to),
	})
	require.NoError(t, err)
	require.Len(t, resp.GetSeries(), 1)
	assert.Equal(t, []string{"qo-path-mine"}, resp.GetSeries()[0].GetLocationPaths())
}
