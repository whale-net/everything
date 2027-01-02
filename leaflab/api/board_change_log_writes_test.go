package main

// M17-06 Testing: one test per board write method asserting that the change
// is recorded with its actor, its previous and new values, and that a refused
// or no-op write records nothing. The recorded log lives in
// fakeRepository.boardChanges (board_change_log_test.go).

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	firmwarepb "github.com/whale-net/everything/firmware/proto"
	configpb "github.com/whale-net/everything/firmware/proto/config"
	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/configcompose"
)

// boardLogNow is the fixed time the server stamps on every recorded change in
// these tests.
var boardLogNow = time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)

func boardLogInt64Ptr(v int64) *int64 { return &v }

func boardLogBoolPtr(v bool) *bool { return &v }

// boardLogSensor is one board inventory entry: an SHT3x sensor.
func boardLogSensor(id int64, name string, address uint32, sensorType firmwarepb.SensorType) configcompose.InventorySensor {
	return configcompose.InventorySensor{
		SensorID: id, Name: name, SensorType: sensorType,
		ChipType: configpb.ChipType_CHIP_TYPE_SHT3X, I2CAddress: address,
	}
}

// boardLogWriteFixture: user 1 ("log-owner") owns board 100 ("log-dev") with
// one sensor 10 "old-name" at 0x23, recorded in region 10; the owner also
// owns region 20 "bench".
func boardLogWriteFixture(t *testing.T) (*fakeRepository, *LeafLabAPIServer) {
	t.Helper()
	repo := newFakeRepository()
	repo.users["log-owner"] = 1
	repo.owners[100] = 1
	repo.devices["log-dev"] = 100
	repo.boardIdentity[100] = BoardIdentity{DeviceID: "log-dev", BoardName: strPtr("old-name")}
	repo.sensorBoards[10] = 100
	repo.inventory[100] = []configcompose.InventorySensor{
		boardLogSensor(10, "old-name", 0x23, firmwarepb.SensorType_SENSOR_TYPE_TEMPERATURE),
	}
	repo.sensorRegions[100] = []SensorRegionRow{
		{SensorID: 10, SensorName: "old-name", RegionID: boardLogInt64Ptr(10), RegionName: "mine"},
	}
	seedFakeRegion(repo, 10, "mine", 0, 1)
	seedFakeRegion(repo, 20, "bench", 0, 1)
	srv := newOwnershipTestServer(repo, &fakePublisher{})
	srv.now = func() time.Time { return boardLogNow }
	return repo, srv
}

// TestBoardChangeLog_RenameBoardRecordsActorAndValues: a board rename records
// the caller, the old and the new name.
func TestBoardChangeLog_RenameBoardRecordsActorAndValues(t *testing.T) {
	repo, srv := boardLogWriteFixture(t)

	_, err := srv.RenameBoard(claimsCtx("log-owner"), &pb.RenameBoardRequest{BoardId: 100, Name: "greenhouse"})
	require.NoError(t, err)

	require.Len(t, repo.boardChanges, 1)
	rec := repo.boardChanges[0]
	assert.Equal(t, int64(100), rec.BoardID)
	assert.Equal(t, boardChangeKindRename, rec.ChangeKind)
	assert.Equal(t, int64(1), rec.ActorUserID)
	assert.True(t, rec.ChangedAt.Equal(boardLogNow), "changed at %v", rec.ChangedAt)
	assert.Nil(t, rec.CredentialID, "a signed-in web user leaves no credential")
	assert.Nil(t, rec.SensorID)
	assert.JSONEq(t, `{"name":"old-name"}`, string(rec.PreviousValue))
	assert.JSONEq(t, `{"name":"greenhouse"}`, string(rec.NewValue))
	assert.Equal(t, `renamed board from "old-name" to "greenhouse"`, rec.Summary)
}

// TestBoardChangeLog_APIKeyRecordsCredential: a call made with an API token
// or agent credential records that credential, and reads mark it by_api_key.
func TestBoardChangeLog_APIKeyRecordsCredential(t *testing.T) {
	repo, srv := boardLogWriteFixture(t)
	credID := uuid.New()
	ctx := context.WithValue(claimsCtx("log-owner"), credentialIDKey{}, credID)

	_, err := srv.RenameBoard(ctx, &pb.RenameBoardRequest{BoardId: 100, Name: "greenhouse"})
	require.NoError(t, err)

	require.Len(t, repo.boardChanges, 1)
	rec := repo.boardChanges[0]
	require.NotNil(t, rec.CredentialID)
	assert.Equal(t, credID, *rec.CredentialID)
	assert.True(t, boardChangeProto(rec).GetByApiKey())

	// The same write by a signed-in web user records no credential.
	webRepo, webSrv := boardLogWriteFixture(t)
	_, err = webSrv.RenameBoard(claimsCtx("log-owner"), &pb.RenameBoardRequest{BoardId: 100, Name: "greenhouse"})
	require.NoError(t, err)
	require.Len(t, webRepo.boardChanges, 1)
	assert.Nil(t, webRepo.boardChanges[0].CredentialID)
	assert.False(t, boardChangeProto(webRepo.boardChanges[0]).GetByApiKey())
}

// TestBoardChangeLog_SetBoardRegionRecordsPlacement: setting, moving and
// clearing a board's location each record both sides; a no-op is refused and
// records nothing.
func TestBoardChangeLog_SetBoardRegionRecordsPlacement(t *testing.T) {
	repo, srv := boardLogWriteFixture(t)
	ctx := claimsCtx("log-owner")

	_, err := srv.SetBoardRegion(ctx, &pb.SetBoardRegionRequest{BoardId: 100, RegionId: boardLogInt64Ptr(10)})
	require.NoError(t, err)
	require.Len(t, repo.boardChanges, 1)
	first := repo.boardChanges[0]
	assert.Equal(t, boardChangeKindBoardPlacement, first.ChangeKind)
	assert.Equal(t, int64(1), first.ActorUserID)
	assert.Nil(t, first.SensorID)
	assert.JSONEq(t, `{"region_id":null}`, string(first.PreviousValue))
	assert.JSONEq(t, `{"region_id":10}`, string(first.NewValue))

	_, err = srv.SetBoardRegion(ctx, &pb.SetBoardRegionRequest{BoardId: 100, RegionId: boardLogInt64Ptr(20)})
	require.NoError(t, err)
	_, err = srv.SetBoardRegion(ctx, &pb.SetBoardRegionRequest{BoardId: 100})
	require.NoError(t, err)
	_, err = srv.SetBoardRegion(ctx, &pb.SetBoardRegionRequest{BoardId: 100, RegionId: boardLogInt64Ptr(20)})
	require.NoError(t, err)
	require.Len(t, repo.boardChanges, 4)

	moved := repo.boardChanges[1]
	assert.JSONEq(t, `{"region_id":10}`, string(moved.PreviousValue))
	assert.JSONEq(t, `{"region_id":20}`, string(moved.NewValue))
	cleared := repo.boardChanges[2]
	assert.JSONEq(t, `{"region_id":20}`, string(cleared.PreviousValue))
	assert.JSONEq(t, `{"region_id":null}`, string(cleared.NewValue))
	replaced := repo.boardChanges[3]
	assert.JSONEq(t, `{"region_id":null}`, string(replaced.PreviousValue))
	assert.JSONEq(t, `{"region_id":20}`, string(replaced.NewValue))

	// Recording the region it is already in is refused and records nothing.
	_, err = srv.SetBoardRegion(ctx, &pb.SetBoardRegionRequest{BoardId: 100, RegionId: boardLogInt64Ptr(20)})
	require.Error(t, err)
	assert.Equal(t, codes.FailedPrecondition, status.Code(err))
	assert.Len(t, repo.boardChanges, 4, "a refused no-op records no change")
}

// TestBoardChangeLog_PlaceSensorRecordsPlacement: moving a sensor records the
// sensor, its name and both locations; placing it in the location it already
// occupies records nothing.
func TestBoardChangeLog_PlaceSensorRecordsPlacement(t *testing.T) {
	repo, srv := boardLogWriteFixture(t)
	ctx := claimsCtx("log-owner")

	_, err := srv.PlaceSensor(ctx, &pb.PlaceSensorRequest{SensorId: 10, RegionId: 20})
	require.NoError(t, err)
	require.Len(t, repo.boardChanges, 1)
	rec := repo.boardChanges[0]
	assert.Equal(t, boardChangeKindSensorPlacement, rec.ChangeKind)
	assert.Equal(t, int64(1), rec.ActorUserID)
	require.NotNil(t, rec.SensorID)
	assert.Equal(t, int64(10), *rec.SensorID)
	assert.Equal(t, "old-name", rec.SensorName)
	assert.JSONEq(t, `{"region_id":10}`, string(rec.PreviousValue))
	assert.JSONEq(t, `{"region_id":20}`, string(rec.NewValue))
	assert.Equal(t, `moved sensor "old-name" from location 10 to location 20`, rec.Summary)

	// The fake keeps the sensor recorded in region 10, so placing it there
	// again is the no-op: it writes nothing to record.
	_, err = srv.PlaceSensor(ctx, &pb.PlaceSensorRequest{SensorId: 10, RegionId: 10})
	require.NoError(t, err)
	assert.Len(t, repo.boardChanges, 1, "a no-op placement records no change")
}

// TestBoardChangeLog_RenameSensorRecordsNameChange: a sensor rename records
// the sensor, its new name and both names.
func TestBoardChangeLog_RenameSensorRecordsNameChange(t *testing.T) {
	repo, srv := boardLogWriteFixture(t)

	_, err := srv.RenameSensor(claimsCtx("log-owner"), &pb.RenameSensorRequest{SensorId: 10, Name: "new-name"})
	require.NoError(t, err)

	require.Len(t, repo.boardChanges, 1)
	rec := repo.boardChanges[0]
	assert.Equal(t, boardChangeKindSensorRename, rec.ChangeKind)
	assert.Equal(t, int64(1), rec.ActorUserID)
	require.NotNil(t, rec.SensorID)
	assert.Equal(t, int64(10), *rec.SensorID)
	assert.Equal(t, "new-name", rec.SensorName)
	assert.JSONEq(t, `{"name":"old-name"}`, string(rec.PreviousValue))
	assert.JSONEq(t, `{"name":"new-name"}`, string(rec.NewValue))
	assert.Equal(t, `renamed sensor "old-name" to "new-name"`, rec.Summary)
}

// TestBoardChangeLog_AddSensorChipRecordsTheAddedSensor: adding a chip
// records each added sensor with its whole wiring and no previous value.
func TestBoardChangeLog_AddSensorChipRecordsTheAddedSensor(t *testing.T) {
	repo, srv := boardLogWriteFixture(t)

	_, err := srv.AddSensorChip(claimsCtx("log-owner"), &pb.AddSensorChipRequest{
		BoardId: 100, ChipType: configpb.ChipType_CHIP_TYPE_SHT3X, I2CAddress: 0x44,
		Sensors: []*pb.ChipSensorName{{Name: "added", SensorType: firmwarepb.SensorType_SENSOR_TYPE_TEMPERATURE}},
	})
	require.NoError(t, err)

	require.Len(t, repo.boardChanges, 1)
	rec := repo.boardChanges[0]
	assert.Equal(t, boardChangeKindSensorAdd, rec.ChangeKind)
	assert.Equal(t, int64(1), rec.ActorUserID)
	assert.Nil(t, rec.SensorID, "an added sensor has no sensor row yet")
	assert.Equal(t, "added", rec.SensorName)
	assert.Empty(t, rec.PreviousValue)
	assert.JSONEq(t, `{"name":"added","sensor_type":"temperature","chip_type":"sht3x","i2c_address":68,"mux_path":[]}`,
		string(rec.NewValue))
	assert.Equal(t, `added sensor "added"`, rec.Summary)
}

// TestBoardChangeLog_RewireChipRecordsWiringChange: rewiring a chip records
// every sensor on the chip, with its old and new wiring.
func TestBoardChangeLog_RewireChipRecordsWiringChange(t *testing.T) {
	repo, srv := boardLogWriteFixture(t)
	repo.sensorBoards[11] = 100
	repo.inventory[100] = append(repo.inventory[100],
		boardLogSensor(11, "old-humidity", 0x23, firmwarepb.SensorType_SENSOR_TYPE_HUMIDITY))

	_, err := srv.RewireChip(claimsCtx("log-owner"), &pb.RewireChipRequest{SensorId: 10, I2CAddress: 0x44})
	require.NoError(t, err)

	require.Len(t, repo.boardChanges, 2, "every sensor on the chip is rewired")
	bySensor := map[int64]boardChangeRecord{}
	for _, rec := range repo.boardChanges {
		assert.Equal(t, boardChangeKindSensorRewire, rec.ChangeKind)
		assert.Equal(t, int64(1), rec.ActorUserID)
		require.NotNil(t, rec.SensorID)
		bySensor[*rec.SensorID] = rec
	}

	temp, ok := bySensor[10]
	require.True(t, ok, "temperature sensor rewired")
	assert.Equal(t, "old-name", temp.SensorName)
	assert.JSONEq(t, `{"sensor_type":"temperature","chip_type":"sht3x","i2c_address":35,"mux_path":[]}`,
		string(temp.PreviousValue))
	assert.JSONEq(t, `{"sensor_type":"temperature","chip_type":"sht3x","i2c_address":68,"mux_path":[]}`,
		string(temp.NewValue))

	humidity, ok := bySensor[11]
	require.True(t, ok, "humidity sensor rewired")
	assert.Equal(t, "old-humidity", humidity.SensorName)
	assert.JSONEq(t, `{"sensor_type":"humidity","chip_type":"sht3x","i2c_address":35,"mux_path":[]}`,
		string(humidity.PreviousValue))
	assert.JSONEq(t, `{"sensor_type":"humidity","chip_type":"sht3x","i2c_address":68,"mux_path":[]}`,
		string(humidity.NewValue))
}

// TestBoardChangeLog_RetireSensorRecordsTheRetire: retiring a sensor records
// the sensor and its retired flag going false to true.
func TestBoardChangeLog_RetireSensorRecordsTheRetire(t *testing.T) {
	repo, srv := boardLogWriteFixture(t)

	_, err := srv.RetireSensor(claimsCtx("log-owner"), &pb.RetireSensorRequest{SensorId: 10})
	require.NoError(t, err)

	require.Len(t, repo.boardChanges, 1)
	rec := repo.boardChanges[0]
	assert.Equal(t, boardChangeKindSensorRetire, rec.ChangeKind)
	assert.Equal(t, int64(1), rec.ActorUserID)
	require.NotNil(t, rec.SensorID)
	assert.Equal(t, int64(10), *rec.SensorID)
	assert.Equal(t, "old-name", rec.SensorName)
	assert.JSONEq(t, `{"retired":false}`, string(rec.PreviousValue))
	assert.JSONEq(t, `{"retired":true}`, string(rec.NewValue))
	assert.Equal(t, `retired sensor "old-name"`, rec.Summary)
}

// TestBoardChangeLog_PushDeviceConfigRecordsSensorChangesThenThePush: a
// config push records each sensor change it carries, previous and new values
// included, and the push itself last so it reads as the board's last change.
func TestBoardChangeLog_PushDeviceConfigRecordsSensorChangesThenThePush(t *testing.T) {
	repo, srv := boardLogWriteFixture(t)

	_, err := srv.PushDeviceConfig(claimsCtx("log-owner"), &pb.PushDeviceConfigRequest{
		DeviceId: "log-dev",
		Sensors: []*configpb.SensorConfig{{
			I2CAddress: 0x23, Name: "new-name",
			Enabled: boardLogBoolPtr(false), PollIntervalMs: 5000,
		}},
	})
	require.NoError(t, err)

	require.Len(t, repo.boardChanges, 4, "three sensor changes then the push")
	kinds := make([]string, 0, 4)
	for _, rec := range repo.boardChanges {
		assert.Equal(t, int64(100), rec.BoardID)
		assert.Equal(t, int64(1), rec.ActorUserID)
		kinds = append(kinds, rec.ChangeKind)
	}
	assert.Equal(t, []string{
		boardChangeKindSensorRename, boardChangeKindSensorEnable,
		boardChangeKindSensorPoll, boardChangeKindConfigPush,
	}, kinds, "the push is recorded last")

	rename := repo.boardChanges[0]
	require.NotNil(t, rename.SensorID)
	assert.Equal(t, int64(10), *rename.SensorID)
	assert.JSONEq(t, `{"name":"old-name"}`, string(rename.PreviousValue))
	assert.JSONEq(t, `{"name":"new-name"}`, string(rename.NewValue))

	enable := repo.boardChanges[1]
	assert.JSONEq(t, `{"enabled":true}`, string(enable.PreviousValue))
	assert.JSONEq(t, `{"enabled":false}`, string(enable.NewValue))
	assert.Equal(t, `disabled sensor "old-name"`, enable.Summary)

	poll := repo.boardChanges[2]
	assert.JSONEq(t, `{"poll_interval_ms":0}`, string(poll.PreviousValue))
	assert.JSONEq(t, `{"poll_interval_ms":5000}`, string(poll.NewValue))

	push := repo.boardChanges[3]
	assert.Nil(t, push.SensorID)
	assert.Empty(t, push.PreviousValue)
	assert.JSONEq(t, `{"version":1}`, string(push.NewValue))
	assert.Equal(t, "pushed config version 1", push.Summary)
}

// TestBoardChangeLog_ApproveSetupChangeRecordsTheApprovingUser: a change an
// approved agent proposal applies is recorded under the approving user.
func TestBoardChangeLog_ApproveSetupChangeRecordsTheApprovingUser(t *testing.T) {
	t.Setenv(envSetupAgentChangesEnabled, "true")
	srv, repo := newSetupProposalsServer(t)
	repo.settings[1] = true

	proposed, err := srv.ProposeSetupChange(setupProposalsClaimCtx("prop-alice", true),
		renameBoardProposal(10, "Proposed Name"))
	require.NoError(t, err)
	id := proposed.GetProposal().GetProposalId()

	_, err = srv.ApproveSetupChange(setupProposalsOIDC("prop-alice"), &pb.ApproveSetupChangeRequest{ProposalId: id})
	require.NoError(t, err)

	require.Len(t, repo.boardChanges, 1)
	rec := repo.boardChanges[0]
	assert.Equal(t, boardChangeKindRename, rec.ChangeKind)
	assert.Equal(t, int64(1), rec.ActorUserID, "the approving user is the actor")
	assert.Equal(t, int64(10), rec.BoardID)
	assert.Nil(t, rec.CredentialID)
	assert.JSONEq(t, `{"name":"Proposed Name"}`, string(rec.NewValue))
}

// TestBoardChangeLog_RefusedWriteRecordsNothing: a write the caller may not
// make records no change.
func TestBoardChangeLog_RefusedWriteRecordsNothing(t *testing.T) {
	repo, srv := boardLogWriteFixture(t)
	repo.users["log-other"] = 2

	_, err := srv.RenameBoard(claimsCtx("log-other"), &pb.RenameBoardRequest{BoardId: 100, Name: "not-mine"})
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	assert.Empty(t, repo.boardChanges)
}

// TestBoardChangeLog_UnretireChangesRecordTheRevivedSensor: reviving a
// retired sensor by adding one of its name records the retired flag going
// true to false.
func TestBoardChangeLog_UnretireChangesRecordTheRevivedSensor(t *testing.T) {
	before := []configcompose.InventorySensor{
		{SensorID: 12, Name: "back", Retired: true},
		{SensorID: 10, Name: "old-name"},
	}
	after := []configcompose.InventorySensor{
		{SensorID: 12, Name: "back"},
		{SensorID: 10, Name: "old-name"},
	}

	recs := boardUnretireChanges(100, before, after)
	require.Len(t, recs, 1)
	rec := recs[0]
	assert.Equal(t, boardChangeKindSensorUnretire, rec.ChangeKind)
	require.NotNil(t, rec.SensorID)
	assert.Equal(t, int64(12), *rec.SensorID)
	assert.Equal(t, "back", rec.SensorName)
	assert.JSONEq(t, `{"retired":true}`, string(rec.PreviousValue))
	assert.JSONEq(t, `{"retired":false}`, string(rec.NewValue))
}
