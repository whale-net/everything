//go:build integration

package main

// Two-owner cases for the "history" access group: readings, wiring, changes,
// firmware and enrolment state that the caller's ownership and history window
// limit. Expectations follow the access inventory (NFR fc47ddb6).

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/whale-net/everything/leaflab/api/proto"
)

func init() {
	twoOwnerCases["GetSensorReadingHistory"] = twoOwnerHistoryReadingHistory
	twoOwnerCases["GetDeviceConfig"] = twoOwnerHistoryDeviceConfig
	twoOwnerCases["QueryReadings"] = twoOwnerHistoryQueryReadings
	twoOwnerCases["ExportReadings"] = twoOwnerHistoryExportReadings
	twoOwnerCases["GetSensorWiringHistory"] = twoOwnerHistoryWiringHistory
	twoOwnerCases["ListBoardChanges"] = twoOwnerHistoryListBoardChanges
	twoOwnerCases["ListSensorChanges"] = twoOwnerHistoryListSensorChanges
	twoOwnerCases["GetSensorChange"] = twoOwnerHistoryGetSensorChange
	twoOwnerCases["GetBoardSensorTimeline"] = twoOwnerHistoryBoardSensorTimeline
	twoOwnerCases["GetBoardFirmwareStatus"] = twoOwnerHistoryFirmwareStatus
	twoOwnerCases["GetBoardFirmwareHistory"] = twoOwnerHistoryFirmwareHistory
	twoOwnerCases["GetEnrolmentCodeStatus"] = twoOwnerHistoryEnrolmentCodeStatus
	twoOwnerCases["CheckBrowserFlashBoard"] = twoOwnerHistoryCheckBrowserFlashBoard
	twoOwnerCases["GetBrowserFlashCheckIn"] = twoOwnerHistoryBrowserFlashCheckIn
}

// twoOwnerHistoryMissingID is an id no fixture row has.
const twoOwnerHistoryMissingID = int64(987654321)

// twoOwnerHistoryExec runs a fixture setup statement.
func twoOwnerHistoryExec(t *testing.T, f *twoOwnerFixture, sql string, args ...any) {
	t.Helper()
	_, err := f.pool.Exec(f.ctx, sql, args...)
	require.NoError(t, err)
}

// twoOwnerHistoryOpenedAt returns when the board's open ownership began.
func twoOwnerHistoryOpenedAt(t *testing.T, f *twoOwnerFixture, boardID int64) time.Time {
	t.Helper()
	var from time.Time
	require.NoError(t, f.pool.QueryRow(f.ctx,
		`SELECT valid_from FROM board_owner_history WHERE board_id = $1 AND valid_to IS NULL`, boardID).Scan(&from))
	return from
}

// twoOwnerHistoryShape returns a NotFound message with the id blanked, so a hidden id can be compared with an unknown one.
func twoOwnerHistoryShape(err error, id int64) string {
	return strings.ReplaceAll(status.Convert(err).Message(), fmt.Sprint(id), "N")
}

// twoOwnerHistoryRequireNotFound asserts err is NotFound and reads the same as the unknown id's answer.
func twoOwnerHistoryRequireNotFound(t *testing.T, who string, err error, id int64, unknown string) {
	t.Helper()
	require.Equalf(t, codes.NotFound, status.Code(err), "%s on hidden id %d: %v", who, id, err)
	require.Equalf(t, unknown, twoOwnerHistoryShape(err, id), "%s: hidden id answers differently from an unknown id", who)
}

// twoOwnerHistorySeedChange records one submitted add of sensorID on boardID at submittedAt.
func twoOwnerHistorySeedChange(t *testing.T, f *twoOwnerFixture, boardID, sensorID, submittedBy int64, submittedAt time.Time, name string) int64 {
	t.Helper()
	var id int64
	require.NoError(t, f.pool.QueryRow(f.ctx, `INSERT INTO sensor_change
		(board_id, kind, chip_type, i2c_address, sensors, submitted_at, submitted_by_user_id)
		VALUES ($1, 'add', 'SHT3x', 68, $2::jsonb, $3, $4) RETURNING sensor_change_id`,
		boardID, fmt.Sprintf(`[{"sensor_id": %d, "sensor_type": "temperature", "name": %q}]`, sensorID, name),
		submittedAt, submittedBy).Scan(&id))
	return id
}

// twoOwnerHistoryExportRows streams an export and returns the rows it reported.
func twoOwnerHistoryExportRows(f *twoOwnerFixture, client pb.LeafLabAPIClient, c twoOwnerCaller, req *pb.ExportReadingsRequest) (int64, error) {
	stream, err := client.ExportReadings(f.as(c), req)
	if err != nil {
		return 0, err
	}
	var rows int64
	for {
		chunk, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return rows, nil
		}
		if err != nil {
			return rows, err
		}
		rows += chunk.GetRowCount()
	}
}

// twoOwnerHistoryReadingHistory: owner-only raw readings, clamped to the window; credentials refused.
func twoOwnerHistoryReadingHistory(t *testing.T, f *twoOwnerFixture) {
	now := time.Now()
	seedReading(t, f.pool, f.sensorA, now, true)
	seedReading(t, f.pool, f.sensorHanded, now, true)
	typeID := seedSensorType(t, f.pool, "temperature")
	retired := seedSensor(t, f.pool, f.boardHanded, typeID, "retired-probe")
	twoOwnerHistoryExec(t, f, `INSERT INTO sensor_retirement_history (sensor_id, valid_from, valid_to)
		VALUES ($1, NOW() - INTERVAL '10 days', NULL)`, retired)

	reading := func(sensorID int64, back time.Duration) *pb.GetSensorReadingHistoryRequest {
		return &pb.GetSensorReadingHistoryRequest{SensorId: sensorID,
			From: timestamppb.New(now.Add(-back)), To: timestamppb.New(now.Add(time.Hour))}
	}
	count := func(c twoOwnerCaller, sensorID int64, back time.Duration) (int, error) {
		resp, err := f.client.GetSensorReadingHistory(f.as(c), reading(sensorID, back))
		if err != nil {
			return 0, err
		}
		return len(resp.GetPoints()), nil
	}

	// The fixture's sensorA reading predates ownerA's ownership, so only the new reading is visible.
	for _, c := range []twoOwnerCurrentNamed{{"ownerA", f.ownerA}, {"grantA", f.grantA}} {
		n, err := count(c.caller, f.sensorA, 72*time.Hour)
		require.NoErrorf(t, err, "%s", c.name)
		require.Equalf(t, 1, n, "%s: only readings inside ownership", c.name)
	}
	n, err := count(f.ownerB, f.sensorHanded, 72*time.Hour)
	require.NoError(t, err)
	require.Equal(t, 1, n, "ownerB must not see the reading from before its ownership")

	unknownErr := func() error { _, err := count(f.ownerA, twoOwnerHistoryMissingID, 72*time.Hour); return err }()
	unknown := twoOwnerHistoryShape(unknownErr, twoOwnerHistoryMissingID)
	for _, h := range []struct {
		name   string
		c      twoOwnerCaller
		sensor int64
	}{
		{"ownerB", f.ownerB, f.sensorA},
		{"admin", f.admin, f.sensorA},
		{"noRow", f.noRow, f.sensorA},
		{"ownerA", f.ownerA, f.sensorHanded},
		{"ownerB-retired", f.ownerB, retired},
	} {
		_, err := count(h.c, h.sensor, 72*time.Hour)
		twoOwnerHistoryRequireNotFound(t, h.name, err, h.sensor, unknown)
	}

	// A board released and re-enrolled by the same owner hides its earlier readings.
	reBoard := seedBoard(t, f.pool, "two-owner-history-reenrolled")
	openBoardOwnerHistory(t, f.pool, reBoard, f.ownerAID)
	twoOwnerHistoryExec(t, f, `UPDATE board_owner_history SET valid_from = NOW() - INTERVAL '10 days'
		WHERE board_id = $1 AND valid_to IS NULL`, reBoard)
	reSensor := seedSensor(t, f.pool, reBoard, typeID, "re-probe")
	seedReading(t, f.pool, reSensor, now.Add(-5*24*time.Hour), true)
	closeBoardOwnerHistory(t, f.pool, reBoard)
	openBoardOwnerHistory(t, f.pool, reBoard, f.ownerAID)
	seedReading(t, f.pool, reSensor, time.Now(), true)
	n, err = count(f.ownerA, reSensor, 10*24*time.Hour)
	require.NoError(t, err)
	require.Equal(t, 1, n, "re-enrolled owner must not see readings from the earlier ownership")

	// A single open full-history ownership with no earlier record keeps its old readings.
	fullBoard := seedBoard(t, f.pool, "two-owner-history-full")
	openBoardOwnerHistory(t, f.pool, fullBoard, f.ownerAID)
	twoOwnerHistoryExec(t, f, `UPDATE board_owner_history SET valid_from = NOW() - INTERVAL '10 days', full_history = TRUE
		WHERE board_id = $1 AND valid_to IS NULL`, fullBoard)
	fullSensor := seedSensor(t, f.pool, fullBoard, typeID, "full-probe")
	seedReading(t, f.pool, fullSensor, now.Add(-5*24*time.Hour), true)
	seedReading(t, f.pool, fullSensor, now, true)
	n, err = count(f.ownerA, fullSensor, 10*24*time.Hour)
	require.NoError(t, err)
	require.Equal(t, 2, n, "full-history owner keeps every reading")

	for _, c := range twoOwnerCurrentCredentials(f) {
		_, err := count(c.caller, f.sensorA, 72*time.Hour)
		requireTwoOwnerCurrentRefused(t, c.name, err)
	}
}

// twoOwnerHistoryDeviceConfig: any board's accepted config to its owner only; other callers get Found=false.
func twoOwnerHistoryDeviceConfig(t *testing.T, f *twoOwnerFixture) {
	const device = "two-owner-config-board"
	board := seedBoard(t, f.pool, device)
	openBoardOwnerHistory(t, f.pool, board, f.ownerAID)
	twoOwnerHistoryExec(t, f, `INSERT INTO device_config (board_id, version, config_json, accepted)
		VALUES ($1, 1, '{}', TRUE)`, board)

	req := &pb.GetDeviceConfigRequest{DeviceId: device}
	for _, c := range []twoOwnerCurrentNamed{{"ownerA", f.ownerA}, {"grantA", f.grantA}} {
		resp, err := f.client.GetDeviceConfig(f.as(c.caller), req)
		require.NoErrorf(t, err, "%s", c.name)
		require.Truef(t, resp.GetFound(), "%s: owner reads the accepted config", c.name)
		require.NotNilf(t, resp.GetConfig(), "%s", c.name)
	}

	unknown, err := f.client.GetDeviceConfig(f.as(f.ownerA), &pb.GetDeviceConfigRequest{DeviceId: "two-owner-config-missing"})
	require.NoError(t, err)
	for _, c := range []twoOwnerCurrentNamed{{"ownerB", f.ownerB}, {"admin", f.admin}, {"noRow", f.noRow}} {
		resp, err := f.client.GetDeviceConfig(f.as(c.caller), req)
		require.NoErrorf(t, err, "%s", c.name)
		require.Falsef(t, resp.GetFound(), "%s must not read another owner's config", c.name)
		require.Equalf(t, protojson.Format(unknown), protojson.Format(resp), "%s: hidden board answers like an unknown device", c.name)
	}
	for _, c := range twoOwnerCurrentCredentials(f) {
		_, err := f.client.GetDeviceConfig(f.as(c.caller), req)
		requireTwoOwnerCurrentRefused(t, c.name, err)
	}
}

// twoOwnerHistoryQueryReadings: named invisible sensors, boards and regions answer like unknown ids.
func twoOwnerHistoryQueryReadings(t *testing.T, f *twoOwnerFixture) {
	now := time.Now()
	seedReading(t, f.pool, f.sensorA, now, true)
	seedReading(t, f.pool, f.sensorHanded, now, true)
	query := func(filter *pb.ReadingFilter) *pb.QueryReadingsRequest {
		return &pb.QueryReadingsRequest{Filter: filter,
			From: timestamppb.New(now.Add(-10 * 24 * time.Hour)), To: timestamppb.New(now.Add(time.Hour))}
	}
	points := func(resp *pb.QueryReadingsResponse) int {
		n := 0
		for _, s := range resp.GetSeries() {
			n += len(s.GetPoints())
		}
		return n
	}

	for _, c := range []twoOwnerCurrentNamed{{"ownerA", f.ownerA}, {"grantA", f.grantA}} {
		resp, err := f.client.QueryReadings(f.as(c.caller), query(&pb.ReadingFilter{SensorIds: []int64{f.sensorA}}))
		require.NoErrorf(t, err, "%s", c.name)
		require.Equalf(t, 1, points(resp), "%s: sensor readings inside ownership", c.name)
	}
	resp, err := f.client.QueryReadings(f.as(f.ownerA), query(&pb.ReadingFilter{BoardIds: []int64{f.boardA}}))
	require.NoError(t, err)
	require.Equal(t, 1, points(resp), "board filter reads own board")
	twoOwnerCurrentLeakFree(t, "ownerA", protojson.Format(resp), "b-probe", "two-owner-b-board")

	resp, err = f.client.QueryReadings(f.as(f.ownerB), query(&pb.ReadingFilter{SensorIds: []int64{f.sensorHanded}}))
	require.NoError(t, err)
	require.Equal(t, 1, points(resp), "ownerB's handed sensor excludes readings before its ownership")

	unknownErr := func() error {
		_, err := f.client.QueryReadings(f.as(f.ownerA), query(&pb.ReadingFilter{SensorIds: []int64{twoOwnerHistoryMissingID}}))
		return err
	}()
	unknown := twoOwnerHistoryShape(unknownErr, twoOwnerHistoryMissingID)

	for _, h := range []struct {
		name   string
		c      twoOwnerCaller
		sensor int64
	}{
		{"ownerB", f.ownerB, f.sensorA},
		{"admin", f.admin, f.sensorA},
		{"noRow", f.noRow, f.sensorA},
		{"ownerA", f.ownerA, f.sensorHanded},
	} {
		_, err := f.client.QueryReadings(f.as(h.c), query(&pb.ReadingFilter{SensorIds: []int64{h.sensor}}))
		twoOwnerHistoryRequireNotFound(t, h.name+" single sensor", err, h.sensor, unknown)
	}

	// An owned sensor named alongside another owner's still answers NotFound for the hidden one.
	_, err = f.client.QueryReadings(f.as(f.ownerA), query(&pb.ReadingFilter{SensorIds: []int64{f.sensorA, f.sensorB}}))
	twoOwnerHistoryRequireNotFound(t, "ownerA mixed sensors", err, f.sensorB, unknown)

	_, err = f.client.QueryReadings(f.as(f.ownerA), query(&pb.ReadingFilter{BoardIds: []int64{f.boardB}}))
	require.Equal(t, codes.NotFound, status.Code(err), "ownerA on boardB")
	_, err = f.client.QueryReadings(f.as(f.ownerA), query(&pb.ReadingFilter{RegionIds: []int64{f.regionB}}))
	require.Equal(t, codes.NotFound, status.Code(err), "ownerA on regionB")

	for _, c := range twoOwnerCurrentCredentials(f) {
		_, err := f.client.QueryReadings(f.as(c.caller), query(&pb.ReadingFilter{SensorIds: []int64{f.sensorA}}))
		requireTwoOwnerCurrentRefused(t, c.name, err)
	}
}

// twoOwnerHistoryExportReadings: the export stream follows the same visibility as QueryReadings.
func twoOwnerHistoryExportReadings(t *testing.T, f *twoOwnerFixture) {
	exports := f.client
	now := time.Now()
	seedReading(t, f.pool, f.sensorA, now, true)
	seedReading(t, f.pool, f.sensorHanded, now, true)
	export := func(sensors ...int64) *pb.ExportReadingsRequest {
		return &pb.ExportReadingsRequest{
			Filter: &pb.ReadingFilter{SensorIds: sensors},
			From:   timestamppb.New(now.Add(-10 * 24 * time.Hour)),
			To:     timestamppb.New(now.Add(time.Hour)),
			Format: pb.ExportFormat_EXPORT_FORMAT_CSV,
		}
	}

	for _, c := range []twoOwnerCurrentNamed{{"ownerA", f.ownerA}, {"grantA", f.grantA}} {
		rows, err := twoOwnerHistoryExportRows(f, exports, c.caller, export(f.sensorA))
		require.NoErrorf(t, err, "%s", c.name)
		require.Equalf(t, int64(1), rows, "%s: rows inside ownership", c.name)
	}
	rows, err := twoOwnerHistoryExportRows(f, exports, f.ownerB, export(f.sensorHanded))
	require.NoError(t, err)
	require.Equal(t, int64(1), rows, "ownerB's export excludes readings before its ownership")

	_, unknownErr := twoOwnerHistoryExportRows(f, exports, f.ownerA, export(twoOwnerHistoryMissingID))
	unknown := twoOwnerHistoryShape(unknownErr, twoOwnerHistoryMissingID)
	for _, h := range []struct {
		name   string
		c      twoOwnerCaller
		sensor int64
	}{
		{"ownerB", f.ownerB, f.sensorA},
		{"admin", f.admin, f.sensorA},
		{"noRow", f.noRow, f.sensorA},
		{"ownerA", f.ownerA, f.sensorHanded},
	} {
		_, err := twoOwnerHistoryExportRows(f, exports, h.c, export(h.sensor))
		twoOwnerHistoryRequireNotFound(t, h.name, err, h.sensor, unknown)
	}
	_, err = twoOwnerHistoryExportRows(f, exports, f.ownerA, export(f.sensorA, f.sensorB))
	twoOwnerHistoryRequireNotFound(t, "ownerA mixed sensors", err, f.sensorB, unknown)

	// API tokens are refused on streams, whatever the credential's owner.
	for _, c := range twoOwnerCurrentCredentials(f) {
		_, err := twoOwnerHistoryExportRows(f, exports, c.caller, export(f.sensorA))
		requireTwoOwnerCurrentRefused(t, c.name, err)
	}
}

// twoOwnerHistoryWiringHistory: wiring periods clamp to the window; credentials of the owner read them too.
func twoOwnerHistoryWiringHistory(t *testing.T, f *twoOwnerFixture) {
	start := twoOwnerHistoryOpenedAt(t, f, f.boardA)
	twoOwnerHistoryExec(t, f, `INSERT INTO sensor_hw_history (sensor_id, i2c_address, mux_path, valid_from, valid_to)
		VALUES ($1, 68, '[]', $2, $3), ($1, 35, '[]', $4, NULL)`,
		f.sensorA, start.Add(-10*24*time.Hour), start.Add(-5*24*time.Hour), start.Add(-24*time.Hour))

	check := func(who string, c twoOwnerCaller) {
		resp, err := f.client.GetSensorWiringHistory(f.as(c), &pb.GetSensorWiringHistoryRequest{SensorId: f.sensorA})
		require.NoErrorf(t, err, "%s", who)
		require.Lenf(t, resp.GetPeriods(), 1, "%s: only the wiring that overlaps ownership", who)
		p := resp.GetPeriods()[0]
		require.Equalf(t, uint32(35), p.GetI2CAddress(), "%s", who)
		require.Truef(t, p.GetValidFrom().AsTime().Equal(start), "%s: period starts at the ownership start", who)
		require.Nilf(t, p.ValidTo, "%s: open period", who)
	}
	check("ownerA", f.ownerA)
	check("grantA", f.grantA)
	check("tokenRead", f.tokenReadA)
	check("agent", f.agentA)

	req := &pb.GetSensorWiringHistoryRequest{SensorId: f.sensorA}
	_, unknownErr := f.client.GetSensorWiringHistory(f.as(f.ownerA), &pb.GetSensorWiringHistoryRequest{SensorId: twoOwnerHistoryMissingID})
	unknown := twoOwnerHistoryShape(unknownErr, twoOwnerHistoryMissingID)
	for _, c := range []twoOwnerCurrentNamed{{"ownerB", f.ownerB}, {"admin", f.admin}, {"noRow", f.noRow}} {
		_, err := f.client.GetSensorWiringHistory(f.as(c.caller), req)
		twoOwnerHistoryRequireNotFound(t, c.name, err, f.sensorA, unknown)
	}
}

// twoOwnerHistoryListSensorChanges: changes submitted before the window are hidden; the owner's credentials read them.
func twoOwnerHistoryListSensorChanges(t *testing.T, f *twoOwnerFixture) {
	now := time.Now()
	startA := twoOwnerHistoryOpenedAt(t, f, f.boardA)
	startH := twoOwnerHistoryOpenedAt(t, f, f.boardHanded)
	newA := twoOwnerHistorySeedChange(t, f, f.boardA, f.sensorA, f.ownerAID, now, "a-now")
	twoOwnerHistorySeedChange(t, f, f.boardA, f.sensorA, f.ownerAID, startA.Add(-24*time.Hour), "a-old")
	twoOwnerHistorySeedChange(t, f, f.boardHanded, f.sensorHanded, f.ownerAID, startH.Add(-24*time.Hour), "h-old")
	newH := twoOwnerHistorySeedChange(t, f, f.boardHanded, f.sensorHanded, f.ownerBID, now, "h-now")

	ids := func(c twoOwnerCaller, board int64) ([]int64, error) {
		resp, err := f.client.ListSensorChanges(f.as(c), &pb.ListSensorChangesRequest{BoardId: board})
		if err != nil {
			return nil, err
		}
		var out []int64
		for _, ch := range resp.GetChanges() {
			out = append(out, ch.GetChangeId())
		}
		return out, nil
	}
	for _, c := range []twoOwnerCurrentNamed{
		{"ownerA", f.ownerA}, {"grantA", f.grantA}, {"tokenRead", f.tokenReadA}, {"tokenChange", f.tokenChangeA}, {"agent", f.agentA},
	} {
		got, err := ids(c.caller, f.boardA)
		require.NoErrorf(t, err, "%s", c.name)
		require.Equalf(t, []int64{newA}, got, "%s: changes on own board inside ownership", c.name)
	}
	got, err := ids(f.ownerB, f.boardHanded)
	require.NoError(t, err)
	require.Equal(t, []int64{newH}, got, "ownerB sees changes from its ownership only")

	resp, err := f.client.ListSensorChanges(f.as(f.ownerB), &pb.ListSensorChangesRequest{BoardId: f.boardHanded})
	require.NoError(t, err)
	twoOwnerCurrentLeakFree(t, "ownerB", protojson.Format(resp), "a-now", "a-old", "h-old")

	unknownErr := func() error { _, err := ids(f.ownerA, twoOwnerHistoryMissingID); return err }()
	unknown := twoOwnerHistoryShape(unknownErr, twoOwnerHistoryMissingID)
	for _, h := range []struct {
		name  string
		c     twoOwnerCaller
		board int64
	}{
		{"ownerA on handed board", f.ownerA, f.boardHanded},
		{"ownerB", f.ownerB, f.boardA},
		{"admin", f.admin, f.boardA},
		{"noRow", f.noRow, f.boardA},
		{"tokenRead on handed board", f.tokenReadA, f.boardHanded},
	} {
		_, err := ids(h.c, h.board)
		twoOwnerHistoryRequireNotFound(t, h.name, err, h.board, unknown)
	}
}

// twoOwnerHistoryGetSensorChange: one change by id, with the same window and ownership as the list.
func twoOwnerHistoryGetSensorChange(t *testing.T, f *twoOwnerFixture) {
	now := time.Now()
	startA := twoOwnerHistoryOpenedAt(t, f, f.boardA)
	startH := twoOwnerHistoryOpenedAt(t, f, f.boardHanded)
	newA := twoOwnerHistorySeedChange(t, f, f.boardA, f.sensorA, f.ownerAID, now, "a-now")
	oldA := twoOwnerHistorySeedChange(t, f, f.boardA, f.sensorA, f.ownerAID, startA.Add(-24*time.Hour), "a-old")
	oldH := twoOwnerHistorySeedChange(t, f, f.boardHanded, f.sensorHanded, f.ownerAID, startH.Add(-24*time.Hour), "h-old")
	newH := twoOwnerHistorySeedChange(t, f, f.boardHanded, f.sensorHanded, f.ownerBID, now, "h-now")

	get := func(c twoOwnerCaller, id int64) (*pb.GetSensorChangeResponse, error) {
		return f.client.GetSensorChange(f.as(c), &pb.GetSensorChangeRequest{ChangeId: id})
	}
	for _, c := range []twoOwnerCurrentNamed{
		{"ownerA", f.ownerA}, {"grantA", f.grantA}, {"tokenRead", f.tokenReadA}, {"agent", f.agentA},
	} {
		resp, err := get(c.caller, newA)
		require.NoErrorf(t, err, "%s", c.name)
		require.Equalf(t, newA, resp.GetChange().GetChangeId(), "%s", c.name)
	}
	resp, err := get(f.ownerB, newH)
	require.NoError(t, err)
	require.Equal(t, newH, resp.GetChange().GetChangeId())

	unknownErr := func() error { _, err := get(f.ownerA, twoOwnerHistoryMissingID); return err }()
	unknown := twoOwnerHistoryShape(unknownErr, twoOwnerHistoryMissingID)
	for _, h := range []struct {
		name   string
		c      twoOwnerCaller
		change int64
	}{
		{"ownerA on pre-window change", f.ownerA, oldA},
		{"tokenRead on pre-window change", f.tokenReadA, oldA},
		{"ownerB on owner A's change", f.ownerB, newA},
		{"ownerB on pre-window change", f.ownerB, oldH},
		{"ownerA on handed board's change", f.ownerA, newH},
		{"admin", f.admin, newA},
		{"noRow", f.noRow, newA},
	} {
		_, err := get(h.c, h.change)
		twoOwnerHistoryRequireNotFound(t, h.name, err, h.change, unknown)
	}
}

// twoOwnerHistoryBoardSensorTimeline: owner-only timeline, with periods starting no earlier than the window.
func twoOwnerHistoryBoardSensorTimeline(t *testing.T, f *twoOwnerFixture) {
	startA := twoOwnerHistoryOpenedAt(t, f, f.boardA)
	startH := twoOwnerHistoryOpenedAt(t, f, f.boardHanded)
	twoOwnerHistoryExec(t, f, `INSERT INTO sensor_name_history (sensor_id, name, valid_from, valid_to)
		VALUES ($1, 'before-owner', $2, $3)`, f.sensorA, startA.Add(-3*24*time.Hour), startA.Add(-24*time.Hour))

	check := func(who string, c twoOwnerCaller, board, sensor int64, windowStart time.Time) {
		resp, err := f.client.GetBoardSensorTimeline(f.as(c), &pb.GetBoardSensorTimelineRequest{BoardId: board})
		require.NoErrorf(t, err, "%s", who)
		require.Lenf(t, resp.GetSensors(), 1, "%s", who)
		require.Equalf(t, sensor, resp.GetSensors()[0].GetSensorId(), "%s", who)
		for _, p := range resp.GetSensors()[0].GetPeriods() {
			require.Falsef(t, p.GetStart().AsTime().Before(windowStart), "%s: period starts before the window", who)
			require.NotEqualf(t, "before-owner", p.GetSensorName(), "%s sees a name from before ownership", who)
		}
	}
	check("ownerA", f.ownerA, f.boardA, f.sensorA, startA)
	check("grantA", f.grantA, f.boardA, f.sensorA, startA)
	check("ownerB on handed board", f.ownerB, f.boardHanded, f.sensorHanded, startH)

	unknownErr := func() error {
		_, err := f.client.GetBoardSensorTimeline(f.as(f.ownerA), &pb.GetBoardSensorTimelineRequest{BoardId: twoOwnerHistoryMissingID})
		return err
	}()
	unknown := twoOwnerHistoryShape(unknownErr, twoOwnerHistoryMissingID)
	for _, c := range []twoOwnerCurrentNamed{{"ownerB", f.ownerB}, {"admin", f.admin}, {"noRow", f.noRow}} {
		_, err := f.client.GetBoardSensorTimeline(f.as(c.caller), &pb.GetBoardSensorTimelineRequest{BoardId: f.boardA})
		twoOwnerHistoryRequireNotFound(t, c.name, err, f.boardA, unknown)
	}
	for _, c := range twoOwnerCurrentCredentials(f) {
		_, err := f.client.GetBoardSensorTimeline(f.as(c.caller), &pb.GetBoardSensorTimelineRequest{BoardId: f.boardA})
		requireTwoOwnerCurrentRefused(t, c.name, err)
	}
}

// twoOwnerHistoryFirmwareStatus: the report and its commit come from the current ownership only.
func twoOwnerHistoryFirmwareStatus(t *testing.T, f *twoOwnerFixture) {
	now := time.Now()
	startH := twoOwnerHistoryOpenedAt(t, f, f.boardHanded)
	// The newest report on the handed board predates ownerB.
	twoOwnerHistoryExec(t, f, `INSERT INTO board_firmware_report (board_id, reported_at, running_build, hardware_target, login_kind)
		VALUES ($1, $2, 4, 'esp32', 'own')`, f.boardHanded, startH.Add(-24*time.Hour))
	resp, err := f.client.GetBoardFirmwareStatus(f.as(f.ownerB), &pb.GetBoardFirmwareStatusRequest{BoardId: f.boardHanded})
	require.NoError(t, err)
	require.False(t, resp.GetReported(), "ownerB must not see a report from before its ownership")
	require.Zero(t, resp.GetRunningBuild())

	twoOwnerHistoryExec(t, f, `INSERT INTO board_firmware_report (board_id, reported_at, running_build, hardware_target, login_kind)
		VALUES ($1, $2, 6, 'esp32', 'own')`, f.boardHanded, now)
	resp, err = f.client.GetBoardFirmwareStatus(f.as(f.ownerB), &pb.GetBoardFirmwareStatusRequest{BoardId: f.boardHanded})
	require.NoError(t, err)
	require.True(t, resp.GetReported())
	require.Equal(t, int64(6), resp.GetRunningBuild())
	require.True(t, resp.GetDevBuild(), "build 6 has no published release, so it is a dev build")
	require.Empty(t, resp.GetDevBuildCommit(), "ownerB sees no dev offer commit from before its ownership")

	// A dev offer's source commit shows only when the offer was queued in the current ownership.
	twoOwnerHistoryExec(t, f, `INSERT INTO firmware_offer
		(board_id, channel, build_number, image_sha256, size_bytes, download_location, queued_by_leaflab_user_id, queued_at, superseded_at, git_commit)
		VALUES ($1, 'dev', 6, 'old-owner-sha', 1, 'dev/old-owner', $2, $3, $4, 'old-owner-commit')`,
		f.boardHanded, f.ownerAID, startH.Add(-24*time.Hour), startH.Add(-23*time.Hour))
	twoOwnerHistoryExec(t, f, `INSERT INTO firmware_offer
		(board_id, channel, build_number, image_sha256, size_bytes, download_location, queued_by_leaflab_user_id, queued_at, git_commit)
		VALUES ($1, 'dev', 6, 'handed-sha', 1, 'dev/handed', $2, $3, 'handed-owner-commit')`,
		f.boardHanded, f.ownerBID, now)
	resp, err = f.client.GetBoardFirmwareStatus(f.as(f.ownerB), &pb.GetBoardFirmwareStatusRequest{BoardId: f.boardHanded})
	require.NoError(t, err)
	require.Equal(t, "handed-owner-commit", resp.GetDevBuildCommit(), "ownerB reads the commit from its own dev offer")

	twoOwnerHistoryExec(t, f, `INSERT INTO board_firmware_report (board_id, reported_at, running_build, hardware_target, login_kind)
		VALUES ($1, $2, 5, 'esp32', 'own')`, f.boardA, now)
	twoOwnerHistoryExec(t, f, `INSERT INTO firmware_offer
		(board_id, channel, build_number, image_sha256, size_bytes, download_location, queued_by_leaflab_user_id, queued_at, git_commit)
		VALUES ($1, 'dev', 5, 'a-sha', 1, 'dev/a', $2, $3, 'a-owner-commit')`, f.boardA, f.ownerAID, now)
	for _, c := range []twoOwnerCurrentNamed{
		{"ownerA", f.ownerA}, {"grantA", f.grantA}, {"tokenRead", f.tokenReadA}, {"agent", f.agentA},
	} {
		resp, err := f.client.GetBoardFirmwareStatus(f.as(c.caller), &pb.GetBoardFirmwareStatusRequest{BoardId: f.boardA})
		require.NoErrorf(t, err, "%s", c.name)
		require.Truef(t, resp.GetReported(), "%s: owner sees the report", c.name)
		require.Equalf(t, int64(5), resp.GetRunningBuild(), "%s", c.name)
		require.Equalf(t, "a-owner-commit", resp.GetDevBuildCommit(), "%s: owner sees the commit of its own dev offer", c.name)
	}

	unknownErr := func() error {
		_, err := f.client.GetBoardFirmwareStatus(f.as(f.ownerA), &pb.GetBoardFirmwareStatusRequest{BoardId: twoOwnerHistoryMissingID})
		return err
	}()
	unknown := twoOwnerHistoryShape(unknownErr, twoOwnerHistoryMissingID)
	for _, h := range []struct {
		name  string
		c     twoOwnerCaller
		board int64
	}{
		{"ownerB on boardA", f.ownerB, f.boardA},
		{"admin", f.admin, f.boardA},
		{"noRow", f.noRow, f.boardA},
		{"tokenRead on handed board", f.tokenReadA, f.boardHanded},
	} {
		_, err := f.client.GetBoardFirmwareStatus(f.as(h.c), &pb.GetBoardFirmwareStatusRequest{BoardId: h.board})
		twoOwnerHistoryRequireNotFound(t, h.name, err, h.board, unknown)
	}
}

// twoOwnerHistoryFirmwareHistory: owner-only release list; unapproved, unpromoted builds stay hidden and
// earlier owners' approvals are not shown.
func twoOwnerHistoryFirmwareHistory(t *testing.T, f *twoOwnerFixture) {
	now := time.Now()
	startH := twoOwnerHistoryOpenedAt(t, f, f.boardHanded)
	releaseTestInsert(t, f.repo, 4, "esp32")
	releaseTestInsert(t, f.repo, 5, "esp32")
	unpromoted, err := f.repo.InsertFirmwareRelease(f.ctx, releaseTestInput(6, "esp32"))
	require.NoError(t, err)

	// ownerA approved build 6 on its own board; ownerA's approval on the handed board predates ownerB.
	twoOwnerHistoryExec(t, f, `INSERT INTO firmware_release_approval (board_id, firmware_release_id, approved_by_leaflab_user_id, state)
		VALUES ($1, $2, $3, 'installed')`, f.boardA, unpromoted.ReleaseID, f.ownerAID)
	twoOwnerHistoryExec(t, f, `INSERT INTO firmware_release_approval (board_id, firmware_release_id, approved_by_leaflab_user_id, approved_at, state)
		VALUES ($1, $2, $3, $4, 'installed')`, f.boardHanded, unpromoted.ReleaseID, f.ownerAID, startH.Add(-24*time.Hour))
	twoOwnerHistoryExec(t, f, `INSERT INTO board_firmware_report (board_id, reported_at, running_build, hardware_target, login_kind)
		VALUES ($1, $2, 5, 'esp32', 'own'), ($3, $4, 5, 'esp32', 'own')`,
		f.boardA, now, f.boardHanded, now)

	builds := func(c twoOwnerCaller, board int64) ([]int64, *pb.GetBoardFirmwareHistoryResponse, error) {
		resp, err := f.client.GetBoardFirmwareHistory(f.as(c), &pb.GetBoardFirmwareHistoryRequest{BoardId: board})
		if err != nil {
			return nil, nil, err
		}
		var out []int64
		for _, e := range resp.GetReleases() {
			out = append(out, e.GetRelease().GetBuildNumber())
		}
		return out, resp, nil
	}

	got, resp, err := builds(f.ownerA, f.boardA)
	require.NoError(t, err)
	require.Equal(t, []int64{6, 5, 4}, got, "owner sees promoted, running and approved builds")
	require.Equal(t, pb.FirmwareApprovalState_FIRMWARE_APPROVAL_STATE_INSTALLED, resp.GetReleases()[0].GetApprovalState())
	require.True(t, resp.GetReleases()[1].GetRunning(), "build 5 is the running build")

	got, _, err = builds(f.grantA, f.boardA)
	require.NoError(t, err)
	require.Equal(t, []int64{6, 5, 4}, got, "grant sign-in reads the owner's history")

	got, _, err = builds(f.ownerB, f.boardHanded)
	require.NoError(t, err)
	require.Equal(t, []int64{5, 4}, got, "ownerB does not see build 6 approved before its ownership")

	_, _, unknownErr := builds(f.ownerA, twoOwnerHistoryMissingID)
	unknown := twoOwnerHistoryShape(unknownErr, twoOwnerHistoryMissingID)
	for _, h := range []struct {
		name  string
		c     twoOwnerCaller
		board int64
	}{
		{"ownerB on boardA", f.ownerB, f.boardA},
		{"ownerA on handed board", f.ownerA, f.boardHanded},
		{"admin", f.admin, f.boardA},
		{"noRow", f.noRow, f.boardA},
	} {
		_, _, err := builds(h.c, h.board)
		twoOwnerHistoryRequireNotFound(t, h.name, err, h.board, unknown)
	}
	for _, c := range twoOwnerCurrentCredentials(f) {
		_, _, err := builds(c.caller, f.boardA)
		requireTwoOwnerCurrentRefused(t, c.name, err)
	}
}

// twoOwnerHistoryEnrolmentCodeStatus: only the issuer sees a code; the board only while the issuer still owns it.
func twoOwnerHistoryEnrolmentCodeStatus(t *testing.T, f *twoOwnerFixture) {
	seedCode := func(hash string, issuer int64, board any, used bool) int64 {
		var id int64
		require.NoError(t, f.pool.QueryRow(f.ctx, `INSERT INTO enrolment_code
			(code_hash, kind, issuer_leaflab_user_id, expires_at, enrolled_board_id, consumed_at)
			VALUES ($1, 'enrol', $2, NOW() + INTERVAL '1 day', $3, CASE WHEN $4 THEN NOW() ELSE NULL END)
			RETURNING enrolment_code_id`, hash, issuer, board, used).Scan(&id))
		return id
	}
	codeA := seedCode("two-owner-history-code-a", f.ownerAID, f.boardA, true)
	codeAHanded := seedCode("two-owner-history-code-ah", f.ownerAID, f.boardHanded, true)
	codeAOpen := seedCode("two-owner-history-code-open", f.ownerAID, nil, false)
	codeB := seedCode("two-owner-history-code-b", f.ownerBID, f.boardB, true)

	status_ := func(c twoOwnerCaller, id int64) (*pb.GetEnrolmentCodeStatusResponse, error) {
		return f.client.GetEnrolmentCodeStatus(f.as(c), &pb.GetEnrolmentCodeStatusRequest{CodeId: id})
	}
	resp, err := status_(f.ownerA, codeA)
	require.NoError(t, err)
	require.Equal(t, pb.EnrolmentCodeState_ENROLMENT_CODE_STATE_USED, resp.GetState())
	require.Equal(t, f.boardA, resp.GetBoardId(), "issuer sees its board while it owns it")
	require.Equal(t, "two-owner-a-board", resp.GetDeviceId())

	resp, err = status_(f.ownerA, codeAOpen)
	require.NoError(t, err)
	require.Equal(t, pb.EnrolmentCodeState_ENROLMENT_CODE_STATE_UNUSED, resp.GetState())

	resp, err = status_(f.ownerA, codeAHanded)
	require.NoError(t, err)
	require.Equal(t, pb.EnrolmentCodeState_ENROLMENT_CODE_STATE_USED, resp.GetState())
	require.Nil(t, resp.BoardId, "issuer no longer owns the handed board, so its id is hidden")
	require.Empty(t, resp.GetDeviceId())
	twoOwnerCurrentLeakFree(t, "ownerA", protojson.Format(resp), "two-owner-handed-board")

	resp, err = status_(f.tokenReadA, codeA)
	require.NoError(t, err)
	require.Equal(t, f.boardA, resp.GetBoardId(), "issuer's credential sees the same as the issuer")

	resp, err = status_(f.ownerB, codeB)
	require.NoError(t, err)
	require.Equal(t, f.boardB, resp.GetBoardId())

	unknownErr := func() error { _, err := status_(f.ownerA, twoOwnerHistoryMissingID); return err }()
	unknown := twoOwnerHistoryShape(unknownErr, twoOwnerHistoryMissingID)
	for _, h := range []struct {
		name string
		c    twoOwnerCaller
		code int64
	}{
		{"ownerB on owner A's code", f.ownerB, codeA},
		{"admin", f.admin, codeA},
		{"tokenRead on owner B's code", f.tokenReadA, codeB},
	} {
		_, err := status_(h.c, h.code)
		twoOwnerHistoryRequireNotFound(t, h.name, err, h.code, unknown)
	}
	_, err = status_(f.noRow, codeA)
	requireTwoOwnerCurrentRefused(t, "noRow", err)
}

// twoOwnerHistoryCheckBrowserFlashBoard: ownership is shown to anyone, a name only to the owner. The unowned
// name stays hidden, as browser_flash_test.go and browser_flash_integration_test.go assert.
func twoOwnerHistoryCheckBrowserFlashBoard(t *testing.T, f *twoOwnerFixture) {
	twoOwnerHistoryExec(t, f, `UPDATE board SET name = 'Kitchen Probe' WHERE board_id = $1`, f.boardA)
	twoOwnerHistoryExec(t, f, `UPDATE board SET name = 'Handed Probe' WHERE board_id = $1`, f.boardHanded)
	seedBoard(t, f.pool, "two-owner-history-unowned")

	check := func(c twoOwnerCaller, device string) (*pb.CheckBrowserFlashBoardResponse, error) {
		return f.client.CheckBrowserFlashBoard(f.as(c), &pb.CheckBrowserFlashBoardRequest{DeviceId: device})
	}
	resp, err := check(f.ownerA, "two-owner-a-board")
	require.NoError(t, err)
	require.True(t, resp.GetKnown())
	require.Equal(t, pb.BrowserFlashBoardOwnership_BROWSER_FLASH_BOARD_OWNERSHIP_CALLER, resp.GetOwnership())
	require.Equal(t, "Kitchen Probe", resp.GetDisplayName())

	for _, c := range []twoOwnerCurrentNamed{{"ownerB", f.ownerB}, {"admin", f.admin}, {"noRow", f.noRow}} {
		resp, err := check(c.caller, "two-owner-a-board")
		require.NoErrorf(t, err, "%s", c.name)
		require.Equalf(t, pb.BrowserFlashBoardOwnership_BROWSER_FLASH_BOARD_OWNERSHIP_OTHER, resp.GetOwnership(), "%s", c.name)
		require.Emptyf(t, resp.GetDisplayName(), "%s must not see another owner's name", c.name)
		twoOwnerCurrentLeakFree(t, c.name, protojson.Format(resp), "Kitchen Probe")
	}

	resp, err = check(f.ownerA, "two-owner-handed-board")
	require.NoError(t, err)
	require.Equal(t, pb.BrowserFlashBoardOwnership_BROWSER_FLASH_BOARD_OWNERSHIP_OTHER, resp.GetOwnership(), "handed board is no longer ownerA's")
	require.Empty(t, resp.GetDisplayName())

	resp, err = check(f.ownerB, "two-owner-handed-board")
	require.NoError(t, err)
	require.Equal(t, "Handed Probe", resp.GetDisplayName())

	for _, c := range []twoOwnerCurrentNamed{{"ownerA", f.ownerA}, {"ownerB", f.ownerB}, {"noRow", f.noRow}} {
		resp, err := check(c.caller, "two-owner-history-unowned")
		require.NoErrorf(t, err, "%s", c.name)
		require.Equalf(t, pb.BrowserFlashBoardOwnership_BROWSER_FLASH_BOARD_OWNERSHIP_UNOWNED, resp.GetOwnership(), "%s", c.name)
		require.Emptyf(t, resp.GetDisplayName(), "%s: unowned board name is hidden", c.name)
	}

	resp, err = check(f.ownerA, "two-owner-history-missing")
	require.NoError(t, err)
	require.False(t, resp.GetKnown())
	require.Equal(t, pb.BrowserFlashBoardOwnership_BROWSER_FLASH_BOARD_OWNERSHIP_NONE, resp.GetOwnership())

	for _, c := range twoOwnerCurrentCredentials(f) {
		_, err := check(c.caller, "two-owner-a-board")
		requireTwoOwnerCurrentRefused(t, c.name, err)
	}
}

// twoOwnerHistoryBrowserFlashCheckIn: an owner reads reports from its ownership only; others read nothing.
// Unowned boards report nothing, as browser_flash_test.go asserts.
func twoOwnerHistoryBrowserFlashCheckIn(t *testing.T, f *twoOwnerFixture) {
	now := time.Now()
	startA := twoOwnerHistoryOpenedAt(t, f, f.boardA)
	startH := twoOwnerHistoryOpenedAt(t, f, f.boardHanded)
	twoOwnerHistoryExec(t, f, `INSERT INTO board_firmware_report (board_id, reported_at, running_build, login_kind)
		VALUES ($1, $2, 3, 'own'), ($3, $4, 2, 'own')`,
		f.boardA, startA.Add(-24*time.Hour), f.boardHanded, startH.Add(-24*time.Hour))
	twoOwnerHistoryExec(t, f, `INSERT INTO board_firmware_report (board_id, reported_at, running_build, login_kind)
		VALUES ($1, $2, 8, 'own')`, f.boardHanded, now)

	checkIn := func(c twoOwnerCaller, device string, since time.Time) (*pb.GetBrowserFlashCheckInResponse, error) {
		return f.client.GetBrowserFlashCheckIn(f.as(c), &pb.GetBrowserFlashCheckInRequest{
			DeviceId: device, Since: timestamppb.New(since)})
	}
	resp, err := checkIn(f.ownerA, "two-owner-a-board", time.Time{})
	require.NoError(t, err)
	require.False(t, resp.GetReported(), "ownerA sees no report from before its ownership")

	twoOwnerHistoryExec(t, f, `INSERT INTO board_firmware_report (board_id, reported_at, running_build, login_kind)
		VALUES ($1, $2, 9, 'own')`, f.boardA, now)
	resp, err = checkIn(f.ownerA, "two-owner-a-board", time.Time{})
	require.NoError(t, err)
	require.True(t, resp.GetReported())
	require.Equal(t, int64(9), resp.GetBuildNumber())

	resp, err = checkIn(f.ownerA, "two-owner-a-board", now.Add(time.Hour))
	require.NoError(t, err)
	require.False(t, resp.GetReported(), "a report before since is not returned")

	resp, err = checkIn(f.grantA, "two-owner-a-board", time.Time{})
	require.NoError(t, err)
	require.Equal(t, int64(9), resp.GetBuildNumber(), "grant sign-in reads the owner's check-in")

	resp, err = checkIn(f.ownerB, "two-owner-handed-board", time.Time{})
	require.NoError(t, err)
	require.Equal(t, int64(8), resp.GetBuildNumber(), "ownerB reads its own report only")

	resp, err = checkIn(f.ownerA, "two-owner-handed-board", time.Time{})
	require.NoError(t, err)
	require.False(t, resp.GetReported(), "ownerA no longer owns the handed board")

	for _, c := range []twoOwnerCurrentNamed{{"ownerB", f.ownerB}, {"admin", f.admin}, {"noRow", f.noRow}} {
		resp, err := checkIn(c.caller, "two-owner-a-board", time.Time{})
		require.NoErrorf(t, err, "%s", c.name)
		require.Falsef(t, resp.GetReported(), "%s must not read another owner's check-in", c.name)
	}

	unowned := seedBoard(t, f.pool, "two-owner-history-unowned")
	twoOwnerHistoryExec(t, f, `INSERT INTO board_firmware_report (board_id, reported_at, running_build, login_kind)
		VALUES ($1, $2, 7, 'own')`, unowned, now)
	for _, c := range []twoOwnerCurrentNamed{{"ownerA", f.ownerA}, {"ownerB", f.ownerB}, {"noRow", f.noRow}} {
		resp, err := checkIn(c.caller, "two-owner-history-unowned", time.Time{})
		require.NoErrorf(t, err, "%s", c.name)
		require.Falsef(t, resp.GetReported(), "%s: unowned board reports nothing", c.name)
	}

	for _, c := range twoOwnerCurrentCredentials(f) {
		_, err := checkIn(c.caller, "two-owner-a-board", time.Time{})
		requireTwoOwnerCurrentRefused(t, c.name, err)
	}
}

// twoOwnerHistorySeedBoardChange appends one change to boardID's log at changedAt and returns its id.
func twoOwnerHistorySeedBoardChange(t *testing.T, f *twoOwnerFixture, boardID, actorID, sensorID int64,
	changedAt time.Time, kind, summary string) int64 {
	t.Helper()
	rec := boardChangeRecord{BoardID: boardID, ChangedAt: changedAt, ActorUserID: actorID,
		ChangeKind: kind, Summary: summary, NewValue: json.RawMessage(`{"name":"` + summary + `"}`)}
	if sensorID != 0 {
		id := sensorID
		rec.SensorID = &id
	}
	id, err := f.repo.InsertBoardChange(f.ctx, rec)
	require.NoError(t, err)
	return id
}

// twoOwnerHistoryListBoardChanges: the owner, the owner's credentials and a household member
// read a board's changes inside their history window, newest first. A friend grant, an ended
// grantee, another owner, an admin and an unlinked sign-in get the unknown board's NotFound.
func twoOwnerHistoryListBoardChanges(t *testing.T, f *twoOwnerFixture) {
	startA := twoOwnerHistoryOpenedAt(t, f, f.boardA)
	startH := twoOwnerHistoryOpenedAt(t, f, f.boardHanded)

	// A member of ownerA's household sees boardA's changes; the friend grant and the
	// ended share opened below do not.
	householdID := twoOwnerHouseholdSeedHousehold(t, f, f.ownerAID)
	memberSub := "two-owner-history-household-member"
	memberID := seedLeafLabUser(t, f.pool, memberSub)
	twoOwnerHouseholdSeedMember(t, f, householdID, memberID, f.ownerAID)
	twoOwnerHouseholdShareSeedBoardShare(t, f, householdID, f.boardA, f.ownerAID)
	member := twoOwnerCaller{sub: memberSub, azp: twoOwnerUIClient}
	twoOwnerOpenFriendShare(t, f, f.boardA)
	twoOwnerSeedFormerShare(t, f, f.boardA)

	twoOwnerHistorySeedBoardChange(t, f, f.boardA, f.ownerAID, 0, startA.Add(-24*time.Hour),
		boardChangeKindRename, "two-owner-history-a-old")
	aNew := twoOwnerHistorySeedBoardChange(t, f, f.boardA, f.ownerAID, 0, startA.Add(time.Millisecond),
		boardChangeKindRename, "two-owner-history-a-new")
	aSensor := twoOwnerHistorySeedBoardChange(t, f, f.boardA, f.ownerAID, f.sensorA, startA.Add(2*time.Millisecond),
		boardChangeKindSensorPoll, "two-owner-history-a-sensor")
	twoOwnerHistorySeedBoardChange(t, f, f.boardHanded, f.ownerAID, 0, startH.Add(-24*time.Hour),
		boardChangeKindRename, "two-owner-history-h-old")
	hNew := twoOwnerHistorySeedBoardChange(t, f, f.boardHanded, f.ownerBID, 0, startH.Add(time.Millisecond),
		boardChangeKindRename, "two-owner-history-h-new")

	changes := func(c twoOwnerCaller, board int64, limit int32) ([]int64, *pb.ListBoardChangesResponse, error) {
		resp, err := f.client.ListBoardChanges(f.as(c), &pb.ListBoardChangesRequest{BoardId: board, Limit: limit})
		if err != nil {
			return nil, nil, err
		}
		var ids []int64
		for _, ch := range resp.GetChanges() {
			ids = append(ids, ch.GetBoardChangeLogId())
		}
		return ids, resp, nil
	}

	for _, c := range []twoOwnerCurrentNamed{
		{"ownerA", f.ownerA}, {"grantA", f.grantA}, {"tokenRead", f.tokenReadA},
		{"tokenChange", f.tokenChangeA}, {"agent", f.agentA}, {"householdMember", member},
	} {
		got, resp, err := changes(c.caller, f.boardA, 0)
		require.NoErrorf(t, err, "%s", c.name)
		require.Equalf(t, []int64{aSensor, aNew}, got, "%s: window changes, newest first", c.name)
		twoOwnerCurrentLeakFree(t, c.name, protojson.Format(resp),
			"two-owner-history-a-old", "two-owner-history-h-old", "two-owner-history-h-new")
	}

	limited, _, err := changes(f.ownerA, f.boardA, 1)
	require.NoError(t, err)
	require.Equal(t, []int64{aSensor}, limited, "limit keeps the newest change only")
	_, err = f.client.ListBoardChanges(f.as(f.ownerA), &pb.ListBoardChangesRequest{BoardId: f.boardA, Limit: -1})
	require.Equal(t, codes.InvalidArgument, status.Code(err))

	got, resp, err := changes(f.ownerB, f.boardHanded, 0)
	require.NoError(t, err)
	require.Equal(t, []int64{hNew}, got, "ownerB sees only the changes from its ownership")
	twoOwnerCurrentLeakFree(t, "ownerB", protojson.Format(resp), "two-owner-history-h-old")

	unknownErr := func() error { _, _, err := changes(f.ownerA, twoOwnerHistoryMissingID, 0); return err }()
	unknown := twoOwnerHistoryShape(unknownErr, twoOwnerHistoryMissingID)
	for _, h := range []struct {
		name  string
		c     twoOwnerCaller
		board int64
	}{
		{"ownerA on handed board", f.ownerA, f.boardHanded},
		{"ownerB", f.ownerB, f.boardA},
		{"admin", f.admin, f.boardA},
		{"noRow", f.noRow, f.boardA},
		{"friend", f.friend, f.boardA},
		{"former", f.former, f.boardA},
		{"tokenRead on handed board", f.tokenReadA, f.boardHanded},
	} {
		_, _, err := changes(h.c, h.board, 0)
		twoOwnerHistoryRequireNotFound(t, h.name, err, h.board, unknown)
	}
}
