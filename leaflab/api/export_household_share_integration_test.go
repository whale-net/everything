//go:build integration

package main

// M17-09: exports for a household member, a location-only viewer and a former
// member cover the own-only default with the left-out notice, the
// include-shared opt-in, naming a shared item, owner naming on rows and in the
// chunk header, refusals for items the caller cannot see, and ended access
// over an existing credential.

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/whale-net/everything/leaflab/api/proto"
)

// exportHouseholdShareHeaderChunk returns the first chunk, which carries the
// export's window, owners and left-out notice.
func exportHouseholdShareHeaderChunk(t *testing.T, chunks []*pb.ExportReadingsChunk) *pb.ExportReadingsChunk {
	t.Helper()
	require.NotEmpty(t, chunks, "an export always sends at least one chunk")
	return chunks[0]
}

// TestExportHouseholdShare_RealDB_BoardShareMemberMatrix covers a board shared
// with the household: the own-only default leaves it out and says so, the
// opt-in and a named board or sensor include it with the owner named, an
// unshared location is neither named nor reachable by id, and after the share
// is withdrawn the member's existing credential gets NotFound for the named
// board and no rows or stale notice on the opt-in.
func TestExportHouseholdShare_RealDB_BoardShareMemberMatrix(t *testing.T) {
	s := newHouseholdShareScene(t)
	now := time.Now()
	base := now.Add(-48 * time.Hour)
	shareID := s.shareBoard(s.boardID)
	householdLocationShareBackdateShare(t, s.pool, shareID, base)
	householdLocationShareBackdateOwnership(t, s.pool, s.boardID, base)
	householdLocationShareSeedReading(t, s.pool, s.sensorID, 7.0, base.Add(time.Hour))

	from, to := timestamppb.New(base), timestamppb.New(now.Add(time.Hour))
	sensorTypeFilter := &pb.ReadingFilter{SensorTypes: []string{"temperature"}}

	// Default: own rows only, the shared board left out and announced.
	defaultCSV, defaultChunks, err := householdShareExport(t, s.srv, s.memberCtx, &pb.ExportReadingsRequest{
		Filter: sensorTypeFilter, From: from, To: to, Format: pb.ExportFormat_EXPORT_FORMAT_CSV,
	})
	require.NoError(t, err)
	assert.Empty(t, householdLocationShareExportRows(t, defaultCSV), "the own-only default leaves the shared board out")
	defaultHeader := exportHouseholdShareHeaderChunk(t, defaultChunks)
	assert.True(t, defaultHeader.GetSharedLeftOut(), "the left-out shared board is announced")
	assert.NotContains(t, defaultCSV, householdShareOwnerName)

	// Opt-in: the shared board's rows join, name their owner and drop the
	// location the household was not shared.
	optCSV, optChunks, err := householdShareExport(t, s.srv, s.memberCtx, &pb.ExportReadingsRequest{
		Filter: sensorTypeFilter, From: from, To: to, Format: pb.ExportFormat_EXPORT_FORMAT_CSV, IncludeShared: true,
	})
	require.NoError(t, err)
	optRows := householdLocationShareExportRows(t, optCSV)
	require.Len(t, optRows, 2, "the scene reading and the seeded reading are both exported")
	values := []string{optRows[0][1], optRows[1][1]}
	assert.ElementsMatch(t, []string{"2", "7"}, values)
	for _, row := range optRows {
		assert.Equal(t, householdShareBoardName, row[7])
		assert.Empty(t, row[8], "a location not shared with the household is not named")
		assert.Equal(t, householdShareOwnerName, row[10], "every shared row names its owner")
	}
	optHeader := exportHouseholdShareHeaderChunk(t, optChunks)
	assert.False(t, optHeader.GetSharedLeftOut())
	assert.Equal(t, []*pb.ContentOwner{{
		OwnerDisplayName: householdShareOwnerName, AccessLevel: string(AccessChange),
	}}, optHeader.GetOwners(), "the chunk header names the owner and access level the export covers")

	// Named item: naming the shared board or sensor needs no include_shared and
	// names its owner too.
	for _, tc := range []struct {
		name   string
		filter *pb.ReadingFilter
	}{
		{"named shared board", &pb.ReadingFilter{BoardIds: []int64{s.boardID}}},
		{"named shared sensor", &pb.ReadingFilter{SensorIds: []int64{s.sensorID}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			csvText, chunks, err := householdShareExport(t, s.srv, s.memberCtx, &pb.ExportReadingsRequest{
				Filter: tc.filter, From: from, To: to, Format: pb.ExportFormat_EXPORT_FORMAT_CSV,
			})
			require.NoError(t, err)
			rows := householdLocationShareExportRows(t, csvText)
			require.Len(t, rows, 2)
			for _, row := range rows {
				assert.Equal(t, householdShareOwnerName, row[10])
				assert.Empty(t, row[8])
			}
			assert.False(t, exportHouseholdShareHeaderChunk(t, chunks).GetSharedLeftOut())
		})
	}

	// Refusals: the owner's unshared location and an unknown board are NotFound
	// and carry no rows.
	t.Run("unshared location by id is refused", func(t *testing.T) {
		_, chunks, err := householdShareExport(t, s.srv, s.memberCtx, &pb.ExportReadingsRequest{
			Filter: &pb.ReadingFilter{RegionIds: []int64{s.regionID}},
			From:   from, To: to, Format: pb.ExportFormat_EXPORT_FORMAT_CSV, IncludeShared: true,
		})
		require.Error(t, err)
		assert.Equal(t, codes.NotFound, status.Code(err))
		assert.Empty(t, chunks, "a refused export streams nothing")
	})
	t.Run("unknown board by id is refused", func(t *testing.T) {
		_, chunks, err := householdShareExport(t, s.srv, s.memberCtx, &pb.ExportReadingsRequest{
			Filter: &pb.ReadingFilter{BoardIds: []int64{987654321}},
			From:   from, To: to, Format: pb.ExportFormat_EXPORT_FORMAT_CSV, IncludeShared: true,
		})
		require.Error(t, err)
		assert.Equal(t, codes.NotFound, status.Code(err))
		assert.Empty(t, chunks)
	})
	t.Run("unrelated user naming the shared board is refused", func(t *testing.T) {
		_, chunks, err := householdShareExport(t, s.srv, s.strangerCtx, &pb.ExportReadingsRequest{
			Filter: &pb.ReadingFilter{BoardIds: []int64{s.boardID}},
			From:   from, To: to, Format: pb.ExportFormat_EXPORT_FORMAT_CSV, IncludeShared: true,
		})
		require.Error(t, err)
		assert.Equal(t, codes.NotFound, status.Code(err))
		assert.Empty(t, chunks)
	})

	// Ended access over the existing credential: after the owner withdraws the
	// share, naming the board is NotFound and an opt-in export of the board's
	// sensor type is refused like a type the member cannot see, streaming
	// nothing.
	_, err = s.srv.EndHouseholdShare(s.ownerCtx, &pb.EndHouseholdShareRequest{HouseholdShareId: shareID})
	require.NoError(t, err)

	_, chunks, err := householdShareExport(t, s.srv, s.memberCtx, &pb.ExportReadingsRequest{
		Filter: &pb.ReadingFilter{BoardIds: []int64{s.boardID}},
		From:   from, To: to, Format: pb.ExportFormat_EXPORT_FORMAT_CSV, IncludeShared: true,
	})
	require.Error(t, err)
	assert.Equal(t, codes.NotFound, status.Code(err))
	assert.Empty(t, chunks)

	_, chunks, err = householdShareExport(t, s.srv, s.memberCtx, &pb.ExportReadingsRequest{
		Filter: sensorTypeFilter, From: from, To: to, Format: pb.ExportFormat_EXPORT_FORMAT_CSV, IncludeShared: true,
	})
	require.Error(t, err, "ended access must fail visibly, not export a stale set")
	assert.Equal(t, codes.NotFound, status.Code(err))
	assert.Empty(t, chunks, "a refused export streams nothing, not even a stale notice")
}

// TestExportHouseholdShare_RealDB_FormerMemberRefused covers a member removed
// from the household: their existing credential gets NotFound for the shared
// content they could name or filter by, streaming nothing.
func TestExportHouseholdShare_RealDB_FormerMemberRefused(t *testing.T) {
	s := newHouseholdShareScene(t)
	now := time.Now()
	base := now.Add(-48 * time.Hour)
	shareID := s.shareBoard(s.boardID)
	householdLocationShareBackdateShare(t, s.pool, shareID, base)
	householdLocationShareBackdateOwnership(t, s.pool, s.boardID, base)
	householdLocationShareSeedReading(t, s.pool, s.sensorID, 7.0, base.Add(time.Hour))

	_, err := s.srv.RemoveMember(s.managerCtx, &pb.RemoveMemberRequest{LeaflabUserId: s.memberID})
	require.NoError(t, err)

	from, to := timestamppb.New(base), timestamppb.New(now.Add(time.Hour))
	_, chunks, err := householdShareExport(t, s.srv, s.memberCtx, &pb.ExportReadingsRequest{
		Filter: &pb.ReadingFilter{BoardIds: []int64{s.boardID}},
		From:   from, To: to, Format: pb.ExportFormat_EXPORT_FORMAT_CSV, IncludeShared: true,
	})
	require.Error(t, err, "a removed member's export of the board is refused")
	assert.Equal(t, codes.NotFound, status.Code(err))
	assert.Empty(t, chunks)

	optCSV, optChunks, err := householdShareExport(t, s.srv, s.memberCtx, &pb.ExportReadingsRequest{
		Filter: &pb.ReadingFilter{SensorTypes: []string{"temperature"}},
		From:   from, To: to, Format: pb.ExportFormat_EXPORT_FORMAT_CSV, IncludeShared: true,
	})
	require.Error(t, err, "a removed member's opt-in export is refused, not served from the ended share")
	assert.Equal(t, codes.NotFound, status.Code(err))
	assert.Empty(t, chunks, "a refused export streams nothing")
	assert.Empty(t, optCSV)
	assert.Empty(t, optChunks)
}

// TestExportHouseholdShare_RealDB_LocationShareViewerMatrix covers a location
// shared view-only with the household: the own-only default leaves it out and
// says so, the opt-in exports only the owner's readings recorded inside the
// location, naming the owner and location, an unshared location and the
// owner's board are neither named nor reachable by id, and withdrawing the
// share ends an existing credential's access visibly.
func TestExportHouseholdShare_RealDB_LocationShareViewerMatrix(t *testing.T) {
	s := newHouseholdShareScene(t)
	now := time.Now()
	base := now.Add(-48 * time.Hour)
	shareID := s.shareRegion(s.regionID)
	householdLocationShareBackdateShare(t, s.pool, shareID, base)
	householdLocationShareBackdateOwnership(t, s.pool, s.boardID, base)
	householdLocationShareSeedReading(t, s.pool, s.sensorID, 9.0, base.Add(time.Hour))

	// A reading recorded while the sensor sat in the owner's unshared location.
	unsharedRegion, err := s.repo.CreateRegion(s.ctx, "hh-loc-export-elsewhere", nil, s.ownerID)
	require.NoError(t, err)
	require.NoError(t, s.repo.PlaceSensor(s.ctx, s.sensorID, unsharedRegion))
	householdLocationShareSeedReading(t, s.pool, s.sensorID, 500.0, base.Add(2*time.Hour))
	require.NoError(t, s.repo.PlaceSensor(s.ctx, s.sensorID, s.regionID))

	from, to := timestamppb.New(base), timestamppb.New(now.Add(time.Hour))
	sensorTypeFilter := &pb.ReadingFilter{SensorTypes: []string{"temperature"}}

	// Default: own rows only, the shared location left out and announced.
	defaultCSV, defaultChunks, err := householdShareExport(t, s.srv, s.memberCtx, &pb.ExportReadingsRequest{
		Filter: sensorTypeFilter, From: from, To: to, Format: pb.ExportFormat_EXPORT_FORMAT_CSV,
	})
	require.NoError(t, err)
	assert.Empty(t, householdLocationShareExportRows(t, defaultCSV))
	assert.True(t, exportHouseholdShareHeaderChunk(t, defaultChunks).GetSharedLeftOut())

	// Opt-in: only the readings recorded in the shared location join, naming the
	// owner and the shared location; the unshared location's reading stays out.
	optCSV, optChunks, err := householdShareExport(t, s.srv, s.memberCtx, &pb.ExportReadingsRequest{
		Filter: sensorTypeFilter, From: from, To: to, Format: pb.ExportFormat_EXPORT_FORMAT_CSV, IncludeShared: true,
	})
	require.NoError(t, err)
	optRows := householdLocationShareExportRows(t, optCSV)
	require.Len(t, optRows, 2, "only the two readings recorded in the shared location are exported")
	values := []string{optRows[0][1], optRows[1][1]}
	assert.ElementsMatch(t, []string{"2", "9"}, values)
	for _, row := range optRows {
		assert.Equal(t, householdShareRegionName, row[8])
		assert.Equal(t, householdShareOwnerName, row[10])
	}
	optHeader := exportHouseholdShareHeaderChunk(t, optChunks)
	assert.False(t, optHeader.GetSharedLeftOut())
	assert.Equal(t, []*pb.ContentOwner{{
		OwnerDisplayName: householdShareOwnerName, AccessLevel: string(AccessView),
	}}, optHeader.GetOwners(), "a location viewer's export names the owner view-only")

	// Named item: naming the shared location or a sensor reached only through it
	// needs no include_shared.
	for _, tc := range []struct {
		name   string
		filter *pb.ReadingFilter
	}{
		{"named shared location", &pb.ReadingFilter{RegionIds: []int64{s.regionID}}},
		{"named sensor in shared location", &pb.ReadingFilter{SensorIds: []int64{s.sensorID}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			csvText, chunks, err := householdShareExport(t, s.srv, s.memberCtx, &pb.ExportReadingsRequest{
				Filter: tc.filter, From: from, To: to, Format: pb.ExportFormat_EXPORT_FORMAT_CSV,
			})
			require.NoError(t, err)
			rows := householdLocationShareExportRows(t, csvText)
			require.Len(t, rows, 2)
			for _, row := range rows {
				assert.Equal(t, householdShareRegionName, row[8])
				assert.Equal(t, householdShareOwnerName, row[10])
			}
			assert.False(t, exportHouseholdShareHeaderChunk(t, chunks).GetSharedLeftOut())
		})
	}

	// Refusals: the owner's board and unshared location stay unreachable by id.
	t.Run("owner's board by id is refused", func(t *testing.T) {
		_, chunks, err := householdShareExport(t, s.srv, s.memberCtx, &pb.ExportReadingsRequest{
			Filter: &pb.ReadingFilter{BoardIds: []int64{s.boardID}},
			From:   from, To: to, Format: pb.ExportFormat_EXPORT_FORMAT_CSV, IncludeShared: true,
		})
		require.Error(t, err)
		assert.Equal(t, codes.NotFound, status.Code(err))
		assert.Empty(t, chunks)
	})
	t.Run("unshared location by id is refused", func(t *testing.T) {
		_, chunks, err := householdShareExport(t, s.srv, s.memberCtx, &pb.ExportReadingsRequest{
			Filter: &pb.ReadingFilter{RegionIds: []int64{unsharedRegion}},
			From:   from, To: to, Format: pb.ExportFormat_EXPORT_FORMAT_CSV, IncludeShared: true,
		})
		require.Error(t, err)
		assert.Equal(t, codes.NotFound, status.Code(err))
		assert.Empty(t, chunks)
	})

	// Ended access over the existing credential: after the owner withdraws the
	// location share, naming it is NotFound and an opt-in export of the
	// location's sensor type is refused like a type the member cannot see.
	_, err = s.srv.EndHouseholdShare(s.ownerCtx, &pb.EndHouseholdShareRequest{HouseholdShareId: shareID})
	require.NoError(t, err)

	_, chunks, err := householdShareExport(t, s.srv, s.memberCtx, &pb.ExportReadingsRequest{
		Filter: &pb.ReadingFilter{RegionIds: []int64{s.regionID}},
		From:   from, To: to, Format: pb.ExportFormat_EXPORT_FORMAT_CSV, IncludeShared: true,
	})
	require.Error(t, err)
	assert.Equal(t, codes.NotFound, status.Code(err))
	assert.Empty(t, chunks)

	_, chunks, err = householdShareExport(t, s.srv, s.memberCtx, &pb.ExportReadingsRequest{
		Filter: sensorTypeFilter, From: from, To: to, Format: pb.ExportFormat_EXPORT_FORMAT_CSV, IncludeShared: true,
	})
	require.Error(t, err, "ended access must fail visibly, not export a stale set")
	assert.Equal(t, codes.NotFound, status.Code(err))
	assert.Empty(t, chunks, "a refused export streams nothing, not even a stale notice")
}
