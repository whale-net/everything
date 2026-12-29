package main

import (
	"context"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/libs/go/grpcauth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Satisfy membershipStore on fakeRepository so existing server_test.go tests compile unchanged.
func (f *fakeRepository) ListSensorTypes(context.Context) ([]string, error) {
	return nil, nil
}

func (f *fakeRepository) ListSensors(context.Context, SensorFilter) ([]SensorSummaryRow, error) {
	return nil, nil
}

type membershipFakeRepo struct {
	*fakeRepository
	types      []string
	sensors    []SensorSummaryRow
	lastFilter SensorFilter
}

func newMembershipFakeRepo() *membershipFakeRepo {
	return &membershipFakeRepo{
		fakeRepository: newFakeRepository(),
	}
}

func (f *membershipFakeRepo) ListSensorTypes(context.Context) ([]string, error) {
	return f.types, nil
}

func (f *membershipFakeRepo) ListSensors(_ context.Context, filter SensorFilter) ([]SensorSummaryRow, error) {
	f.lastFilter = filter
	return f.sensors, nil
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

func TestListSensorTypes_ReturnsTypes(t *testing.T) {
	repo := newMembershipFakeRepo()
	repo.users["sub-alice"] = 1
	repo.types = []string{"humidity", "temperature"}
	srv := NewLeafLabAPIServer(repo, &fakePublisher{}, slog.Default())
	ctx := grpcauth.ContextWithClaims(context.Background(), &grpcauth.Claims{Subject: "sub-alice"})

	resp, err := srv.ListSensorTypes(ctx, &pb.ListSensorTypesRequest{})
	require.NoError(t, err)
	assert.Equal(t, []string{"humidity", "temperature"}, resp.SensorTypes)
}

func TestListSensors_ForwardsFiltersAndMapsSummary(t *testing.T) {
	repo := newMembershipFakeRepo()
	repo.users["sub-alice"] = 1
	repo.sensors = []SensorSummaryRow{
		{
			SensorID:            10,
			SensorName:          "Shelf Temp",
			BoardID:             3,
			BoardName:           "Board A",
			SensorType:          "temperature",
			Unit:                "degC",
			CurrentLocationPath: "Greenhouse / Shelf 1",
		},
	}
	srv := NewLeafLabAPIServer(repo, &fakePublisher{}, slog.Default())
	ctx := grpcauth.ContextWithClaims(context.Background(), &grpcauth.Claims{Subject: "sub-alice"})

	regionID := int64(5)
	boardID := int64(3)
	sensorType := "temperature"
	resp, err := srv.ListSensors(ctx, &pb.ListSensorsRequest{
		RegionId:   &regionID,
		BoardId:    &boardID,
		SensorType: &sensorType,
	})
	require.NoError(t, err)
	require.NotNil(t, repo.lastFilter.RegionID)
	assert.Equal(t, int64(5), *repo.lastFilter.RegionID)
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
	assert.Equal(t, "Greenhouse / Shelf 1", s.CurrentLocationPath)
}

func TestListSensors_NilRequestAndEmptyResult(t *testing.T) {
	repo := newMembershipFakeRepo()
	srv := NewLeafLabAPIServer(repo, &fakePublisher{}, slog.Default())
	ctx := grpcauth.ContextWithClaims(context.Background(), &grpcauth.Claims{Subject: "sub-new"})

	resp, err := srv.ListSensors(ctx, nil)
	require.NoError(t, err)
	assert.NotNil(t, resp.Sensors)
	assert.Empty(t, resp.Sensors)
	assert.Nil(t, repo.lastFilter.RegionID)
	assert.Nil(t, repo.lastFilter.BoardID)
	assert.Nil(t, repo.lastFilter.SensorType)
}
