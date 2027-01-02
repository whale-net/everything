//go:build integration

package main

// Acceptance for RV-6 (6e5b9ba3): a support view serves the target's current
// content only and records every viewed item before returning it, across
// every served RPC. Also covers refusal of changes, ending an access, and a
// recording failure returning none of the data.

import (
	"context"
	"errors"
	"log/slog"
	"sort"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/libs/go/grpcauth"
)

const (
	supportServingReason        = "diagnose sensor"
	supportServingOldSensorName = "support-serving-previous-sensor"
	supportServingOldChangeName = "support-serving-previous-change"
)

type supportServingFixture struct {
	*twoOwnerFixture
	accessID        int64
	adminBoard      int64
	adminSensor     int64
	oldChangeID     int64
	newChangeID     int64
	windowStart     time.Time
	now             time.Time
	handedSensorVal float64
}

func supportServingEnv(t *testing.T) {
	t.Helper()
	t.Setenv("GRPC_WEB_CLIENT_ID", twoOwnerUIClient)
	t.Setenv("GRPC_GRANT_CLIENT_ID", twoOwnerGrantClient)
}

func supportServingAs(f *twoOwnerFixture, c twoOwnerCaller, accessID int64) context.Context {
	md, ok := metadata.FromOutgoingContext(f.as(c))
	if ok {
		md = md.Copy()
	} else {
		md = metadata.MD{}
	}
	md.Set(SupportMetadataKey, strconv.FormatInt(accessID, 10))
	return metadata.NewOutgoingContext(f.ctx, md)
}

func supportServingExec(t *testing.T, f *twoOwnerFixture, sql string, args ...any) {
	t.Helper()
	_, err := f.pool.Exec(f.ctx, sql, args...)
	require.NoError(t, err)
}

func supportServingInsertReading(t *testing.T, f *twoOwnerFixture, sensorID int64, at time.Time, value float64) {
	t.Helper()
	supportServingExec(t, f, `
		INSERT INTO sensor_reading (sensor_id, value, valid, uptime_s, recorded_at)
		VALUES ($1, $2, TRUE, 1, $3)`, sensorID, value, at)
}

func supportServingRequireView(t *testing.T, f *twoOwnerFixture, accessID int64, kind SupportViewKind, itemID int64, name string) {
	t.Helper()
	entries, err := f.repo.ListTrail(f.ctx, f.ownerBID)
	require.NoError(t, err)
	for _, e := range entries {
		if e.Access.SupportAccessID != accessID {
			continue
		}
		for _, v := range e.Views {
			if v.Kind == kind && v.ItemID == itemID {
				require.Equal(t, name, v.Name, "recorded name of %s %d", kind, itemID)
				return
			}
		}
	}
	t.Fatalf("no %s view of %d recorded for access %d", kind, itemID, accessID)
}

func newSupportServingFixture(t *testing.T) *supportServingFixture {
	t.Helper()
	f := newTwoOwnerFixture(t)
	supportServingEnv(t)
	ctx := f.ctx
	now := time.Now()
	startH := twoOwnerHistoryOpenedAt(t, f, f.boardHanded)
	require.True(t, now.After(startH), "fixture window must start before now")

	// Every reading on the handed board: two from the previous owner, one from
	// the target's current ownership. Board B gets a current reading too.
	for _, sensor := range []int64{f.sensorB, f.sensorHanded} {
		supportServingExec(t, f, `DELETE FROM sensor_reading WHERE sensor_id = $1`, sensor)
	}
	const handedSensorVal = 7.5
	supportServingInsertReading(t, f, f.sensorHanded, startH.Add(-48*time.Hour), 999)
	supportServingInsertReading(t, f, f.sensorHanded, startH.Add(-1*time.Hour), 500)
	supportServingInsertReading(t, f, f.sensorHanded, now, handedSensorVal)
	supportServingInsertReading(t, f, f.sensorB, now, 3.25)

	// Content shared with the target: ownerA's boardA is shared to ownerB.
	// Support access may not show it.
	var boardAHistory int64
	require.NoError(t, f.pool.QueryRow(ctx, `
		SELECT board_owner_history_id FROM board_owner_history
		WHERE board_id = $1 AND valid_to IS NULL`, f.boardA).Scan(&boardAHistory))
	accessRuleSeedShare(t, f.pool, f.boardA, f.ownerBID, boardAHistory, f.ownerAID)
	supportServingInsertReading(t, f, f.sensorA, now, 55)

	// The admin's own board must not mix into the support view.
	typeID := seedSensorType(t, f.pool, "temperature")
	adminBoard := seedBoard(t, f.pool, "support-serving-admin-board")
	openBoardOwnerHistory(t, f.pool, adminBoard, f.adminID)
	adminSensor := seedSensor(t, f.pool, adminBoard, typeID, "support-serving-admin-sensor")
	supportServingInsertReading(t, f, adminSensor, now, 66)

	// Target-owned placement (regionB) and a sensor placed in another owner's
	// region (regionA), whose name must not be disclosed.
	supportServingExec(t, f, `INSERT INTO sensor_region_history (sensor_id, region_id) VALUES ($1, $2)`, f.sensorB, f.regionB)
	supportServingExec(t, f, `INSERT INTO sensor_region_history (sensor_id, region_id) VALUES ($1, $2)`, f.sensorHanded, f.regionA)

	// Pre-ownership sensor name on the handed sensor, renamed at ownership start.
	supportServingExec(t, f, `DELETE FROM sensor_name_history WHERE sensor_id = $1`, f.sensorHanded)
	supportServingExec(t, f, `
		INSERT INTO sensor_name_history (sensor_id, name, valid_from, valid_to)
		VALUES ($1, $2, $3, $4), ($1, 'handed-probe', $4, NULL)`,
		f.sensorHanded, supportServingOldSensorName, startH.Add(-72*time.Hour), startH)

	// Pre-ownership and current wiring periods.
	supportServingExec(t, f, `
		INSERT INTO sensor_hw_history (sensor_id, i2c_address, mux_path, valid_from, valid_to)
		VALUES ($1, 68, '[]', $2, $3), ($1, 35, '[]', $4, NULL)`,
		f.sensorHanded, startH.Add(-10*24*time.Hour), startH.Add(-5*24*time.Hour), startH.Add(-24*time.Hour))

	// Pre-ownership and current submitted changes.
	oldChange := twoOwnerHistorySeedChange(t, f, f.boardHanded, f.sensorHanded, f.ownerAID, startH.Add(-24*time.Hour), supportServingOldChangeName)
	newChange := twoOwnerHistorySeedChange(t, f, f.boardHanded, f.sensorHanded, f.ownerBID, now, "handed-probe")

	// A pre-ownership firmware report on the handed board and a current one on boardB.
	supportServingExec(t, f, `
		INSERT INTO board_firmware_report (board_id, reported_at, running_build, hardware_target, login_kind)
		VALUES ($1, $2, 4, 'esp32', 'own')`, f.boardHanded, startH.Add(-24*time.Hour))
	supportServingExec(t, f, `
		INSERT INTO board_firmware_report (board_id, reported_at, running_build, hardware_target, login_kind)
		VALUES ($1, $2, 5, 'esp32', 'own')`, f.boardB, now)
	releaseTestInsert(t, f.repo, 5, "esp32")

	// An accepted config on the handed board and one on the admin's own board.
	supportServingExec(t, f, `
		INSERT INTO device_config (board_id, version, config_json, accepted)
		VALUES ($1, 1, '{}', TRUE)`, f.boardHanded)
	supportServingExec(t, f, `
		INSERT INTO device_config (board_id, version, config_json, accepted)
		VALUES ($1, 1, '{}', TRUE)`, adminBoard)

	access, err := f.repo.Create(ctx, f.adminID, f.ownerBID, supportServingReason)
	require.NoError(t, err)

	return &supportServingFixture{
		twoOwnerFixture: f,
		accessID:        access.SupportAccessID,
		adminBoard:      adminBoard,
		adminSensor:     adminSensor,
		oldChangeID:     oldChange,
		newChangeID:     newChange,
		windowStart:     startH,
		now:             now,
		handedSensorVal: handedSensorVal,
	}
}

func supportServingSortedIDs(ids []int64) []int64 {
	out := append([]int64(nil), ids...)
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// TestSupportRead_ServedRPCsShowOnlyTargetCurrentOwnership exercises every
// served RPC under an active support access.
func TestSupportRead_ServedRPCsShowOnlyTargetCurrentOwnership(t *testing.T) {
	sf := newSupportServingFixture(t)
	f := sf.twoOwnerFixture
	ctx := supportServingAs(f, f.admin, sf.accessID)
	forbidden := []string{
		"two-owner-a-board", "two-owner-a-room", "support-serving-admin",
		supportServingOldSensorName, supportServingOldChangeName,
	}

	// Without the metadata, the same admin's request answers as if no access existed.
	noSupportCtx := f.as(f.admin)
	_, err := f.client.GetBoardDetail(noSupportCtx, &pb.GetBoardDetailRequest{BoardId: f.boardB})
	require.Equal(t, codes.NotFound, status.Code(err), "admin without support metadata must not see the target's board")

	t.Run("ListBoards", func(t *testing.T) {
		resp, err := f.client.ListBoards(ctx, &pb.ListBoardsRequest{IncludeShared: true})
		require.NoError(t, err)
		var ids []int64
		for _, b := range resp.GetBoards() {
			ids = append(ids, b.GetBoardId())
			require.Equal(t, "view", b.GetAccessLevel())
		}
		require.Equal(t, supportServingSortedIDs([]int64{f.boardB, f.boardHanded}), supportServingSortedIDs(ids))
		twoOwnerCurrentLeakFree(t, "support", protojson.Format(resp), forbidden...)
		supportServingRequireView(t, f, sf.accessID, SupportViewBoard, f.boardB, "two-owner-b-board")
		supportServingRequireView(t, f, sf.accessID, SupportViewBoard, f.boardHanded, "two-owner-handed-board")
	})

	t.Run("ListBoardsWithState", func(t *testing.T) {
		resp, err := f.client.ListBoardsWithState(ctx, &pb.ListBoardsWithStateRequest{IncludeShared: true})
		require.NoError(t, err)
		var ids []int64
		var handed *pb.BoardWithState
		for _, b := range resp.GetBoards() {
			ids = append(ids, b.GetBoardId())
			require.Nil(t, b.GetOwner(), "support view withholds owner contact")
			require.False(t, b.GetOwnedByCaller())
			require.Equal(t, "view", b.GetAccessLevel())
			if b.GetBoardId() == f.boardHanded {
				handed = b
			}
		}
		require.Equal(t, supportServingSortedIDs([]int64{f.boardB, f.boardHanded}), supportServingSortedIDs(ids))
		require.NotNil(t, handed)
		require.True(t, handed.GetLastReadingAt().AsTime().After(sf.windowStart),
			"last reading must be inside current ownership, not the previous owner's")
		twoOwnerCurrentLeakFree(t, "support", protojson.Format(resp), forbidden...)
	})

	t.Run("GetBoardDetail", func(t *testing.T) {
		resp, err := f.client.GetBoardDetail(ctx, &pb.GetBoardDetailRequest{BoardId: f.boardHanded})
		require.NoError(t, err)
		require.Len(t, resp.GetSensors(), 1)
		sd := resp.GetSensors()[0]
		require.Equal(t, f.sensorHanded, sd.GetSensorId())
		require.NotNil(t, sd.GetLatestReading())
		require.Equal(t, sf.handedSensorVal, sd.GetLatestReading().GetValue(),
			"only the current-ownership reading may be the latest")
		require.Nil(t, sd.RegionId, "a region owned by a third party is withheld")
		require.Empty(t, sd.GetRegionName())
		require.Nil(t, resp.GetOwner())
		require.False(t, resp.GetOwnedByCaller())
		require.Equal(t, "view", resp.GetAccessLevel())
		twoOwnerCurrentLeakFree(t, "support", protojson.Format(resp), forbidden...)

		for _, hidden := range []int64{f.boardA, sf.adminBoard} {
			_, err := f.client.GetBoardDetail(ctx, &pb.GetBoardDetailRequest{BoardId: hidden})
			require.Equalf(t, codes.NotFound, status.Code(err), "board %d must not be visible in support view", hidden)
		}
		supportServingRequireView(t, f, sf.accessID, SupportViewBoard, f.boardHanded, "two-owner-handed-board")
		supportServingRequireView(t, f, sf.accessID, SupportViewSensor, f.sensorHanded, "handed-probe")
	})

	t.Run("ListSensors", func(t *testing.T) {
		resp, err := f.client.ListSensors(ctx, &pb.ListSensorsRequest{IncludeShared: true})
		require.NoError(t, err)
		var ids []int64
		for _, s := range resp.GetSensors() {
			ids = append(ids, s.GetSensorId())
			require.Equal(t, "view", s.GetAccessLevel())
		}
		require.Equal(t, supportServingSortedIDs([]int64{f.sensorB, f.sensorHanded}), supportServingSortedIDs(ids))
		twoOwnerCurrentLeakFree(t, "support", protojson.Format(resp), forbidden...)
		supportServingRequireView(t, f, sf.accessID, SupportViewSensor, f.sensorB, "b-probe")
	})

	t.Run("ListSensorTypes", func(t *testing.T) {
		resp, err := f.client.ListSensorTypes(ctx, &pb.ListSensorTypesRequest{IncludeShared: true})
		require.NoError(t, err)
		require.Contains(t, resp.GetSensorTypes(), "temperature")
		twoOwnerCurrentLeakFree(t, "support", protojson.Format(resp), forbidden...)
	})

	t.Run("GetRegionTree", func(t *testing.T) {
		resp, err := f.client.GetRegionTree(ctx, &pb.GetRegionTreeRequest{})
		require.NoError(t, err)
		require.Len(t, resp.GetRegions(), 1)
		node := resp.GetRegions()[0]
		require.Equal(t, f.regionB, node.GetRegionId())
		require.Equal(t, "two-owner-b-room", node.GetName())
		require.EqualValues(t, 1, node.GetSensorCount())
		twoOwnerCurrentLeakFree(t, "support", protojson.Format(resp), forbidden...)
		supportServingRequireView(t, f, sf.accessID, SupportViewLocation, f.regionB, "two-owner-b-room")
	})

	t.Run("GetSensorReadingHistory", func(t *testing.T) {
		resp, err := f.client.GetSensorReadingHistory(ctx, &pb.GetSensorReadingHistoryRequest{
			SensorId: f.sensorHanded,
			From:     timestamppb.New(sf.windowStart.Add(-72 * time.Hour)),
			To:       timestamppb.New(sf.now.Add(time.Hour)),
		})
		require.NoError(t, err)
		require.Len(t, resp.GetPoints(), 1, "readings from before current ownership must be hidden")
		require.Equal(t, sf.handedSensorVal, resp.GetPoints()[0].GetValue())
		require.False(t, resp.GetPoints()[0].GetRecordedAt().AsTime().Before(sf.windowStart))
		supportServingRequireView(t, f, sf.accessID, SupportViewSensor, f.sensorHanded, "handed-probe")
	})

	t.Run("GetDeviceConfig", func(t *testing.T) {
		resp, err := f.client.GetDeviceConfig(ctx, &pb.GetDeviceConfigRequest{DeviceId: "two-owner-handed-board"})
		require.NoError(t, err)
		require.True(t, resp.GetFound())
		require.NotNil(t, resp.GetConfig())
		supportServingRequireView(t, f, sf.accessID, SupportViewBoard, f.boardHanded, "two-owner-handed-board")

		shared, err := f.client.GetDeviceConfig(ctx, &pb.GetDeviceConfigRequest{DeviceId: "two-owner-a-board"})
		require.NoError(t, err)
		require.False(t, shared.GetFound(), "a board shared with the target is not part of the support view")
	})

	t.Run("QueryReadings", func(t *testing.T) {
		resp, err := f.client.QueryReadings(ctx, &pb.QueryReadingsRequest{
			Filter: &pb.ReadingFilter{SensorIds: []int64{f.sensorHanded}},
			From:   timestamppb.New(sf.windowStart.Add(-72 * time.Hour)),
			To:     timestamppb.New(sf.now.Add(time.Hour)),
		})
		require.NoError(t, err)
		var points int
		for _, series := range resp.GetSeries() {
			points += len(series.GetPoints())
			for _, p := range series.GetPoints() {
				require.Equal(t, sf.handedSensorVal, p.GetAverage())
				require.False(t, p.GetTime().AsTime().Before(sf.windowStart))
			}
		}
		require.Equal(t, 1, points, "only current-ownership readings are returned")
		twoOwnerCurrentLeakFree(t, "support", protojson.Format(resp), forbidden...)
		supportServingRequireView(t, f, sf.accessID, SupportViewSensor, f.sensorHanded, "handed-probe")

		shared, err := f.client.QueryReadings(ctx, &pb.QueryReadingsRequest{
			Filter: &pb.ReadingFilter{BoardIds: []int64{f.boardA}},
			From:   timestamppb.New(sf.windowStart.Add(-72 * time.Hour)),
			To:     timestamppb.New(sf.now.Add(time.Hour)),
		})
		if err == nil {
			twoOwnerCurrentLeakFree(t, "support", protojson.Format(shared), forbidden...)
			require.Empty(t, shared.GetSeries(), "shared board content is not served by support")
		}
	})

	t.Run("GetSensorWiringHistory", func(t *testing.T) {
		resp, err := f.client.GetSensorWiringHistory(ctx, &pb.GetSensorWiringHistoryRequest{SensorId: f.sensorHanded})
		require.NoError(t, err)
		require.Len(t, resp.GetPeriods(), 1, "only wiring overlapping current ownership is returned")
		p := resp.GetPeriods()[0]
		require.EqualValues(t, 35, p.GetI2CAddress())
		require.False(t, p.GetValidFrom().AsTime().Before(sf.windowStart))
		supportServingRequireView(t, f, sf.accessID, SupportViewSensor, f.sensorHanded, "handed-probe")
	})

	t.Run("ListSensorChanges", func(t *testing.T) {
		resp, err := f.client.ListSensorChanges(ctx, &pb.ListSensorChangesRequest{BoardId: f.boardHanded})
		require.NoError(t, err)
		require.Len(t, resp.GetChanges(), 1, "changes from before current ownership must be hidden")
		require.Equal(t, sf.newChangeID, resp.GetChanges()[0].GetChangeId())
		twoOwnerCurrentLeakFree(t, "support", protojson.Format(resp), forbidden...)
		supportServingRequireView(t, f, sf.accessID, SupportViewBoard, f.boardHanded, "two-owner-handed-board")
	})

	t.Run("GetSensorChange", func(t *testing.T) {
		_, err := f.client.GetSensorChange(ctx, &pb.GetSensorChangeRequest{ChangeId: sf.oldChangeID})
		require.Equal(t, codes.NotFound, status.Code(err), "a pre-ownership change is not found")
		resp, err := f.client.GetSensorChange(ctx, &pb.GetSensorChangeRequest{ChangeId: sf.newChangeID})
		require.NoError(t, err)
		require.Equal(t, sf.newChangeID, resp.GetChange().GetChangeId())
	})

	t.Run("GetBoardSensorTimeline", func(t *testing.T) {
		resp, err := f.client.GetBoardSensorTimeline(ctx, &pb.GetBoardSensorTimelineRequest{BoardId: f.boardHanded})
		require.NoError(t, err)
		require.Len(t, resp.GetSensors(), 1)
		row := resp.GetSensors()[0]
		require.Equal(t, f.sensorHanded, row.GetSensorId())
		require.NotEmpty(t, row.GetPeriods())
		for _, p := range row.GetPeriods() {
			require.False(t, p.GetStart().AsTime().Before(sf.windowStart), "period starts inside current ownership")
			require.NotEqual(t, supportServingOldSensorName, p.GetSensorName())
			require.NotEqual(t, "two-owner-a-room", p.GetRegionName(), "third-party region name is withheld")
		}
		twoOwnerCurrentLeakFree(t, "support", protojson.Format(resp), forbidden...)
		supportServingRequireView(t, f, sf.accessID, SupportViewSensor, f.sensorHanded, "handed-probe")
	})

	t.Run("GetBoardFirmwareStatus", func(t *testing.T) {
		resp, err := f.client.GetBoardFirmwareStatus(ctx, &pb.GetBoardFirmwareStatusRequest{BoardId: f.boardHanded})
		require.NoError(t, err)
		require.False(t, resp.GetReported(), "a report from before current ownership is not reported")
		require.NotEqualValues(t, 4, resp.GetRunningBuild())

		cur, err := f.client.GetBoardFirmwareStatus(ctx, &pb.GetBoardFirmwareStatusRequest{BoardId: f.boardB})
		require.NoError(t, err)
		require.True(t, cur.GetReported())
		require.EqualValues(t, 5, cur.GetRunningBuild())
		supportServingRequireView(t, f, sf.accessID, SupportViewBoard, f.boardB, "two-owner-b-board")
	})

	t.Run("GetBoardFirmwareHistory", func(t *testing.T) {
		resp, err := f.client.GetBoardFirmwareHistory(ctx, &pb.GetBoardFirmwareHistoryRequest{BoardId: f.boardHanded})
		require.NoError(t, err)
		require.Empty(t, resp.GetReleases(), "no release history from before current ownership")

		cur, err := f.client.GetBoardFirmwareHistory(ctx, &pb.GetBoardFirmwareHistoryRequest{BoardId: f.boardB})
		require.NoError(t, err)
		require.Len(t, cur.GetReleases(), 1)
		require.EqualValues(t, 5, cur.GetReleases()[0].GetRelease().GetBuildNumber())
		require.True(t, cur.GetReleases()[0].GetRunning())
		supportServingRequireView(t, f, sf.accessID, SupportViewBoard, f.boardHanded, "two-owner-handed-board")
	})
}

// supportServingFailingRepo fails every support view record so the handler's
// record-before-data contract can be proven.
type supportServingFailingRepo struct {
	*Repository
}

func (r *supportServingFailingRepo) RecordView(context.Context, int64, SupportViewKind, int64, string) error {
	return errors.New("support view store unavailable")
}

func TestSupportRead_RefusalsEndingAndRecordFailure(t *testing.T) {
	sf := newSupportServingFixture(t)
	f := sf.twoOwnerFixture
	ctx := supportServingAs(f, f.admin, sf.accessID)

	t.Run("EveryRefusedMethodChangesNothing", func(t *testing.T) {
		before := credentialScopeSnapshot(t, f.pool)
		for name, rule := range apiAccessRules {
			if rule.Support != apiSupportRefused {
				continue
			}
			if name == "ExportReadings" {
				stream, err := f.client.ExportReadings(ctx, &pb.ExportReadingsRequest{})
				if err == nil {
					_, err = stream.Recv()
				}
				require.Equalf(t, codes.PermissionDenied, status.Code(err), "ExportReadings: %v", err)
				continue
			}
			err := f.conn.Invoke(ctx, "/leaflab.api.v1.LeafLabAPI/"+name,
				&pb.ListBoardsRequest{}, &pb.ListBoardsRequest{})
			require.Equalf(t, codes.PermissionDenied, status.Code(err), "%s: %v", name, err)
		}
		after := credentialScopeSnapshot(t, f.pool)
		require.Equal(t, before, after, "a refused support call changed the database")
	})

	t.Run("RecordFailureReturnsNoData", func(t *testing.T) {
		failing := NewLeafLabAPIServer(&supportServingFailingRepo{Repository: f.repo}, nil, slog.Default())
		direct := grpcauth.ContextWithClaims(context.Background(), &grpcauth.Claims{
			Subject:  f.admin.sub,
			ClientID: twoOwnerUIClient,
		})
		direct = metadata.NewIncomingContext(direct, metadata.Pairs(
			SupportMetadataKey, strconv.FormatInt(sf.accessID, 10)))

		resp, err := failing.ListBoards(direct, &pb.ListBoardsRequest{IncludeShared: true})
		require.Nil(t, resp, "no data may be returned when the view record fails")
		require.Equal(t, codes.Internal, status.Code(err))

		detail, err := failing.GetBoardDetail(direct, &pb.GetBoardDetailRequest{BoardId: f.boardHanded})
		require.Nil(t, detail, "no data may be returned when the view record fails")
		require.Equal(t, codes.Internal, status.Code(err))

		sensors, err := failing.ListSensors(direct, &pb.ListSensorsRequest{IncludeShared: true})
		require.Nil(t, sensors, "no data may be returned when the view record fails")
		require.Equal(t, codes.Internal, status.Code(err))

		regions, err := failing.GetRegionTree(direct, &pb.GetRegionTreeRequest{})
		require.Nil(t, regions, "no data may be returned when the view record fails")
		require.Equal(t, codes.Internal, status.Code(err))

		history, err := failing.GetSensorReadingHistory(direct, &pb.GetSensorReadingHistoryRequest{
			SensorId: f.sensorHanded,
			From:     timestamppb.New(sf.windowStart.Add(-72 * time.Hour)),
			To:       timestamppb.New(sf.now.Add(time.Hour)),
		})
		require.Nil(t, history, "no data may be returned when the view record fails")
		require.Equal(t, codes.Internal, status.Code(err))

		query, err := failing.QueryReadings(direct, &pb.QueryReadingsRequest{
			Filter: &pb.ReadingFilter{SensorIds: []int64{f.sensorHanded}},
			From:   timestamppb.New(sf.windowStart.Add(-72 * time.Hour)),
			To:     timestamppb.New(sf.now.Add(time.Hour)),
		})
		require.Nil(t, query, "no data may be returned when the view record fails")
		require.Equal(t, codes.Internal, status.Code(err))

		wiring, err := failing.GetSensorWiringHistory(direct, &pb.GetSensorWiringHistoryRequest{SensorId: f.sensorHanded})
		require.Nil(t, wiring, "no data may be returned when the view record fails")
		require.Equal(t, codes.Internal, status.Code(err))

		changes, err := failing.ListSensorChanges(direct, &pb.ListSensorChangesRequest{BoardId: f.boardHanded})
		require.Nil(t, changes, "no data may be returned when the view record fails")
		require.Equal(t, codes.Internal, status.Code(err))

		timeline, err := failing.GetBoardSensorTimeline(direct, &pb.GetBoardSensorTimelineRequest{BoardId: f.boardHanded})
		require.Nil(t, timeline, "no data may be returned when the view record fails")
		require.Equal(t, codes.Internal, status.Code(err))
	})

	t.Run("EndedAccessGivesNothingFurther", func(t *testing.T) {
		require.NoError(t, f.repo.End(f.ctx, sf.accessID, f.adminID))
		_, err := f.client.GetBoardDetail(ctx, &pb.GetBoardDetailRequest{BoardId: f.boardHanded})
		require.Equal(t, codes.NotFound, status.Code(err))
		_, err = f.client.GetSensorReadingHistory(ctx, &pb.GetSensorReadingHistoryRequest{
			SensorId: f.sensorHanded,
			From:     timestamppb.New(sf.windowStart.Add(-72 * time.Hour)),
			To:       timestamppb.New(sf.now.Add(time.Hour)),
		})
		require.Equal(t, codes.NotFound, status.Code(err))
		resp, err := f.client.ListBoards(ctx, &pb.ListBoardsRequest{IncludeShared: true})
		require.NoError(t, err)
		for _, b := range resp.GetBoards() {
			require.NotEqual(t, f.boardB, b.GetBoardId())
			require.NotEqual(t, f.boardHanded, b.GetBoardId())
		}
	})

	var expiredID int64
	require.NoError(t, f.pool.QueryRow(f.ctx, `
		INSERT INTO support_access (admin_leaflab_user_id, target_leaflab_user_id, reason, started_at)
		VALUES ($1, $2, $3, $4) RETURNING support_access_id`,
		f.adminID, f.ownerBID, supportServingReason, sf.now.Add(-2*time.Hour)).Scan(&expiredID))

	t.Run("ExpiredAccessGivesNothingFurther", func(t *testing.T) {
		expiredCtx := supportServingAs(f, f.admin, expiredID)
		_, err := f.client.GetBoardDetail(expiredCtx, &pb.GetBoardDetailRequest{BoardId: f.boardB})
		require.Equal(t, codes.NotFound, status.Code(err))
	})

	t.Run("AdminRoleLostGivesNothingFurther", func(t *testing.T) {
		lost, err := f.repo.Create(f.ctx, f.adminID, f.ownerBID, supportServingReason)
		require.NoError(t, err)
		supportServingExec(t, f, `
			UPDATE leaflab_user_role SET valid_to = NOW()
			WHERE leaflab_user_id = $1 AND role = 'admin' AND valid_to IS NULL`, f.adminID)
		lostCtx := supportServingAs(f, f.admin, lost.SupportAccessID)
		_, err = f.client.GetBoardDetail(lostCtx, &pb.GetBoardDetailRequest{BoardId: f.boardB})
		require.Equal(t, codes.NotFound, status.Code(err))
		supportServingExec(t, f, `
			INSERT INTO leaflab_user_role (leaflab_user_id, role) VALUES ($1, 'admin')`, f.adminID)
	})

	t.Run("BoardLeavingOwnershipGivesNothingFurther", func(t *testing.T) {
		left, err := f.repo.Create(f.ctx, f.adminID, f.ownerBID, supportServingReason)
		require.NoError(t, err)
		supportServingExec(t, f, `
			UPDATE board_owner_history SET valid_to = NOW()
			WHERE board_id = $1 AND leaflab_user_id = $2 AND valid_to IS NULL`,
			f.boardB, f.ownerBID)
		leftCtx := supportServingAs(f, f.admin, left.SupportAccessID)
		_, err = f.client.GetBoardDetail(leftCtx, &pb.GetBoardDetailRequest{BoardId: f.boardB})
		require.Equal(t, codes.NotFound, status.Code(err))
		// The target's other board is still served under the same access.
		_, err = f.client.GetBoardDetail(leftCtx, &pb.GetBoardDetailRequest{BoardId: f.boardHanded})
		require.NoError(t, err)
	})
}
