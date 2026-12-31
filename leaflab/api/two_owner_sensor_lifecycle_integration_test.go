//go:build integration

// Two-owner lifecycle of sensors on a board handed from ownerA to ownerB. Each
// step is taken as ownerB; after each, what ownerB and ownerA can read is
// checked against FR eb00364e: nothing dated before ownerB's ownership, and
// ownerA gets not-found for the board and its sensors.
package main

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	firmwarepb "github.com/whale-net/everything/firmware/proto"
	configpb "github.com/whale-net/everything/firmware/proto/config"
	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/desiredstate"
)

// twoOwnerLife is one board handed from ownerA to ownerB and the sensors the lifecycle works on.
type twoOwnerLife struct {
	f         *twoOwnerFixture
	boardID   int64
	start     time.Time // when ownerB's ownership began
	keep      int64     // kept through the handover
	gone      int64     // retired by ownerA before the handover
	lux       int64     // added by ownerB
	addChange int64     // ownerB's add of lux
}

// twoOwnerLifeSetup owns a board by ownerA with keep and gone, both read an hour ago,
// retires gone as ownerA, and hands the board to ownerB through the admin.
func twoOwnerLifeSetup(t *testing.T, f *twoOwnerFixture) *twoOwnerLife {
	t.Helper()
	twoOwnerBoardWriteCatalog(t, f)
	l := &twoOwnerLife{f: f}
	l.boardID = seedBoard(t, f.pool, "two-owner-life-board")
	openBoardOwnerHistory(t, f.pool, l.boardID, f.ownerAID)
	typeID := seedSensorType(t, f.pool, "illuminance")
	l.keep = seedSensor(t, f.pool, l.boardID, typeID, "keep")
	seedReading(t, f.pool, l.keep, time.Now().Add(-time.Hour), true)
	l.gone = seedSensor(t, f.pool, l.boardID, typeID, "gone")
	seedReading(t, f.pool, l.gone, time.Now().Add(-time.Hour), true)

	_, err := f.client.RetireSensor(f.as(f.ownerA), &pb.RetireSensorRequest{SensorId: l.gone})
	require.NoError(t, err)
	_, err = f.client.ReassignBoardOwner(f.as(f.admin), &pb.ReassignBoardOwnerRequest{
		BoardId: l.boardID, NewOwnerLeaflabUserId: f.ownerBID})
	require.NoError(t, err)
	l.start = twoOwnerHistoryOpenedAt(t, f, l.boardID)
	return l
}

// accept simulates the board accepting its newest config, which answers the changes it carried.
func (l *twoOwnerLife) accept(t *testing.T) {
	t.Helper()
	var version int64
	require.NoError(t, l.f.pool.QueryRow(l.f.ctx,
		`SELECT COALESCE(MAX(version), 0) FROM device_config WHERE board_id = $1`, l.boardID).Scan(&version))
	require.NoError(t, desiredstate.MarkAccepted(l.f.ctx, l.f.pool, l.boardID, version))
	twoOwnerHistoryExec(t, l.f, `UPDATE device_config SET accepted = TRUE WHERE board_id = $1 AND version = $2`,
		l.boardID, version)
}

// report simulates the board reporting a BH1750 sensor it has just been given, with one reading now.
func (l *twoOwnerLife) report(t *testing.T, name string, address int, sensorID int64) int64 {
	t.Helper()
	if sensorID == 0 {
		sensorID = seedSensor(t, l.f.pool, l.boardID, seedSensorType(t, l.f.pool, "illuminance"), name)
	}
	twoOwnerHistoryExec(t, l.f, `UPDATE sensor SET i2c_address = $2,
		sensor_chip_id = (SELECT sensor_chip_id FROM sensor_chip WHERE name = 'BH1750') WHERE sensor_id = $1`,
		sensorID, address)
	seedReading(t, l.f.pool, sensorID, time.Now(), true)
	return sensorID
}

// names returns the sensor names ListSensors and GetBoardDetail show c for the board.
func (l *twoOwnerLife) names(t *testing.T, c twoOwnerCaller) (listed, detail []string) {
	t.Helper()
	list, err := l.f.client.ListSensors(l.f.as(c), &pb.ListSensorsRequest{BoardId: &l.boardID})
	require.NoError(t, err)
	for _, s := range list.GetSensors() {
		listed = append(listed, s.GetSensorName())
	}
	board, err := l.f.client.GetBoardDetail(l.f.as(c), &pb.GetBoardDetailRequest{BoardId: l.boardID})
	require.NoError(t, err)
	for _, s := range board.GetSensors() {
		detail = append(detail, s.GetSensorName())
	}
	return listed, detail
}

// requireNames asserts ownerB sees exactly want, in both the sensor list and the board detail.
func (l *twoOwnerLife) requireNames(t *testing.T, step string, want ...string) {
	t.Helper()
	listed, detail := l.names(t, l.f.ownerB)
	require.ElementsMatchf(t, want, listed, "%s: ListSensors", step)
	require.ElementsMatchf(t, want, detail, "%s: GetBoardDetail", step)
}

// readingReq asks for every reading of a sensor over the last ten days.
func readingReq(id int64) *pb.GetSensorReadingHistoryRequest {
	return &pb.GetSensorReadingHistoryRequest{SensorId: id,
		From: timestamppb.New(time.Now().Add(-10 * 24 * time.Hour)), To: timestamppb.New(time.Now().Add(time.Hour))}
}

// requireRetired asserts ownerB's sensor list shows id as retired, not gone.
func (l *twoOwnerLife) requireRetired(t *testing.T, step string, id int64) {
	t.Helper()
	list, err := l.f.client.ListSensors(l.f.as(l.f.ownerB), &pb.ListSensorsRequest{BoardId: &l.boardID})
	require.NoError(t, err)
	for _, s := range list.GetSensors() {
		if s.GetSensorId() == id {
			require.Equalf(t, pb.SensorState_SENSOR_STATE_RETIRED, s.GetState(), "%s: sensor %d state", step, id)
			return
		}
	}
	require.Failf(t, "sensor missing", "%s: retired sensor %d is not listed", step, id)
}

// requireOwnedWindow asserts ownerB's readings, wiring periods and timeline for the board all start at or after its ownership.
func (l *twoOwnerLife) requireOwnedWindow(t *testing.T, step string, id int64) (readings int) {
	t.Helper()
	resp, err := l.f.client.GetSensorReadingHistory(l.f.as(l.f.ownerB), readingReq(id))
	require.NoErrorf(t, err, "%s: readings of %d", step, id)
	for _, p := range resp.GetPoints() {
		require.Falsef(t, p.GetRecordedAt().AsTime().Before(l.start),
			"%s: reading of sensor %d before ownership", step, id)
	}
	wiring, err := l.f.client.GetSensorWiringHistory(l.f.as(l.f.ownerB), &pb.GetSensorWiringHistoryRequest{SensorId: id})
	require.NoErrorf(t, err, "%s: wiring of %d", step, id)
	for _, p := range wiring.GetPeriods() {
		require.Falsef(t, p.GetValidFrom().AsTime().Before(l.start),
			"%s: wiring of sensor %d before ownership", step, id)
	}

	timeline, err := l.f.client.GetBoardSensorTimeline(l.f.as(l.f.ownerB), &pb.GetBoardSensorTimelineRequest{BoardId: l.boardID})
	require.NoErrorf(t, err, "%s: timeline", step)
	for _, row := range timeline.GetSensors() {
		if row.GetLastHeard() != nil {
			require.Falsef(t, row.GetLastHeard().AsTime().Before(l.start),
				"%s: %s last heard before ownership", step, row.GetSensorName())
		}
		for _, p := range row.GetPeriods() {
			require.Falsef(t, p.GetStart().AsTime().Before(l.start),
				"%s: %s timeline period before ownership", step, row.GetSensorName())
		}
	}
	return len(resp.GetPoints())
}

// unknownNotFound is the not-found message for an id that does not exist, as c sees it.
func (l *twoOwnerLife) unknownNotFound(t *testing.T, c twoOwnerCaller) string {
	t.Helper()
	_, err := l.f.client.GetSensorReadingHistory(l.f.as(c), readingReq(twoOwnerHistoryMissingID))
	return twoOwnerHistoryShape(err, twoOwnerHistoryMissingID)
}

// unknownBoard is the not-found message for a board id that does not exist, as c sees it.
func (l *twoOwnerLife) unknownBoard(t *testing.T, c twoOwnerCaller) string {
	t.Helper()
	_, err := l.f.client.GetBoardDetail(l.f.as(c), &pb.GetBoardDetailRequest{BoardId: twoOwnerHistoryMissingID})
	return twoOwnerHistoryShape(err, twoOwnerHistoryMissingID)
}

// unknownChange is the not-found message for a change id that does not exist, as c sees it.
func (l *twoOwnerLife) unknownChange(t *testing.T, c twoOwnerCaller) string {
	t.Helper()
	_, err := l.f.client.GetSensorChange(l.f.as(c), &pb.GetSensorChangeRequest{ChangeId: twoOwnerHistoryMissingID})
	return twoOwnerHistoryShape(err, twoOwnerHistoryMissingID)
}

// requireHiddenFromB asserts a sensor ownerB may not see yet answers exactly like an unknown id.
func (l *twoOwnerLife) requireHiddenFromB(t *testing.T, step string, id int64) {
	t.Helper()
	unknown := l.unknownNotFound(t, l.f.ownerB)
	_, err := l.f.client.GetSensorReadingHistory(l.f.as(l.f.ownerB), readingReq(id))
	twoOwnerHistoryRequireNotFound(t, step+": readings", err, id, unknown)
	_, err = l.f.client.GetSensorWiringHistory(l.f.as(l.f.ownerB), &pb.GetSensorWiringHistoryRequest{SensorId: id})
	twoOwnerHistoryRequireNotFound(t, step+": wiring", err, id, unknown)
}

// requireAwayFromA asserts ownerA, who no longer owns the board, gets not-found everywhere it could read it.
func (l *twoOwnerLife) requireAwayFromA(t *testing.T, step string, sensors ...int64) {
	t.Helper()
	unknown := l.unknownNotFound(t, l.f.ownerA)
	_, err := l.f.client.GetBoardDetail(l.f.as(l.f.ownerA), &pb.GetBoardDetailRequest{BoardId: l.boardID})
	twoOwnerHistoryRequireNotFound(t, step+": board detail", err, l.boardID, l.unknownBoard(t, l.f.ownerA))
	_, err = l.f.client.ListSensorChanges(l.f.as(l.f.ownerA), &pb.ListSensorChangesRequest{BoardId: l.boardID})
	twoOwnerHistoryRequireNotFound(t, step+": changes", err, l.boardID, l.unknownBoard(t, l.f.ownerA))
	_, err = l.f.client.GetBoardSensorTimeline(l.f.as(l.f.ownerA), &pb.GetBoardSensorTimelineRequest{BoardId: l.boardID})
	twoOwnerHistoryRequireNotFound(t, step+": timeline", err, l.boardID, l.unknownBoard(t, l.f.ownerA))
	if l.addChange != 0 {
		_, err = l.f.client.GetSensorChange(l.f.as(l.f.ownerA), &pb.GetSensorChangeRequest{ChangeId: l.addChange})
		twoOwnerHistoryRequireNotFound(t, step+": change", err, l.addChange, l.unknownChange(t, l.f.ownerA))
	}
	_, err = l.f.client.ListSensors(l.f.as(l.f.ownerA), &pb.ListSensorsRequest{BoardId: &l.boardID})
	twoOwnerHistoryRequireNotFound(t, step+": sensor list", err, l.boardID, l.unknownBoard(t, l.f.ownerA))
	for _, id := range sensors {
		_, err := l.f.client.GetSensorReadingHistory(l.f.as(l.f.ownerA), readingReq(id))
		twoOwnerHistoryRequireNotFound(t, step+": readings", err, id, unknown)
	}
}

// changeIDs returns the change ids ownerB lists for the board.
func (l *twoOwnerLife) changeIDs(t *testing.T) []int64 {
	t.Helper()
	resp, err := l.f.client.ListSensorChanges(l.f.as(l.f.ownerB), &pb.ListSensorChangesRequest{BoardId: l.boardID})
	require.NoError(t, err)
	var ids []int64
	for _, c := range resp.GetChanges() {
		ids = append(ids, c.GetChangeId())
	}
	return ids
}

// TestTwoOwner_SensorLifecycleOnHandedBoard: adding, rewiring, renaming, retiring and re-adding
// sensors on a handed-over board shows ownerB nothing from before its ownership.
func TestTwoOwner_SensorLifecycleOnHandedBoard(t *testing.T) {
	f := newTwoOwnerFixture(t)
	l := twoOwnerLifeSetup(t, f)

	l.requireNames(t, "handed over", "keep")
	require.Zero(t, l.requireOwnedWindow(t, "handed over: keep", l.keep), "keep's readings predate ownerB")
	l.requireHiddenFromB(t, "handed over: retired gone", l.gone)
	l.requireAwayFromA(t, "handed over", l.keep, l.gone)

	// Add: ownerB adds lux on a second BH1750 address.
	added, err := f.client.AddSensorChip(f.as(f.ownerB), &pb.AddSensorChipRequest{BoardId: l.boardID,
		ChipType: configpb.ChipType_CHIP_TYPE_BH1750, I2CAddress: 92,
		Sensors: []*pb.ChipSensorName{{Name: "lux", SensorType: firmwarepb.SensorType_SENSOR_TYPE_ILLUMINANCE}}})
	require.NoError(t, err)
	l.addChange = added.GetChangeId()
	l.accept(t)
	l.lux = l.report(t, "lux", 92, 0)
	l.requireNames(t, "after add", "keep", "lux")
	require.ElementsMatch(t, []int64{l.addChange}, l.changeIDs(t), "ownerB's changes start with its add")
	l.requireOwnedWindow(t, "after add: lux", l.lux)
	l.requireHiddenFromB(t, "after add: retired gone", l.gone)
	l.requireAwayFromA(t, "after add", l.keep, l.lux)

	// Rewire: lux moves to the default address.
	rewired, err := f.client.RewireChip(f.as(f.ownerB), &pb.RewireChipRequest{SensorId: l.lux, I2CAddress: 35})
	require.NoError(t, err)
	l.accept(t)
	twoOwnerHistoryExec(t, f, `UPDATE sensor SET i2c_address = 35 WHERE sensor_id = $1`, l.lux)
	require.ElementsMatch(t, []int64{l.addChange, rewired.GetChangeId()}, l.changeIDs(t))
	l.requireNames(t, "after rewire", "keep", "lux")
	l.requireOwnedWindow(t, "after rewire: lux", l.lux)
	l.requireAwayFromA(t, "after rewire", l.keep, l.lux)

	// Rename: keep is shown under its new name, and the old name is not kept.
	_, err = f.client.RenameSensor(f.as(f.ownerB), &pb.RenameSensorRequest{SensorId: l.keep, Name: "keep-b"})
	require.NoError(t, err)
	l.accept(t)
	l.requireNames(t, "after rename", "keep-b", "lux")
	l.requireOwnedWindow(t, "after rename: keep", l.keep)

	// Retire: lux leaves the list, and ownerB still reads its history from its ownership.
	_, err = f.client.RetireSensor(f.as(f.ownerB), &pb.RetireSensorRequest{SensorId: l.lux})
	require.NoError(t, err)
	l.accept(t)
	l.requireNames(t, "after retire", "keep-b", "lux")
	l.requireRetired(t, "after retire", l.lux)
	l.requireAwayFromA(t, "after retire", l.keep, l.lux)

	// Re-add: gone was retired before ownerB's ownership. Once ownerB adds it and the board reports it,
	// it is shown with only the readings and wiring from ownerB's time.
	readd, err := f.client.AddSensorChip(f.as(f.ownerB), &pb.AddSensorChipRequest{BoardId: l.boardID,
		ChipType: configpb.ChipType_CHIP_TYPE_BH1750, I2CAddress: 35,
		Sensors: []*pb.ChipSensorName{{Name: "gone", SensorType: firmwarepb.SensorType_SENSOR_TYPE_ILLUMINANCE}}})
	require.NoError(t, err)
	l.accept(t)
	require.Equal(t, l.gone, l.report(t, "gone", 35, l.gone))
	require.Contains(t, l.changeIDs(t), readd.GetChangeId())
	l.requireNames(t, "after re-add", "keep-b", "lux", "gone")
	require.Equal(t, 1, l.requireOwnedWindow(t, "after re-add: gone", l.gone),
		"gone shows only the reading reported after ownership began")
	l.requireAwayFromA(t, "after re-add", l.keep, l.gone)
}
