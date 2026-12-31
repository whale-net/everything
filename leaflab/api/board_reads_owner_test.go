package main

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whale-net/everything/leaflab/api/proto"
)

// boardReadsOwnerRepo: user 1 ("owner") owns board 100 with sensors 10 and 11,
// board 100 is recorded in region 50 (owned by user 2), sensor 10 sits in region
// 50 and sensor 11 in region 60 (owned by user 1). Board 300 is unowned. User 2
// ("other") owns nothing here; user 3 ("admin") holds the admin role and owns
// nothing. "nobody" has no leaflab_user row.
func boardReadsOwnerRepo() *fakeRepository {
	repo := newFakeRepository()
	repo.users["owner"], repo.users["other"], repo.users["admin"] = 1, 2, 3
	repo.admins[3] = true
	repo.owners[100] = 1
	repo.devices["mine"], repo.devices["unowned-dev"] = 100, 300

	foreignShed, ownedGreenhouse := int64(50), int64(60)
	repo.regions = map[int64]RegionIdentity{
		50: {RegionID: 50, Name: "Shed", OwnerLeaflabUserID: ptrInt64ForVisibility(2)},
		60: {RegionID: 60, Name: "Greenhouse", OwnerLeaflabUserID: ptrInt64ForVisibility(1)},
	}
	repo.boardRegions = map[int64]int64{100: foreignShed}
	repo.boardRegionNames = map[int64]string{foreignShed: "Shed"}

	recorded := time.Now()
	repo.boardsWithState = []BoardWithReadingRow{
		{BoardID: 100, DeviceID: "mine", Owner: &OwnerRow{LeafLabUserID: 1}, LastHeardAt: &recorded,
			RecordedRegionID: &foreignShed, RecordedRegionName: "Shed"},
		{BoardID: 300, DeviceID: "unowned-dev"},
	}
	repo.boardIdentity[100] = BoardIdentity{DeviceID: "mine", Owner: &OwnerRow{LeafLabUserID: 1},
		RecordedRegionID: &foreignShed, RecordedRegionName: "Shed", LastSeenAt: &recorded}
	repo.boardIdentity[300] = BoardIdentity{DeviceID: "unowned-dev"}
	repo.sensorDetails[100] = []SensorDetailRow{
		{SensorID: 10, SensorName: "soil", RegionID: &foreignShed, RegionName: "Shed"},
		{SensorID: 11, SensorName: "air", RegionID: &ownedGreenhouse, RegionName: "Greenhouse"},
	}
	return repo
}

func TestBoardReadsOwner_ForeignAndAdminSeeNotFoundLikeUnknown(t *testing.T) {
	srv := newOwnershipTestServer(boardReadsOwnerRepo(), &fakePublisher{})
	for _, subject := range []string{"other", "admin"} {
		_, foreignErr := srv.GetBoardDetail(claimsCtx(subject), &pb.GetBoardDetailRequest{BoardId: 100})
		_, unknownErr := srv.GetBoardDetail(claimsCtx(subject), &pb.GetBoardDetailRequest{BoardId: 999})
		_, unownedErr := srv.GetBoardDetail(claimsCtx(subject), &pb.GetBoardDetailRequest{BoardId: 300})
		assert.Equal(t, codes.NotFound, status.Code(foreignErr), subject)
		assert.Equal(t, codes.NotFound, status.Code(unknownErr), subject)
		assert.Equal(t, codes.NotFound, status.Code(unownedErr), subject)
	}
}

func TestBoardReadsOwner_UnknownAccountSeesNothing(t *testing.T) {
	srv := newOwnershipTestServer(boardReadsOwnerRepo(), &fakePublisher{})
	ctx := claimsCtx("nobody")

	boards, err := srv.ListBoards(ctx, &pb.ListBoardsRequest{})
	require.NoError(t, err)
	assert.Empty(t, boards.Boards)

	withState, err := srv.ListBoardsWithState(ctx, &pb.ListBoardsWithStateRequest{})
	require.NoError(t, err)
	assert.Empty(t, withState.Boards)

	_, err = srv.GetBoardDetail(ctx, &pb.GetBoardDetailRequest{BoardId: 100})
	assert.Equal(t, codes.NotFound, status.Code(err))
}

func TestBoardReadsOwner_AdminListsNoForeignBoards(t *testing.T) {
	srv := newOwnershipTestServer(boardReadsOwnerRepo(), &fakePublisher{})
	ctx := claimsCtx("admin", adminRole)

	boards, err := srv.ListBoards(ctx, &pb.ListBoardsRequest{})
	require.NoError(t, err)
	assert.Empty(t, boards.Boards)

	withState, err := srv.ListBoardsWithState(ctx, &pb.ListBoardsWithStateRequest{})
	require.NoError(t, err)
	assert.Empty(t, withState.Boards)
	assert.True(t, withState.CallerIsAdmin, "admin presentation flag is unchanged")
}

func TestBoardReadsOwner_OwnerSeesOwnBoardOnly(t *testing.T) {
	srv := newOwnershipTestServer(boardReadsOwnerRepo(), &fakePublisher{})
	ctx := claimsCtx("owner")

	boards, err := srv.ListBoards(ctx, &pb.ListBoardsRequest{})
	require.NoError(t, err)
	require.Len(t, boards.Boards, 1)
	assert.EqualValues(t, 100, boards.Boards[0].BoardId)
	assert.Equal(t, "mine", boards.Boards[0].DeviceId)

	withState, err := srv.ListBoardsWithState(ctx, &pb.ListBoardsWithStateRequest{})
	require.NoError(t, err)
	require.Len(t, withState.Boards, 1)
	assert.EqualValues(t, 100, withState.Boards[0].BoardId)
}

func TestBoardReadsOwner_UnownedBoardAbsentFromLists(t *testing.T) {
	srv := newOwnershipTestServer(boardReadsOwnerRepo(), &fakePublisher{})
	withState, err := srv.ListBoardsWithState(claimsCtx("owner"), &pb.ListBoardsWithStateRequest{})
	require.NoError(t, err)
	assert.Nil(t, boardWithStateByID(withState.Boards, 300))
}

func TestBoardReadsOwner_ForeignLocationIsHiddenAndSensorUnplaced(t *testing.T) {
	srv := newOwnershipTestServer(boardReadsOwnerRepo(), &fakePublisher{})
	ctx := claimsCtx("owner")

	withState, err := srv.ListBoardsWithState(ctx, &pb.ListBoardsWithStateRequest{})
	require.NoError(t, err)
	require.Len(t, withState.Boards, 1)
	assert.Nil(t, withState.Boards[0].RecordedRegionId)
	assert.Empty(t, withState.Boards[0].RecordedRegionName)

	detail, err := srv.GetBoardDetail(ctx, &pb.GetBoardDetailRequest{BoardId: 100})
	require.NoError(t, err)
	assert.Nil(t, detail.RecordedRegionId)
	assert.Empty(t, detail.RecordedRegionName)
	require.Len(t, detail.Sensors, 2)
	soil, air := detail.Sensors[0], detail.Sensors[1]
	assert.Nil(t, soil.RegionId, "sensor in another owner's location is unplaced")
	assert.Empty(t, soil.RegionName)
	require.NotNil(t, air.RegionId)
	assert.EqualValues(t, 60, *air.RegionId)
	assert.Equal(t, "Greenhouse", air.RegionName)
}

func TestBoardReadsOwner_PreOwnershipDataHiddenUntilFullHistory(t *testing.T) {
	now := time.Now()
	ownedFrom := now.Add(-time.Hour)
	beforeOwnership := now.Add(-2 * time.Hour)
	afterOwnership := now.Add(-30 * time.Minute)
	value, valid := 1.5, true

	repo := boardReadsOwnerRepo()
	repo.historyFrom[100] = ownedFrom
	repo.boardsWithState[0].LastReadingAt = &beforeOwnership
	repo.boardsWithState[0].LastHeardAt = &beforeOwnership
	repo.boardIdentity[100] = BoardIdentity{DeviceID: "mine", Owner: &OwnerRow{LeafLabUserID: 1},
		LastSeenAt: &beforeOwnership}
	repo.sensorDetails[100] = []SensorDetailRow{
		{SensorID: 10, SensorName: "soil", LatestRecordedAt: &beforeOwnership, LatestValue: &value, LatestValid: &valid},
		{SensorID: 11, SensorName: "air", LatestRecordedAt: &afterOwnership, LatestValue: &value, LatestValid: &valid},
	}
	srv := newOwnershipTestServer(repo, &fakePublisher{})
	ctx := claimsCtx("owner")

	withState, err := srv.ListBoardsWithState(ctx, &pb.ListBoardsWithStateRequest{})
	require.NoError(t, err)
	require.Len(t, withState.Boards, 1)
	assert.Equal(t, pb.ReportingState_REPORTING_STATE_NEVER_REPORTED, withState.Boards[0].ReportingState)
	assert.Nil(t, withState.Boards[0].LastReadingAt)
	assert.False(t, withState.Boards[0].Online)

	detail, err := srv.GetBoardDetail(ctx, &pb.GetBoardDetailRequest{BoardId: 100})
	require.NoError(t, err)
	assert.False(t, detail.Online)
	require.Len(t, detail.Sensors, 2)
	assert.Nil(t, detail.Sensors[0].LatestReading, "pre-ownership reading is withheld")
	assert.Nil(t, detail.Sensors[0].LastHeard)
	assert.Equal(t, pb.ReportingState_REPORTING_STATE_NEVER_REPORTED, detail.Sensors[0].ReportingState)
	require.NotNil(t, detail.Sensors[1].LatestReading, "reading inside the window is shown")

	// The same readings are visible to an owner with full history.
	repo.historyFrom = map[int64]time.Time{}
	fullSrv := newOwnershipTestServer(repo, &fakePublisher{})
	full, err := fullSrv.GetBoardDetail(ctx, &pb.GetBoardDetailRequest{BoardId: 100})
	require.NoError(t, err)
	require.NotNil(t, full.Sensors[0].LatestReading)
}

func TestBoardReadsOwner_SensorRetiredBeforeOwnershipIsHidden(t *testing.T) {
	repo := boardReadsOwnerRepo()
	repo.hiddenSensors = map[int64]bool{10: true}
	srv := newOwnershipTestServer(repo, &fakePublisher{})

	detail, err := srv.GetBoardDetail(claimsCtx("owner"), &pb.GetBoardDetailRequest{BoardId: 100})
	require.NoError(t, err)
	require.Len(t, detail.Sensors, 1)
	assert.EqualValues(t, 11, detail.Sensors[0].SensorId)
}
