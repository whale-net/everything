//go:build integration

// Two-owner reads of GetDeviceConfig on a board handed from ownerA to ownerB.
// The accepted config is filtered for the caller: location ids of regions the
// caller does not own are unset, and earlier-retired sensors are omitted.
package main

import (
	"testing"

	"github.com/stretchr/testify/require"

	configpb "github.com/whale-net/everything/firmware/proto/config"
	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/desiredstate"
)

// twoOwnerDevCfgBoard seeds a board owned by ownerA and the BH1750 catalog it needs.
func twoOwnerDevCfgBoard(t *testing.T, f *twoOwnerFixture, device string) int64 {
	t.Helper()
	twoOwnerBoardWriteCatalog(t, f)
	boardID := seedBoard(t, f.pool, device)
	openBoardOwnerHistory(t, f.pool, boardID, f.ownerAID)
	return boardID
}

// twoOwnerDevCfgPush submits the board's composed config as c.
func twoOwnerDevCfgPush(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, device string) {
	t.Helper()
	_, err := f.client.PushDeviceConfig(f.as(c), &pb.PushDeviceConfigRequest{DeviceId: device})
	require.NoError(t, err)
}

// twoOwnerDevCfgAccept has the board accept its newest config version.
func twoOwnerDevCfgAccept(t *testing.T, f *twoOwnerFixture, boardID int64) {
	t.Helper()
	var version int64
	require.NoError(t, f.pool.QueryRow(f.ctx,
		`SELECT COALESCE(MAX(version), 0) FROM device_config WHERE board_id = $1`, boardID).Scan(&version))
	require.NoError(t, desiredstate.MarkAccepted(f.ctx, f.pool, boardID, version))
	twoOwnerHistoryExec(t, f, `UPDATE device_config SET accepted = TRUE WHERE board_id = $1 AND version = $2`,
		boardID, version)
}

// twoOwnerDevCfgRead returns the sensor entries of the accepted config c is shown.
func twoOwnerDevCfgRead(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, device string) []*configpb.SensorConfig {
	t.Helper()
	resp, err := f.client.GetDeviceConfig(f.as(c), &pb.GetDeviceConfigRequest{DeviceId: device})
	require.NoError(t, err)
	require.True(t, resp.GetFound(), "accepted config is found")
	return resp.GetConfig().GetSensors()
}

// twoOwnerDevCfgEntry returns the entry named name, failing when it is absent.
func twoOwnerDevCfgEntry(t *testing.T, sensors []*configpb.SensorConfig, name string) *configpb.SensorConfig {
	t.Helper()
	for _, s := range sensors {
		if s.GetName() == name {
			return s
		}
	}
	require.Failf(t, "entry missing", "no config entry named %q", name)
	return nil
}

// twoOwnerDevCfgNames returns the entry names in sensors.
func twoOwnerDevCfgNames(sensors []*configpb.SensorConfig) []string {
	names := make([]string, 0, len(sensors))
	for _, s := range sensors {
		names = append(names, s.GetName())
	}
	return names
}

// TestTwoOwner_DeviceConfigHidesForeignRegionIDs: after a handover, the location ids of
// ownerA's regions are not shown to ownerB, in the config accepted before the handover
// and in the ones ownerB pushes afterwards, while ownerB's own location id is kept.
func TestTwoOwner_DeviceConfigHidesForeignRegionIDs(t *testing.T) {
	f := newTwoOwnerFixture(t)
	const device = "two-owner-devcfg-region"
	boardID := twoOwnerDevCfgBoard(t, f, device)
	bench := twoOwnerBoardWriteChipSensor(t, f, boardID, "bench", 35)
	_, err := f.client.PlaceSensor(f.as(f.ownerA), &pb.PlaceSensorRequest{SensorId: bench, RegionId: f.regionA})
	require.NoError(t, err)
	twoOwnerDevCfgPush(t, f, f.ownerA, device)
	twoOwnerDevCfgAccept(t, f, boardID)

	own := twoOwnerDevCfgRead(t, f, f.ownerA, device)
	require.EqualValues(t, f.regionA, twoOwnerDevCfgEntry(t, own, "bench").GetRegionId(),
		"ownerA still sees its own location id")

	_, err = f.client.ReassignBoardOwner(f.as(f.admin), &pb.ReassignBoardOwnerRequest{
		BoardId: boardID, NewOwnerLeaflabUserId: f.ownerBID})
	require.NoError(t, err)

	before := twoOwnerDevCfgRead(t, f, f.ownerB, device)
	require.Len(t, before, 1)
	require.Zero(t, twoOwnerDevCfgEntry(t, before, "bench").GetRegionId(),
		"the pre-handover accepted config hides ownerA's location id from ownerB")

	lux := twoOwnerBoardWriteChipSensor(t, f, boardID, "lux", 92)
	_, err = f.client.PlaceSensor(f.as(f.ownerB), &pb.PlaceSensorRequest{SensorId: lux, RegionId: f.regionB})
	require.NoError(t, err)
	twoOwnerDevCfgPush(t, f, f.ownerB, device)
	twoOwnerDevCfgAccept(t, f, boardID)

	after := twoOwnerDevCfgRead(t, f, f.ownerB, device)
	require.ElementsMatch(t, []string{"bench", "lux"}, twoOwnerDevCfgNames(after))
	require.Zero(t, twoOwnerDevCfgEntry(t, after, "bench").GetRegionId(),
		"ownerB's own push still carries ownerA's location id, which ownerB must not see")
	require.EqualValues(t, f.regionB, twoOwnerDevCfgEntry(t, after, "lux").GetRegionId(),
		"ownerB's own location id is kept")
}

// TestTwoOwner_DeviceConfigOmitsEarlierRetiredSensor: a sensor ownerA retired before the
// handover is left out of the accepted config ownerB is shown, even though the retire
// config was never accepted, and stays out of ownerB's own later push.
func TestTwoOwner_DeviceConfigOmitsEarlierRetiredSensor(t *testing.T) {
	f := newTwoOwnerFixture(t)
	const device = "two-owner-devcfg-retired"
	boardID := twoOwnerDevCfgBoard(t, f, device)
	twoOwnerBoardWriteChipSensor(t, f, boardID, "keep", 35)
	gone := twoOwnerBoardWriteChipSensor(t, f, boardID, "gone", 92)
	twoOwnerDevCfgPush(t, f, f.ownerA, device)
	twoOwnerDevCfgAccept(t, f, boardID)

	_, err := f.client.RetireSensor(f.as(f.ownerA), &pb.RetireSensorRequest{SensorId: gone})
	require.NoError(t, err)
	_, err = f.client.ReassignBoardOwner(f.as(f.admin), &pb.ReassignBoardOwnerRequest{
		BoardId: boardID, NewOwnerLeaflabUserId: f.ownerBID})
	require.NoError(t, err)

	shown := twoOwnerDevCfgRead(t, f, f.ownerB, device)
	require.Equal(t, []string{"keep"}, twoOwnerDevCfgNames(shown),
		"the earlier-retired sensor is omitted from the config ownerB is shown")

	twoOwnerDevCfgPush(t, f, f.ownerB, device)
	twoOwnerDevCfgAccept(t, f, boardID)
	after := twoOwnerDevCfgRead(t, f, f.ownerB, device)
	require.Equal(t, []string{"keep"}, twoOwnerDevCfgNames(after),
		"ownerB's own accepted push still omits the retired sensor")
}
