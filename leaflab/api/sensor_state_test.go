package main

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"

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

	// ListSensors takes no API token; MCP reads it with the owner's sign-in grant.
	list, err := srv.ListSensors(claimsCtx(apiTokenTestSub), &pb.ListSensorsRequest{})
	require.NoError(t, err)

	// GetBoardDetail as a read-only API token reaches it.
	interceptor := selectiveUnaryInterceptor(jwtFailingAuth(t),
		&apiTokenFakeStore{origin: apitoken.OriginTokensPage, readOnly: true})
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
