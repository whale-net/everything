package main

import (
	"bytes"
	"encoding/csv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/whale-net/everything/leaflab/api/proto"
)

// exportFakeRowVisible mirrors the SQL visibility rules: a row is emitted only from a
// visible board, at or after that board's history start, and never from a hidden sensor.
func exportFakeRowVisible(params exportQueryParams, r ExportRow) bool {
	var board *VisibleBoard
	for i := range params.VisibleBoards {
		if params.VisibleBoards[i].BoardID == r.BoardID {
			board = &params.VisibleBoards[i]
			break
		}
	}
	if board == nil || !board.Sees(r.RecordedAt) {
		return false
	}
	for _, id := range params.HiddenSensorIDs {
		if id == r.SensorID {
			return false
		}
	}
	return true
}

// exportOwnerNow is the export start time; exportOwnerFrom..exportOwnerTo sits wholly before it.
var (
	exportOwnerFrom = time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	exportOwnerTo   = exportOwnerFrom.Add(time.Hour)
	exportOwnerNow  = exportOwnerFrom.Add(2 * time.Hour)
)

// exportOwnerFixture: user 1 owns board 10 (sensor 1, temperature) and region 100;
// user 2 owns board 20 (sensor 2, humidity) and region 200; user 3 is an admin owning nothing.
func exportOwnerFixture(t *testing.T) *exportFakeRepo {
	t.Helper()
	repo := newExportFakeRepo()
	repo.admins[3] = true
	repo.sensors[2] = querySensor{SensorID: 2, BoardID: 20, BoardName: "theirs-board", Name: "Hum B", SensorType: "humidity", Unit: "pct"}
	repo.knownBoards[20] = struct{}{}
	repo.knownTypes["humidity"] = struct{}{}
	repo.boardOwners = map[int64]int64{10: 1, 20: 2}
	repo.regionRows[200] = ownedRegionRow{RegionID: 200, Name: "Cellar"}
	repo.regionOwners = map[int64]int64{100: 1, 200: 2}
	repo.rows = []ExportRow{
		{RecordedAt: exportOwnerFrom.Add(10 * time.Minute), Value: 1, Unit: "C", SensorType: "temperature", SensorID: 1, SensorName: "Temp A", BoardID: 10, BoardName: "bench-board", OwnerDisplayName: "Owner One"},
		{RecordedAt: exportOwnerFrom.Add(20 * time.Minute), Value: 3, Unit: "pct", SensorType: "humidity", SensorID: 2, SensorName: "Hum B", BoardID: 20, BoardName: "theirs-board", OwnerDisplayName: "Owner Two"},
		{RecordedAt: exportOwnerFrom.Add(40 * time.Minute), Value: 2, Unit: "C", SensorType: "temperature", SensorID: 1, SensorName: "Temp A", BoardID: 10, BoardName: "bench-board", OwnerDisplayName: "Owner One"},
	}
	return repo
}

func exportOwnerReq(filter *pb.ReadingFilter) *pb.ExportReadingsRequest {
	return &pb.ExportReadingsRequest{
		Filter: filter,
		From:   timestamppb.New(exportOwnerFrom),
		To:     timestamppb.New(exportOwnerTo),
		Format: pb.ExportFormat_EXPORT_FORMAT_CSV,
	}
}

// runOwnerExport runs an export as sub and returns the stream, which is empty on refusal.
func runOwnerExport(t *testing.T, repo *exportFakeRepo, sub string, req *pb.ExportReadingsRequest) (*fakeExportStream, error) {
	t.Helper()
	srv := newExportTestServer(repo, exportOwnerNow)
	stream := newFakeExportStream(exportAuthCtx(sub))
	err := srv.ExportReadings(req, stream)
	return stream, err
}

// Each named id another owner holds gets the same NotFound as a missing id, and is audited invalid.
func TestExportReadings_OtherOwnersNamedIDsNotFound(t *testing.T) {
	cases := []struct {
		name   string
		filter *pb.ReadingFilter
		want   string
	}{
		{"other owner's sensor", &pb.ReadingFilter{SensorIds: []int64{2}}, "sensor 2 not found"},
		{"owned sensor with other owner's sensor", &pb.ReadingFilter{SensorIds: []int64{1, 2}}, "sensor 2 not found"},
		{"other owner's board", &pb.ReadingFilter{BoardIds: []int64{20}}, "board 20 not found"},
		{"owned board with other owner's board", &pb.ReadingFilter{BoardIds: []int64{10, 20}}, "board 20 not found"},
		{"other owner's region", &pb.ReadingFilter{RegionIds: []int64{200}}, "region 200 not found"},
		{"sensor type only another owner has", &pb.ReadingFilter{SensorTypes: []string{"humidity"}}, `sensor type "humidity" not found`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := exportOwnerFixture(t)
			stream, err := runOwnerExport(t, repo, "user-sub-1", exportOwnerReq(tc.filter))
			require.Error(t, err)
			assert.Equal(t, codes.NotFound, status.Code(err))
			assert.Contains(t, err.Error(), tc.want)
			assert.Empty(t, stream.chunks)
			audits := repo.auditEntries()
			require.Len(t, audits, 1)
			assert.Equal(t, "invalid", audits[0].Outcome)
		})
	}
}

// A type only another owner has is refused exactly like a type nobody has.
func TestExportReadings_OtherOwnersTypeLikeUnknownType(t *testing.T) {
	repo := exportOwnerFixture(t)
	_, otherErr := runOwnerExport(t, repo, "user-sub-1", exportOwnerReq(&pb.ReadingFilter{SensorTypes: []string{"humidity"}}))
	_, unknownErr := runOwnerExport(t, repo, "user-sub-1", exportOwnerReq(&pb.ReadingFilter{SensorTypes: []string{"barometric"}}))
	require.Error(t, otherErr)
	require.Error(t, unknownErr)
	assert.Equal(t, status.Code(unknownErr), status.Code(otherErr))
	assert.Equal(t, `sensor type "humidity" not found`, status.Convert(otherErr).Message())
	assert.Equal(t, `sensor type "barometric" not found`, status.Convert(unknownErr).Message())
}

// An admin who does not own the sensor, board or region gets NotFound like anyone else.
func TestExportReadings_AdminNonOwnerRefused(t *testing.T) {
	repo := exportOwnerFixture(t)
	for _, filter := range []*pb.ReadingFilter{
		{SensorIds: []int64{1}},
		{BoardIds: []int64{10}},
		{RegionIds: []int64{100}},
	} {
		stream, err := runOwnerExport(t, repo, "user-sub-3", exportOwnerReq(filter))
		require.Error(t, err)
		assert.Equal(t, codes.NotFound, status.Code(err))
		assert.Empty(t, stream.chunks)
	}
}

// A valid sign-in with no leaflab_user row sees nothing: every named id is NotFound.
func TestExportReadings_UnknownAccountNamedIDsNotFound(t *testing.T) {
	repo := exportOwnerFixture(t)
	for _, filter := range []*pb.ReadingFilter{
		{SensorIds: []int64{1}},
		{BoardIds: []int64{10}},
		{RegionIds: []int64{100}},
		{SensorTypes: []string{"temperature"}},
	} {
		_, err := runOwnerExport(t, repo, "export-stranger", exportOwnerReq(filter))
		require.Error(t, err)
		assert.Equal(t, codes.NotFound, status.Code(err))
	}
}

// A hidden sensor is NotFound when named, and its readings are not exported when reached by a board.
func TestExportReadings_HiddenSensorExcluded(t *testing.T) {
	repo := exportOwnerFixture(t)
	repo.hiddenSensors = map[int64]bool{1: true}

	_, err := runOwnerExport(t, repo, "user-sub-1", exportOwnerReq(&pb.ReadingFilter{SensorIds: []int64{1}}))
	assert.Equal(t, codes.NotFound, status.Code(err))

	stream, err := runOwnerExport(t, repo, "user-sub-1", exportOwnerReq(&pb.ReadingFilter{BoardIds: []int64{10}}))
	require.NoError(t, err)
	assert.Equal(t, int64(0), stream.totalRowCount())
	assert.Equal(t, []int64{1}, repo.lastParams.HiddenSensorIDs)
}

// Each owner exports only their own board's rows.
func TestExportReadings_TwoOwnersEachSeeOwnRows(t *testing.T) {
	repo := exportOwnerFixture(t)

	stream, err := runOwnerExport(t, repo, "user-sub-1", exportOwnerReq(&pb.ReadingFilter{SensorTypes: []string{"temperature"}}))
	require.NoError(t, err)
	assert.Equal(t, int64(2), stream.totalRowCount())

	stream, err = runOwnerExport(t, repo, "user-sub-2", exportOwnerReq(&pb.ReadingFilter{BoardIds: []int64{20}}))
	require.NoError(t, err)
	assert.Equal(t, int64(1), stream.totalRowCount())
	records := stream.payloadBytes()
	assert.Contains(t, string(records), "Hum B")
	assert.NotContains(t, string(records), "Temp A")
}

// Readings before the board's ownership began are not exported; the owner's later readings are.
func TestExportReadings_HistoryWindowFromOwnershipStart(t *testing.T) {
	repo := exportOwnerFixture(t)
	repo.boardHistoryFrom = map[int64]time.Time{10: exportOwnerFrom.Add(30 * time.Minute)}

	stream, err := runOwnerExport(t, repo, "user-sub-1", exportOwnerReq(&pb.ReadingFilter{BoardIds: []int64{10}}))
	require.NoError(t, err)
	assert.Equal(t, int64(1), stream.totalRowCount())
	require.Len(t, repo.lastParams.VisibleBoards, 1)
	assert.Equal(t, exportOwnerFrom.Add(30*time.Minute), repo.lastParams.VisibleBoards[0].HistoryFrom)
}

// A full-history owner gets every reading in the range, including those before the window start.
func TestExportReadings_FullHistoryOwnerSeesWholeRange(t *testing.T) {
	repo := exportOwnerFixture(t)

	stream, err := runOwnerExport(t, repo, "user-sub-1", exportOwnerReq(&pb.ReadingFilter{BoardIds: []int64{10}}))
	require.NoError(t, err)
	assert.Equal(t, int64(2), stream.totalRowCount())
	require.Len(t, repo.lastParams.VisibleBoards, 1)
	assert.True(t, repo.lastParams.VisibleBoards[0].HistoryFrom.IsZero())
}

// A caller whose only region is owned but who owns no boards gets a header-only file, audited ok.
func TestExportReadings_NoVisibleBoardsHeaderOnlyAudited(t *testing.T) {
	repo := exportOwnerFixture(t)
	repo.regionRows[300] = ownedRegionRow{RegionID: 300, Name: "Empty Shed"}
	repo.regionOwners[300] = 3

	stream, err := runOwnerExport(t, repo, "user-sub-3", exportOwnerReq(&pb.ReadingFilter{RegionIds: []int64{300}}))
	require.NoError(t, err)
	assert.Equal(t, int64(0), stream.totalRowCount())
	require.NotEmpty(t, stream.chunks)
	rows, err := csv.NewReader(bytes.NewReader(stream.payloadBytes())).ReadAll()
	require.NoError(t, err)
	require.Len(t, rows, 1, "header only")
	assert.Equal(t, exportColumns, rows[0])
	audits := repo.auditEntries()
	require.Len(t, audits, 1)
	assert.Equal(t, "ok", audits[0].Outcome)
}
