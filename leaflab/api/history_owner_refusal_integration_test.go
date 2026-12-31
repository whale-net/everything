//go:build integration

package main

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/whale-net/everything/leaflab/api/proto"
)

// historyRefusalAdminCtx seeds an admin who owns nothing on the board and
// returns a signed-in context for them.
func historyRefusalAdminCtx(t *testing.T, b *submitBoard, sub string) context.Context {
	t.Helper()
	seedLeafLabUser(t, b.pool, sub)
	b.refusalExec(`INSERT INTO leaflab_user_role (leaflab_user_id, role)
		SELECT leaflab_user_id, 'admin' FROM leaflab_user WHERE oidc_sub = $1`, sub)
	return boardRegionCallerCtx(sub)
}

// An admin who does not own a board reads every history RPC as NotFound,
// the same answer as an unknown id, while the owner reads them normally.
func TestHistoryReads_AdminNonOwnerGetsNotFound(t *testing.T) {
	b := newSubmitBoard(t)
	b.acceptedConfig()
	sensorID := b.sensorNamed("light")
	changeID := b.addSHT3x(0x44, refusalNew("air"))
	admin := historyRefusalAdminCtx(t, b, "history-admin")
	from, to := timestamppb.New(time.Now().Add(-time.Hour)), timestamppb.New(time.Now().Add(time.Hour))

	_, err := b.srv.GetSensorReadingHistory(b.ctx, &pb.GetSensorReadingHistoryRequest{SensorId: sensorID, From: from, To: to})
	require.NoError(t, err, "owner reads reading history")
	_, err = b.srv.GetSensorWiringHistory(b.ctx, &pb.GetSensorWiringHistoryRequest{SensorId: sensorID})
	require.NoError(t, err, "owner reads wiring history")
	_, err = b.srv.ListSensorChanges(b.ctx, &pb.ListSensorChangesRequest{BoardId: b.boardID})
	require.NoError(t, err, "owner lists sensor changes")
	_, err = b.srv.GetSensorChange(b.ctx, &pb.GetSensorChangeRequest{ChangeId: changeID})
	require.NoError(t, err, "owner reads a sensor change")
	_, err = b.srv.GetBoardSensorTimeline(b.ctx, &pb.GetBoardSensorTimelineRequest{BoardId: b.boardID})
	require.NoError(t, err, "owner reads the sensor timeline")
	owned, err := b.srv.GetDeviceConfig(b.ctx, &pb.GetDeviceConfigRequest{DeviceId: ownerPushDevice})
	require.NoError(t, err)
	require.True(t, owned.Found, "owner reads device config")

	_, err = b.srv.GetSensorReadingHistory(admin, &pb.GetSensorReadingHistoryRequest{SensorId: sensorID, From: from, To: to})
	assert.Equal(t, codes.NotFound, status.Code(err), "admin: reading history")
	_, err = b.srv.GetSensorWiringHistory(admin, &pb.GetSensorWiringHistoryRequest{SensorId: sensorID})
	assert.Equal(t, codes.NotFound, status.Code(err), "admin: wiring history")
	_, err = b.srv.ListSensorChanges(admin, &pb.ListSensorChangesRequest{BoardId: b.boardID})
	assert.Equal(t, codes.NotFound, status.Code(err), "admin: list sensor changes")
	_, err = b.srv.GetSensorChange(admin, &pb.GetSensorChangeRequest{ChangeId: changeID})
	assert.Equal(t, codes.NotFound, status.Code(err), "admin: get sensor change")
	_, err = b.srv.GetBoardSensorTimeline(admin, &pb.GetBoardSensorTimelineRequest{BoardId: b.boardID})
	assert.Equal(t, codes.NotFound, status.Code(err), "admin: sensor timeline")

	adminCfg, err := b.srv.GetDeviceConfig(admin, &pb.GetDeviceConfigRequest{DeviceId: ownerPushDevice})
	require.NoError(t, err)
	assert.False(t, adminCfg.Found, "admin: device config reads as unknown")
	assert.Nil(t, adminCfg.Config)
}

// Another owner's device, an unowned device and an unknown device all answer
// the same Found:false, with no config.
func TestGetDeviceConfig_OtherOwnerMatchesUnknownDevice(t *testing.T) {
	b := newSubmitBoard(t)
	b.acceptedConfig()
	seedBoard(t, b.pool, "config-unowned")
	seedLeafLabUser(t, b.pool, "config-stranger")
	stranger := boardRegionCallerCtx("config-stranger")

	other, err := b.srv.GetDeviceConfig(stranger, &pb.GetDeviceConfigRequest{DeviceId: ownerPushDevice})
	require.NoError(t, err)
	unowned, err := b.srv.GetDeviceConfig(stranger, &pb.GetDeviceConfigRequest{DeviceId: "config-unowned"})
	require.NoError(t, err)
	unknown, err := b.srv.GetDeviceConfig(stranger, &pb.GetDeviceConfigRequest{DeviceId: "config-no-such-board"})
	require.NoError(t, err)

	assert.False(t, other.Found, "another owner's device")
	assert.Nil(t, other.Config)
	assert.True(t, proto.Equal(other, unknown), "another owner's device answers exactly like an unknown device")
	assert.True(t, proto.Equal(unowned, unknown), "an unowned device answers exactly like an unknown device")

	mine, err := b.srv.GetDeviceConfig(b.ctx, &pb.GetDeviceConfigRequest{DeviceId: ownerPushDevice})
	require.NoError(t, err)
	assert.True(t, mine.Found, "the owner still reads the config")
}

// A new owner is given the board's current accepted config; the previous
// owner, whose ownership has ended, is answered as an unknown device.
func TestGetDeviceConfig_OwnershipChangeMovesConfigAccess(t *testing.T) {
	b := newSubmitBoard(t)
	b.acceptedConfig()
	previous := b.ctx
	newOwner := boardRegionCallerCtx("config-new-owner")
	closeBoardOwnerHistory(t, b.pool, b.boardID)
	openBoardOwnerHistory(t, b.pool, b.boardID, seedLeafLabUser(t, b.pool, "config-new-owner"))

	cur, err := b.srv.GetDeviceConfig(newOwner, &pb.GetDeviceConfigRequest{DeviceId: ownerPushDevice})
	require.NoError(t, err)
	assert.True(t, cur.Found, "the new owner gets the last accepted config")
	assert.NotNil(t, cur.Config)

	old, err := b.srv.GetDeviceConfig(previous, &pb.GetDeviceConfigRequest{DeviceId: ownerPushDevice})
	require.NoError(t, err)
	unknown, err := b.srv.GetDeviceConfig(previous, &pb.GetDeviceConfigRequest{DeviceId: "config-no-such-board"})
	require.NoError(t, err)
	assert.False(t, old.Found, "the previous owner no longer reads the config")
	assert.True(t, proto.Equal(old, unknown))
}
