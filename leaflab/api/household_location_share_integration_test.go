//go:build integration

package main

// Household location shares (M17-05) against the real schema: the location
// window carried in the rule's answer, a sensor moved in and out of the shared
// location, a location reparented in and out of the shared subtree over time,
// inferred parent history never matching a reading, a previous owner's
// readings withheld, another owner's sensor in the shared location not covered,
// and summaries computed only from the visible rows.

import (
	"context"
	"encoding/csv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/whale-net/everything/leaflab/api/proto"
)

func householdLocationShareValidFrom(t *testing.T, pool *pgxpool.Pool, shareID int64) time.Time {
	t.Helper()
	var from time.Time
	require.NoError(t, pool.QueryRow(context.Background(),
		`SELECT valid_from FROM household_share WHERE household_share_id = $1`, shareID).Scan(&from))
	return from
}

// householdLocationShareBackdateShare moves a share's start back so a fixture
// can record readings inside the location window without waiting.
func householdLocationShareBackdateShare(t *testing.T, pool *pgxpool.Pool, shareID int64, from time.Time) {
	t.Helper()
	_, err := pool.Exec(context.Background(),
		`UPDATE household_share SET valid_from = $2 WHERE household_share_id = $1`, shareID, from)
	require.NoError(t, err)
}

// householdLocationShareBackdateOwnership moves the board's open ownership
// start back alongside a backdated share.
func householdLocationShareBackdateOwnership(t *testing.T, pool *pgxpool.Pool, boardID int64, from time.Time) {
	t.Helper()
	_, err := pool.Exec(context.Background(),
		`UPDATE board_owner_history SET valid_from = $2 WHERE board_id = $1 AND valid_to IS NULL`, boardID, from)
	require.NoError(t, err)
}

func householdLocationShareSeedReading(t *testing.T, pool *pgxpool.Pool, sensorID int64, value float64, at time.Time) {
	t.Helper()
	require.NoError(t, insertReadingAtCurrentPlacement(context.Background(), pool, sensorID, value, at))
}

// householdLocationShareSensor seeds a sensor on boardID and places it in
// regionID.
func householdLocationShareSensor(t *testing.T, repo *Repository, pool *pgxpool.Pool, boardID, typeID int64, name string, regionID int64) int64 {
	t.Helper()
	sensorID := seedSensor(t, pool, boardID, typeID, name)
	require.NoError(t, repo.PlaceSensor(context.Background(), sensorID, regionID))
	return sensorID
}

func householdLocationShareSensorIDs(sensors []*pb.SensorSummary) []int64 {
	out := make([]int64, 0, len(sensors))
	for _, s := range sensors {
		out = append(out, s.GetSensorId())
	}
	return out
}

func householdLocationShareHistoryValues(points []*pb.ReadingPoint) []float64 {
	out := make([]float64, 0, len(points))
	for _, p := range points {
		out = append(out, p.GetValue())
	}
	return out
}

func householdLocationShareRegionNode(nodes []*pb.RegionTreeNode, regionID int64) *pb.RegionTreeNode {
	for _, n := range nodes {
		if n.GetRegionId() == regionID {
			return n
		}
		if found := householdLocationShareRegionNode(n.GetChildren(), regionID); found != nil {
			return found
		}
	}
	return nil
}

// householdLocationShareExportRows parses a CSV export and returns its data rows.
func householdLocationShareExportRows(t *testing.T, csvText string) [][]string {
	t.Helper()
	records, err := csv.NewReader(strings.NewReader(csvText)).ReadAll()
	require.NoError(t, err)
	require.NotEmpty(t, records, "the CSV has a header row")
	return records[1:]
}

// TestHouseholdLocationShare_RealDB_RuleAnswerCarriesLocationWindow checks the
// access rule's answer for a shared location and the owner's sensor in it: the
// location window, the view-only grant, the disclosed field classes, and none
// for an outsider or a sensor moved out.
func TestHouseholdLocationShare_RealDB_RuleAnswerCarriesLocationWindow(t *testing.T) {
	s := newHouseholdShareScene(t)
	childID, err := s.repo.CreateRegion(s.ctx, "hh-loc-rule-child", &s.regionID, s.ownerID)
	require.NoError(t, err)
	otherRegion, err := s.repo.CreateRegion(s.ctx, "hh-loc-rule-elsewhere", nil, s.ownerID)
	require.NoError(t, err)

	shareID := s.shareRegion(s.regionID)
	shareFrom := householdLocationShareValidFrom(t, s.pool, shareID)
	var childRPHFrom, ownershipFrom time.Time
	require.NoError(t, s.pool.QueryRow(s.ctx, `
		SELECT valid_from FROM region_parent_history WHERE region_id = $1 AND valid_to IS NULL`, childID).Scan(&childRPHFrom))
	require.NoError(t, s.pool.QueryRow(s.ctx, `
		SELECT valid_from FROM board_owner_history WHERE board_id = $1 AND valid_to IS NULL`, s.boardID).Scan(&ownershipFrom))
	childFrom := shareFrom
	if childRPHFrom.After(childFrom) {
		childFrom = childRPHFrom
	}
	sensorFrom := shareFrom
	if ownershipFrom.After(sensorFrom) {
		sensorFrom = ownershipFrom
	}
	subtree := []int64{s.regionID, childID}

	regionAns, err := s.repo.Access(s.ctx, s.memberID, Thing{Kind: ThingRegion, ID: s.regionID})
	require.NoError(t, err)
	assert.True(t, regionAns.MaySee)
	assert.False(t, regionAns.MayChange)
	assert.Equal(t, AccessView, regionAns.Level)
	assert.Equal(t, householdShareOwnerName, regionAns.OwnerDisplayName)
	require.NotNil(t, regionAns.Grant)
	assert.Equal(t, GrantRef{Kind: GrantHouseholdLocation, ID: shareID}, *regionAns.Grant)
	assert.True(t, regionAns.Earliest.Equal(shareFrom))
	require.NotNil(t, regionAns.ReadingLimit)
	assert.ElementsMatch(t, subtree, regionAns.ReadingLimit.RegionIDs)
	assert.True(t, regionAns.ReadingLimit.From.Equal(shareFrom))
	assert.Nil(t, regionAns.ReadingLimit.To)
	for class := range friendFieldClasses() {
		assert.True(t, regionAns.Discloses(class), class)
	}
	assert.True(t, regionAns.Discloses(FieldLocation), "the shared location itself is named")
	for _, hidden := range []FieldClass{FieldConfig, FieldWiring, FieldChanges, FieldFirmware, FieldEnrolment, FieldOwnerContact} {
		assert.False(t, regionAns.Discloses(hidden), hidden)
	}

	childAns, err := s.repo.Access(s.ctx, s.memberID, Thing{Kind: ThingRegion, ID: childID})
	require.NoError(t, err)
	assert.True(t, childAns.MaySee)
	assert.Equal(t, AccessView, childAns.Level)
	require.NotNil(t, childAns.ReadingLimit)
	assert.ElementsMatch(t, subtree, childAns.ReadingLimit.RegionIDs)
	assert.True(t, childAns.ReadingLimit.From.Equal(childFrom), "a location beneath the shared one starts when it entered the subtree")

	sensorAns, err := s.repo.Access(s.ctx, s.memberID, Thing{Kind: ThingSensor, ID: s.sensorID})
	require.NoError(t, err)
	assert.True(t, sensorAns.MaySee)
	assert.False(t, sensorAns.MayChange)
	assert.Equal(t, AccessView, sensorAns.Level)
	assert.Equal(t, householdShareOwnerName, sensorAns.OwnerDisplayName)
	require.NotNil(t, sensorAns.Grant)
	assert.Equal(t, GrantRef{Kind: GrantHouseholdLocation, ID: shareID}, *sensorAns.Grant)
	require.NotNil(t, sensorAns.ReadingLimit)
	assert.ElementsMatch(t, subtree, sensorAns.ReadingLimit.RegionIDs)
	assert.True(t, sensorAns.ReadingLimit.From.Equal(sensorFrom))
	assert.Nil(t, sensorAns.ReadingLimit.To)

	// Nobody outside the household gets the location grant.
	for _, caller := range []int64{s.friendID, s.strangerID} {
		none, err := s.repo.Access(s.ctx, caller, Thing{Kind: ThingRegion, ID: s.regionID})
		require.NoError(t, err)
		assert.False(t, none.MaySee, "caller %d", caller)
		assert.Equal(t, AccessNone, none.Level)
		assert.Nil(t, none.Grant)
	}

	// Moving the sensor out ends the grant.
	require.NoError(t, s.repo.PlaceSensor(s.ctx, s.sensorID, otherRegion))
	movedAns, err := s.repo.Access(s.ctx, s.memberID, Thing{Kind: ThingSensor, ID: s.sensorID})
	require.NoError(t, err)
	assert.False(t, movedAns.MaySee)
	assert.Equal(t, AccessNone, movedAns.Level)
	assert.Nil(t, movedAns.Grant)
}

// TestHouseholdLocationShare_RealDB_SensorMovedInAndOut covers a sensor placed
// into a shared location after the share and one moved out of it: covered
// while inside, readings from elsewhere withheld, and access ended on the move
// out.
func TestHouseholdLocationShare_RealDB_SensorMovedInAndOut(t *testing.T) {
	s := newHouseholdShareScene(t)
	now := time.Now()
	base := now.Add(-48 * time.Hour)
	typeID := seedSensorType(t, s.pool, "temperature")

	shareID := s.shareRegion(s.regionID)
	householdLocationShareBackdateShare(t, s.pool, shareID, base)
	householdLocationShareBackdateOwnership(t, s.pool, s.boardID, base)
	otherRegion, err := s.repo.CreateRegion(s.ctx, "hh-loc-move-elsewhere", nil, s.ownerID)
	require.NoError(t, err)

	// A sensor placed outside the shared location first, with a reading
	// recorded there.
	mover := householdLocationShareSensor(t, s.repo, s.pool, s.boardID, typeID, "hh-loc-move-probe", otherRegion)
	householdLocationShareSeedReading(t, s.pool, mover, 4.0, now.Add(-2*time.Hour))

	// Not covered while it sits outside the shared location.
	sensors, err := s.srv.ListSensors(s.memberCtx, &pb.ListSensorsRequest{IncludeShared: true})
	require.NoError(t, err)
	assert.NotContains(t, householdLocationShareSensorIDs(sensors.GetSensors()), mover)
	_, err = s.srv.GetSensorReadingHistory(s.memberCtx, &pb.GetSensorReadingHistoryRequest{
		SensorId: mover, From: timestamppb.New(base), To: timestamppb.New(now.Add(time.Hour)),
	})
	assert.Equal(t, codes.NotFound, status.Code(err))

	// Placed into the shared location later: covered, and only the reading
	// recorded there is visible.
	require.NoError(t, s.repo.PlaceSensor(s.ctx, mover, s.regionID))
	householdLocationShareSeedReading(t, s.pool, mover, 5.0, now)
	sensors, err = s.srv.ListSensors(s.memberCtx, &pb.ListSensorsRequest{IncludeShared: true})
	require.NoError(t, err)
	row := householdShareSensorByID(t, sensors.GetSensors(), mover)
	assert.Equal(t, s.regionID, row.GetRegionId())
	assert.Equal(t, householdShareRegionName, row.GetCurrentLocationPath())
	assert.Equal(t, householdShareOwnerName, row.GetOwnerDisplayName())
	assert.Equal(t, string(AccessView), row.GetAccessLevel())
	assert.False(t, row.GetPlacedSomewhereNotShared())
	hist, err := s.srv.GetSensorReadingHistory(s.memberCtx, &pb.GetSensorReadingHistoryRequest{
		SensorId: mover, From: timestamppb.New(base), To: timestamppb.New(now.Add(time.Hour)),
	})
	require.NoError(t, err)
	assert.Equal(t, []float64{5.0}, householdLocationShareHistoryValues(hist.GetPoints()))
	assert.Equal(t, householdShareOwnerName, hist.GetOwnerDisplayName())
	assert.Equal(t, string(AccessView), hist.GetAccessLevel())

	// The original sensor is visible in the shared location, then moved out.
	origHist, err := s.srv.GetSensorReadingHistory(s.memberCtx, &pb.GetSensorReadingHistoryRequest{
		SensorId: s.sensorID, From: timestamppb.New(base), To: timestamppb.New(now.Add(time.Hour)),
	})
	require.NoError(t, err)
	assert.Equal(t, []float64{2.0}, householdLocationShareHistoryValues(origHist.GetPoints()))

	require.NoError(t, s.repo.PlaceSensor(s.ctx, s.sensorID, otherRegion))
	sensors, err = s.srv.ListSensors(s.memberCtx, &pb.ListSensorsRequest{IncludeShared: true})
	require.NoError(t, err)
	assert.NotContains(t, householdLocationShareSensorIDs(sensors.GetSensors()), s.sensorID,
		"moving a sensor out ends access to it")
	_, err = s.srv.GetSensorReadingHistory(s.memberCtx, &pb.GetSensorReadingHistoryRequest{
		SensorId: s.sensorID, From: timestamppb.New(base), To: timestamppb.New(now.Add(time.Hour)),
	})
	assert.Equal(t, codes.NotFound, status.Code(err))
	_, err = s.srv.QueryReadings(s.memberCtx, &pb.QueryReadingsRequest{
		Filter: &pb.ReadingFilter{SensorIds: []int64{s.sensorID}},
		From:   timestamppb.New(base), To: timestamppb.New(now.Add(time.Hour)),
		IncludeShared: true,
	})
	assert.Equal(t, codes.NotFound, status.Code(err), "a named sensor the caller cannot see reads as unknown")

	// Moved back in: covered again.
	require.NoError(t, s.repo.PlaceSensor(s.ctx, s.sensorID, s.regionID))
	sensors, err = s.srv.ListSensors(s.memberCtx, &pb.ListSensorsRequest{IncludeShared: true})
	require.NoError(t, err)
	assert.Contains(t, householdLocationShareSensorIDs(sensors.GetSensors()), s.sensorID)
}

// TestHouseholdLocationShare_RealDB_RegionReparentedInAndOutOfSharedSubtree
// covers a location reparented beneath the shared one and later out again:
// access starts when it enters the subtree, only readings recorded while it
// was inside are visible, and the move out ends access.
func TestHouseholdLocationShare_RealDB_RegionReparentedInAndOutOfSharedSubtree(t *testing.T) {
	s := newHouseholdShareScene(t)
	now := time.Now()
	base := now.Add(-48 * time.Hour)
	typeID := seedSensorType(t, s.pool, "temperature")
	shareID := s.shareRegion(s.regionID)
	householdLocationShareBackdateShare(t, s.pool, shareID, base)
	householdLocationShareBackdateOwnership(t, s.pool, s.boardID, base)

	relocated, err := s.repo.CreateRegion(s.ctx, "hh-loc-relocated-room", nil, s.ownerID)
	require.NoError(t, err)
	probe := householdLocationShareSensor(t, s.repo, s.pool, s.boardID, typeID, "hh-loc-relocated-probe", relocated)
	householdLocationShareSeedReading(t, s.pool, probe, 6.0, now.Add(-1*time.Hour))

	// Outside the shared subtree: not named, not listed, not readable.
	tree, err := s.srv.GetRegionTree(s.memberCtx, &pb.GetRegionTreeRequest{IncludeShared: true})
	require.NoError(t, err)
	assert.NotContains(t, protojson.Format(tree), "hh-loc-relocated-room")
	sensors, err := s.srv.ListSensors(s.memberCtx, &pb.ListSensorsRequest{IncludeShared: true})
	require.NoError(t, err)
	assert.NotContains(t, householdLocationShareSensorIDs(sensors.GetSensors()), probe)
	_, err = s.srv.GetSensorReadingHistory(s.memberCtx, &pb.GetSensorReadingHistoryRequest{
		SensorId: probe, From: timestamppb.New(base), To: timestamppb.New(now.Add(2 * time.Hour)),
	})
	assert.Equal(t, codes.NotFound, status.Code(err))

	// Reparented under the shared location.
	require.NoError(t, s.repo.ReparentRegion(s.ctx, relocated, &s.regionID))
	var reparentedAt time.Time
	require.NoError(t, s.pool.QueryRow(s.ctx, `
		SELECT valid_from FROM region_parent_history WHERE region_id = $1 AND valid_to IS NULL`, relocated).Scan(&reparentedAt))
	householdLocationShareSeedReading(t, s.pool, probe, 7.0, reparentedAt.Add(time.Second))

	tree, err = s.srv.GetRegionTree(s.memberCtx, &pb.GetRegionTreeRequest{IncludeShared: true})
	require.NoError(t, err)
	node := householdLocationShareRegionNode(tree.GetRegions(), relocated)
	require.NotNil(t, node)
	assert.Equal(t, "hh-loc-relocated-room", node.GetName())
	assert.Equal(t, householdShareOwnerName, node.GetOwnerDisplayName())
	assert.Equal(t, string(AccessView), node.GetAccessLevel())
	assert.Equal(t, householdShareRegionName+" / hh-loc-relocated-room", node.GetFullPath())
	assert.Equal(t, int64(1), node.GetInclusiveSensorCount())

	sensors, err = s.srv.ListSensors(s.memberCtx, &pb.ListSensorsRequest{IncludeShared: true})
	require.NoError(t, err)
	row := householdShareSensorByID(t, sensors.GetSensors(), probe)
	assert.Equal(t, relocated, row.GetRegionId())
	assert.Equal(t, householdShareRegionName+" / hh-loc-relocated-room", row.GetCurrentLocationPath())
	assert.Equal(t, householdShareOwnerName, row.GetOwnerDisplayName())
	assert.Equal(t, string(AccessView), row.GetAccessLevel())
	assert.False(t, row.GetPlacedSomewhereNotShared())

	// Naming the shared location itself opts the sensor in without include_shared.
	named, err := s.srv.ListSensors(s.memberCtx, &pb.ListSensorsRequest{RegionId: &relocated})
	require.NoError(t, err)
	assert.Contains(t, householdLocationShareSensorIDs(named.GetSensors()), probe)
	assert.False(t, named.GetSharedLeftOut())

	// Only the reading recorded after the location entered the shared subtree
	// is visible.
	hist, err := s.srv.GetSensorReadingHistory(s.memberCtx, &pb.GetSensorReadingHistoryRequest{
		SensorId: probe, From: timestamppb.New(base), To: timestamppb.New(now.Add(2 * time.Hour)),
	})
	require.NoError(t, err)
	assert.Equal(t, []float64{7.0}, householdLocationShareHistoryValues(hist.GetPoints()))

	// Reparented back out: access ends.
	require.NoError(t, s.repo.ReparentRegion(s.ctx, relocated, nil))
	tree, err = s.srv.GetRegionTree(s.memberCtx, &pb.GetRegionTreeRequest{IncludeShared: true})
	require.NoError(t, err)
	assert.NotContains(t, protojson.Format(tree), "hh-loc-relocated-room")
	sensors, err = s.srv.ListSensors(s.memberCtx, &pb.ListSensorsRequest{IncludeShared: true})
	require.NoError(t, err)
	assert.NotContains(t, householdLocationShareSensorIDs(sensors.GetSensors()), probe)
	_, err = s.srv.GetSensorReadingHistory(s.memberCtx, &pb.GetSensorReadingHistoryRequest{
		SensorId: probe, From: timestamppb.New(base), To: timestamppb.New(now.Add(2 * time.Hour)),
	})
	assert.Equal(t, codes.NotFound, status.Code(err))
}

// TestHouseholdLocationShare_RealDB_InferredHistoryWithheld covers a location
// under the shared one whose earlier parent history is an inferred row: the
// sensor is covered, but a reading matching only through inferred history is
// withheld on every read path.
func TestHouseholdLocationShare_RealDB_InferredHistoryWithheld(t *testing.T) {
	s := newHouseholdShareScene(t)
	now := time.Now()
	base := now.Add(-72 * time.Hour)
	mid := now.Add(-24 * time.Hour)
	typeID := seedSensorType(t, s.pool, "temperature")
	shareID := s.shareRegion(s.regionID)
	householdLocationShareBackdateShare(t, s.pool, shareID, base)
	householdLocationShareBackdateOwnership(t, s.pool, s.boardID, base)

	// A location beneath the shared one whose earlier parent history is an
	// inferred row (migration 023's shape): the recorded row starts at mid.
	inferredRegion, err := s.repo.CreateRegion(s.ctx, "hh-loc-inferred-room", &s.regionID, s.ownerID)
	require.NoError(t, err)
	_, err = s.pool.Exec(s.ctx, `
		UPDATE region_parent_history
		SET valid_from = $2, valid_to = $3, inferred = TRUE
		WHERE region_id = $1 AND valid_to IS NULL`, inferredRegion, base, mid)
	require.NoError(t, err)
	_, err = s.pool.Exec(s.ctx, `
		INSERT INTO region_parent_history (region_id, parent_region_id, valid_from, valid_to, inferred)
		VALUES ($1, $2, $3, NULL, FALSE)`, inferredRegion, s.regionID, mid)
	require.NoError(t, err)

	probe := householdLocationShareSensor(t, s.repo, s.pool, s.boardID, typeID, "hh-loc-inferred-probe", inferredRegion)
	householdLocationShareSeedReading(t, s.pool, probe, 11.0, base.Add(4*time.Hour)) // inferred interval
	householdLocationShareSeedReading(t, s.pool, probe, 12.0, mid.Add(2*time.Hour))  // recorded interval

	sensors, err := s.srv.ListSensors(s.memberCtx, &pb.ListSensorsRequest{IncludeShared: true})
	require.NoError(t, err)
	assert.Contains(t, householdLocationShareSensorIDs(sensors.GetSensors()), probe)

	hist, err := s.srv.GetSensorReadingHistory(s.memberCtx, &pb.GetSensorReadingHistoryRequest{
		SensorId: probe, From: timestamppb.New(base), To: timestamppb.New(now.Add(time.Hour)),
	})
	require.NoError(t, err)
	assert.Equal(t, []float64{12.0}, householdLocationShareHistoryValues(hist.GetPoints()),
		"a reading matching only through inferred tree history is withheld")

	query, err := s.srv.QueryReadings(s.memberCtx, &pb.QueryReadingsRequest{
		Filter: &pb.ReadingFilter{SensorIds: []int64{probe}},
		From:   timestamppb.New(base), To: timestamppb.New(now.Add(time.Hour)),
		IncludeShared: true, WholePeriod: true,
	})
	require.NoError(t, err)
	require.Len(t, query.GetSeries(), 1)
	require.Len(t, query.GetSeries()[0].GetPoints(), 1)
	pt := query.GetSeries()[0].GetPoints()[0]
	assert.Equal(t, uint32(1), pt.GetCount(), "only the recorded-history reading is counted")
	assert.InDelta(t, 12.0, pt.GetMin(), 1e-9)
	assert.InDelta(t, 12.0, pt.GetMax(), 1e-9)
	assert.InDelta(t, 12.0, pt.GetAverage(), 1e-9)
	assert.False(t, query.GetPlacementInferred())

	csvText, _, err := householdShareExport(t, s.srv, s.memberCtx, &pb.ExportReadingsRequest{
		Filter: &pb.ReadingFilter{SensorIds: []int64{probe}},
		From:   timestamppb.New(base), To: timestamppb.New(now.Add(time.Hour)),
		Format: pb.ExportFormat_EXPORT_FORMAT_CSV, IncludeShared: true,
	})
	require.NoError(t, err)
	rows := householdLocationShareExportRows(t, csvText)
	require.Len(t, rows, 1)
	assert.Equal(t, "12", rows[0][1])
	assert.Equal(t, householdShareRegionName+" / hh-loc-inferred-room", rows[0][8])
	assert.Equal(t, householdShareOwnerName, rows[0][10])
}

// TestHouseholdLocationShare_RealDB_PreviousOwnersReadingsWithheld covers a
// board handed to the location's owner: readings from the earlier ownership
// stay withheld even though they were recorded in the shared location.
func TestHouseholdLocationShare_RealDB_PreviousOwnersReadingsWithheld(t *testing.T) {
	s := newHouseholdShareScene(t)
	now := time.Now()
	handoff := now.Add(-2 * time.Hour)
	typeID := seedSensorType(t, s.pool, "temperature")

	handed := seedBoard(t, s.pool, "hh-loc-handed-board")
	_, err := s.pool.Exec(s.ctx, `
		INSERT INTO board_owner_history (board_id, leaflab_user_id, valid_from, valid_to)
		VALUES ($1, $2, $3, $4), ($1, $5, $4, NULL)`,
		handed, s.strangerID, handoff.Add(-48*time.Hour), handoff, s.ownerID)
	require.NoError(t, err)
	handedSensor := householdLocationShareSensor(t, s.repo, s.pool, handed, typeID, "hh-loc-handed-probe", s.regionID)
	householdLocationShareSeedReading(t, s.pool, handedSensor, 21.0, handoff.Add(-24*time.Hour))
	householdLocationShareSeedReading(t, s.pool, handedSensor, 22.0, handoff.Add(time.Hour))

	shareID := s.shareRegion(s.regionID)
	// Only the ownership start cuts the window here.
	householdLocationShareBackdateShare(t, s.pool, shareID, handoff.Add(-48*time.Hour))

	hist, err := s.srv.GetSensorReadingHistory(s.memberCtx, &pb.GetSensorReadingHistoryRequest{
		SensorId: handedSensor, From: timestamppb.New(handoff.Add(-48 * time.Hour)), To: timestamppb.New(now.Add(time.Hour)),
	})
	require.NoError(t, err)
	assert.Equal(t, []float64{22.0}, householdLocationShareHistoryValues(hist.GetPoints()),
		"a reading from an earlier ownership is withheld")

	query, err := s.srv.QueryReadings(s.memberCtx, &pb.QueryReadingsRequest{
		Filter: &pb.ReadingFilter{SensorIds: []int64{handedSensor}},
		From:   timestamppb.New(handoff.Add(-48 * time.Hour)), To: timestamppb.New(now.Add(time.Hour)),
		IncludeShared: true, WholePeriod: true,
	})
	require.NoError(t, err)
	require.Len(t, query.GetSeries(), 1)
	require.Len(t, query.GetSeries()[0].GetPoints(), 1)
	pt := query.GetSeries()[0].GetPoints()[0]
	assert.Equal(t, uint32(1), pt.GetCount())
	assert.InDelta(t, 22.0, pt.GetMin(), 1e-9)
	assert.InDelta(t, 22.0, pt.GetMax(), 1e-9)
}

// TestHouseholdLocationShare_RealDB_OtherOwnersSensorInLocationNotCovered
// covers another owner's sensor placed in the shared location and another
// owner's location beneath it: neither is reachable through the grant.
func TestHouseholdLocationShare_RealDB_OtherOwnersSensorInLocationNotCovered(t *testing.T) {
	s := newHouseholdShareScene(t)
	now := time.Now()
	base := now.Add(-48 * time.Hour)
	shareID := s.shareRegion(s.regionID)
	householdLocationShareBackdateShare(t, s.pool, shareID, base)
	householdLocationShareBackdateOwnership(t, s.pool, s.boardID, base)

	// Another owner's sensor placed in the shared location.
	foreignType := seedSensorType(t, s.pool, "hh-loc-humidity")
	foreignBoard := sharingIntegBoard(t, s.pool, "hh-loc-foreign-board", "Foreign Board", s.strangerID)
	foreignSensor := householdLocationShareSensor(t, s.repo, s.pool, foreignBoard, foreignType, "hh-loc-foreign-probe", s.regionID)
	householdLocationShareSeedReading(t, s.pool, foreignSensor, 31.0, now.Add(-1*time.Hour))

	// Another owner's location beneath the shared one, with its own sensor.
	foreignRegion, err := s.repo.CreateRegion(s.ctx, "hh-loc-foreign-room", &s.regionID, s.strangerID)
	require.NoError(t, err)
	foreignInner := householdLocationShareSensor(t, s.repo, s.pool, foreignBoard, foreignType, "hh-loc-foreign-inner", foreignRegion)
	householdLocationShareSeedReading(t, s.pool, foreignInner, 32.0, now.Add(-30*time.Minute))

	// The fixture is real: the foreign owner still reads their own sensors.
	own, err := s.srv.ListSensors(s.strangerCtx, &pb.ListSensorsRequest{})
	require.NoError(t, err)
	assert.Contains(t, householdLocationShareSensorIDs(own.GetSensors()), foreignSensor)
	assert.Contains(t, householdLocationShareSensorIDs(own.GetSensors()), foreignInner)

	// The member sees only the owner's sensor and location.
	sensors, err := s.srv.ListSensors(s.memberCtx, &pb.ListSensorsRequest{IncludeShared: true})
	require.NoError(t, err)
	assert.ElementsMatch(t, []int64{s.sensorID}, householdLocationShareSensorIDs(sensors.GetSensors()))

	types, err := s.srv.ListSensorTypes(s.memberCtx, &pb.ListSensorTypesRequest{IncludeShared: true})
	require.NoError(t, err)
	assert.Equal(t, []string{"temperature"}, types.GetSensorTypes())
	assert.False(t, types.GetSharedLeftOut())

	tree, err := s.srv.GetRegionTree(s.memberCtx, &pb.GetRegionTreeRequest{IncludeShared: true})
	require.NoError(t, err)
	assert.Contains(t, protojson.Format(tree), householdShareRegionName)
	assert.NotContains(t, protojson.Format(tree), "hh-loc-foreign-room")
	rootNode := householdLocationShareRegionNode(tree.GetRegions(), s.regionID)
	require.NotNil(t, rootNode)
	assert.Equal(t, int64(1), rootNode.GetInclusiveSensorCount(), "only the owner's sensor is counted")

	for _, foreignID := range []int64{foreignSensor, foreignInner} {
		_, err := s.srv.GetSensorReadingHistory(s.memberCtx, &pb.GetSensorReadingHistoryRequest{
			SensorId: foreignID, From: timestamppb.New(base), To: timestamppb.New(now.Add(time.Hour)),
		})
		assert.Equal(t, codes.NotFound, status.Code(err))
		_, err = s.srv.QueryReadings(s.memberCtx, &pb.QueryReadingsRequest{
			Filter: &pb.ReadingFilter{SensorIds: []int64{foreignID}},
			From:   timestamppb.New(base), To: timestamppb.New(now.Add(time.Hour)),
			IncludeShared: true,
		})
		assert.Equal(t, codes.NotFound, status.Code(err))
	}
	foreignRegionAns, err := s.repo.Access(s.ctx, s.memberID, Thing{Kind: ThingRegion, ID: foreignRegion})
	require.NoError(t, err)
	assert.False(t, foreignRegionAns.MaySee)

	query, err := s.srv.QueryReadings(s.memberCtx, &pb.QueryReadingsRequest{
		Filter: &pb.ReadingFilter{RegionIds: []int64{s.regionID}},
		From:   timestamppb.New(base), To: timestamppb.New(now.Add(time.Hour)), IncludeShared: true,
	})
	require.NoError(t, err)
	require.Len(t, query.GetSeries(), 1)
	assert.Equal(t, s.sensorID, query.GetSeries()[0].GetSensorId())

	csvText, _, err := householdShareExport(t, s.srv, s.memberCtx, &pb.ExportReadingsRequest{
		Filter: &pb.ReadingFilter{RegionIds: []int64{s.regionID}},
		From:   timestamppb.New(base), To: timestamppb.New(now.Add(time.Hour)),
		Format: pb.ExportFormat_EXPORT_FORMAT_CSV, IncludeShared: true,
	})
	require.NoError(t, err)
	rows := householdLocationShareExportRows(t, csvText)
	require.Len(t, rows, 1)
	assert.Equal(t, householdShareProbeName, rows[0][5])
	assert.Equal(t, householdShareOwnerName, rows[0][10])
}

// TestHouseholdLocationShare_RealDB_ReadsNarrowedToVisibleRows covers the read
// surfaces narrowing by the location window: history, chart buckets,
// QueryReadings, ExportReadings, summaries/extremes, latest values,
// ListSensors/ListSensorTypes and GetRegionTree opt-in with owner naming, and
// the disclosure refusals of a location-only grant.
func TestHouseholdLocationShare_RealDB_ReadsNarrowedToVisibleRows(t *testing.T) {
	s := newHouseholdShareScene(t)
	now := time.Now()
	base := now.Add(-24 * time.Hour)
	typeID := seedSensorType(t, s.pool, "temperature")
	shareID := s.shareRegion(s.regionID)
	householdLocationShareBackdateShare(t, s.pool, shareID, base)
	householdLocationShareBackdateOwnership(t, s.pool, s.boardID, base)
	otherRegion, err := s.repo.CreateRegion(s.ctx, "hh-loc-narrow-elsewhere", nil, s.ownerID)
	require.NoError(t, err)

	// The scene's reading at now (2.0) and one inside the window (10.0) are
	// visible; one before the window (100.0) and one recorded in an unshared
	// location (500.0) are not.
	householdLocationShareSeedReading(t, s.pool, s.sensorID, 10.0, base.Add(time.Hour))
	householdLocationShareSeedReading(t, s.pool, s.sensorID, 100.0, base.Add(-6*time.Hour))
	require.NoError(t, s.repo.PlaceSensor(s.ctx, s.sensorID, otherRegion))
	householdLocationShareSeedReading(t, s.pool, s.sensorID, 500.0, base.Add(2*time.Hour))
	require.NoError(t, s.repo.PlaceSensor(s.ctx, s.sensorID, s.regionID))

	// A sensor whose only reading is before the window: listed, never heard
	// inside it, and left out of summaries.
	stale := householdLocationShareSensor(t, s.repo, s.pool, s.boardID, typeID, "hh-loc-narrow-stale", s.regionID)
	householdLocationShareSeedReading(t, s.pool, stale, 999.0, base.Add(-6*time.Hour))

	fromPB, toPB := timestamppb.New(base.Add(-12*time.Hour)), timestamppb.New(now.Add(time.Hour))
	sharedRegionFilter := &pb.ReadingFilter{RegionIds: []int64{s.regionID}}

	// QueryReadings: summaries and extremes computed only from visible rows.
	whole, err := s.srv.QueryReadings(s.memberCtx, &pb.QueryReadingsRequest{
		Filter: sharedRegionFilter,
		From:   fromPB, To: toPB, IncludeShared: true, WholePeriod: true,
	})
	require.NoError(t, err)
	require.Len(t, whole.GetSeries(), 1)
	series := whole.GetSeries()[0]
	assert.Equal(t, s.sensorID, series.GetSensorId())
	assert.Equal(t, householdShareBoardName, series.GetBoardName())
	assert.Equal(t, householdShareOwnerName, series.GetOwnerDisplayName())
	assert.Equal(t, string(AccessView), series.GetAccessLevel())
	assert.Equal(t, []string{householdShareRegionName}, series.GetLocationPaths())
	require.Len(t, series.GetPoints(), 1)
	pt := series.GetPoints()[0]
	assert.Equal(t, uint32(2), pt.GetCount())
	assert.InDelta(t, 6.0, pt.GetAverage(), 1e-9)
	assert.InDelta(t, 2.0, pt.GetMin(), 1e-9)
	assert.InDelta(t, 10.0, pt.GetMax(), 1e-9)
	assert.Equal(t, householdShareOwnerName, pt.GetMinOwnerDisplayName())
	assert.Equal(t, householdShareOwnerName, pt.GetMaxOwnerDisplayName())
	require.Len(t, whole.GetOwners(), 1)
	assert.Equal(t, householdShareOwnerName, whole.GetOwners()[0].GetOwnerDisplayName())
	assert.Equal(t, string(AccessView), whole.GetOwners()[0].GetAccessLevel())
	assert.False(t, whole.GetSharedLeftOut())
	assert.NotContains(t, protojson.Format(whole), householdShareOwnerEmail)

	// Chart buckets: the same two rows and nothing else.
	bucketed, err := s.srv.QueryReadings(s.memberCtx, &pb.QueryReadingsRequest{
		Filter: sharedRegionFilter,
		From:   fromPB, To: toPB, IncludeShared: true,
		BucketWidth: durationpb.New(time.Hour), TimeZone: "UTC",
	})
	require.NoError(t, err)
	require.Len(t, bucketed.GetSeries(), 1)
	var counts uint32
	var minValue, maxValue float64
	for _, p := range bucketed.GetSeries()[0].GetPoints() {
		counts += p.GetCount()
		if p.GetCount() == 0 {
			continue
		}
		if minValue == 0 || p.GetMin() < minValue {
			minValue = p.GetMin()
		}
		if p.GetMax() > maxValue {
			maxValue = p.GetMax()
		}
	}
	assert.Equal(t, uint32(2), counts)
	assert.InDelta(t, 2.0, minValue, 1e-9)
	assert.InDelta(t, 10.0, maxValue, 1e-9)

	// History: the same two readings, owner name and view level.
	hist, err := s.srv.GetSensorReadingHistory(s.memberCtx, &pb.GetSensorReadingHistoryRequest{
		SensorId: s.sensorID, From: fromPB, To: toPB,
	})
	require.NoError(t, err)
	assert.ElementsMatch(t, []float64{10.0, 2.0}, householdLocationShareHistoryValues(hist.GetPoints()))
	assert.Equal(t, householdShareOwnerName, hist.GetOwnerDisplayName())
	assert.Equal(t, string(AccessView), hist.GetAccessLevel())

	// ExportReadings: the same two rows, naming the owner and the shared location.
	csvText, _, err := householdShareExport(t, s.srv, s.memberCtx, &pb.ExportReadingsRequest{
		Filter: sharedRegionFilter,
		From:   fromPB, To: toPB, Format: pb.ExportFormat_EXPORT_FORMAT_CSV, IncludeShared: true,
	})
	require.NoError(t, err)
	rows := householdLocationShareExportRows(t, csvText)
	require.Len(t, rows, 2)
	values := []string{rows[0][1], rows[1][1]}
	assert.ElementsMatch(t, []string{"2", "10"}, values)
	for _, row := range rows {
		assert.Equal(t, householdShareRegionName, row[8])
		assert.Equal(t, householdShareOwnerName, row[10])
	}

	// ListSensors: opt-in, named shared location, latest value narrowed.
	sensorsOmitted, err := s.srv.ListSensors(s.memberCtx, &pb.ListSensorsRequest{})
	require.NoError(t, err)
	assert.Empty(t, sensorsOmitted.GetSensors())
	assert.True(t, sensorsOmitted.GetSharedLeftOut())

	sensors, err := s.srv.ListSensors(s.memberCtx, &pb.ListSensorsRequest{IncludeShared: true})
	require.NoError(t, err)
	assert.ElementsMatch(t, []int64{s.sensorID, stale}, householdLocationShareSensorIDs(sensors.GetSensors()))
	live := householdShareSensorByID(t, sensors.GetSensors(), s.sensorID)
	assert.Equal(t, s.regionID, live.GetRegionId())
	assert.Equal(t, householdShareRegionName, live.GetCurrentLocationPath())
	assert.Equal(t, householdShareOwnerName, live.GetOwnerDisplayName())
	assert.Equal(t, string(AccessView), live.GetAccessLevel())
	assert.False(t, live.GetPlacedSomewhereNotShared())
	require.NotNil(t, live.GetLastHeard())
	quiet := householdShareSensorByID(t, sensors.GetSensors(), stale)
	assert.Nil(t, quiet.GetLastHeard(), "a latest value before the window is not disclosed")
	assert.NotContains(t, protojson.Format(sensors), householdShareOwnerEmail)

	// ListSensorTypes: opt-in with left-out, owner's type only.
	typesOmitted, err := s.srv.ListSensorTypes(s.memberCtx, &pb.ListSensorTypesRequest{})
	require.NoError(t, err)
	assert.Empty(t, typesOmitted.GetSensorTypes())
	assert.True(t, typesOmitted.GetSharedLeftOut())
	types, err := s.srv.ListSensorTypes(s.memberCtx, &pb.ListSensorTypesRequest{IncludeShared: true})
	require.NoError(t, err)
	assert.Equal(t, []string{"temperature"}, types.GetSensorTypes())

	// GetRegionTree: own-only by default with left-out, include_shared adds the
	// shared location with view access and owner naming, a named shared root
	// opts in by itself.
	treeOmitted, err := s.srv.GetRegionTree(s.memberCtx, &pb.GetRegionTreeRequest{})
	require.NoError(t, err)
	assert.Empty(t, treeOmitted.GetRegions())
	assert.True(t, treeOmitted.GetSharedLeftOut())
	tree, err := s.srv.GetRegionTree(s.memberCtx, &pb.GetRegionTreeRequest{IncludeShared: true})
	require.NoError(t, err)
	assert.False(t, tree.GetSharedLeftOut())
	rootNode := householdLocationShareRegionNode(tree.GetRegions(), s.regionID)
	require.NotNil(t, rootNode)
	assert.Equal(t, householdShareRegionName, rootNode.GetName())
	assert.Equal(t, householdShareRegionName, rootNode.GetFullPath())
	assert.Equal(t, householdShareOwnerName, rootNode.GetOwnerDisplayName())
	assert.Equal(t, string(AccessView), rootNode.GetAccessLevel())
	assert.Equal(t, int64(2), rootNode.GetInclusiveSensorCount(), "both the owner's sensors are counted")
	drilled, err := s.srv.GetRegionTree(s.memberCtx, &pb.GetRegionTreeRequest{RootRegionId: s.regionID})
	require.NoError(t, err)
	assert.False(t, drilled.GetSharedLeftOut(), "naming the shared location needs no include_shared")
	assert.NotNil(t, householdLocationShareRegionNode(drilled.GetRegions(), s.regionID))

	// Nothing beyond the friend disclosure is served for a location-only grant.
	detail, err := s.srv.GetBoardDetail(s.memberCtx, &pb.GetBoardDetailRequest{BoardId: s.boardID})
	assert.Equal(t, codes.NotFound, status.Code(err), detail)
	timeline, err := s.srv.GetBoardSensorTimeline(s.memberCtx, &pb.GetBoardSensorTimelineRequest{BoardId: s.boardID})
	assert.Equal(t, codes.NotFound, status.Code(err), timeline)
	_, err = s.srv.GetSensorWiringHistory(s.memberCtx, &pb.GetSensorWiringHistoryRequest{SensorId: s.sensorID})
	assert.Equal(t, codes.NotFound, status.Code(err))
	_, err = s.srv.ListSensorChanges(s.memberCtx, &pb.ListSensorChangesRequest{BoardId: s.boardID})
	assert.Equal(t, codes.NotFound, status.Code(err))
	_, err = s.srv.GetBoardFirmwareStatus(s.memberCtx, &pb.GetBoardFirmwareStatusRequest{BoardId: s.boardID})
	assert.Equal(t, codes.NotFound, status.Code(err))
	config, err := s.srv.GetDeviceConfig(s.memberCtx, &pb.GetDeviceConfigRequest{DeviceId: householdShareDevice})
	require.NoError(t, err)
	assert.False(t, config.GetFound())
	boards, err := s.srv.ListBoardsWithState(s.memberCtx, &pb.ListBoardsWithStateRequest{IncludeShared: true})
	require.NoError(t, err)
	assert.Empty(t, boards.GetBoards(), "a location share names no boards")
}

// TestHouseholdLocationShare_RealDB_CombinedWithBoardShareGetsWiderView covers
// a household board share alongside a location share: the caller gets the
// wider board view, and the location shared to the household is named on that
// board.
func TestHouseholdLocationShare_RealDB_CombinedWithBoardShareGetsWiderView(t *testing.T) {
	s := newHouseholdShareScene(t)
	now := time.Now()
	s.shareBoard(s.boardID)
	shareID := s.shareRegion(s.regionID)
	householdLocationShareBackdateShare(t, s.pool, shareID, now.Add(-48*time.Hour))

	detail, err := s.srv.GetBoardDetail(s.memberCtx, &pb.GetBoardDetailRequest{BoardId: s.boardID})
	require.NoError(t, err)
	require.NotNil(t, detail.RecordedRegionId)
	assert.Equal(t, householdShareRegionName, detail.GetRecordedRegionName())
	assert.False(t, detail.GetPlacedSomewhereNotShared())
	require.Len(t, detail.GetSensors(), 1)
	sd := detail.GetSensors()[0]
	require.NotNil(t, sd.RegionId)
	assert.Equal(t, householdShareRegionName, sd.GetRegionName())
	assert.False(t, sd.GetPlacedSomewhereNotShared())
	assert.Equal(t, householdShareSensorAddress, sd.GetI2CAddress(), "the household board grant still shows wiring")
	require.NotNil(t, sd.GetLatestReading())

	sensors, err := s.srv.ListSensors(s.memberCtx, &pb.ListSensorsRequest{IncludeShared: true})
	require.NoError(t, err)
	row := householdShareSensorByID(t, sensors.GetSensors(), s.sensorID)
	assert.Equal(t, s.regionID, row.GetRegionId())
	assert.Equal(t, householdShareRegionName, row.GetCurrentLocationPath())
	assert.Equal(t, householdShareOwnerName, row.GetOwnerDisplayName())
	assert.Equal(t, string(AccessChange), row.GetAccessLevel(), "the household board grant gives the wider help-run level")
	assert.False(t, row.GetPlacedSomewhereNotShared())

	timeline, err := s.srv.GetBoardSensorTimeline(s.memberCtx, &pb.GetBoardSensorTimelineRequest{BoardId: s.boardID})
	require.NoError(t, err)
	assert.Equal(t, householdShareOwnerName, timeline.GetOwnerDisplayName())
	assert.Equal(t, string(AccessChange), timeline.GetAccessLevel())
	require.Len(t, timeline.GetSensors(), 1)
	assert.Equal(t, householdShareRegionName, timeline.GetSensors()[0].GetRegionName())
	assert.Contains(t, protojson.Format(timeline), householdShareRegionName)

	tree, err := s.srv.GetRegionTree(s.memberCtx, &pb.GetRegionTreeRequest{IncludeShared: true})
	require.NoError(t, err)
	node := householdLocationShareRegionNode(tree.GetRegions(), s.regionID)
	require.NotNil(t, node)
	assert.Equal(t, string(AccessView), node.GetAccessLevel())

	// The own-only default leaves the shared board and location out and says so.
	omitted, err := s.srv.QueryReadings(s.memberCtx, &pb.QueryReadingsRequest{
		Filter: &pb.ReadingFilter{SensorTypes: []string{"temperature"}},
		From:   timestamppb.New(now.Add(-72 * time.Hour)), To: timestamppb.New(now.Add(time.Hour)),
	})
	require.NoError(t, err)
	assert.Empty(t, omitted.GetSeries())
	assert.True(t, omitted.GetSharedLeftOut())
	csvText, chunks, err := householdShareExport(t, s.srv, s.memberCtx, &pb.ExportReadingsRequest{
		Filter: &pb.ReadingFilter{SensorTypes: []string{"temperature"}},
		From:   timestamppb.New(now.Add(-72 * time.Hour)), To: timestamppb.New(now.Add(time.Hour)),
		Format: pb.ExportFormat_EXPORT_FORMAT_CSV,
	})
	require.NoError(t, err)
	assert.Empty(t, householdLocationShareExportRows(t, csvText))
	require.NotEmpty(t, chunks)
	assert.True(t, chunks[0].GetSharedLeftOut())
}

// TestHouseholdLocationShare_RealDB_SensorTypeFilterReachesLocationSensor
// covers a sensor-type filter for a caller whose only visible sensor of that
// type is reached through a household location share: the type ListSensorTypes
// names must be accepted by QueryReadings and ExportReadings.
func TestHouseholdLocationShare_RealDB_SensorTypeFilterReachesLocationSensor(t *testing.T) {
	s := newHouseholdShareScene(t)
	now := time.Now()
	base := now.Add(-48 * time.Hour)
	// A distinct type keeps the probe the only visible sensor of it: the scene's
	// own sensor is also temperature and also sits in the shared location.
	typeID := seedSensorType(t, s.pool, "pressure")
	shareID := s.shareRegion(s.regionID)
	householdLocationShareBackdateShare(t, s.pool, shareID, base)
	householdLocationShareBackdateOwnership(t, s.pool, s.boardID, base)
	probe := householdLocationShareSensor(t, s.repo, s.pool, s.boardID, typeID, "hh-loc-filter-probe", s.regionID)
	householdLocationShareSeedReading(t, s.pool, probe, 8.0, now.Add(-1*time.Hour))

	types, err := s.srv.ListSensorTypes(s.memberCtx, &pb.ListSensorTypesRequest{IncludeShared: true})
	require.NoError(t, err)
	require.Equal(t, []string{"pressure", "temperature"}, types.GetSensorTypes())

	query, err := s.srv.QueryReadings(s.memberCtx, &pb.QueryReadingsRequest{
		Filter: &pb.ReadingFilter{SensorTypes: []string{"pressure"}},
		From:   timestamppb.New(base), To: timestamppb.New(now.Add(time.Hour)),
		IncludeShared: true,
	})
	require.NoError(t, err, "a type ListSensorTypes names must be accepted as a filter")
	require.Len(t, query.GetSeries(), 1)
	assert.Equal(t, probe, query.GetSeries()[0].GetSensorId())

	csvText, _, err := householdShareExport(t, s.srv, s.memberCtx, &pb.ExportReadingsRequest{
		Filter: &pb.ReadingFilter{SensorTypes: []string{"pressure"}},
		From:   timestamppb.New(base), To: timestamppb.New(now.Add(time.Hour)),
		Format: pb.ExportFormat_EXPORT_FORMAT_CSV, IncludeShared: true,
	})
	require.NoError(t, err, "a type ListSensorTypes names must be accepted as a filter")
	rows := householdLocationShareExportRows(t, csvText)
	require.Len(t, rows, 1)
	assert.Equal(t, "8", rows[0][1])
}

// TestHouseholdLocationShare_RealDB_ExportNamedLocationSensor covers an export
// naming a sensor the caller reaches only through a household location share:
// it succeeds and carries only the visible rows.
func TestHouseholdLocationShare_RealDB_ExportNamedLocationSensor(t *testing.T) {
	s := newHouseholdShareScene(t)
	now := time.Now()
	base := now.Add(-24 * time.Hour)
	shareID := s.shareRegion(s.regionID)
	householdLocationShareBackdateShare(t, s.pool, shareID, base)
	householdLocationShareBackdateOwnership(t, s.pool, s.boardID, base)
	householdLocationShareSeedReading(t, s.pool, s.sensorID, 9.0, base.Add(-6*time.Hour))
	householdLocationShareSeedReading(t, s.pool, s.sensorID, 7.0, base.Add(time.Hour))

	csvText, _, err := householdShareExport(t, s.srv, s.memberCtx, &pb.ExportReadingsRequest{
		Filter: &pb.ReadingFilter{SensorIds: []int64{s.sensorID}},
		From:   timestamppb.New(base.Add(-12 * time.Hour)), To: timestamppb.New(now.Add(time.Hour)),
		Format: pb.ExportFormat_EXPORT_FORMAT_CSV,
	})
	require.NoError(t, err, "naming a sensor the caller reaches through a location share must export it")
	rows := householdLocationShareExportRows(t, csvText)
	require.Len(t, rows, 2)
	assert.ElementsMatch(t, []string{"2", "7"}, []string{rows[0][1], rows[1][1]})
	for _, row := range rows {
		assert.Equal(t, householdShareRegionName, row[8])
		assert.Equal(t, householdShareOwnerName, row[10])
	}
}

// TestHouseholdLocationShare_RealDB_OwnerOwnShareKeepsOwnedAccess covers an
// owner who shares their own location with their household: owned access wins
// over the household location grant, so the location stays named and
// changeable on every read and write path and the board timeline keeps the
// owner's own placement from before the share, while the household still gets
// the view-only grant.
func TestHouseholdLocationShare_RealDB_OwnerOwnShareKeepsOwnedAccess(t *testing.T) {
	s := newHouseholdShareScene(t)
	base := time.Now().Add(-24 * time.Hour)
	placedAt := base.Add(time.Hour)
	householdLocationShareBackdateOwnership(t, s.pool, s.boardID, base)
	_, err := s.pool.Exec(s.ctx, `UPDATE sensor SET registered_at = $2 WHERE sensor_id = $1`, s.sensorID, base)
	require.NoError(t, err)
	_, err = s.pool.Exec(s.ctx, `UPDATE sensor_name_history SET valid_from = $2 WHERE sensor_id = $1 AND valid_to IS NULL`, s.sensorID, base)
	require.NoError(t, err)
	_, err = s.pool.Exec(s.ctx, `UPDATE sensor_region_history SET valid_from = $2 WHERE sensor_id = $1 AND valid_to IS NULL`, s.sensorID, placedAt)
	require.NoError(t, err)
	s.shareRegion(s.regionID)

	// The rule still answers the owner's own location with owned access.
	ownAns, err := s.repo.Access(s.ctx, s.ownerID, Thing{Kind: ThingRegion, ID: s.regionID})
	require.NoError(t, err)
	assert.True(t, ownAns.MayChange)
	assert.Equal(t, AccessChange, ownAns.Level)
	require.NotNil(t, ownAns.Grant)
	assert.Equal(t, GrantOwner, ownAns.Grant.Kind)

	ownerRegions, err := s.repo.ListVisibleRegions(s.ctx, s.ownerID)
	require.NoError(t, err)
	own, ok := ownerRegions[s.regionID]
	require.True(t, ok)
	assert.False(t, own.Shared, "owned access wins over the household location grant")
	assert.Equal(t, AccessChange, own.AccessLevel)
	assert.True(t, own.HistoryFrom.IsZero())

	// GetRegionTree names the owner's own location without include_shared.
	tree, err := s.srv.GetRegionTree(s.ownerCtx, &pb.GetRegionTreeRequest{})
	require.NoError(t, err)
	assert.False(t, tree.GetSharedLeftOut())
	node := householdLocationShareRegionNode(tree.GetRegions(), s.regionID)
	require.NotNil(t, node)
	assert.Equal(t, string(AccessChange), node.GetAccessLevel())
	assert.Equal(t, householdShareRegionName, node.GetFullPath())

	// The household still sees the same location view-only.
	memberTree, err := s.srv.GetRegionTree(s.memberCtx, &pb.GetRegionTreeRequest{IncludeShared: true})
	require.NoError(t, err)
	memberNode := householdLocationShareRegionNode(memberTree.GetRegions(), s.regionID)
	require.NotNil(t, memberNode)
	assert.Equal(t, string(AccessView), memberNode.GetAccessLevel())

	// The board timeline keeps the owner's own placement from before the share.
	timeline, err := s.srv.GetBoardSensorTimeline(s.ownerCtx, &pb.GetBoardSensorTimelineRequest{BoardId: s.boardID})
	require.NoError(t, err)
	require.Len(t, timeline.GetSensors(), 1)
	var placed *pb.SensorTimelinePeriod
	for _, p := range timeline.GetSensors()[0].GetPeriods() {
		if p.GetRegionName() == householdShareRegionName {
			placed = p
			break
		}
	}
	require.NotNil(t, placed, "the owner's placed period names the location")
	assert.WithinDuration(t, placedAt, placed.GetStart().AsTime(), time.Millisecond,
		"own placement is not clipped to the share start")

	// Every write path naming the owner's own shared location still resolves it.
	_, err = s.srv.CreateRegion(s.ownerCtx, &pb.CreateRegionRequest{Name: "hh-loc-owner-child", ParentRegionId: s.regionID})
	require.NoError(t, err)
	elsewhere, err := s.srv.CreateRegion(s.ownerCtx, &pb.CreateRegionRequest{Name: "hh-loc-owner-elsewhere"})
	require.NoError(t, err)
	require.NotZero(t, elsewhere.GetRegionId())
	_, err = s.srv.SetBoardRegion(s.ownerCtx, &pb.SetBoardRegionRequest{BoardId: s.boardID, RegionId: &elsewhere.RegionId})
	require.NoError(t, err)
	_, err = s.srv.SetBoardRegion(s.ownerCtx, &pb.SetBoardRegionRequest{BoardId: s.boardID, RegionId: &s.regionID})
	require.NoError(t, err)
	_, err = s.srv.ReparentRegion(s.ownerCtx, &pb.ReparentRegionRequest{RegionId: elsewhere.RegionId, ParentRegionId: s.regionID})
	require.NoError(t, err)
	_, err = s.srv.RenameRegion(s.ownerCtx, &pb.RenameRegionRequest{RegionId: s.regionID, Name: "hh-share-room-renamed"})
	require.NoError(t, err)
}

// TestHouseholdLocationShare_RealDB_ListSensorsLastHeardStaysInSharedLocation
// covers a sensor heard in an unshared location after its last reading inside
// the shared one: ListSensors reports only the latest reading recorded in the
// shared location, never the later time from elsewhere.
func TestHouseholdLocationShare_RealDB_ListSensorsLastHeardStaysInSharedLocation(t *testing.T) {
	s := newHouseholdShareScene(t)
	now := time.Now()
	base := now.Add(-24 * time.Hour)
	typeID := seedSensorType(t, s.pool, "temperature")
	shareID := s.shareRegion(s.regionID)
	householdLocationShareBackdateShare(t, s.pool, shareID, base)
	householdLocationShareBackdateOwnership(t, s.pool, s.boardID, base)
	otherRegion, err := s.repo.CreateRegion(s.ctx, "hh-loc-lastheard-elsewhere", nil, s.ownerID)
	require.NoError(t, err)

	probe := householdLocationShareSensor(t, s.repo, s.pool, s.boardID, typeID, "hh-loc-lastheard-probe", s.regionID)
	insideAt := base.Add(time.Hour)
	householdLocationShareSeedReading(t, s.pool, probe, 10.0, insideAt)
	require.NoError(t, s.repo.PlaceSensor(s.ctx, probe, otherRegion))
	householdLocationShareSeedReading(t, s.pool, probe, 500.0, base.Add(2*time.Hour))
	require.NoError(t, s.repo.PlaceSensor(s.ctx, probe, s.regionID))

	sensors, err := s.srv.ListSensors(s.memberCtx, &pb.ListSensorsRequest{IncludeShared: true})
	require.NoError(t, err)
	row := householdShareSensorByID(t, sensors.GetSensors(), probe)
	assert.Equal(t, s.regionID, row.GetRegionId())
	require.NotNil(t, row.GetLastHeard())
	assert.WithinDuration(t, insideAt, row.GetLastHeard().AsTime(), time.Millisecond,
		"last heard is the latest reading inside the shared location, not elsewhere")
}
