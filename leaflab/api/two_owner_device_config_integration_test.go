//go:build integration

// Two-owner reads of GetDeviceConfig on a board handed from ownerA to ownerB.
// The accepted config is filtered for the caller: location ids of regions the
// caller does not own are unset, and earlier-retired sensors are omitted.
package main

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	firmwarepb "github.com/whale-net/everything/firmware/proto"
	configpb "github.com/whale-net/everything/firmware/proto/config"
	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/desiredstate"
	"github.com/whale-net/everything/leaflab/sensoringest"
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

// twoOwnerDevCfgManifest returns the board's sensors as its next report lists them, with
// their current names and wiring, and their sensor_ids in the same order.
func twoOwnerDevCfgManifest(t *testing.T, f *twoOwnerFixture, boardID int64) ([]sensoringest.ReportedSensor, []int64) {
	t.Helper()
	rows, err := f.pool.Query(f.ctx, `
		SELECT s.sensor_id, s.sensor_type_id, COALESCE(snh.name, s.name), s.unit, s.i2c_address, s.mux_path
		FROM sensor s
		LEFT JOIN sensor_name_history snh ON snh.sensor_id = s.sensor_id AND snh.valid_to IS NULL
		WHERE s.board_id = $1
		ORDER BY s.sensor_id`, boardID)
	require.NoError(t, err)
	defer rows.Close()
	var reported []sensoringest.ReportedSensor
	var ids []int64
	for rows.Next() {
		var (
			id, typeID int64
			name, unit string
			address    *int32
			muxJSON    []byte
		)
		require.NoError(t, rows.Scan(&id, &typeID, &name, &unit, &address, &muxJSON))
		r := sensoringest.ReportedSensor{SensorTypeID: typeID, Name: name, Unit: unit, ChipModel: "BH1750"}
		if address != nil {
			r.HW = &sensoringest.HardwareAddress{I2CAddress: uint32(*address)}
			require.NoError(t, json.Unmarshal(muxJSON, &r.HW.MuxPath))
		}
		reported = append(reported, r)
		ids = append(ids, id)
	}
	require.NoError(t, rows.Err())
	return reported, ids
}

// twoOwnerDevCfgSend submits a board report the way the processor's manifest handler does:
// the sensor upsert, then each sensor's name, wiring and chip history. It returns one result
// per reported sensor, in order.
func twoOwnerDevCfgSend(t *testing.T, f *twoOwnerFixture, boardID int64, reported []sensoringest.ReportedSensor) []sensoringest.SensorUpsert {
	t.Helper()
	results, err := sensoringest.UpsertSensors(f.ctx, f.pool, boardID, reported)
	require.NoError(t, err)
	require.Len(t, results, len(reported))
	for i, r := range results {
		require.NoError(t, r.Err)
		require.NoError(t, sensoringest.UpsertSensorLabel(f.ctx, f.pool, r.SensorID, r.Name))
		require.NoError(t, sensoringest.UpsertSensorHWHistory(f.ctx, f.pool, r.SensorID, reported[i].HW))
		require.NoError(t, sensoringest.SetSensorChipID(f.ctx, f.pool, r.SensorID, reported[i].ChipModel))
	}
	return results
}

// twoOwnerDevCfgReport makes the board report sensorID at address behind mux channel
// muxChannel (0 for none), with the rest of its sensors as they are.
func twoOwnerDevCfgReport(t *testing.T, f *twoOwnerFixture, sensorID int64, address uint32, muxChannel uint32) {
	t.Helper()
	var boardID int64
	require.NoError(t, f.pool.QueryRow(f.ctx,
		`SELECT board_id FROM sensor WHERE sensor_id = $1`, sensorID).Scan(&boardID))
	reported, ids := twoOwnerDevCfgManifest(t, f, boardID)
	hw := &sensoringest.HardwareAddress{I2CAddress: address}
	if muxChannel != 0 {
		hw.MuxPath = []sensoringest.MuxHop{{MuxAddress: 112, MuxChannel: muxChannel}}
	}
	for i, id := range ids {
		if id == sensorID {
			reported[i].HW = hw
		}
	}
	results := twoOwnerDevCfgSend(t, f, boardID, reported)
	for i, id := range ids {
		if id == sensorID {
			require.Equal(t, sensorID, results[i].SensorID, "the report lands on the moved sensor")
		}
	}
}

// twoOwnerDevCfgFit has the board report a new sensor name at address, as a sensor the board
// has not reported before, and returns its sensor_id.
func twoOwnerDevCfgFit(t *testing.T, f *twoOwnerFixture, boardID int64, name string, address uint32) int64 {
	t.Helper()
	reported, _ := twoOwnerDevCfgManifest(t, f, boardID)
	fit := sensoringest.ReportedSensor{
		SensorTypeID: reported[0].SensorTypeID, Name: name, Unit: reported[0].Unit, ChipModel: "BH1750",
		HW: &sensoringest.HardwareAddress{I2CAddress: address},
	}
	results := twoOwnerDevCfgSend(t, f, boardID, append(reported, fit))
	return results[len(results)-1].SensorID
}

// TestTwoOwner_DeviceConfigOmitsMovedRetiredSensor: a sensor ownerA retired while its move was
// not yet accepted is omitted from ownerB's config whatever the order of move, retire and report,
// and even when another sensor now sits at its old position.
func TestTwoOwner_DeviceConfigOmitsMovedRetiredSensor(t *testing.T) {
	type order func(t *testing.T, f *twoOwnerFixture, gone int64)
	rewireReported := func(t *testing.T, f *twoOwnerFixture, gone int64) {
		_, err := f.client.RewireChip(f.as(f.ownerA), &pb.RewireChipRequest{SensorId: gone, I2CAddress: 36})
		require.NoError(t, err)
		twoOwnerDevCfgReport(t, f, gone, 36, 0)
		twoOwnerDevCfgRetire(t, f, gone)
	}
	movedNoRewire := func(t *testing.T, f *twoOwnerFixture, gone int64) {
		twoOwnerDevCfgReport(t, f, gone, 92, 1)
		twoOwnerDevCfgRetire(t, f, gone)
	}
	retireFirst := func(t *testing.T, f *twoOwnerFixture, gone int64) {
		twoOwnerDevCfgRetire(t, f, gone)
		twoOwnerDevCfgReport(t, f, gone, 92, 1)
	}
	tests := []struct {
		name  string
		order order
	}{
		{"rewire applied and reported, not acked, then retired", rewireReported},
		{"chip moved behind a mux with no rewire, then retired", movedNoRewire},
		{"retired, then the board reports the new position", retireFirst},
	}
	for i, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newTwoOwnerFixture(t)
			device := fmt.Sprintf("two-owner-devcfg-moved-%d", i)
			boardID := twoOwnerDevCfgBoard(t, f, device)
			twoOwnerBoardWriteChipSensor(t, f, boardID, "keep", 35)
			gone := twoOwnerBoardWriteChipSensor(t, f, boardID, "gone", 92)
			twoOwnerDevCfgPush(t, f, f.ownerA, device)
			twoOwnerDevCfgAccept(t, f, boardID)

			tc.order(t, f, gone)
			_, err := f.client.ReassignBoardOwner(f.as(f.admin), &pb.ReassignBoardOwnerRequest{
				BoardId: boardID, NewOwnerLeaflabUserId: f.ownerBID})
			require.NoError(t, err)

			shown := twoOwnerDevCfgRead(t, f, f.ownerB, device)
			require.Equal(t, []string{"keep"}, twoOwnerDevCfgNames(shown),
				"the moved, earlier-retired sensor is omitted from ownerB's view")
		})
	}

	t.Run("another visible sensor at its old position under another name", func(t *testing.T) {
		f := newTwoOwnerFixture(t)
		const device = "two-owner-devcfg-moved-reused"
		boardID := twoOwnerDevCfgBoard(t, f, device)
		gone := twoOwnerBoardWriteChipSensor(t, f, boardID, "gone", 92)
		twoOwnerDevCfgPush(t, f, f.ownerA, device)
		twoOwnerDevCfgAccept(t, f, boardID)
		movedNoRewire(t, f, gone)

		_, err := f.client.ReassignBoardOwner(f.as(f.admin), &pb.ReassignBoardOwnerRequest{
			BoardId: boardID, NewOwnerLeaflabUserId: f.ownerBID})
		require.NoError(t, err)
		twoOwnerDevCfgFit(t, f, boardID, "fresh", 92)

		shown := twoOwnerDevCfgRead(t, f, f.ownerB, device)
		require.Empty(t, twoOwnerDevCfgNames(shown),
			"the retired sensor's entry is omitted although a new sensor sits at its old position")
	})
}

// twoOwnerDevCfgRetire retires sensorID as ownerA.
func twoOwnerDevCfgRetire(t *testing.T, f *twoOwnerFixture, sensorID int64) {
	t.Helper()
	_, err := f.client.RetireSensor(f.as(f.ownerA), &pb.RetireSensorRequest{SensorId: sensorID})
	require.NoError(t, err)
}

// TestTwoOwner_DeviceConfigOmitsRetiredNameAfterMove: a sensor ownerA renamed from lux to fresh
// is moved onto the position of a lux sensor ownerA retired. ownerB is not shown the retired
// sensor's entry, and the renamed sensor's own entry stays.
func TestTwoOwner_DeviceConfigOmitsRetiredNameAfterMove(t *testing.T) {
	f := newTwoOwnerFixture(t)
	const device = "two-owner-devcfg-lux-moved"
	boardID := twoOwnerDevCfgBoard(t, f, device)
	twoOwnerBoardWriteChipSensor(t, f, boardID, "keep", 35)
	former := twoOwnerBoardWriteChipSensor(t, f, boardID, "lux", 36)
	twoOwnerDevCfgPush(t, f, f.ownerA, device)
	twoOwnerDevCfgAccept(t, f, boardID)

	_, err := f.client.RenameSensor(f.as(f.ownerA), &pb.RenameSensorRequest{SensorId: former, Name: "fresh"})
	require.NoError(t, err)
	twoOwnerDevCfgPush(t, f, f.ownerA, device)
	twoOwnerDevCfgAccept(t, f, boardID)

	gone := twoOwnerDevCfgFit(t, f, boardID, "lux", 92)
	twoOwnerDevCfgPush(t, f, f.ownerA, device)
	twoOwnerDevCfgAccept(t, f, boardID)
	twoOwnerDevCfgRetire(t, f, gone)

	// The board now reports the renamed sensor at the retired one's position, without the retired one.
	reported, ids := twoOwnerDevCfgManifest(t, f, boardID)
	var moved []sensoringest.ReportedSensor
	for i, id := range ids {
		switch id {
		case gone:
			continue
		case former:
			reported[i].HW = &sensoringest.HardwareAddress{I2CAddress: 92}
		}
		moved = append(moved, reported[i])
	}
	twoOwnerDevCfgSend(t, f, boardID, moved)

	_, err = f.client.ReassignBoardOwner(f.as(f.admin), &pb.ReassignBoardOwnerRequest{
		BoardId: boardID, NewOwnerLeaflabUserId: f.ownerBID})
	require.NoError(t, err)

	shown := twoOwnerDevCfgRead(t, f, f.ownerB, device)
	require.ElementsMatch(t, []string{"keep", "fresh"}, twoOwnerDevCfgNames(shown),
		"the retired lux entry is omitted; the renamed sensor's own entry is kept")
}

// TestTwoOwner_DeviceConfigKeepsRenamedSensorAtReusedPosition: ownerB's sensor at a position
// ownerA's retired sensor held, renamed without the rename accepted, keeps its accepted entry.
func TestTwoOwner_DeviceConfigKeepsRenamedSensorAtReusedPosition(t *testing.T) {
	f := newTwoOwnerFixture(t)
	const device = "two-owner-devcfg-renamed"
	boardID := twoOwnerDevCfgBoard(t, f, device)
	twoOwnerBoardWriteChipSensor(t, f, boardID, "keep", 35)
	gone := twoOwnerBoardWriteChipSensor(t, f, boardID, "gone", 92)
	twoOwnerDevCfgPush(t, f, f.ownerA, device)
	twoOwnerDevCfgAccept(t, f, boardID)
	twoOwnerDevCfgRetire(t, f, gone)

	_, err := f.client.ReassignBoardOwner(f.as(f.admin), &pb.ReassignBoardOwnerRequest{
		BoardId: boardID, NewOwnerLeaflabUserId: f.ownerBID})
	require.NoError(t, err)

	fresh := twoOwnerDevCfgFit(t, f, boardID, "fresh", 92)
	// The board accepts ownerB's entry for fresh at the reused position.
	const acceptedJSON = `{"deviceId": %q, "sensors": [
		{"name": "keep", "chipType": "CHIP_TYPE_BH1750", "i2cAddress": 35, "sensorType": "SENSOR_TYPE_ILLUMINANCE"},
		{"name": "fresh", "chipType": "CHIP_TYPE_BH1750", "i2cAddress": 92, "sensorType": "SENSOR_TYPE_ILLUMINANCE"}]}`
	twoOwnerHistoryExec(t, f, `INSERT INTO device_config (board_id, version, config_json, accepted)
		VALUES ($1, (SELECT COALESCE(MAX(version), 0) + 1 FROM device_config WHERE board_id = $1), $2::jsonb, TRUE)`,
		boardID, fmt.Sprintf(acceptedJSON, device))

	_, err = f.client.RenameSensor(f.as(f.ownerB), &pb.RenameSensorRequest{SensorId: fresh, Name: "fresh-renamed"})
	require.NoError(t, err)

	shown := twoOwnerDevCfgRead(t, f, f.ownerB, device)
	require.ElementsMatch(t, []string{"keep", "fresh"}, twoOwnerDevCfgNames(shown),
		"ownerB's renamed, not yet accepted sensor at a reused position is returned under its accepted name")
}

// TestTwoOwner_DeviceConfigShowsUnreportedAddBesideRetiredSensor: an accepted AddSensorChip ownerB
// made at a free position, which the board has not reported, is returned while ownerA's retired
// sensor is hidden.
func TestTwoOwner_DeviceConfigShowsUnreportedAddBesideRetiredSensor(t *testing.T) {
	f := newTwoOwnerFixture(t)
	const device = "two-owner-devcfg-unreported-add"
	boardID := twoOwnerDevCfgBoard(t, f, device)
	twoOwnerBoardWriteChipSensor(t, f, boardID, "keep", 35)
	gone := twoOwnerBoardWriteChipSensor(t, f, boardID, "gone", 92)
	twoOwnerDevCfgPush(t, f, f.ownerA, device)
	twoOwnerDevCfgAccept(t, f, boardID)
	twoOwnerDevCfgRetire(t, f, gone)

	_, err := f.client.ReassignBoardOwner(f.as(f.admin), &pb.ReassignBoardOwnerRequest{
		BoardId: boardID, NewOwnerLeaflabUserId: f.ownerBID})
	require.NoError(t, err)

	_, err = f.client.AddSensorChip(f.as(f.ownerB), &pb.AddSensorChipRequest{
		BoardId:    boardID,
		ChipType:   configpb.ChipType_CHIP_TYPE_BH1750,
		I2CAddress: 36,
		Sensors: []*pb.ChipSensorName{{
			Name:       "fresh",
			SensorType: firmwarepb.SensorType_SENSOR_TYPE_ILLUMINANCE,
		}},
	})
	require.NoError(t, err)
	twoOwnerDevCfgPush(t, f, f.ownerB, device)
	twoOwnerDevCfgAccept(t, f, boardID)

	shown := twoOwnerDevCfgRead(t, f, f.ownerB, device)
	require.ElementsMatch(t, []string{"keep", "fresh"}, twoOwnerDevCfgNames(shown),
		"ownerB's accepted add, not yet reported by the board, is returned; the retired sensor stays hidden")
}

// TestTwoOwner_DeviceConfigOmitsRetiredSensorRenamePendingThenMoved: ownerA's rename of a sensor
// is not yet reported when the sensor is moved and retired. Whether the board reports the new or
// the old name, ownerB is not shown the retired sensor's accepted entry.
func TestTwoOwner_DeviceConfigOmitsRetiredSensorRenamePendingThenMoved(t *testing.T) {
	for _, reportOldName := range []bool{false, true} {
		t.Run(fmt.Sprintf("board reports old name %v", reportOldName), func(t *testing.T) {
			f := newTwoOwnerFixture(t)
			device := fmt.Sprintf("two-owner-devcfg-pending-rename-%v", reportOldName)
			boardID := twoOwnerDevCfgBoard(t, f, device)
			twoOwnerBoardWriteChipSensor(t, f, boardID, "keep", 35)
			gone := twoOwnerBoardWriteChipSensor(t, f, boardID, "old", 92)
			twoOwnerDevCfgPush(t, f, f.ownerA, device)
			twoOwnerDevCfgAccept(t, f, boardID)

			_, err := f.client.RenameSensor(f.as(f.ownerA), &pb.RenameSensorRequest{SensorId: gone, Name: "new"})
			require.NoError(t, err)

			reported, ids := twoOwnerDevCfgManifest(t, f, boardID)
			for i, id := range ids {
				if id != gone {
					continue
				}
				reported[i].HW = &sensoringest.HardwareAddress{
					I2CAddress: 92,
					MuxPath:    []sensoringest.MuxHop{{MuxAddress: 112, MuxChannel: 1}},
				}
				if reportOldName {
					reported[i].Name = "old"
				}
			}
			twoOwnerDevCfgSend(t, f, boardID, reported)
			twoOwnerDevCfgRetire(t, f, gone)

			_, err = f.client.ReassignBoardOwner(f.as(f.admin), &pb.ReassignBoardOwnerRequest{
				BoardId: boardID, NewOwnerLeaflabUserId: f.ownerBID})
			require.NoError(t, err)

			shown := twoOwnerDevCfgRead(t, f, f.ownerB, device)
			require.Equal(t, []string{"keep"}, twoOwnerDevCfgNames(shown),
				"the retired sensor's accepted entry under its old name is omitted")
		})
	}
}

// TestTwoOwner_DeviceConfigOmitsRetiredSensorWithUnreportedPushedRename: ownerA pushed a rename of
// a sensor the board acked but never reported back, then retired it. ownerB is not shown the
// retired sensor's entry under the pushed name, and the renamed visible sensor keeps its entry.
func TestTwoOwner_DeviceConfigOmitsRetiredSensorWithUnreportedPushedRename(t *testing.T) {
	f := newTwoOwnerFixture(t)
	const device = "two-owner-devcfg-pushed-rename"
	boardID := twoOwnerDevCfgBoard(t, f, device)
	twoOwnerBoardWriteChipSensor(t, f, boardID, "keep", 35)
	lux := twoOwnerBoardWriteChipSensor(t, f, boardID, "lux", 36)
	gone := twoOwnerBoardWriteChipSensor(t, f, boardID, "gone", 92)
	twoOwnerDevCfgPush(t, f, f.ownerA, device)
	twoOwnerDevCfgAccept(t, f, boardID)

	_, err := f.client.RenameSensor(f.as(f.ownerA), &pb.RenameSensorRequest{SensorId: lux, Name: "x"})
	require.NoError(t, err)
	twoOwnerDevCfgPush(t, f, f.ownerA, device)
	twoOwnerDevCfgAccept(t, f, boardID)
	reported, ids := twoOwnerDevCfgManifest(t, f, boardID)
	for i, id := range ids {
		if id == lux {
			reported[i].Name = "x"
		}
	}
	twoOwnerDevCfgSend(t, f, boardID, reported)

	// The rename rides on the push only: the board acks it, but its report never reaches the processor.
	_, err = f.client.PushDeviceConfig(f.as(f.ownerA), &pb.PushDeviceConfigRequest{
		DeviceId: device,
		IdentifiedSensors: []*pb.IdentifiedSensor{{
			SensorId: gone, Config: &configpb.SensorConfig{Name: "lux"},
		}},
	})
	require.NoError(t, err)
	twoOwnerDevCfgAccept(t, f, boardID)
	twoOwnerDevCfgRetire(t, f, gone)

	_, err = f.client.ReassignBoardOwner(f.as(f.admin), &pb.ReassignBoardOwnerRequest{
		BoardId: boardID, NewOwnerLeaflabUserId: f.ownerBID})
	require.NoError(t, err)

	shown := twoOwnerDevCfgRead(t, f, f.ownerB, device)
	require.ElementsMatch(t, []string{"keep", "x"}, twoOwnerDevCfgNames(shown),
		"the retired sensor's entry under its pushed name is omitted")
}

// TestTwoOwner_DeviceConfigKeepsNewSensorNamedLikeRetiredOne: ownerB's newly reported sensor takes
// the name of ownerA's retired sensor at a position that sensor never held. Its accepted entry is
// returned, and the retired sensor's entry stays hidden.
func TestTwoOwner_DeviceConfigKeepsNewSensorNamedLikeRetiredOne(t *testing.T) {
	f := newTwoOwnerFixture(t)
	const device = "two-owner-devcfg-new-at-old-position"
	boardID := twoOwnerDevCfgBoard(t, f, device)
	twoOwnerBoardWriteChipSensor(t, f, boardID, "keep", 35)
	gone := twoOwnerBoardWriteChipSensor(t, f, boardID, "light", 92)
	twoOwnerDevCfgPush(t, f, f.ownerA, device)
	twoOwnerDevCfgAccept(t, f, boardID)

	_, err := f.client.RenameSensor(f.as(f.ownerA), &pb.RenameSensorRequest{SensorId: gone, Name: "shelf"})
	require.NoError(t, err)
	twoOwnerDevCfgPush(t, f, f.ownerA, device)
	twoOwnerDevCfgAccept(t, f, boardID)
	reported, ids := twoOwnerDevCfgManifest(t, f, boardID)
	for i, id := range ids {
		if id == gone {
			reported[i].Name = "shelf"
		}
	}
	twoOwnerDevCfgSend(t, f, boardID, reported)
	twoOwnerDevCfgRetire(t, f, gone)
	twoOwnerDevCfgPush(t, f, f.ownerA, device)
	twoOwnerDevCfgAccept(t, f, boardID)

	_, err = f.client.ReassignBoardOwner(f.as(f.admin), &pb.ReassignBoardOwnerRequest{
		BoardId: boardID, NewOwnerLeaflabUserId: f.ownerBID})
	require.NoError(t, err)

	// The board no longer has the retired sensor, so its report leaves it out.
	reported, ids = twoOwnerDevCfgManifest(t, f, boardID)
	var present []sensoringest.ReportedSensor
	for i, id := range ids {
		if id != gone {
			present = append(present, reported[i])
		}
	}
	fit := sensoringest.ReportedSensor{
		SensorTypeID: reported[0].SensorTypeID, Name: "light", Unit: reported[0].Unit, ChipModel: "BH1750",
		HW: &sensoringest.HardwareAddress{I2CAddress: 36},
	}
	results := twoOwnerDevCfgSend(t, f, boardID, append(present, fit))
	fresh := results[len(results)-1].SensorID
	twoOwnerDevCfgPush(t, f, f.ownerB, device)
	twoOwnerDevCfgAccept(t, f, boardID)
	_, err = f.client.RenameSensor(f.as(f.ownerB), &pb.RenameSensorRequest{SensorId: fresh, Name: "kitchen"})
	require.NoError(t, err)

	shown := twoOwnerDevCfgRead(t, f, f.ownerB, device)
	require.ElementsMatch(t, []string{"keep", "light"}, twoOwnerDevCfgNames(shown),
		"ownerB's sensor under the retired sensor's name is returned; the retired entry is not")
}
