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
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/whale-net/everything/leaflab/api/proto"
)

// handedOverQueryBoard seeds a board whose previous owner A held it until handover
// and whose new owner B starts at handover. It returns the board and its sensor.
func handedOverQueryBoard(t *testing.T, ctx context.Context, pool *pgxpool.Pool, handover time.Time) (boardID, sensorID int64, ownerB string) {
	t.Helper()
	userA := insertQueryOwnerUser(t, pool, "hq-owner-a")
	userB := insertQueryOwnerUser(t, pool, "hq-owner-b")
	boardID, sensorID = insertQuerySensorFixture(t, ctx, pool, "hq-board", "hq-temp", "temperature", "degC")
	openQueryOwnership(t, pool, boardID, userA, handover.Add(-time.Hour*24*365), true)
	_, err := pool.Exec(ctx, `UPDATE board_owner_history SET valid_to = $2 WHERE board_id = $1 AND valid_to IS NULL`, boardID, handover)
	require.NoError(t, err, "close previous owner")
	openQueryOwnership(t, pool, boardID, userB, handover, false)
	return boardID, sensorID, "hq-owner-b"
}

// A window holding only the previous owner's readings answers the same as a window
// holding none, for both the board_ids and sensor_types filters.
func TestTwoOwnerQueryWindowPreOwnershipReadingsAreInvisible(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	srv := NewLeafLabAPIServer(NewRepository(pool), nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	handover := time.Date(2025, 6, 1, 12, 0, 0, 0, time.UTC)
	boardID, sensorID, ownerB := handedOverQueryBoard(t, ctx, pool, handover)
	insertQueryReading(t, ctx, pool, sensorID, handover.Add(-2*time.Hour), 1, true)
	insertQueryReading(t, ctx, pool, sensorID, handover.Add(-time.Hour), 2, true)
	insertQueryReading(t, ctx, pool, sensorID, handover.Add(time.Hour), 3, true)
	asB := signedInAs(ownerB)

	query := func(c context.Context, from, to time.Time, filter *pb.ReadingFilter) *pb.QueryReadingsResponse {
		t.Helper()
		resp, err := srv.QueryReadings(c, &pb.QueryReadingsRequest{
			From:     timestamppb.New(from),
			To:       timestamppb.New(to),
			Filter:   filter,
			TimeZone: "UTC",
		})
		require.NoError(t, err)
		return resp
	}
	preOnlyFrom, preOnlyTo := handover.Add(-2*time.Hour), handover.Add(-30*time.Minute)
	emptyFrom, emptyTo := handover.Add(-6*time.Hour), handover.Add(-5*time.Hour)

	for _, tc := range []struct {
		name   string
		filter *pb.ReadingFilter
	}{
		{"board_ids", &pb.ReadingFilter{BoardIds: []int64{boardID}}},
		{"sensor_types", &pb.ReadingFilter{SensorTypes: []string{"temperature"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			preOnly := query(asB, preOnlyFrom, preOnlyTo, tc.filter)
			empty := query(asB, emptyFrom, emptyTo, tc.filter)
			assert.Empty(t, empty.GetSeries(), "window with no readings has no series")
			assert.Equal(t, len(empty.GetSeries()), len(preOnly.GetSeries()),
				"pre-ownership-only window has the same series count as an empty window")
			assert.Empty(t, preOnly.GetSeries(), "previous owner's readings do not select the sensor")
		})
	}
}

// handedOverQueryUserID returns the leaflab_user_id for a sub inserted by handedOverQueryBoard.
func handedOverQueryUserID(t *testing.T, ctx context.Context, pool *pgxpool.Pool, sub string) int64 {
	t.Helper()
	var id int64
	require.NoError(t, pool.QueryRow(ctx, `SELECT leaflab_user_id FROM leaflab_user WHERE oidc_sub = $1`, sub).Scan(&id))
	return id
}

// A window straddling the handover returns only readings from the handover on, and
// a window before the handover returns nothing for the new owner.
func TestTwoOwnerQueryWindowStraddlesHandover(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	srv := NewLeafLabAPIServer(NewRepository(pool), nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	handover := time.Date(2025, 6, 2, 12, 0, 0, 0, time.UTC)
	boardID, sensorID, ownerB := handedOverQueryBoard(t, ctx, pool, handover)
	insertQueryReading(t, ctx, pool, sensorID, handover.Add(-time.Hour), 1, true)
	insertQueryReading(t, ctx, pool, sensorID, handover.Add(time.Hour), 7, true)
	insertQueryReading(t, ctx, pool, sensorID, handover.Add(2*time.Hour), 8, true)
	asB := signedInAs(ownerB)

	resp, err := srv.QueryReadings(asB, &pb.QueryReadingsRequest{
		From:     timestamppb.New(handover.Add(-2 * time.Hour)),
		To:       timestamppb.New(handover.Add(3 * time.Hour)),
		Filter:   &pb.ReadingFilter{BoardIds: []int64{boardID}},
		TimeZone: "UTC",
	})
	require.NoError(t, err)
	require.Len(t, resp.GetSeries(), 1, "the straddling window selects the sensor on its readings from handover on")
	assert.Len(t, resp.GetSeries()[0].GetPoints(), 2, "only the two readings from handover on")

	before, err := srv.QueryReadings(asB, &pb.QueryReadingsRequest{
		From:     timestamppb.New(handover.Add(-3 * time.Hour)),
		To:       timestamppb.New(handover),
		Filter:   &pb.ReadingFilter{BoardIds: []int64{boardID}},
		TimeZone: "UTC",
	})
	require.NoError(t, err)
	assert.Empty(t, before.GetSeries(), "a window wholly before the handover has no series for the new owner")
}

// A location filter over a window holding only the previous owner's readings in that
// location answers the same as an empty window.
func TestTwoOwnerQueryWindowLocationFilterIgnoresPreOwnership(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	srv := NewLeafLabAPIServer(NewRepository(pool), nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	handover := time.Date(2025, 6, 3, 12, 0, 0, 0, time.UTC)
	_, sensorID, ownerB := handedOverQueryBoard(t, ctx, pool, handover)
	regionID := insertQueryRegion(t, ctx, pool, "hq-region")
	setQueryRegionOwner(t, pool, regionID, handedOverQueryUserID(t, ctx, pool, ownerB))
	region := &regionID
	insertQueryReadingInRegion(t, ctx, pool, sensorID, region, handover.Add(-time.Hour), 1, true)
	insertQueryReadingInRegion(t, ctx, pool, sensorID, region, handover.Add(time.Hour), 2, true)
	asB := signedInAs(ownerB)
	filter := &pb.ReadingFilter{RegionIds: []int64{regionID}}

	query := func(from, to time.Time) *pb.QueryReadingsResponse {
		t.Helper()
		resp, err := srv.QueryReadings(asB, &pb.QueryReadingsRequest{
			From: timestamppb.New(from), To: timestamppb.New(to), Filter: filter, TimeZone: "UTC",
		})
		require.NoError(t, err)
		return resp
	}
	preOnly := query(handover.Add(-2*time.Hour), handover.Add(-30*time.Minute))
	empty := query(handover.Add(-6*time.Hour), handover.Add(-5*time.Hour))
	assert.Empty(t, empty.GetSeries(), "window with no readings has no series")
	assert.Equal(t, len(empty.GetSeries()), len(preOnly.GetSeries()),
		"pre-ownership-only location window has the same series count as an empty window")

	owned := query(handover.Add(-2*time.Hour), handover.Add(2*time.Hour))
	require.Len(t, owned.GetSeries(), 1, "the owned window selects the sensor in the location")
	assert.Len(t, owned.GetSeries()[0].GetPoints(), 1, "only the reading from handover on")
}

// One request spanning two boards with different ownership starts selects each board's
// sensor only on that board's own readings.
func TestTwoOwnerQueryWindowPerBoardStartsInOneRequest(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	srv := NewLeafLabAPIServer(NewRepository(pool), nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	handover := time.Date(2025, 6, 4, 12, 0, 0, 0, time.UTC)
	boardX, sensorX, ownerB := handedOverQueryBoard(t, ctx, pool, handover)
	userB := handedOverQueryUserID(t, ctx, pool, ownerB)
	boardY, sensorY := insertQuerySensorFixture(t, ctx, pool, "hq-board-y", "hq-temp-y", "temperature", "degC")
	openQueryOwnership(t, pool, boardY, userB, handover.Add(-2*time.Hour), false)
	insertQueryReading(t, ctx, pool, sensorX, handover.Add(-time.Hour), 1, true)
	insertQueryReading(t, ctx, pool, sensorY, handover.Add(-time.Hour), 2, true)
	insertQueryReading(t, ctx, pool, sensorY, handover.Add(time.Hour), 3, true)
	asB := signedInAs(ownerB)

	for _, tc := range []struct {
		name   string
		filter *pb.ReadingFilter
	}{
		{"board_ids", &pb.ReadingFilter{BoardIds: []int64{boardX, boardY}}},
		{"sensor_types", &pb.ReadingFilter{SensorTypes: []string{"temperature"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := srv.QueryReadings(asB, &pb.QueryReadingsRequest{
				From:     timestamppb.New(handover.Add(-2 * time.Hour)),
				To:       timestamppb.New(handover.Add(2 * time.Hour)),
				Filter:   tc.filter,
				TimeZone: "UTC",
			})
			require.NoError(t, err)
			require.Len(t, resp.GetSeries(), 1, "only the board whose ownership covers the reading is selected")
			assert.Equal(t, sensorY, resp.GetSeries()[0].GetSensorId())
			assert.Len(t, resp.GetSeries()[0].GetPoints(), 2, "board Y's readings from its own start on")
		})
	}
}

// A full-history owner sees readings before the ownership start, so a window holding
// only them still selects the sensor.
func TestTwoOwnerQueryWindowFullHistoryOwnerUnchanged(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	srv := NewLeafLabAPIServer(NewRepository(pool), nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	handover := time.Date(2025, 6, 5, 12, 0, 0, 0, time.UTC)
	userC := insertQueryOwnerUser(t, pool, "hq-full-c")
	boardID, sensorID := insertQuerySensorFixture(t, ctx, pool, "hq-board-full", "hq-temp-full", "temperature", "degC")
	openQueryOwnership(t, pool, boardID, userC, handover.Add(-time.Hour*24*365), true)
	insertQueryReading(t, ctx, pool, sensorID, handover.Add(-time.Hour), 4, true)

	resp, err := srv.QueryReadings(signedInAs("hq-full-c"), &pb.QueryReadingsRequest{
		From:     timestamppb.New(handover.Add(-2 * time.Hour)),
		To:       timestamppb.New(handover.Add(-30 * time.Minute)),
		Filter:   &pb.ReadingFilter{BoardIds: []int64{boardID}},
		TimeZone: "UTC",
	})
	require.NoError(t, err)
	require.Len(t, resp.GetSeries(), 1, "full-history owner's pre-window readings select the sensor")
	assert.Equal(t, sensorID, resp.GetSeries()[0].GetSensorId())
	assert.Len(t, resp.GetSeries()[0].GetPoints(), 1)
}
