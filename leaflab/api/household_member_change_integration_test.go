//go:build integration

package main

// M17-07 household members help run a shared board against the real schema:
// the full help-run change set and its change-log attribution, every
// owner-only refusal across callers, hidden-placement preservation,
// interleaved owner/member writes, member setup-change proposals, member
// change-access tokens and the end of access.

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"

	firmwarepb "github.com/whale-net/everything/firmware/proto"
	configpb "github.com/whale-net/everything/firmware/proto/config"
	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/apitoken"
	"github.com/whale-net/everything/libs/go/whagent"
)

type householdMemberChangeScene struct {
	*householdShareScene
	effects *credentialScopeEffects
}

func newHouseholdMemberChangeScene(t *testing.T) *householdMemberChangeScene {
	t.Helper()
	s := newHouseholdShareScene(t)
	effects := &credentialScopeEffects{}
	s.srv.publisher = effects
	s.srv.WithDevUploads(effects)
	return &householdMemberChangeScene{householdShareScene: s, effects: effects}
}

// seedChipCatalog adds the SHT3x chip catalog rows AddSensorChip and RewireChip
// validate against.
func (s *householdMemberChangeScene) seedChipCatalog(t *testing.T) {
	t.Helper()
	s.pool.Exec(s.ctx, `INSERT INTO sensor_chip (name) VALUES ('SHT3x') ON CONFLICT (name) DO NOTHING`)
	for _, typeName := range []string{"temperature", "humidity"} {
		seedSensorType(t, s.pool, typeName)
		_, err := s.pool.Exec(s.ctx, `
			INSERT INTO sensor_chip_type (sensor_chip_id, sensor_type_id)
			SELECT c.sensor_chip_id, st.sensor_type_id FROM sensor_chip c, sensor_type st
			WHERE c.name = 'SHT3x' AND st.name = $1 ON CONFLICT DO NOTHING`, typeName)
		require.NoError(t, err)
	}
	for i, address := range []int{0x44, 0x45} {
		_, err := s.pool.Exec(s.ctx, `
			INSERT INTO sensor_chip_address (sensor_chip_id, i2c_address, is_default)
			SELECT sensor_chip_id, $2, $3 FROM sensor_chip WHERE name = $1 ON CONFLICT DO NOTHING`,
			"SHT3x", address, i == 0)
		require.NoError(t, err)
	}
}

// chipifySensor moves a seeded sensor onto the SHT3x chip at address.
func (s *householdMemberChangeScene) chipifySensor(t *testing.T, sensorID int64, address int) {
	t.Helper()
	_, err := s.pool.Exec(s.ctx, `
		UPDATE sensor SET i2c_address = $2,
		       sensor_chip_id = (SELECT sensor_chip_id FROM sensor_chip WHERE name = 'SHT3x')
		WHERE sensor_id = $1`, sensorID, address)
	require.NoError(t, err)
}

func householdMemberChangeBool(v bool) *bool { return &v }

func householdMemberChangeCreateRegion(s *householdMemberChangeScene, name string, parent *int64) int64 {
	s.t.Helper()
	id, err := s.repo.CreateRegion(s.ctx, name, parent, s.ownerID)
	require.NoError(s.t, err)
	return id
}

func householdMemberChangeBoardRegion(s *householdMemberChangeScene, boardID int64) *int64 {
	s.t.Helper()
	region, _, err := s.repo.GetCurrentBoardRegion(s.ctx, boardID)
	require.NoError(s.t, err)
	return region
}

func householdMemberChangeSensorRegion(s *householdMemberChangeScene, sensorID int64) *int64 {
	s.t.Helper()
	var region *int64
	require.NoError(s.t, s.pool.QueryRow(s.ctx, `SELECT region_id FROM sensor WHERE sensor_id = $1`, sensorID).Scan(&region))
	return region
}

func householdMemberChangeChanges(s *householdMemberChangeScene, boardID int64) []boardChangeRecord {
	s.t.Helper()
	recs, err := s.repo.ListBoardChanges(s.ctx, boardID, boardChangeMaxLimit)
	require.NoError(s.t, err)
	return recs
}

func householdMemberChangeLatestConfig(s *householdMemberChangeScene, boardID int64) *configpb.DeviceConfig {
	s.t.Helper()
	var raw []byte
	require.NoError(s.t, s.pool.QueryRow(s.ctx,
		`SELECT config_json FROM device_config WHERE board_id = $1 ORDER BY version DESC LIMIT 1`, boardID).Scan(&raw))
	cfg := &configpb.DeviceConfig{}
	require.NoError(s.t, protojson.Unmarshal(raw, cfg))
	return cfg
}

func householdMemberChangeConfigSensor(cfg *configpb.DeviceConfig, name string) *configpb.SensorConfig {
	for _, sensor := range cfg.GetSensors() {
		if sensor.GetName() == name {
			return sensor
		}
	}
	return nil
}

func householdMemberChangeAssertNothingWritten(t *testing.T, s *householdMemberChangeScene, before map[string]string, effects credentialScopeEffects, why string) {
	t.Helper()
	assert.Equal(t, before, credentialScopeSnapshot(t, s.pool), "%s: database changed on refusal", why)
	assert.Equal(t, effects, *s.effects, "%s: published or presigned on refusal", why)
}

// TestHouseholdMemberChange_RealDB_EveryAllowedMethod runs each help-run
// change as a current household member and checks M17-06 records every one
// under the member, not the owner.
func TestHouseholdMemberChange_RealDB_EveryAllowedMethod(t *testing.T) {
	s := newHouseholdMemberChangeScene(t)
	s.shareBoard(s.boardID)
	s.shareRegion(s.regionID)
	childID := householdMemberChangeCreateRegion(s, "hh-member-child", &s.regionID)
	s.seedChipCatalog(t)
	s.chipifySensor(t, s.sensorID, 0x44)

	_, err := s.srv.RenameBoard(s.memberCtx, &pb.RenameBoardRequest{BoardId: s.boardID, Name: "hh-member-board"})
	require.NoError(t, err)
	_, err = s.srv.RenameSensor(s.memberCtx, &pb.RenameSensorRequest{SensorId: s.sensorID, Name: "hh-member-probe"})
	require.NoError(t, err)
	_, err = s.srv.RewireChip(s.memberCtx, &pb.RewireChipRequest{SensorId: s.sensorID, I2CAddress: 0x45})
	require.NoError(t, err)
	_, err = s.srv.PushDeviceConfig(s.memberCtx, &pb.PushDeviceConfigRequest{
		DeviceId: householdShareDevice,
		IdentifiedSensors: []*pb.IdentifiedSensor{{
			SensorId: s.sensorID,
			Config:   &configpb.SensorConfig{Enabled: householdMemberChangeBool(false), PollIntervalMs: 30000},
		}},
	})
	require.NoError(t, err)
	_, err = s.srv.PushDeviceConfig(s.memberCtx, &pb.PushDeviceConfigRequest{
		DeviceId: householdShareDevice,
		IdentifiedSensors: []*pb.IdentifiedSensor{{
			SensorId: s.sensorID,
			Config:   &configpb.SensorConfig{Enabled: householdMemberChangeBool(true)},
		}},
	})
	require.NoError(t, err)
	_, err = s.srv.AddSensorChip(s.memberCtx, &pb.AddSensorChipRequest{
		BoardId: s.boardID, ChipType: configpb.ChipType_CHIP_TYPE_SHT3X, I2CAddress: 0x44,
		Sensors: []*pb.ChipSensorName{{Name: "hh-member-added", SensorType: firmwarepb.SensorType_SENSOR_TYPE_TEMPERATURE}},
	})
	require.NoError(t, err)
	_, err = s.srv.PlaceSensor(s.memberCtx, &pb.PlaceSensorRequest{SensorId: s.sensorID, RegionId: childID})
	require.NoError(t, err)
	_, err = s.srv.SetBoardRegion(s.memberCtx, &pb.SetBoardRegionRequest{BoardId: s.boardID, RegionId: &childID})
	require.NoError(t, err)
	_, err = s.srv.RetireSensor(s.memberCtx, &pb.RetireSensorRequest{SensorId: s.sensorID})
	require.NoError(t, err)
	_, err = s.srv.AddSensorChip(s.memberCtx, &pb.AddSensorChipRequest{
		BoardId: s.boardID, ChipType: configpb.ChipType_CHIP_TYPE_SHT3X, I2CAddress: 0x45,
		Sensors: []*pb.ChipSensorName{{Name: "hh-member-probe", SensorType: firmwarepb.SensorType_SENSOR_TYPE_TEMPERATURE}},
	})
	require.NoError(t, err, "re-adding a retired sensor's name brings it back")

	detail, err := s.srv.GetBoardDetail(s.memberCtx, &pb.GetBoardDetailRequest{BoardId: s.boardID})
	require.NoError(t, err)
	assert.Equal(t, "hh-member-board", detail.GetBoardName())
	assert.Equal(t, householdShareOwnerName, detail.GetOwnerDisplayName(), "the board stays the owner's")
	assert.Equal(t, &childID, detail.RecordedRegionId)
	var probe *pb.SensorDetail
	for _, sensor := range detail.GetSensors() {
		if sensor.GetSensorName() == "hh-member-probe" {
			probe = sensor
		}
	}
	require.NotNil(t, probe, "the revived sensor is in the detail")
	assert.Equal(t, &childID, probe.RegionId)

	records := householdMemberChangeChanges(s, s.boardID)
	require.NotEmpty(t, records)
	kinds := map[string]bool{}
	for _, rec := range records {
		assert.Equal(t, s.memberID, rec.ActorUserID, "change %s must be recorded under the member", rec.ChangeKind)
		assert.Nil(t, rec.CredentialID, "a web sign-in change has no credential")
		kinds[rec.ChangeKind] = true
	}
	for _, kind := range []string{
		boardChangeKindRename, boardChangeKindSensorRename, boardChangeKindSensorRewire,
		boardChangeKindSensorEnable, boardChangeKindSensorPoll, boardChangeKindConfigPush,
		boardChangeKindSensorAdd, boardChangeKindSensorPlacement, boardChangeKindBoardPlacement,
		boardChangeKindSensorRetire, boardChangeKindSensorUnretire,
	} {
		assert.Truef(t, kinds[kind], "expected a %s row in %v", kind, kinds)
	}
}

// TestHouseholdMemberChange_RealDB_OwnerOnlyRefusals checks every action that
// stays with the owner is refused to a household member with the owner
// message, writes nothing and publishes nothing.
func TestHouseholdMemberChange_RealDB_OwnerOnlyRefusals(t *testing.T) {
	s := newHouseholdMemberChangeScene(t)
	boardShareID := s.shareBoard(s.boardID)
	locationShareID := s.shareRegion(s.regionID)
	release := releaseTestInsert(t, s.repo, 5, "esp32")
	friendShare, err := s.repo.CreateBoardShare(s.ctx, s.boardID, s.friendID, s.ownerID)
	require.NoError(t, err)

	cases := []struct {
		who      string
		code     codes.Code
		ownerMsg bool
		call     func(context.Context) error
	}{
		{"release the shared board", codes.PermissionDenied, true, func(ctx context.Context) error {
			_, err := s.srv.ReleaseBoard(ctx, &pb.ReleaseBoardRequest{BoardId: s.boardID})
			return err
		}},
		{"create a repair code", codes.PermissionDenied, true, func(ctx context.Context) error {
			_, err := s.srv.CreateRepairCode(ctx, &pb.CreateRepairCodeRequest{BoardId: s.boardID})
			return err
		}},
		{"flash the board from the web UI", codes.PermissionDenied, true, func(ctx context.Context) error {
			_, err := s.srv.CheckBrowserFlashBoard(ctx, &pb.CheckBrowserFlashBoardRequest{DeviceId: householdShareDevice})
			return err
		}},
		{"approve firmware", codes.PermissionDenied, true, func(ctx context.Context) error {
			_, err := s.srv.ApproveRelease(ctx, &pb.ApproveReleaseRequest{BoardId: s.boardID, ReleaseId: release.ReleaseID})
			return err
		}},
		{"queue a development build", codes.PermissionDenied, true, func(ctx context.Context) error {
			_, err := s.srv.QueueDevOffer(ctx, &pb.QueueDevOfferRequest{BoardId: s.boardID, Build: 100, Size: 10, Sha256: twoOwnerOwnershipSHA})
			return err
		}},
		{"request a development upload", codes.PermissionDenied, true, func(ctx context.Context) error {
			_, err := s.srv.RequestDevUpload(ctx, &pb.RequestDevUploadRequest{BoardId: s.boardID, Build: 100, Size: 10})
			return err
		}},
		{"share the board with a friend", codes.PermissionDenied, true, func(ctx context.Context) error {
			_, err := s.srv.ShareBoard(ctx, &pb.ShareBoardRequest{BoardId: s.boardID, RecipientEmail: householdShareStrangerEmail})
			return err
		}},
		{"share the board with the household", codes.PermissionDenied, true, func(ctx context.Context) error {
			_, err := s.srv.ShareWithHousehold(ctx, &pb.ShareWithHouseholdRequest{
				Target: &pb.ShareWithHouseholdRequest_BoardId{BoardId: s.boardID},
			})
			return err
		}},
		{"share the owner's location", codes.PermissionDenied, true, func(ctx context.Context) error {
			_, err := s.srv.ShareWithHousehold(ctx, &pb.ShareWithHouseholdRequest{
				Target: &pb.ShareWithHouseholdRequest_RegionId{RegionId: s.regionID},
			})
			return err
		}},
		{"rename the owner's location", codes.PermissionDenied, true, func(ctx context.Context) error {
			_, err := s.srv.RenameRegion(ctx, &pb.RenameRegionRequest{RegionId: s.regionID, Name: "hh-member-hijacked"})
			return err
		}},
		{"move the owner's location", codes.PermissionDenied, true, func(ctx context.Context) error {
			_, err := s.srv.ReparentRegion(ctx, &pb.ReparentRegionRequest{RegionId: s.regionID, ParentRegionId: 0})
			return err
		}},
		{"create a location under the owner's", codes.PermissionDenied, true, func(ctx context.Context) error {
			_, err := s.srv.CreateRegion(ctx, &pb.CreateRegionRequest{Name: "hh-member-hijacked-child", ParentRegionId: s.regionID})
			return err
		}},
		{"end the owner's friend share", codes.PermissionDenied, true, func(ctx context.Context) error {
			_, err := s.srv.EndBoardShare(ctx, &pb.EndBoardShareRequest{BoardShareId: friendShare.BoardShareID})
			return err
		}},
		{"withdraw the owner's household share", codes.PermissionDenied, true, func(ctx context.Context) error {
			_, err := s.srv.EndHouseholdShare(ctx, &pb.EndHouseholdShareRequest{HouseholdShareId: boardShareID})
			return err
		}},
		{"withdraw the owner's location household share", codes.PermissionDenied, true, func(ctx context.Context) error {
			_, err := s.srv.EndHouseholdShare(ctx, &pb.EndHouseholdShareRequest{HouseholdShareId: locationShareID})
			return err
		}},
	}
	for _, c := range cases {
		t.Run(c.who, func(t *testing.T) {
			before, effects := credentialScopeSnapshot(t, s.pool), *s.effects
			err := c.call(s.memberCtx)
			require.Error(t, err, c.who)
			assert.Equal(t, c.code, status.Code(err), "%s: %v", c.who, err)
			if c.ownerMsg {
				assert.Contains(t, status.Convert(err).Message(), "belongs to the owner", c.who)
			}
			householdMemberChangeAssertNothingWritten(t, s, before, effects, c.who)
		})
	}
	assert.Nil(t, householdShareValidTo(t, s.pool, locationShareID))
	assert.Nil(t, householdShareValidTo(t, s.pool, boardShareID))

	// A member creating their own location is not the owner's action.
	own, err := s.srv.CreateRegion(s.memberCtx, &pb.CreateRegionRequest{Name: "hh-member-own-room"})
	require.NoError(t, err)
	identity, err := s.repo.GetRegionIdentity(s.ctx, own.GetRegionId())
	require.NoError(t, err)
	require.NotNil(t, identity.OwnerLeaflabUserID)
	assert.Equal(t, s.memberID, *identity.OwnerLeaflabUserID)
}

// TestHouseholdMemberChange_RealDB_FriendAndLocationViewerRefused: a friend
// and a household member who only sees a shared location stay refused for
// every write, and an admin role adds nothing.
func TestHouseholdMemberChange_RealDB_FriendAndLocationViewerRefused(t *testing.T) {
	writeCases := func(s *householdMemberChangeScene) []struct {
		who  string
		call func(context.Context) error
	} {
		return []struct {
			who  string
			call func(context.Context) error
		}{
			{"rename board", func(ctx context.Context) error {
				_, err := s.srv.RenameBoard(ctx, &pb.RenameBoardRequest{BoardId: s.boardID, Name: "hh-member-nope"})
				return err
			}},
			{"rename sensor", func(ctx context.Context) error {
				_, err := s.srv.RenameSensor(ctx, &pb.RenameSensorRequest{SensorId: s.sensorID, Name: "hh-member-nope"})
				return err
			}},
			{"retire sensor", func(ctx context.Context) error {
				_, err := s.srv.RetireSensor(ctx, &pb.RetireSensorRequest{SensorId: s.sensorID})
				return err
			}},
			{"add sensor chip", func(ctx context.Context) error {
				_, err := s.srv.AddSensorChip(ctx, &pb.AddSensorChipRequest{
					BoardId: s.boardID, ChipType: configpb.ChipType_CHIP_TYPE_SHT3X, I2CAddress: 0x44,
					Sensors: []*pb.ChipSensorName{{Name: "hh-member-nope", SensorType: firmwarepb.SensorType_SENSOR_TYPE_TEMPERATURE}},
				})
				return err
			}},
			{"rewire chip", func(ctx context.Context) error {
				_, err := s.srv.RewireChip(ctx, &pb.RewireChipRequest{SensorId: s.sensorID, I2CAddress: 0x45})
				return err
			}},
			{"push config", func(ctx context.Context) error {
				_, err := s.srv.PushDeviceConfig(ctx, &pb.PushDeviceConfigRequest{DeviceId: householdShareDevice})
				return err
			}},
			{"place sensor", func(ctx context.Context) error {
				_, err := s.srv.PlaceSensor(ctx, &pb.PlaceSensorRequest{SensorId: s.sensorID, RegionId: s.regionID})
				return err
			}},
			{"set board region", func(ctx context.Context) error {
				_, err := s.srv.SetBoardRegion(ctx, &pb.SetBoardRegionRequest{BoardId: s.boardID, RegionId: &s.regionID})
				return err
			}},
		}
	}

	t.Run("friend", func(t *testing.T) {
		s := newHouseholdMemberChangeScene(t)
		_, err := s.repo.CreateBoardShare(s.ctx, s.boardID, s.friendID, s.ownerID)
		require.NoError(t, err)
		for _, c := range writeCases(s) {
			before, effects := credentialScopeSnapshot(t, s.pool), *s.effects
			err := c.call(s.friendCtx)
			require.Error(t, err, c.who)
			assert.Equal(t, codes.PermissionDenied, status.Code(err), "%s: %v", c.who, err)
			assert.NotContains(t, status.Convert(err).Message(), "belongs to the owner", "a friend has no household grant")
			householdMemberChangeAssertNothingWritten(t, s, before, effects, c.who)
		}
	})

	t.Run("location-only viewer", func(t *testing.T) {
		s := newHouseholdMemberChangeScene(t)
		s.shareRegion(s.regionID)
		for _, c := range writeCases(s) {
			before, effects := credentialScopeSnapshot(t, s.pool), *s.effects
			err := c.call(s.memberCtx)
			require.Error(t, err, c.who)
			assert.Equal(t, codes.PermissionDenied, status.Code(err), "%s: %v", c.who, err)
			householdMemberChangeAssertNothingWritten(t, s, before, effects, c.who)
		}
		// Location writes on the shared location are the owner's too.
		before, effects := credentialScopeSnapshot(t, s.pool), *s.effects
		_, err := s.srv.RenameRegion(s.memberCtx, &pb.RenameRegionRequest{RegionId: s.regionID, Name: "hh-member-nope"})
		require.Error(t, err)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
		assert.Contains(t, status.Convert(err).Message(), "belongs to the owner")
		householdMemberChangeAssertNothingWritten(t, s, before, effects, "rename location")
	})

	t.Run("admin role gains nothing", func(t *testing.T) {
		s := newHouseholdMemberChangeScene(t)
		s.shareBoard(s.boardID)
		s.shareRegion(s.regionID)
		boardRegionGrantAdmin(t, s.pool, s.memberID)
		boardRegionGrantAdmin(t, s.pool, s.strangerID)
		adminMemberCtx := householdIntegCtx(householdShareMemberSub, adminRole)
		adminStrangerCtx := householdIntegCtx(householdShareStrangerSub, adminRole)
		release := releaseTestInsert(t, s.repo, 5, "esp32")

		for _, c := range []struct {
			who  string
			call func(context.Context) error
		}{
			{"member admin release", func(ctx context.Context) error {
				_, err := s.srv.ReleaseBoard(ctx, &pb.ReleaseBoardRequest{BoardId: s.boardID})
				return err
			}},
			{"member admin repair code", func(ctx context.Context) error {
				_, err := s.srv.CreateRepairCode(ctx, &pb.CreateRepairCodeRequest{BoardId: s.boardID})
				return err
			}},
			{"member admin approve firmware", func(ctx context.Context) error {
				_, err := s.srv.ApproveRelease(ctx, &pb.ApproveReleaseRequest{BoardId: s.boardID, ReleaseId: release.ReleaseID})
				return err
			}},
			{"member admin rename location", func(ctx context.Context) error {
				_, err := s.srv.RenameRegion(ctx, &pb.RenameRegionRequest{RegionId: s.regionID, Name: "hh-member-nope"})
				return err
			}},
		} {
			before, effects := credentialScopeSnapshot(t, s.pool), *s.effects
			err := c.call(adminMemberCtx)
			require.Error(t, err, c.who)
			assert.Equal(t, codes.PermissionDenied, status.Code(err), "%s: %v", c.who, err)
			assert.Contains(t, status.Convert(err).Message(), "belongs to the owner", c.who)
			householdMemberChangeAssertNothingWritten(t, s, before, effects, c.who)
		}

		for _, c := range []struct {
			who  string
			call func(context.Context) error
		}{
			{"admin stranger rename shared board", func(ctx context.Context) error {
				_, err := s.srv.RenameBoard(ctx, &pb.RenameBoardRequest{BoardId: s.boardID, Name: "hh-member-nope"})
				return err
			}},
			{"admin stranger release shared board", func(ctx context.Context) error {
				_, err := s.srv.ReleaseBoard(ctx, &pb.ReleaseBoardRequest{BoardId: s.boardID})
				return err
			}},
		} {
			before, effects := credentialScopeSnapshot(t, s.pool), *s.effects
			err := c.call(adminStrangerCtx)
			require.Error(t, err, c.who)
			assert.Equal(t, codes.PermissionDenied, status.Code(err), "%s: %v", c.who, err)
			householdMemberChangeAssertNothingWritten(t, s, before, effects, c.who)
		}
	})
}

// TestHouseholdMemberChange_RealDB_HiddenPlacementPreserved: a board or sensor
// placed in an owner's location not shared with the household keeps that
// placement through every member change, and the member cannot change it.
func TestHouseholdMemberChange_RealDB_HiddenPlacementPreserved(t *testing.T) {
	t.Run("board and sensor hidden", func(t *testing.T) {
		s := newHouseholdMemberChangeScene(t)
		s.shareBoard(s.boardID)
		s.shareRegion(s.regionID)
		sharedChild := householdMemberChangeCreateRegion(s, "hh-member-shared-child", &s.regionID)
		hidden := householdMemberChangeCreateRegion(s, "hh-member-hidden-room", nil)
		s.seedChipCatalog(t)
		s.chipifySensor(t, s.sensorID, 0x44)
		require.NoError(t, s.repo.SetBoardRegion(s.ctx, s.boardID, &hidden))
		require.NoError(t, s.repo.PlaceSensor(s.ctx, s.sensorID, hidden))

		_, err := s.srv.RenameBoard(s.memberCtx, &pb.RenameBoardRequest{BoardId: s.boardID, Name: "hh-member-hidden-board"})
		require.NoError(t, err)
		_, err = s.srv.RenameSensor(s.memberCtx, &pb.RenameSensorRequest{SensorId: s.sensorID, Name: "hh-member-hidden-probe"})
		require.NoError(t, err)
		_, err = s.srv.RewireChip(s.memberCtx, &pb.RewireChipRequest{SensorId: s.sensorID, I2CAddress: 0x45})
		require.NoError(t, err)
		_, err = s.srv.PushDeviceConfig(s.memberCtx, &pb.PushDeviceConfigRequest{
			DeviceId: householdShareDevice,
			IdentifiedSensors: []*pb.IdentifiedSensor{{
				SensorId: s.sensorID,
				Config:   &configpb.SensorConfig{PollIntervalMs: 25000},
			}},
		})
		require.NoError(t, err)
		_, err = s.srv.AddSensorChip(s.memberCtx, &pb.AddSensorChipRequest{
			BoardId: s.boardID, ChipType: configpb.ChipType_CHIP_TYPE_SHT3X, I2CAddress: 0x44,
			Sensors: []*pb.ChipSensorName{{Name: "hh-member-hidden-added", SensorType: firmwarepb.SensorType_SENSOR_TYPE_TEMPERATURE}},
		})
		require.NoError(t, err)

		assert.Equal(t, &hidden, householdMemberChangeBoardRegion(s, s.boardID), "member changes must not move the board")
		assert.Equal(t, &hidden, householdMemberChangeSensorRegion(s, s.sensorID), "member changes must not move the sensor")

		refusals := []struct {
			who  string
			code codes.Code
			msg  string
			call func(context.Context) error
		}{
			{"place sensor into shared location", codes.PermissionDenied, "belongs to the owner", func(ctx context.Context) error {
				_, err := s.srv.PlaceSensor(ctx, &pb.PlaceSensorRequest{SensorId: s.sensorID, RegionId: sharedChild})
				return err
			}},
			{"move board to shared location", codes.PermissionDenied, "belongs to the owner", func(ctx context.Context) error {
				_, err := s.srv.SetBoardRegion(ctx, &pb.SetBoardRegionRequest{BoardId: s.boardID, RegionId: &sharedChild})
				return err
			}},
			{"clear board location", codes.PermissionDenied, "belongs to the owner", func(ctx context.Context) error {
				_, err := s.srv.SetBoardRegion(ctx, &pb.SetBoardRegionRequest{BoardId: s.boardID, RegionId: nil})
				return err
			}},
			{"place sensor into hidden location", codes.NotFound, "not found", func(ctx context.Context) error {
				_, err := s.srv.PlaceSensor(ctx, &pb.PlaceSensorRequest{SensorId: s.sensorID, RegionId: hidden})
				return err
			}},
			{"move board to hidden location", codes.NotFound, "not found", func(ctx context.Context) error {
				_, err := s.srv.SetBoardRegion(ctx, &pb.SetBoardRegionRequest{BoardId: s.boardID, RegionId: &hidden})
				return err
			}},
		}
		for _, c := range refusals {
			before, effects := credentialScopeSnapshot(t, s.pool), *s.effects
			err := c.call(s.memberCtx)
			require.Error(t, err, c.who)
			assert.Equal(t, c.code, status.Code(err), "%s: %v", c.who, err)
			assert.Contains(t, status.Convert(err).Message(), c.msg, c.who)
			householdMemberChangeAssertNothingWritten(t, s, before, effects, c.who)
		}
		assert.Equal(t, &hidden, householdMemberChangeBoardRegion(s, s.boardID))
		assert.Equal(t, &hidden, householdMemberChangeSensorRegion(s, s.sensorID))

		// The member's read still masks the placement.
		detail, err := s.srv.GetBoardDetail(s.memberCtx, &pb.GetBoardDetailRequest{BoardId: s.boardID})
		require.NoError(t, err)
		assert.Nil(t, detail.RecordedRegionId)
		assert.True(t, detail.GetPlacedSomewhereNotShared())
		require.Len(t, detail.GetSensors(), 1)
		assert.Nil(t, detail.GetSensors()[0].RegionId)
		assert.True(t, detail.GetSensors()[0].GetPlacedSomewhereNotShared())
		assert.NotContains(t, protojson.Format(detail), "hh-member-hidden-room")
	})

	t.Run("sensor hidden, board visible", func(t *testing.T) {
		s := newHouseholdMemberChangeScene(t)
		s.shareBoard(s.boardID)
		s.shareRegion(s.regionID)
		sharedChild := householdMemberChangeCreateRegion(s, "hh-member-shared-child", &s.regionID)
		hidden := householdMemberChangeCreateRegion(s, "hh-member-hidden-room", nil)
		s.seedChipCatalog(t)
		s.chipifySensor(t, s.sensorID, 0x44)
		require.NoError(t, s.repo.SetBoardRegion(s.ctx, s.boardID, &sharedChild))
		require.NoError(t, s.repo.PlaceSensor(s.ctx, s.sensorID, hidden))

		_, err := s.srv.RenameSensor(s.memberCtx, &pb.RenameSensorRequest{SensorId: s.sensorID, Name: "hh-member-hidden-probe"})
		require.NoError(t, err)
		_, err = s.srv.PushDeviceConfig(s.memberCtx, &pb.PushDeviceConfigRequest{DeviceId: householdShareDevice})
		require.NoError(t, err)
		assert.Equal(t, &hidden, householdMemberChangeSensorRegion(s, s.sensorID))

		before, effects := credentialScopeSnapshot(t, s.pool), *s.effects
		_, err = s.srv.PlaceSensor(s.memberCtx, &pb.PlaceSensorRequest{SensorId: s.sensorID, RegionId: sharedChild})
		require.Error(t, err)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
		assert.Contains(t, status.Convert(err).Message(), "belongs to the owner")
		householdMemberChangeAssertNothingWritten(t, s, before, effects, "place hidden sensor into shared location")
		assert.Equal(t, &hidden, householdMemberChangeSensorRegion(s, s.sensorID))

		// The board's own visible placement can still be changed between shared locations.
		_, err = s.srv.SetBoardRegion(s.memberCtx, &pb.SetBoardRegionRequest{BoardId: s.boardID, RegionId: &s.regionID})
		require.NoError(t, err)
		assert.Equal(t, &s.regionID, householdMemberChangeBoardRegion(s, s.boardID))
		assert.Equal(t, &hidden, householdMemberChangeSensorRegion(s, s.sensorID))
	})
}

// householdMemberChangeBlockingPublisher holds the first Publish inside the
// handler's board write lock until released.
type householdMemberChangeBlockingPublisher struct {
	mu        sync.Mutex
	blockNext bool
	entered   chan struct{}
	release   chan struct{}
}

func (p *householdMemberChangeBlockingPublisher) Publish(context.Context, string, string, interface{}) error {
	p.mu.Lock()
	block := p.blockNext
	p.blockNext = false
	p.mu.Unlock()
	if block {
		close(p.entered)
		<-p.release
	}
	return nil
}

// TestHouseholdMemberChange_RealDB_InterleavedOwnerMemberWrites: an owner push
// and a member rename interleaved on one board both survive, and the member
// waits while the owner is mid compose-write.
func TestHouseholdMemberChange_RealDB_InterleavedOwnerMemberWrites(t *testing.T) {
	s := newHouseholdMemberChangeScene(t)
	s.shareBoard(s.boardID)
	s.seedChipCatalog(t)
	s.chipifySensor(t, s.sensorID, 0x44)

	pub := &householdMemberChangeBlockingPublisher{
		blockNext: true,
		entered:   make(chan struct{}),
		release:   make(chan struct{}),
	}
	s.srv.publisher = pub

	ownerErr := make(chan error, 1)
	go func() {
		_, err := s.srv.PushDeviceConfig(s.ownerCtx, &pb.PushDeviceConfigRequest{
			DeviceId: householdShareDevice,
			IdentifiedSensors: []*pb.IdentifiedSensor{{
				SensorId: s.sensorID,
				Config:   &configpb.SensorConfig{PollIntervalMs: 30000},
			}},
		})
		ownerErr <- err
	}()
	<-pub.entered

	memberErr := make(chan error, 1)
	go func() {
		_, err := s.srv.RenameSensor(s.memberCtx, &pb.RenameSensorRequest{SensorId: s.sensorID, Name: "hh-member-interleaved"})
		memberErr <- err
	}()
	select {
	case err := <-memberErr:
		t.Fatalf("member write ran while the owner was inside compose-write (err=%v)", err)
	case <-time.After(300 * time.Millisecond):
	}
	close(pub.release)
	require.NoError(t, <-ownerErr)
	require.NoError(t, <-memberErr)

	// A final owner push composes the board's full desired state.
	_, err := s.srv.PushDeviceConfig(s.ownerCtx, &pb.PushDeviceConfigRequest{DeviceId: householdShareDevice})
	require.NoError(t, err)
	cfg := householdMemberChangeLatestConfig(s, s.boardID)
	sensor := householdMemberChangeConfigSensor(cfg, "hh-member-interleaved")
	require.NotNil(t, sensor, "the member's rename survived the owner's push")
	assert.Equal(t, uint32(30000), sensor.GetPollIntervalMs(), "the owner's poll interval survived the member's rename")

	byActor := map[string]int64{}
	for _, rec := range householdMemberChangeChanges(s, s.boardID) {
		byActor[rec.ChangeKind] = rec.ActorUserID
	}
	assert.Equal(t, s.ownerID, byActor[boardChangeKindSensorPoll])
	assert.Equal(t, s.memberID, byActor[boardChangeKindSensorRename])
	assert.Equal(t, s.ownerID, byActor[boardChangeKindConfigPush])
}

// TestHouseholdMemberChange_RealDB_SameFieldConflictReported: owner and member
// claiming the same hardware at once leave exactly one change standing; the
// other is refused with the conflict, not silently dropped.
func TestHouseholdMemberChange_RealDB_SameFieldConflictReported(t *testing.T) {
	s := newHouseholdMemberChangeScene(t)
	s.shareBoard(s.boardID)
	s.seedChipCatalog(t)
	s.chipifySensor(t, s.sensorID, 0x45) // leaves 0x44 free

	start := make(chan struct{})
	type result struct {
		err error
	}
	results := make(chan result, 2)
	add := func(ctx context.Context, name string) {
		<-start
		_, err := s.srv.AddSensorChip(ctx, &pb.AddSensorChipRequest{
			BoardId: s.boardID, ChipType: configpb.ChipType_CHIP_TYPE_SHT3X, I2CAddress: 0x44,
			Sensors: []*pb.ChipSensorName{{Name: name, SensorType: firmwarepb.SensorType_SENSOR_TYPE_TEMPERATURE}},
		})
		results <- result{err: err}
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); add(s.ownerCtx, "hh-member-owner-add") }()
	go func() { defer wg.Done(); add(s.memberCtx, "hh-member-member-add") }()
	close(start)
	wg.Wait()
	close(results)

	var ok, refused int
	for r := range results {
		if r.err == nil {
			ok++
			continue
		}
		refused++
		assert.Equal(t, codes.FailedPrecondition, status.Code(r.err), "%v", r.err)
		assert.Contains(t, status.Convert(r.err).Message(), "hardware", "a conflict on the same hardware is reported")
	}
	assert.Equal(t, 1, ok, "exactly one add wins the free hardware")
	assert.Equal(t, 1, refused, "the other add is refused, not dropped")
	changes := householdMemberChangeChanges(s, s.boardID)
	require.Len(t, changes, 1)
	assert.Equal(t, boardChangeKindSensorAdd, changes[0].ChangeKind)
	assert.Contains(t, []int64{s.ownerID, s.memberID}, changes[0].ActorUserID)
}

// TestHouseholdMemberChange_RealDB_SetupProposals: a member proposes and
// approves setup-agent changes on a shared board; the proposal applies under
// the member, keeps the per-user setting and proposal ownership, handles
// member placements and hidden placements, and refuses at apply once access
// has ended.
func TestHouseholdMemberChange_RealDB_SetupProposals(t *testing.T) {
	t.Setenv(envSetupAgentChangesEnabled, "true")
	s := newHouseholdMemberChangeScene(t)
	boardShareID := s.shareBoard(s.boardID)
	s.shareRegion(s.regionID)
	childID := householdMemberChangeCreateRegion(s, "hh-member-child", &s.regionID)
	hidden := householdMemberChangeCreateRegion(s, "hh-member-hidden-room", nil)
	require.NoError(t, s.repo.SetSetupAgentChangesEnabled(s.ctx, s.memberID, true))
	memberClaim := withClaimCaller(s.memberCtx, &whagent.Claim{})

	proposed, err := s.srv.ProposeSetupChange(memberClaim, &pb.ProposeSetupChangeRequest{
		Change: &pb.ProposeSetupChangeRequest_RenameBoard{
			RenameBoard: &pb.RenameBoardRequest{BoardId: s.boardID, Name: "hh-member-proposed"},
		},
	})
	require.NoError(t, err)
	proposalID := proposed.GetProposal().GetProposalId()
	require.NotZero(t, proposalID)

	// The owner cannot see or approve the member's proposal.
	_, err = s.srv.GetSetupChangeProposal(s.ownerCtx, &pb.GetSetupChangeProposalRequest{ProposalId: proposalID})
	assert.Equal(t, codes.NotFound, status.Code(err))
	before, effects := credentialScopeSnapshot(t, s.pool), *s.effects
	_, err = s.srv.ApproveSetupChange(s.ownerCtx, &pb.ApproveSetupChangeRequest{ProposalId: proposalID})
	require.Error(t, err)
	assert.Equal(t, codes.NotFound, status.Code(err))
	householdMemberChangeAssertNothingWritten(t, s, before, effects, "owner approving member proposal")

	approved, err := s.srv.ApproveSetupChange(s.memberCtx, &pb.ApproveSetupChangeRequest{ProposalId: proposalID})
	require.NoError(t, err)
	assert.Equal(t, pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_APPROVED, approved.GetProposal().GetState())
	assert.Equal(t, pb.SetupChangeOutcome_SETUP_CHANGE_OUTCOME_APPLIED, approved.GetProposal().GetOutcome())
	detail, err := s.srv.GetBoardDetail(s.memberCtx, &pb.GetBoardDetailRequest{BoardId: s.boardID})
	require.NoError(t, err)
	assert.Equal(t, "hh-member-proposed", detail.GetBoardName())
	recs := householdMemberChangeChanges(s, s.boardID)
	require.Len(t, recs, 1)
	assert.Equal(t, boardChangeKindRename, recs[0].ChangeKind)
	assert.Equal(t, s.memberID, recs[0].ActorUserID, "the approved change is logged under the member")
	assert.Nil(t, recs[0].CredentialID)

	// A member placement proposal into a shared location applies under the member.
	placed, err := s.srv.ProposeSetupChange(memberClaim, &pb.ProposeSetupChangeRequest{
		Change: &pb.ProposeSetupChangeRequest_PlaceSensor{
			PlaceSensor: &pb.PlaceSensorRequest{SensorId: s.sensorID, RegionId: childID},
		},
	})
	require.NoError(t, err)
	_, err = s.srv.ApproveSetupChange(s.memberCtx, &pb.ApproveSetupChangeRequest{ProposalId: placed.GetProposal().GetProposalId()})
	require.NoError(t, err)
	assert.Equal(t, &childID, householdMemberChangeSensorRegion(s, s.sensorID))
	foundPlacement := false
	for _, rec := range householdMemberChangeChanges(s, s.boardID) {
		if rec.ChangeKind == boardChangeKindSensorPlacement {
			foundPlacement = true
			assert.Equal(t, s.memberID, rec.ActorUserID)
		}
	}
	assert.True(t, foundPlacement)

	// Proposing a placement into an unshared location is refused as unknown.
	before, effects = credentialScopeSnapshot(t, s.pool), *s.effects
	_, err = s.srv.ProposeSetupChange(memberClaim, &pb.ProposeSetupChangeRequest{
		Change: &pb.ProposeSetupChangeRequest_PlaceSensor{
			PlaceSensor: &pb.PlaceSensorRequest{SensorId: s.sensorID, RegionId: hidden},
		},
	})
	require.Error(t, err)
	assert.Equal(t, codes.NotFound, status.Code(err))
	householdMemberChangeAssertNothingWritten(t, s, before, effects, "proposing hidden location placement")

	// A board hidden in an unshared location cannot have its placement proposed.
	require.NoError(t, s.repo.SetBoardRegion(s.ctx, s.boardID, &hidden))
	before, effects = credentialScopeSnapshot(t, s.pool), *s.effects
	_, err = s.srv.ProposeSetupChange(memberClaim, &pb.ProposeSetupChangeRequest{
		Change: &pb.ProposeSetupChangeRequest_SetBoardLocation{
			SetBoardLocation: &pb.SetBoardRegionRequest{BoardId: s.boardID, RegionId: &childID},
		},
	})
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	assert.Contains(t, status.Convert(err).Message(), "belongs to the owner")
	householdMemberChangeAssertNothingWritten(t, s, before, effects, "proposing hidden board move")

	// The per-user setting is rechecked at approve.
	require.NoError(t, s.repo.SetSetupAgentChangesEnabled(s.ctx, s.memberID, false))
	_, err = s.srv.ProposeSetupChange(memberClaim, &pb.ProposeSetupChangeRequest{
		Change: &pb.ProposeSetupChangeRequest_RenameBoard{
			RenameBoard: &pb.RenameBoardRequest{BoardId: s.boardID, Name: "hh-member-setting-off"},
		},
	})
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	assert.Contains(t, status.Convert(err).Message(), "not allowed to change your configuration")

	require.NoError(t, s.repo.SetSetupAgentChangesEnabled(s.ctx, s.memberID, true))
	offProposal, err := s.srv.ProposeSetupChange(memberClaim, &pb.ProposeSetupChangeRequest{
		Change: &pb.ProposeSetupChangeRequest_RenameBoard{
			RenameBoard: &pb.RenameBoardRequest{BoardId: s.boardID, Name: "hh-member-setting-turned-off"},
		},
	})
	require.NoError(t, err)
	require.NoError(t, s.repo.SetSetupAgentChangesEnabled(s.ctx, s.memberID, false))
	boardNameBefore, err := s.repo.GetBoardIdentity(s.ctx, s.boardID)
	require.NoError(t, err)
	_, err = s.srv.ApproveSetupChange(s.memberCtx, &pb.ApproveSetupChangeRequest{ProposalId: offProposal.GetProposal().GetProposalId()})
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	assert.Contains(t, status.Convert(err).Message(), "not allowed to change your configuration")
	boardNameAfter, err := s.repo.GetBoardIdentity(s.ctx, s.boardID)
	require.NoError(t, err)
	assert.Equal(t, boardNameBefore.BoardName, boardNameAfter.BoardName)
	stored, found, err := s.repo.GetSetupChangeProposal(s.ctx, offProposal.GetProposal().GetProposalId())
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_REFUSED, stored.State)

	// Access lost between propose and approve refuses at apply and changes nothing.
	require.NoError(t, s.repo.SetSetupAgentChangesEnabled(s.ctx, s.memberID, true))
	require.NoError(t, s.repo.SetBoardRegion(s.ctx, s.boardID, &s.regionID))
	require.NoError(t, s.repo.PlaceSensor(s.ctx, s.sensorID, s.regionID))
	lostProposal, err := s.srv.ProposeSetupChange(memberClaim, &pb.ProposeSetupChangeRequest{
		Change: &pb.ProposeSetupChangeRequest_RenameBoard{
			RenameBoard: &pb.RenameBoardRequest{BoardId: s.boardID, Name: "hh-member-lost-access"},
		},
	})
	require.NoError(t, err)
	_, err = s.srv.EndHouseholdShare(s.ownerCtx, &pb.EndHouseholdShareRequest{HouseholdShareId: boardShareID})
	require.NoError(t, err)
	changeCountBefore := len(householdMemberChangeChanges(s, s.boardID))
	_, err = s.srv.ApproveSetupChange(s.memberCtx, &pb.ApproveSetupChangeRequest{ProposalId: lostProposal.GetProposal().GetProposalId()})
	require.Error(t, err, "access lost between propose and approve must refuse at apply")
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	assert.Len(t, householdMemberChangeChanges(s, s.boardID), changeCountBefore, "the refused apply records no board change")
	assert.Equal(t, &s.regionID, householdMemberChangeSensorRegion(s, s.sensorID), "the refused apply moves nothing")
	stored, found, err = s.repo.GetSetupChangeProposal(s.ctx, lostProposal.GetProposal().GetProposalId())
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_REFUSED, stored.State)
	detail, err = s.srv.GetBoardDetail(s.ownerCtx, &pb.GetBoardDetailRequest{BoardId: s.boardID})
	require.NoError(t, err)
	assert.Equal(t, "hh-member-proposed", detail.GetBoardName(), "the refused change never landed")
}

func householdMemberChangeInvoke(t *testing.T, store *apitoken.Store, raw, method string, call func(context.Context) error) error {
	t.Helper()
	interceptor := selectiveUnaryInterceptor(nil, store)
	_, err := interceptor(
		metadata.NewIncomingContext(context.Background(), metadata.Pairs("authorization", "Bearer "+raw)), nil,
		&grpc.UnaryServerInfo{FullMethod: credentialScopePrefix + method},
		func(ctx context.Context, _ any) (any, error) { return nil, call(ctx) })
	return err
}

// TestHouseholdMemberChange_RealDB_MemberCredentialWrites: the member's own
// change-access token and agent credential may make the help-run changes on a
// named shared board only, logged under the member with the credential.
func TestHouseholdMemberChange_RealDB_MemberCredentialWrites(t *testing.T) {
	s := newHouseholdMemberChangeScene(t)
	s.shareBoard(s.boardID)
	s.shareRegion(s.regionID)
	childID := householdMemberChangeCreateRegion(s, "hh-member-child", &s.regionID)
	s.seedChipCatalog(t)
	s.chipifySensor(t, s.sensorID, 0x44)
	store, err := apitoken.NewStore(s.ctx, s.pool)
	require.NoError(t, err)
	rawChange, cred, err := store.MintTokensPage(s.ctx, householdShareMemberSub, "member-change", true)
	require.NoError(t, err)

	steps := []struct {
		method string
		call   func(context.Context) error
	}{
		{"RenameBoard", func(ctx context.Context) error {
			_, err := s.srv.RenameBoard(ctx, &pb.RenameBoardRequest{BoardId: s.boardID, Name: "hh-member-token-board"})
			return err
		}},
		{"RenameSensor", func(ctx context.Context) error {
			_, err := s.srv.RenameSensor(ctx, &pb.RenameSensorRequest{SensorId: s.sensorID, Name: "hh-member-token-probe"})
			return err
		}},
		{"RewireChip", func(ctx context.Context) error {
			_, err := s.srv.RewireChip(ctx, &pb.RewireChipRequest{SensorId: s.sensorID, I2CAddress: 0x45})
			return err
		}},
		{"PushDeviceConfig", func(ctx context.Context) error {
			_, err := s.srv.PushDeviceConfig(ctx, &pb.PushDeviceConfigRequest{
				DeviceId: householdShareDevice,
				IdentifiedSensors: []*pb.IdentifiedSensor{{
					SensorId: s.sensorID,
					Config:   &configpb.SensorConfig{PollIntervalMs: 15000},
				}},
			})
			return err
		}},
		{"AddSensorChip", func(ctx context.Context) error {
			_, err := s.srv.AddSensorChip(ctx, &pb.AddSensorChipRequest{
				BoardId: s.boardID, ChipType: configpb.ChipType_CHIP_TYPE_SHT3X, I2CAddress: 0x44,
				Sensors: []*pb.ChipSensorName{{Name: "hh-member-token-added", SensorType: firmwarepb.SensorType_SENSOR_TYPE_TEMPERATURE}},
			})
			return err
		}},
		{"PlaceSensor", func(ctx context.Context) error {
			_, err := s.srv.PlaceSensor(ctx, &pb.PlaceSensorRequest{SensorId: s.sensorID, RegionId: childID})
			return err
		}},
		{"SetBoardRegion", func(ctx context.Context) error {
			_, err := s.srv.SetBoardRegion(ctx, &pb.SetBoardRegionRequest{BoardId: s.boardID, RegionId: &childID})
			return err
		}},
		{"RetireSensor", func(ctx context.Context) error {
			_, err := s.srv.RetireSensor(ctx, &pb.RetireSensorRequest{SensorId: s.sensorID})
			return err
		}},
	}
	for _, step := range steps {
		err := householdMemberChangeInvoke(t, store, rawChange, step.method, step.call)
		require.NoErrorf(t, err, "%s as member's own change-access token", step.method)
	}
	recs := householdMemberChangeChanges(s, s.boardID)
	require.NotEmpty(t, recs)
	for _, rec := range recs {
		assert.Equal(t, s.memberID, rec.ActorUserID, "change %s logged under the member", rec.ChangeKind)
		require.NotNil(t, rec.CredentialID, "change %s records the credential", rec.ChangeKind)
		assert.Equal(t, cred.ID, *rec.CredentialID, "change %s records the member's token", rec.ChangeKind)
	}

	// The same token on a board not shared with the member is refused.
	unsharedBoard := sharingIntegBoard(t, s.pool, "hh-member-unshared-board", "Unowned To Member", s.ownerID)
	before, effects := credentialScopeSnapshot(t, s.pool), *s.effects
	err = householdMemberChangeInvoke(t, store, rawChange, "RenameBoard", func(ctx context.Context) error {
		_, err := s.srv.RenameBoard(ctx, &pb.RenameBoardRequest{BoardId: unsharedBoard, Name: "hh-member-nope"})
		return err
	})
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	householdMemberChangeAssertNothingWritten(t, s, before, effects, "token on unshared board")

	// A read-only token of the member may not change the shared board.
	rawRead, _, err := store.MintTokensPage(s.ctx, householdShareMemberSub, "member-read", false)
	require.NoError(t, err)
	before, effects = credentialScopeSnapshot(t, s.pool), *s.effects
	err = householdMemberChangeInvoke(t, store, rawRead, "RenameBoard", func(ctx context.Context) error {
		_, err := s.srv.RenameBoard(ctx, &pb.RenameBoardRequest{BoardId: s.boardID, Name: "hh-member-nope"})
		return err
	})
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	assert.Contains(t, status.Convert(err).Message(), "change access")
	householdMemberChangeAssertNothingWritten(t, s, before, effects, "read-only member token")

	// A named agent credential with change access works too and is recorded.
	rawAgent, agentCred, err := store.MintNamed(s.ctx, householdShareMemberSub, "member-agent")
	require.NoError(t, err)
	_, err = s.pool.Exec(s.ctx, `UPDATE leaflab_api_token SET origin = $1 WHERE id = $2`, apitoken.OriginSignIn, agentCred.ID)
	require.NoError(t, err)
	require.NoError(t, store.GrantChangeAccess(s.ctx, agentCred.ID, householdShareMemberSub))
	err = householdMemberChangeInvoke(t, store, rawAgent, "RenameBoard", func(ctx context.Context) error {
		_, err := s.srv.RenameBoard(ctx, &pb.RenameBoardRequest{BoardId: s.boardID, Name: "hh-member-agent-board"})
		return err
	})
	require.NoError(t, err)
	newest := householdMemberChangeChanges(s, s.boardID)[0]
	assert.Equal(t, boardChangeKindRename, newest.ChangeKind)
	assert.Equal(t, s.memberID, newest.ActorUserID)
	require.NotNil(t, newest.CredentialID)
	assert.Equal(t, agentCred.ID, *newest.CredentialID)

	// Owner-only actions stay refused with the owner message over the token.
	for _, c := range []struct {
		who    string
		method string
		call   func(context.Context) error
	}{
		{"create repair code", "CreateRepairCode", func(ctx context.Context) error {
			_, err := s.srv.CreateRepairCode(ctx, &pb.CreateRepairCodeRequest{BoardId: s.boardID})
			return err
		}},
		{"request dev upload", "RequestDevUpload", func(ctx context.Context) error {
			_, err := s.srv.RequestDevUpload(ctx, &pb.RequestDevUploadRequest{BoardId: s.boardID, Build: 7, Size: 1})
			return err
		}},
		{"rename owner location", "RenameRegion", func(ctx context.Context) error {
			_, err := s.srv.RenameRegion(ctx, &pb.RenameRegionRequest{RegionId: s.regionID, Name: "hh-member-nope"})
			return err
		}},
	} {
		before, effects = credentialScopeSnapshot(t, s.pool), *s.effects
		err := householdMemberChangeInvoke(t, store, rawChange, c.method, c.call)
		require.Error(t, err, c.who)
		assert.Equal(t, codes.PermissionDenied, status.Code(err), "%s: %v", c.who, err)
		assert.Contains(t, status.Convert(err).Message(), "belongs to the owner", c.who)
		householdMemberChangeAssertNothingWritten(t, s, before, effects, c.who)
	}
}

// TestHouseholdMemberChange_RealDB_EndOfAccess: a change accepted before the
// member's access ends still applies, while nothing further is accepted.
func TestHouseholdMemberChange_RealDB_EndOfAccess(t *testing.T) {
	t.Run("share withdrawn", func(t *testing.T) {
		s := newHouseholdMemberChangeScene(t)
		boardShareID := s.shareBoard(s.boardID)
		locationShareID := s.shareRegion(s.regionID)
		childID := householdMemberChangeCreateRegion(s, "hh-member-child", &s.regionID)
		s.seedChipCatalog(t)
		s.chipifySensor(t, s.sensorID, 0x44)

		_, err := s.srv.RenameSensor(s.memberCtx, &pb.RenameSensorRequest{SensorId: s.sensorID, Name: "hh-member-before-end"})
		require.NoError(t, err)
		_, err = s.srv.AddSensorChip(s.memberCtx, &pb.AddSensorChipRequest{
			BoardId: s.boardID, ChipType: configpb.ChipType_CHIP_TYPE_SHT3X, I2CAddress: 0x45,
			Sensors: []*pb.ChipSensorName{{Name: "hh-member-accepted-before-end", SensorType: firmwarepb.SensorType_SENSOR_TYPE_TEMPERATURE}},
		})
		require.NoError(t, err)
		beforeRecs := householdMemberChangeChanges(s, s.boardID)
		require.NotEmpty(t, beforeRecs)

		_, err = s.srv.EndHouseholdShare(s.ownerCtx, &pb.EndHouseholdShareRequest{HouseholdShareId: boardShareID})
		require.NoError(t, err)
		_, err = s.srv.EndHouseholdShare(s.ownerCtx, &pb.EndHouseholdShareRequest{HouseholdShareId: locationShareID})
		require.NoError(t, err)

		// The accepted change still applies in the board's composed state.
		_, err = s.srv.PushDeviceConfig(s.ownerCtx, &pb.PushDeviceConfigRequest{DeviceId: householdShareDevice})
		require.NoError(t, err)
		cfg := householdMemberChangeLatestConfig(s, s.boardID)
		require.NotNil(t, householdMemberChangeConfigSensor(cfg, "hh-member-before-end"), "the accepted rename still applies")
		require.NotNil(t, householdMemberChangeConfigSensor(cfg, "hh-member-accepted-before-end"), "the accepted add still applies")
		afterRecs := householdMemberChangeChanges(s, s.boardID)
		for _, before := range beforeRecs {
			found := false
			for _, after := range afterRecs {
				if after.BoardChangeLogID == before.BoardChangeLogID {
					found = true
					assert.Equal(t, s.memberID, after.ActorUserID)
				}
			}
			assert.True(t, found, "record %d stays in the log", before.BoardChangeLogID)
		}

		// Nothing further is accepted, by web sign-in or by the member's token.
		store, err := apitoken.NewStore(s.ctx, s.pool)
		require.NoError(t, err)
		rawMemberChange, _, err := store.MintTokensPage(s.ctx, householdShareMemberSub, "member-after-end", true)
		require.NoError(t, err)
		refusals := []struct {
			who  string
			call func(context.Context) error
		}{
			{"rename board", func(ctx context.Context) error {
				_, err := s.srv.RenameBoard(ctx, &pb.RenameBoardRequest{BoardId: s.boardID, Name: "hh-member-after-end"})
				return err
			}},
			{"rename sensor", func(ctx context.Context) error {
				_, err := s.srv.RenameSensor(ctx, &pb.RenameSensorRequest{SensorId: s.sensorID, Name: "hh-member-after-end"})
				return err
			}},
			{"push config", func(ctx context.Context) error {
				_, err := s.srv.PushDeviceConfig(ctx, &pb.PushDeviceConfigRequest{DeviceId: householdShareDevice})
				return err
			}},
			{"place sensor", func(ctx context.Context) error {
				_, err := s.srv.PlaceSensor(ctx, &pb.PlaceSensorRequest{SensorId: s.sensorID, RegionId: childID})
				return err
			}},
			{"set board region", func(ctx context.Context) error {
				_, err := s.srv.SetBoardRegion(ctx, &pb.SetBoardRegionRequest{BoardId: s.boardID, RegionId: &childID})
				return err
			}},
		}
		for _, c := range refusals {
			before, effects := credentialScopeSnapshot(t, s.pool), *s.effects
			err := c.call(s.memberCtx)
			require.Error(t, err, c.who)
			assert.Equal(t, codes.PermissionDenied, status.Code(err), "%s: %v", c.who, err)
			householdMemberChangeAssertNothingWritten(t, s, before, effects, c.who)
		}
		before, effects := credentialScopeSnapshot(t, s.pool), *s.effects
		err = householdMemberChangeInvoke(t, store, rawMemberChange, "RenameBoard", func(ctx context.Context) error {
			_, err := s.srv.RenameBoard(ctx, &pb.RenameBoardRequest{BoardId: s.boardID, Name: "hh-member-after-end"})
			return err
		})
		require.Error(t, err)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
		householdMemberChangeAssertNothingWritten(t, s, before, effects, "member token after access ended")
	})

	t.Run("member leaves household", func(t *testing.T) {
		s := newHouseholdMemberChangeScene(t)
		s.shareBoard(s.boardID)
		_, err := s.srv.RenameBoard(s.memberCtx, &pb.RenameBoardRequest{BoardId: s.boardID, Name: "hh-member-left-before-end"})
		require.NoError(t, err)
		_, err = s.srv.LeaveHousehold(s.memberCtx, &pb.LeaveHouseholdRequest{})
		require.NoError(t, err)

		before, effects := credentialScopeSnapshot(t, s.pool), *s.effects
		_, err = s.srv.RenameBoard(s.memberCtx, &pb.RenameBoardRequest{BoardId: s.boardID, Name: "hh-member-after-leave"})
		require.Error(t, err)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
		householdMemberChangeAssertNothingWritten(t, s, before, effects, "rename after leaving household")

		detail, err := s.srv.GetBoardDetail(s.ownerCtx, &pb.GetBoardDetailRequest{BoardId: s.boardID})
		require.NoError(t, err)
		assert.Equal(t, "hh-member-left-before-end", detail.GetBoardName(), "the accepted change still applies after leaving")
		recs := householdMemberChangeChanges(s, s.boardID)
		require.Len(t, recs, 1)
		assert.Equal(t, s.memberID, recs[0].ActorUserID)
		assert.True(t, strings.Contains(recs[0].Summary, "hh-member-left-before-end"))
	})
}

