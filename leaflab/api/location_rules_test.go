package main

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whale-net/everything/leaflab/api/proto"
)

// locationRulesFixture: user 1 ("owner-sub") owns board 100 and region 10;
// user 2 ("other-sub") owns region 20; user 2 is also an admin. Board 100's
// sensor 10 is on the board; sensor 11 is hidden (retired before ownership).
func locationRulesFixture(t *testing.T) (*fakeRepository, *LeafLabAPIServer) {
	t.Helper()
	repo := newFakeRepository()
	repo.users["owner-sub"] = 1
	repo.users["other-sub"] = 2
	repo.users["admin-sub"] = 2
	repo.admins[2] = true
	repo.owners[100] = 1
	repo.boardIdentity[100] = BoardIdentity{DeviceID: "device-rules"}
	repo.sensorBoards[10] = 100
	repo.sensorBoards[11] = 100
	seedFakeRegion(repo, 10, "mine", 0, 1)
	seedFakeRegion(repo, 20, "theirs", 0, 2)
	return repo, newOwnershipTestServer(repo, &fakePublisher{})
}

// A sensor placed by its board's owner lands only in a region that owner owns.
func TestPlaceSensor_OwnerIntoOtherOwnersRegion_NotFound_NoWrite(t *testing.T) {
	repo, srv := locationRulesFixture(t)

	_, err := srv.PlaceSensor(claimsCtx("owner-sub"), &pb.PlaceSensorRequest{SensorId: 10, RegionId: 20})
	require.Error(t, err)
	assert.Equal(t, codes.NotFound, status.Code(err))
	assert.Equal(t, "region 20 not found", status.Convert(err).Message())
	assert.Empty(t, repo.placedSensors)

	_, err = srv.PlaceSensor(claimsCtx("owner-sub"), &pb.PlaceSensorRequest{SensorId: 10, RegionId: 99})
	require.Error(t, err)
	assert.Equal(t, codes.NotFound, status.Code(err))
	assert.Empty(t, repo.placedSensors)
}

func TestPlaceSensor_OwnerIntoOwnRegion_Succeeds(t *testing.T) {
	repo, srv := locationRulesFixture(t)

	_, err := srv.PlaceSensor(claimsCtx("owner-sub"), &pb.PlaceSensorRequest{SensorId: 10, RegionId: 10})
	require.NoError(t, err)
	require.Len(t, repo.placedSensors, 1)
	assert.Equal(t, placedSensor{sensorID: 10, regionID: 10}, repo.placedSensors[0])
}

// Another user's region is answered exactly as an unknown region.
func TestCreateRegion_UnderOtherOwnersRegion_NotFound_NoWrite(t *testing.T) {
	repo, srv := locationRulesFixture(t)

	_, err := srv.CreateRegion(claimsCtx("owner-sub"), &pb.CreateRegionRequest{Name: "nested", ParentRegionId: 20})
	require.Error(t, err)
	assert.Equal(t, codes.NotFound, status.Code(err))
	assert.Equal(t, fmt.Sprintf("region %d not found", 20), status.Convert(err).Message())
	assert.Empty(t, repo.createdRegions)
}

// Re-parenting a region under another user's region is refused before any
// write, as if the parent did not exist.
func TestReparentRegion_UnderOtherOwnersRegion_NotFound_NoWrite(t *testing.T) {
	repo, srv := locationRulesFixture(t)

	_, err := srv.ReparentRegion(claimsCtx("owner-sub"), &pb.ReparentRegionRequest{RegionId: 10, ParentRegionId: 20})
	require.Error(t, err)
	assert.Equal(t, codes.NotFound, status.Code(err))
	assert.Empty(t, repo.reparentedRegions)
}

// An admin who does not own a board gets no board-region write (FR 3920b43f).
func TestSetBoardRegion_AdminNonOwner_PermissionDenied_NoWrite(t *testing.T) {
	repo, srv := locationRulesFixture(t)

	_, err := srv.SetBoardRegion(claimsCtx("admin-sub", "admin"),
		&pb.SetBoardRegionRequest{BoardId: 100, RegionId: ptrInt64ForRules(10)})
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	assert.Empty(t, repo.boardRegions, "no board region recorded")
}

// Recording the board in another user's region answers the same NotFound as
// an unknown region id, and writes nothing.
func TestSetBoardRegion_OtherOwnersRegion_SameAsUnknown_NoWrite(t *testing.T) {
	repo, srv := locationRulesFixture(t)

	_, errOther := srv.SetBoardRegion(claimsCtx("owner-sub"),
		&pb.SetBoardRegionRequest{BoardId: 100, RegionId: ptrInt64ForRules(20)})
	_, errUnknown := srv.SetBoardRegion(claimsCtx("owner-sub"),
		&pb.SetBoardRegionRequest{BoardId: 100, RegionId: ptrInt64ForRules(99)})
	require.Error(t, errOther)
	require.Error(t, errUnknown)
	assert.Equal(t, codes.NotFound, status.Code(errOther))
	assert.Equal(t, codes.NotFound, status.Code(errUnknown))
	assert.Equal(t, "region 20 not found", status.Convert(errOther).Message())
	assert.Empty(t, repo.boardRegions)
}

// The response blanks sensor placements in regions the caller does not own
// and omits sensors the caller cannot see.
func TestSetBoardRegion_Response_BlanksOthersRegionsAndHidesSensors(t *testing.T) {
	repo, srv := locationRulesFixture(t)
	repo.boardRegionNames[10] = "mine"
	repo.sensorRegions[100] = []SensorRegionRow{
		{SensorID: 10, SensorName: "soil", RegionID: ptrInt64ForRules(10), RegionName: "mine"},
		{SensorID: 11, SensorName: "hidden", RegionID: ptrInt64ForRules(20), RegionName: "theirs"},
		{SensorID: 12, SensorName: "other-place", RegionID: ptrInt64ForRules(20), RegionName: "theirs"},
	}
	repo.hiddenSensors[11] = true

	resp, err := srv.SetBoardRegion(claimsCtx("owner-sub"),
		&pb.SetBoardRegionRequest{BoardId: 100, RegionId: ptrInt64ForRules(10)})
	require.NoError(t, err)
	require.NotNil(t, resp.RegionId)
	assert.Equal(t, int64(10), *resp.RegionId)
	assert.Equal(t, "mine", resp.RegionName)

	require.Len(t, resp.Sensors, 2, "hidden sensor 11 is omitted")
	assert.Equal(t, int64(10), resp.Sensors[0].SensorId)
	require.NotNil(t, resp.Sensors[0].RegionId)
	assert.Equal(t, "mine", resp.Sensors[0].RegionName)

	assert.Equal(t, int64(12), resp.Sensors[1].SensorId)
	assert.Nil(t, resp.Sensors[1].RegionId, "another user's region id is blanked")
	assert.Empty(t, resp.Sensors[1].RegionName, "another user's region name is blanked")
}

func ptrInt64ForRules(v int64) *int64 { return &v }
