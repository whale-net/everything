package main

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/libs/go/grpcauth"
)

// queryOwnerFixture gives user 1 board 10 (sensor 1, temperature) and user 2 board 20
// (sensor 2, humidity), with region 100 owned by user 1 and region 200 by user 2.
func queryOwnerFixture(t *testing.T) (*queryFakeRepo, time.Time, time.Time) {
	t.Helper()
	from := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	repo := newQueryFakeRepo()
	repo.boardOwners = map[int64]int64{10: 1, 20: 2}
	repo.sensors[1] = querySensor{SensorID: 1, BoardID: 10, Name: "mine-temp", SensorType: "temperature", Unit: "C"}
	repo.sensors[2] = querySensor{SensorID: 2, BoardID: 20, Name: "theirs-hum", SensorType: "humidity", Unit: "pct"}
	repo.regionRows = map[int64]ownedRegionRow{
		100: {RegionID: 100, Name: "Mine"},
		200: {RegionID: 200, Name: "Theirs"},
	}
	repo.regionOwners = map[int64]int64{100: 1, 200: 2}
	repo.raw[1] = []ReadingPoint{{RecordedAt: from.Add(time.Minute), Value: 1}}
	repo.raw[2] = []ReadingPoint{{RecordedAt: from.Add(time.Minute), Value: 2}}
	return repo, from, from.Add(time.Hour)
}

func queryOwnerReq(filter *pb.ReadingFilter, from, to time.Time) *pb.QueryReadingsRequest {
	return &pb.QueryReadingsRequest{
		Filter: filter,
		From:   timestamppb.New(from),
		To:     timestamppb.New(to),
	}
}

func seriesSensorIDs(resp *pb.QueryReadingsResponse) []int64 {
	var ids []int64
	for _, s := range resp.GetSeries() {
		ids = append(ids, s.GetSensorId())
	}
	return ids
}

// Each filter kind naming another owner's item gets the same NotFound as a missing id.
func TestQueryReadings_OtherOwnersFilters_NotFound(t *testing.T) {
	repo, from, to := queryOwnerFixture(t)
	srv := newQueryTestServer(repo)
	caller := queryCallerCtx(1)

	cases := []struct {
		name   string
		filter *pb.ReadingFilter
		want   string
	}{
		{"other owner's sensor", &pb.ReadingFilter{SensorIds: []int64{2}}, "sensor 2 not found"},
		{"owned sensor with other owner's sensor", &pb.ReadingFilter{SensorIds: []int64{1, 2}}, "sensor 2 not found"},
		{"other owner's board", &pb.ReadingFilter{BoardIds: []int64{20}}, "board 20 not found"},
		{"owned board with other owner's board", &pb.ReadingFilter{BoardIds: []int64{10, 20}}, "board 20 not found"},
		{"other owner's region", &pb.ReadingFilter{RegionIds: []int64{200}}, "region 200 not found"},
		{"sensor type only another owner has", &pb.ReadingFilter{SensorTypes: []string{"humidity"}}, `sensor type "humidity" not found`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := srv.QueryReadings(caller, queryOwnerReq(tc.filter, from, to))
			require.Error(t, err)
			assert.Nil(t, resp)
			assert.Equal(t, codes.NotFound, status.Code(err))
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}

// A type only another owner has is refused exactly like a type nobody has.
func TestQueryReadings_OtherOwnersTypeLikeUnknownType(t *testing.T) {
	repo, from, to := queryOwnerFixture(t)
	srv := newQueryTestServer(repo)

	_, otherErr := srv.QueryReadings(queryCallerCtx(1), queryOwnerReq(&pb.ReadingFilter{SensorTypes: []string{"humidity"}}, from, to))
	_, unknownErr := srv.QueryReadings(queryCallerCtx(1), queryOwnerReq(&pb.ReadingFilter{SensorTypes: []string{"barometric"}}, from, to))
	require.Error(t, otherErr)
	require.Error(t, unknownErr)
	assert.Equal(t, status.Code(unknownErr), status.Code(otherErr))
	assert.Equal(t, "sensor type \"humidity\" not found", status.Convert(otherErr).Message())
	assert.Equal(t, "sensor type \"barometric\" not found", status.Convert(unknownErr).Message())
}

// An admin who does not own a board gets the same NotFound as anyone else.
func TestQueryReadings_AdminNonOwnerRefused(t *testing.T) {
	repo, from, to := queryOwnerFixture(t)
	repo.admins[3] = true
	srv := newQueryTestServer(repo)

	resp, err := srv.QueryReadings(queryCallerCtx(3), queryOwnerReq(&pb.ReadingFilter{SensorIds: []int64{1}}, from, to))
	require.Error(t, err)
	assert.Nil(t, resp)
	assert.Equal(t, codes.NotFound, status.Code(err))
	assert.Contains(t, err.Error(), "sensor 1 not found")

	_, err = srv.QueryReadings(queryCallerCtx(3), queryOwnerReq(&pb.ReadingFilter{BoardIds: []int64{10}}, from, to))
	assert.Equal(t, codes.NotFound, status.Code(err))
	_, err = srv.QueryReadings(queryCallerCtx(3), queryOwnerReq(&pb.ReadingFilter{RegionIds: []int64{100}}, from, to))
	assert.Equal(t, codes.NotFound, status.Code(err))
}

// Without explicit ids the caller's own sensors are returned and no one else's.
func TestQueryReadings_TwoOwners_SensorTypeFilterReturnsOwnOnly(t *testing.T) {
	repo, from, to := queryOwnerFixture(t)
	repo.sensors[3] = querySensor{SensorID: 3, BoardID: 10, Name: "mine-hum", SensorType: "humidity", Unit: "pct"}
	repo.raw[3] = []ReadingPoint{{RecordedAt: from.Add(time.Minute), Value: 3}}
	for _, id := range []int64{2, 3} {
		repo.readings[id] = []queryFakeReading{{RecordedAt: from.Add(time.Minute), Value: 1, Valid: true}}
		repo.intervals[id] = []measureInterval{{SensorID: id, SensorType: "humidity", Unit: "pct", ValidFrom: from.Add(-time.Hour), ValidTo: to.Add(time.Hour)}}
	}
	srv := newQueryTestServer(repo)

	resp, err := srv.QueryReadings(queryCallerCtx(1), queryOwnerReq(&pb.ReadingFilter{SensorTypes: []string{"humidity"}}, from, to))
	require.NoError(t, err)
	assert.Equal(t, []int64{3}, seriesSensorIDs(resp))

	resp, err = srv.QueryReadings(queryCallerCtx(2), queryOwnerReq(&pb.ReadingFilter{SensorTypes: []string{"humidity"}}, from, to))
	require.NoError(t, err)
	assert.Equal(t, []int64{2}, seriesSensorIDs(resp))
}

// Hidden sensors read as unknown, even when named with owned ids.
func TestQueryReadings_HiddenSensorNotFound(t *testing.T) {
	repo, from, to := queryOwnerFixture(t)
	repo.hiddenSensors = map[int64]bool{1: true}
	srv := newQueryTestServer(repo)

	resp, err := srv.QueryReadings(queryCallerCtx(1), queryOwnerReq(&pb.ReadingFilter{SensorIds: []int64{1}}, from, to))
	require.Error(t, err)
	assert.Nil(t, resp)
	assert.Equal(t, codes.NotFound, status.Code(err))
}

// A caller with a valid sign-in but no leaflab_user row reads nothing, and named ids are NotFound.
func TestQueryReadings_UnknownAccount_ReadsNothing(t *testing.T) {
	repo, from, to := queryOwnerFixture(t)
	srv := newQueryTestServer(repo)
	stranger := grpcauth.ContextWithClaims(context.Background(), &grpcauth.Claims{Subject: "query-stranger"})

	for _, filter := range []*pb.ReadingFilter{
		{SensorIds: []int64{1}},
		{BoardIds: []int64{10}},
		{RegionIds: []int64{100}},
		{SensorTypes: []string{"temperature"}},
	} {
		resp, err := srv.QueryReadings(stranger, queryOwnerReq(filter, from, to))
		require.Error(t, err)
		assert.Nil(t, resp)
		assert.Equal(t, codes.NotFound, status.Code(err))
	}
}

// Readings before the caller's ownership began are never returned.
func TestQueryReadings_HistoryWindowClampsReads(t *testing.T) {
	repo, from, to := queryOwnerFixture(t)
	windowStart := from.Add(30 * time.Minute)
	repo.boardOwners[10] = 2
	repo.boardHistoryFrom = map[int64]time.Time{10: windowStart}
	repo.raw[1] = []ReadingPoint{
		{RecordedAt: from.Add(10 * time.Minute), Value: 1},
		{RecordedAt: from.Add(40 * time.Minute), Value: 2},
	}
	srv := newQueryTestServer(repo)

	resp, err := srv.QueryReadings(queryCallerCtx(2), queryOwnerReq(&pb.ReadingFilter{SensorIds: []int64{1}}, from, to))
	require.NoError(t, err)
	require.Len(t, resp.GetSeries(), 1)
	points := resp.GetSeries()[0].GetPoints()
	require.Len(t, points, 1)
	assert.EqualValues(t, 2, points[0].GetAverage())
	assert.False(t, points[0].GetTime().AsTime().Before(windowStart))
}

// A window that starts after the request ends yields no points, not an error.
func TestQueryReadings_HistoryWindowAfterRangeYieldsNoPoints(t *testing.T) {
	repo, from, to := queryOwnerFixture(t)
	repo.boardOwners[10] = 2
	repo.boardHistoryFrom = map[int64]time.Time{10: to.Add(time.Hour)}
	srv := newQueryTestServer(repo)

	resp, err := srv.QueryReadings(queryCallerCtx(2), queryOwnerReq(&pb.ReadingFilter{SensorIds: []int64{1}}, from, to))
	require.NoError(t, err)
	for _, s := range resp.GetSeries() {
		assert.Empty(t, s.GetPoints())
	}
}

// A caller who owns no boards is refused named ids and gets an empty answer otherwise.
func TestQueryReadings_NoOwnedBoards_EmptyShortCircuit(t *testing.T) {
	repo, from, to := queryOwnerFixture(t)
	repo.regionRows[300] = ownedRegionRow{RegionID: 300, Name: "Empty"}
	repo.regionOwners[300] = 3
	srv := newQueryTestServer(repo)

	before := repo.queryCalls
	resp, err := srv.QueryReadings(queryCallerCtx(3), queryOwnerReq(&pb.ReadingFilter{RegionIds: []int64{300}}, from, to))
	require.NoError(t, err)
	assert.Empty(t, resp.GetSeries())
	assert.Equal(t, before, repo.queryCalls, "a caller with no boards reads no sensors")

	_, err = srv.QueryReadings(queryCallerCtx(3), queryOwnerReq(&pb.ReadingFilter{SensorIds: []int64{1}}, from, to))
	assert.Equal(t, codes.NotFound, status.Code(err))
}

// Mine > Theirs > Mine: a region filter on the top Mine region reaches neither the
// Theirs region nor the Mine region beneath it.
func TestQueryReadings_RegionWalkStopsAtOtherOwner(t *testing.T) {
	repo, from, to := queryOwnerFixture(t)
	repo.regionRows[101] = ownedRegionRow{RegionID: 101, Name: "Theirs under Mine", ParentID: ptrInt64(100)}
	repo.regionOwners[101] = 2
	repo.regionRows[102] = ownedRegionRow{RegionID: 102, Name: "Mine under Theirs", ParentID: ptrInt64(101)}
	repo.regionOwners[102] = 1
	repo.regionChildren = map[int64][]int64{100: {101}, 101: {102}}
	repo.readings[1] = []queryFakeReading{
		{RecordedAt: from.Add(time.Minute), Value: 1, Valid: true, RegionID: 100},
		{RecordedAt: from.Add(2 * time.Minute), Value: 2, Valid: true, RegionID: 102},
	}
	srv := newQueryTestServer(repo)

	resp, err := srv.QueryReadings(queryCallerCtx(1), queryOwnerReq(&pb.ReadingFilter{RegionIds: []int64{100}}, from, to))
	require.NoError(t, err)
	require.Len(t, resp.GetSeries(), 1)
	points := resp.GetSeries()[0].GetPoints()
	require.Len(t, points, 1)
	assert.EqualValues(t, 1, points[0].GetAverage())

	_, err = srv.QueryReadings(queryCallerCtx(1), queryOwnerReq(&pb.ReadingFilter{RegionIds: []int64{101}}, from, to))
	assert.Equal(t, codes.NotFound, status.Code(err))
}

// Location paths name only the caller's own regions.
func TestQueryReadings_LocationPathsOnlyOwnRegions(t *testing.T) {
	repo, from, to := queryOwnerFixture(t)
	farm := int64(10)
	repo.regionRows[10] = ownedRegionRow{RegionID: 10, Name: "Farm"}
	repo.regionRows[11] = ownedRegionRow{RegionID: 11, Name: "Barn", ParentID: &farm}
	repo.regionRows[13] = ownedRegionRow{RegionID: 13, Name: "Other Barn", ParentID: &farm}
	repo.regionOwners[10] = 2
	repo.regionOwners[13] = 2
	repo.locationRegions = map[int64][]int64{1: {11, 13}}
	srv := newQueryTestServer(repo)

	resp, err := srv.QueryReadings(queryCallerCtx(1), queryOwnerReq(&pb.ReadingFilter{SensorIds: []int64{1}}, from, to))
	require.NoError(t, err)
	require.Len(t, resp.GetSeries(), 1)
	assert.Equal(t, []string{"Barn"}, resp.GetSeries()[0].GetLocationPaths())
}

func ptrInt64(v int64) *int64 { return &v }
