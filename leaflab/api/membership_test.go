package main

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/libs/go/grpcauth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Satisfy membershipStore on fakeRepository so existing server_test.go tests compile unchanged.
func (f *fakeRepository) ListSensors(context.Context, SensorFilter) ([]SensorSummaryRow, error) {
	return nil, nil
}

type membershipFakeRepo struct {
	*fakeRepository
	sensors    []SensorSummaryRow
	lastFilter SensorFilter
}

func newMembershipFakeRepo() *membershipFakeRepo {
	return &membershipFakeRepo{
		fakeRepository: newFakeRepository(),
	}
}

// ListSensors applies the board and sensor-type filters as the SQL does. The
// server applies the owner scope and the region filter itself.
func (f *membershipFakeRepo) ListSensors(_ context.Context, filter SensorFilter) ([]SensorSummaryRow, error) {
	f.lastFilter = filter
	out := make([]SensorSummaryRow, 0, len(f.sensors))
	for _, s := range f.sensors {
		if filter.BoardID != nil && s.BoardID != *filter.BoardID {
			continue
		}
		if filter.SensorType != nil && s.SensorType != *filter.SensorType {
			continue
		}
		out = append(out, s)
	}
	return out, nil
}

func TestListSensorTypes_UnauthenticatedRejected(t *testing.T) {
	srv := NewLeafLabAPIServer(newMembershipFakeRepo(), &fakePublisher{}, slog.Default())
	_, err := srv.ListSensorTypes(context.Background(), &pb.ListSensorTypesRequest{})
	require.Error(t, err)
	assert.Equal(t, codes.Unauthenticated, status.Code(err))
}

func TestListSensors_UnauthenticatedRejected(t *testing.T) {
	srv := NewLeafLabAPIServer(newMembershipFakeRepo(), &fakePublisher{}, slog.Default())
	_, err := srv.ListSensors(context.Background(), &pb.ListSensorsRequest{})
	require.Error(t, err)
	assert.Equal(t, codes.Unauthenticated, status.Code(err))
}

func TestListSensorTypes_EmptyReturnsEmptySlice(t *testing.T) {
	repo := newMembershipFakeRepo()
	srv := NewLeafLabAPIServer(repo, &fakePublisher{}, slog.Default())
	ctx := grpcauth.ContextWithClaims(context.Background(), &grpcauth.Claims{Subject: "sub-new"})

	resp, err := srv.ListSensorTypes(ctx, &pb.ListSensorTypesRequest{})
	require.NoError(t, err)
	assert.NotNil(t, resp.SensorTypes)
	assert.Empty(t, resp.SensorTypes)
}

func TestListSensorTypes_OnlyTypesOfOwnedSensors(t *testing.T) {
	repo := newMembershipFakeRepo()
	repo.users["sub-alice"] = 1
	repo.owners[3] = 1
	repo.owners[4] = 2
	repo.sensors = []SensorSummaryRow{
		{SensorID: 10, BoardID: 3, SensorType: "temperature"},
		{SensorID: 11, BoardID: 3, SensorType: "humidity"},
		{SensorID: 12, BoardID: 4, SensorType: "co2"},
	}
	srv := NewLeafLabAPIServer(repo, &fakePublisher{}, slog.Default())
	ctx := grpcauth.ContextWithClaims(context.Background(), &grpcauth.Claims{Subject: "sub-alice"})

	resp, err := srv.ListSensorTypes(ctx, &pb.ListSensorTypesRequest{})
	require.NoError(t, err)
	assert.Equal(t, []string{"humidity", "temperature"}, resp.SensorTypes)
}

func TestListSensors_ForwardsFiltersAndMapsSummary(t *testing.T) {
	repo := newMembershipFakeRepo()
	repo.users["sub-alice"] = 1
	repo.owners[3] = 1
	seedFakeRegion(repo.fakeRepository, 5, "Greenhouse", 0, 1)
	regionID := int64(5)
	repo.sensors = []SensorSummaryRow{
		{
			SensorID:            10,
			SensorName:          "Shelf Temp",
			BoardID:             3,
			BoardName:           "Board A",
			SensorType:          "temperature",
			Unit:                "degC",
			CurrentLocationPath: "stale path from the repository",
			RegionID:            &regionID,
		},
	}
	srv := NewLeafLabAPIServer(repo, &fakePublisher{}, slog.Default())
	ctx := grpcauth.ContextWithClaims(context.Background(), &grpcauth.Claims{Subject: "sub-alice"})

	boardID := int64(3)
	sensorType := "temperature"
	resp, err := srv.ListSensors(ctx, &pb.ListSensorsRequest{
		RegionId:   &regionID,
		BoardId:    &boardID,
		SensorType: &sensorType,
	})
	require.NoError(t, err)
	require.NotNil(t, repo.lastFilter.BoardID)
	assert.Equal(t, int64(3), *repo.lastFilter.BoardID)
	require.NotNil(t, repo.lastFilter.SensorType)
	assert.Equal(t, "temperature", *repo.lastFilter.SensorType)

	require.Len(t, resp.Sensors, 1)
	s := resp.Sensors[0]
	assert.Equal(t, int64(10), s.SensorId)
	assert.Equal(t, "Shelf Temp", s.SensorName)
	assert.Equal(t, int64(3), s.BoardId)
	assert.Equal(t, "Board A", s.BoardName)
	assert.Equal(t, "temperature", s.SensorType)
	assert.Equal(t, "degC", s.Unit)
	assert.Equal(t, "Greenhouse", s.CurrentLocationPath)
	require.NotNil(t, s.RegionId)
	assert.Equal(t, int64(5), *s.RegionId)
}

func TestListSensors_NilRequestAndEmptyResult(t *testing.T) {
	repo := newMembershipFakeRepo()
	srv := NewLeafLabAPIServer(repo, &fakePublisher{}, slog.Default())
	ctx := grpcauth.ContextWithClaims(context.Background(), &grpcauth.Claims{Subject: "sub-new"})

	resp, err := srv.ListSensors(ctx, nil)
	require.NoError(t, err)
	assert.NotNil(t, resp.Sensors)
	assert.Empty(t, resp.Sensors)
	assert.Nil(t, repo.lastFilter.BoardID)
	assert.Nil(t, repo.lastFilter.SensorType)
}

// Other owners' boards and regions, and ids that do not exist, get one
// NotFound, even when the same request also names something the caller owns.
func TestListSensors_UnseeableBoardOrRegionIsNotFound(t *testing.T) {
	repo := newMembershipFakeRepo()
	repo.users["sub-alice"] = 1
	repo.owners[3] = 1
	repo.owners[4] = 2
	seedFakeRegion(repo.fakeRepository, 5, "Greenhouse", 0, 1)
	seedFakeRegion(repo.fakeRepository, 9, "Theirs", 0, 2)
	srv := NewLeafLabAPIServer(repo, &fakePublisher{}, slog.Default())
	ctx := grpcauth.ContextWithClaims(context.Background(), &grpcauth.Claims{Subject: "sub-alice"})

	cases := map[string]*pb.ListSensorsRequest{
		"other owner's board":           {BoardId: int64Ptr(4)},
		"unknown board":                 {BoardId: int64Ptr(999)},
		"other owner's region":          {RegionId: int64Ptr(9)},
		"unknown region":                {RegionId: int64Ptr(999)},
		"owned board with other region": {BoardId: int64Ptr(3), RegionId: int64Ptr(9)},
		"owned region with other board": {RegionId: int64Ptr(5), BoardId: int64Ptr(4)},
	}
	for name, req := range cases {
		_, err := srv.ListSensors(ctx, req)
		assert.Equal(t, codes.NotFound, status.Code(err), name)
	}
}

// A sensor type only other owners have matches nothing, the same as a type nobody has.
func TestListSensors_TypeOnlyOthersHaveMatchesNothing(t *testing.T) {
	repo := newMembershipFakeRepo()
	repo.users["sub-alice"] = 1
	repo.owners[3] = 1
	repo.owners[4] = 2
	repo.sensors = []SensorSummaryRow{
		{SensorID: 10, BoardID: 3, SensorType: "temperature"},
		{SensorID: 11, BoardID: 4, SensorType: "humidity"},
	}
	srv := NewLeafLabAPIServer(repo, &fakePublisher{}, slog.Default())
	ctx := grpcauth.ContextWithClaims(context.Background(), &grpcauth.Claims{Subject: "sub-alice"})

	othersType, err := srv.ListSensors(ctx, &pb.ListSensorsRequest{SensorType: strPtrMembership("humidity")})
	require.NoError(t, err)
	nobodysType, err := srv.ListSensors(ctx, &pb.ListSensorsRequest{SensorType: strPtrMembership("co2")})
	require.NoError(t, err)
	assert.Empty(t, othersType.Sensors)
	assert.Equal(t, nobodysType.Sensors, othersType.Sensors)
}

func TestListSensors_OtherOwnersAndHiddenSensorsAreNotListed(t *testing.T) {
	repo := newMembershipFakeRepo()
	repo.users["sub-alice"] = 1
	repo.owners[3] = 1
	repo.owners[4] = 2
	repo.hiddenSensors = map[int64]bool{12: true}
	repo.sensors = []SensorSummaryRow{
		{SensorID: 10, BoardID: 3},
		{SensorID: 11, BoardID: 4},
		{SensorID: 12, BoardID: 3},
	}
	srv := NewLeafLabAPIServer(repo, &fakePublisher{}, slog.Default())
	ctx := grpcauth.ContextWithClaims(context.Background(), &grpcauth.Claims{Subject: "sub-alice"})

	resp, err := srv.ListSensors(ctx, &pb.ListSensorsRequest{})
	require.NoError(t, err)
	require.Len(t, resp.Sensors, 1)
	assert.Equal(t, int64(10), resp.Sensors[0].SensorId)
}

// Mine > Theirs > Mine2: Mine2 is top level for the caller, carries no trace of
// Theirs, and is not counted under Mine. A sensor in Theirs is unplaced.
func TestListSensors_LocationUnderOthersRegionIsUnplaced(t *testing.T) {
	repo := newMembershipFakeRepo()
	repo.users["sub-alice"] = 1
	repo.owners[3] = 1
	seedFakeRegion(repo.fakeRepository, 10, "Mine", 0, 1)
	seedFakeRegion(repo.fakeRepository, 11, "Theirs", 10, 2)
	seedFakeRegion(repo.fakeRepository, 12, "Mine2", 11, 1)
	repo.sensors = []SensorSummaryRow{
		{SensorID: 20, BoardID: 3, RegionID: int64Ptr(12), CurrentLocationPath: "Mine / Theirs / Mine2"},
		{SensorID: 21, BoardID: 3, RegionID: int64Ptr(11), CurrentLocationPath: "Mine / Theirs"},
		{SensorID: 22, BoardID: 3, RegionID: int64Ptr(10), CurrentLocationPath: "Mine"},
	}
	srv := NewLeafLabAPIServer(repo, &fakePublisher{}, slog.Default())
	ctx := grpcauth.ContextWithClaims(context.Background(), &grpcauth.Claims{Subject: "sub-alice"})

	resp, err := srv.ListSensors(ctx, &pb.ListSensorsRequest{})
	require.NoError(t, err)
	require.Len(t, resp.Sensors, 3)
	byID := map[int64]*pb.SensorSummary{}
	for _, s := range resp.Sensors {
		byID[s.SensorId] = s
	}
	assert.Equal(t, "Mine2", byID[20].CurrentLocationPath)
	require.NotNil(t, byID[20].RegionId)
	assert.Equal(t, int64(12), *byID[20].RegionId)
	assert.Empty(t, byID[21].CurrentLocationPath)
	assert.Nil(t, byID[21].RegionId)
	assert.Equal(t, "Mine", byID[22].CurrentLocationPath)

	// Filtering on Mine does not reach Mine2, which the caller sees as top level.
	under, err := srv.ListSensors(ctx, &pb.ListSensorsRequest{RegionId: int64Ptr(10)})
	require.NoError(t, err)
	require.Len(t, under.Sensors, 1)
	assert.Equal(t, int64(22), under.Sensors[0].SensorId)
}

func TestListSensors_LastHeardBeforeOwnershipIsNil(t *testing.T) {
	ownedFrom := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	repo := newMembershipFakeRepo()
	repo.users["sub-alice"] = 1
	repo.owners[3] = 1
	repo.historyFrom[3] = ownedFrom
	before := ownedFrom.Add(-time.Hour)
	after := ownedFrom.Add(time.Hour)
	repo.sensors = []SensorSummaryRow{
		{SensorID: 10, BoardID: 3, LastHeardAt: &before},
		{SensorID: 11, BoardID: 3, LastHeardAt: &after},
	}
	srv := NewLeafLabAPIServer(repo, &fakePublisher{}, slog.Default())
	ctx := grpcauth.ContextWithClaims(context.Background(), &grpcauth.Claims{Subject: "sub-alice"})

	resp, err := srv.ListSensors(ctx, &pb.ListSensorsRequest{})
	require.NoError(t, err)
	require.Len(t, resp.Sensors, 2)
	assert.Nil(t, resp.Sensors[0].LastHeard)
	assert.NotNil(t, resp.Sensors[1].LastHeard)
}

func strPtrMembership(s string) *string {
	return &s
}
