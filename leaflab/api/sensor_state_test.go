package main

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/apitoken"
)

func TestSensorStateOf(t *testing.T) {
	for name, tc := range map[string]struct {
		retired, missing bool
		want             pb.SensorState
	}{
		"in the last report, or no report yet": {want: pb.SensorState_SENSOR_STATE_ACTIVE},
		"missing from the last report":         {missing: true, want: pb.SensorState_SENSOR_STATE_INACTIVE},
		"retired but still reported":           {retired: true, want: pb.SensorState_SENSOR_STATE_RETIRED},
		"retired and missing":                  {retired: true, missing: true, want: pb.SensorState_SENSOR_STATE_RETIRED},
	} {
		assert.Equal(t, tc.want, SensorStateOf(tc.retired, tc.missing), name)
	}
}

var sensorStateAll = []pb.SensorState{
	pb.SensorState_SENSOR_STATE_ACTIVE,
	pb.SensorState_SENSOR_STATE_INACTIVE,
	pb.SensorState_SENSOR_STATE_RETIRED,
}

func TestListings_ReadOnlyCallersSeeEveryState(t *testing.T) {
	heard := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)

	value, valid := 0.0, false
	repo := newMembershipFakeRepo()
	repo.users[apiTokenTestSub] = 1
	repo.owners[100] = 1
	repo.boardIdentity[100] = BoardIdentity{Owner: &OwnerRow{LeafLabUserID: 1}}
	repo.sensors = []SensorSummaryRow{
		{SensorID: 1, LastHeardAt: &heard},
		{SensorID: 2, MissingFromReport: true, LastHeardAt: &heard},
		{SensorID: 3, Retired: true},
	}
	repo.sensorDetails[100] = []SensorDetailRow{
		{SensorID: 1, LatestRecordedAt: &heard, LatestValue: &value, LatestValid: &valid},
		{SensorID: 2, MissingFromReport: true, LatestRecordedAt: &heard, LatestValue: &value, LatestValid: &valid},
		{SensorID: 3, Retired: true},
	}
	srv := NewLeafLabAPIServer(repo, &fakePublisher{}, slog.Default())

	repo.boardsWithState = []BoardWithReadingRow{{BoardID: 100, Owner: &OwnerRow{LeafLabUserID: 1}}}
	for i := range repo.sensors {
		repo.sensors[i].BoardID = 100
	}

	// Both listings as a read-only API token reaches them.
	interceptor := selectiveUnaryInterceptor(jwtFailingAuth(t),
		&apiTokenFakeStore{origin: apitoken.OriginTokensPage, readOnly: true})
	listResp, err := interceptor(apiTokenCtx(apiTokenTestRaw), nil,
		&grpc.UnaryServerInfo{FullMethod: credentialPolicyPrefix + "ListSensors"},
		func(ctx context.Context, _ interface{}) (interface{}, error) {
			return srv.ListSensors(ctx, &pb.ListSensorsRequest{})
		})
	require.NoError(t, err)
	list := listResp.(*pb.ListSensorsResponse)

	resp, err := interceptor(apiTokenCtx(apiTokenTestRaw), nil,
		&grpc.UnaryServerInfo{FullMethod: credentialPolicyPrefix + "GetBoardDetail"},
		func(ctx context.Context, _ interface{}) (interface{}, error) {
			return srv.GetBoardDetail(ctx, &pb.GetBoardDetailRequest{BoardId: 100})
		})
	require.NoError(t, err)
	detail := resp.(*pb.GetBoardDetailResponse)

	require.Len(t, list.Sensors, 3)
	require.Len(t, detail.Sensors, 3)
	for i, want := range sensorStateAll {
		id := int64(i + 1)
		assert.Equal(t, id, list.Sensors[i].SensorId)
		assert.Equal(t, want, list.Sensors[i].State, "ListSensors sensor %d", id)
		assert.Equal(t, id, detail.Sensors[i].SensorId)
		assert.Equal(t, want, detail.Sensors[i].State, "GetBoardDetail sensor %d", id)
	}
	for _, at := range []time.Time{list.Sensors[1].LastHeard.AsTime(), detail.Sensors[1].LastHeard.AsTime()} {
		assert.Equal(t, heard, at)
	}
	assert.Nil(t, list.Sensors[2].LastHeard)
	assert.Nil(t, detail.Sensors[2].LastHeard)
}

// sensorStateTokenCall runs call as a read-only API token on ListSensors.
func sensorStateTokenCall(t *testing.T, srv *LeafLabAPIServer, req *pb.ListSensorsRequest) (*pb.ListSensorsResponse, error) {
	t.Helper()
	interceptor := selectiveUnaryInterceptor(jwtFailingAuth(t),
		&apiTokenFakeStore{origin: apitoken.OriginTokensPage, readOnly: true})
	resp, err := interceptor(apiTokenCtx(apiTokenTestRaw), nil,
		&grpc.UnaryServerInfo{FullMethod: credentialPolicyPrefix + "ListSensors"},
		func(ctx context.Context, _ interface{}) (interface{}, error) {
			return srv.ListSensors(ctx, req)
		})
	if err != nil {
		return nil, err
	}
	return resp.(*pb.ListSensorsResponse), nil
}

// A token and a signed-in user both list only the sensors on boards they own,
// matching GetBoardDetail; another board's id is NotFound.
func TestListSensors_TokenSeesOnlyOwnedBoards(t *testing.T) {
	repo := newMembershipFakeRepo()
	repo.users[apiTokenTestSub] = 1
	repo.owners[100] = 1
	repo.owners[200] = 2
	repo.boardsWithState = []BoardWithReadingRow{
		{BoardID: 100, Owner: &OwnerRow{LeafLabUserID: 1}},
		{BoardID: 200, Owner: &OwnerRow{LeafLabUserID: 2}},
		{BoardID: 300},
	}
	repo.sensors = []SensorSummaryRow{{SensorID: 1, BoardID: 100}, {SensorID: 2, BoardID: 200}, {SensorID: 3, BoardID: 300}}
	srv := NewLeafLabAPIServer(repo, &fakePublisher{}, slog.Default())

	resp, err := sensorStateTokenCall(t, srv, &pb.ListSensorsRequest{})
	require.NoError(t, err)
	require.Len(t, resp.Sensors, 1)
	assert.Equal(t, int64(1), resp.Sensors[0].SensorId)

	for _, other := range []int64{200, 300} {
		_, err = sensorStateTokenCall(t, srv, &pb.ListSensorsRequest{BoardId: &other})
		assert.Equal(t, codes.NotFound, status.Code(err), "board %d", other)
	}

	signedIn, err := srv.ListSensors(claimsCtx(apiTokenTestSub), &pb.ListSensorsRequest{})
	require.NoError(t, err)
	require.Len(t, signedIn.Sensors, 1)
	assert.Equal(t, int64(1), signedIn.Sensors[0].SensorId)
}

// A board that has never been heard from, one long offline, and a sensor with
// failing readings all leave the sensor state to the last report alone.
func TestGetBoardDetail_SensorStateEdges(t *testing.T) {
	longAgo := time.Now().Add(-30 * 24 * time.Hour)
	recent := time.Now()
	value, failed := 0.0, false
	for name, tc := range map[string]struct {
		lastSeen *time.Time
		row      SensorDetailRow
		want     pb.SensorState
	}{
		"first report not yet recorded": {want: pb.SensorState_SENSOR_STATE_ACTIVE},
		"offline board, reported":       {lastSeen: &longAgo, want: pb.SensorState_SENSOR_STATE_ACTIVE},
		"offline board, missing": {
			lastSeen: &longAgo, row: SensorDetailRow{MissingFromReport: true}, want: pb.SensorState_SENSOR_STATE_INACTIVE,
		},
		"failing readings": {
			lastSeen: &recent,
			row:      SensorDetailRow{LatestRecordedAt: &recent, LatestValue: &value, LatestValid: &failed},
			want:     pb.SensorState_SENSOR_STATE_ACTIVE,
		},
	} {
		repo := newFakeRepository()
		repo.users[apiTokenTestSub] = 1
		repo.owners[100] = 1
		repo.boardIdentity[100] = BoardIdentity{LastSeenAt: tc.lastSeen}
		repo.sensorDetails[100] = []SensorDetailRow{tc.row}
		srv := NewLeafLabAPIServer(repo, &fakePublisher{}, slog.Default())

		resp, err := srv.GetBoardDetail(claimsCtx(apiTokenTestSub), &pb.GetBoardDetailRequest{BoardId: 100})
		require.NoError(t, err, name)
		require.Len(t, resp.Sensors, 1, name)
		assert.Equal(t, tc.want, resp.Sensors[0].State, name)
	}
}
