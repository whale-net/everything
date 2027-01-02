//go:build integration

package main

// Household shares (M17-04) against the real schema: sharing one chosen board
// or location with the owner's own household, the view-only reads that follow,
// placement masking, every way the share ends, and an open export stream
// across withdrawal.

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/whale-net/everything/leaflab/api/proto"
)

const (
	householdShareManagerSub  = "hh-share-manager"
	householdShareOwnerSub    = "hh-share-owner"
	householdShareMemberSub   = "hh-share-member"
	householdShareFriendSub   = "hh-share-friend"
	householdShareBothSub     = "hh-share-both"
	householdShareStrangerSub = "hh-share-stranger"
	householdShareAdminSub    = "hh-share-admin"

	householdShareManagerEmail  = "hh-share-manager@example.com"
	householdShareOwnerEmail    = "hh-share-owner@example.com"
	householdShareMemberEmail   = "hh-share-member@example.com"
	householdShareFriendEmail   = "hh-share-friend@example.com"
	householdShareBothEmail     = "hh-share-both@example.com"
	householdShareStrangerEmail = "hh-share-stranger@example.com"

	householdShareManagerName = "Household Manager"
	householdShareOwnerName   = "Household Owner"

	householdShareDevice    = "hh-share-board"
	householdShareBoardName = "Greenhouse"

	householdShareHandedDevice = "hh-share-handed"

	householdShareRegionName = "hh-share-room"

	householdShareProbeName   = "hh-share-probe"
	householdShareHandedProbe = "hh-share-handed-probe"

	householdShareSensorAddress = uint32(35)
)

// householdShareScene is a household of four (a manager, the owner of the
// boards and locations, a plain member and a member who is also a friend),
// plus a friend-only caller and an unrelated user.
type householdShareScene struct {
	t    *testing.T
	ctx  context.Context
	repo *Repository
	pool *pgxpool.Pool
	srv  *LeafLabAPIServer

	managerID, ownerID, memberID, friendID, bothID, strangerID int64
	householdID                                                int64

	boardID, sensorID, regionID int64
	ownerHistoryStart           time.Time

	managerCtx, ownerCtx, memberCtx, friendCtx, bothCtx, strangerCtx context.Context
}

func newHouseholdShareScene(t *testing.T) *householdShareScene {
	t.Helper()
	ctx := context.Background()
	repo, pool := newTestRepository(t)
	s := &householdShareScene{t: t, ctx: ctx, repo: repo, pool: pool,
		srv: NewLeafLabAPIServer(repo, boardRegionNopPublisher{}, slog.Default())}

	s.managerID = householdIntegSeedUser(t, pool, householdShareManagerSub, householdShareManagerName, householdShareManagerEmail, true)
	s.ownerID = householdIntegSeedUser(t, pool, householdShareOwnerSub, householdShareOwnerName, householdShareOwnerEmail, true)
	s.memberID = householdIntegSeedUser(t, pool, householdShareMemberSub, "Household Member", householdShareMemberEmail, true)
	s.friendID = householdIntegSeedUser(t, pool, householdShareFriendSub, "Household Friend", householdShareFriendEmail, true)
	s.bothID = householdIntegSeedUser(t, pool, householdShareBothSub, "Household Both", householdShareBothEmail, true)
	s.strangerID = householdIntegSeedUser(t, pool, householdShareStrangerSub, "Household Stranger", householdShareStrangerEmail, true)

	s.managerCtx = householdIntegCtx(householdShareManagerSub)
	s.ownerCtx = householdIntegCtx(householdShareOwnerSub)
	s.memberCtx = householdIntegCtx(householdShareMemberSub)
	s.friendCtx = householdIntegCtx(householdShareFriendSub)
	s.bothCtx = householdIntegCtx(householdShareBothSub)
	s.strangerCtx = householdIntegCtx(householdShareStrangerSub)

	created, err := s.srv.CreateHousehold(s.managerCtx, &pb.CreateHouseholdRequest{})
	require.NoError(t, err)
	s.householdID = created.GetHouseholdId()
	for _, invitee := range []struct {
		email string
		ctx   context.Context
	}{
		{householdShareOwnerEmail, s.ownerCtx},
		{householdShareMemberEmail, s.memberCtx},
		{householdShareBothEmail, s.bothCtx},
	} {
		inv, err := s.srv.InviteToHousehold(s.managerCtx, &pb.InviteToHouseholdRequest{RecipientEmail: invitee.email})
		require.NoError(t, err)
		_, err = s.srv.RespondToInvitation(invitee.ctx, &pb.RespondToInvitationRequest{
			HouseholdInvitationId: inv.GetHouseholdInvitationId(), Accept: true,
		})
		require.NoError(t, err)
	}

	// The owner's board, sensor, location and one placed reading.
	typeID := seedSensorType(t, pool, "temperature")
	s.boardID = sharingIntegBoard(t, pool, householdShareDevice, householdShareBoardName, s.ownerID)
	s.sensorID = seedSensor(t, pool, s.boardID, typeID, householdShareProbeName)
	require.NoError(t, pool.QueryRow(ctx, `
		SELECT valid_from FROM board_owner_history WHERE board_id = $1 AND valid_to IS NULL`, s.boardID).Scan(&s.ownerHistoryStart))
	_, err = pool.Exec(ctx, `UPDATE sensor SET i2c_address = $2 WHERE sensor_id = $1`, s.sensorID, householdShareSensorAddress)
	require.NoError(t, err)
	s.regionID, err = repo.CreateRegion(ctx, householdShareRegionName, nil, s.ownerID)
	require.NoError(t, err)
	require.NoError(t, repo.SetBoardRegion(ctx, s.boardID, &s.regionID))
	require.NoError(t, repo.PlaceSensor(ctx, s.sensorID, s.regionID))
	require.NoError(t, insertReadingAtCurrentPlacement(ctx, pool, s.sensorID, 2.0, time.Now()))
	return s
}

// shareBoard shares boardID with the owner's household and returns the share id.
func (s *householdShareScene) shareBoard(boardID int64) int64 {
	s.t.Helper()
	resp, err := s.srv.ShareWithHousehold(s.ownerCtx, &pb.ShareWithHouseholdRequest{
		Target: &pb.ShareWithHouseholdRequest_BoardId{BoardId: boardID},
	})
	require.NoError(s.t, err)
	require.NotZero(s.t, resp.GetHouseholdShareId())
	return resp.GetHouseholdShareId()
}

// shareRegion shares regionID with the owner's household and returns the share id.
func (s *householdShareScene) shareRegion(regionID int64) int64 {
	s.t.Helper()
	resp, err := s.srv.ShareWithHousehold(s.ownerCtx, &pb.ShareWithHouseholdRequest{
		Target: &pb.ShareWithHouseholdRequest_RegionId{RegionId: regionID},
	})
	require.NoError(s.t, err)
	require.NotZero(s.t, resp.GetHouseholdShareId())
	return resp.GetHouseholdShareId()
}

// boardIDs lists the boards c sees through ListBoardsWithState.
func (s *householdShareScene) boardIDs(c context.Context, includeShared bool) []int64 {
	s.t.Helper()
	resp, err := s.srv.ListBoardsWithState(c, &pb.ListBoardsWithStateRequest{IncludeShared: includeShared})
	require.NoError(s.t, err)
	ids := make([]int64, 0, len(resp.GetBoards()))
	for _, b := range resp.GetBoards() {
		ids = append(ids, b.GetBoardId())
	}
	return householdShareSortedIDs(ids)
}

// shareRow is one ListShares row from either direction, flattened.
type householdShareListRow struct {
	shareKind        pb.ShareKind
	targetKind       pb.ShareTargetKind
	targetID         int64
	targetName       string
	boardID          int64
	ownerName        string
	sharedWithName   string
	access           pb.SharedAccess
	viewOnly         bool
	householdShareID int64
	since            time.Time
}

func householdShareWithMeRows(t *testing.T, resp *pb.ListSharesResponse) []householdShareListRow {
	t.Helper()
	out := make([]householdShareListRow, 0, len(resp.GetSharedWithMe()))
	for _, r := range resp.GetSharedWithMe() {
		out = append(out, householdShareListRow{
			shareKind: r.GetShareKind(), targetKind: r.GetTargetKind(),
			targetID: r.GetTargetId(), targetName: r.GetTargetName(), boardID: r.GetBoardId(),
			ownerName: r.GetOwnerDisplayName(), access: r.GetAccess(), viewOnly: r.GetViewOnly(),
			householdShareID: r.GetHouseholdShareId(), since: r.GetSince().AsTime(),
		})
	}
	return out
}

func householdShareByMeRows(t *testing.T, resp *pb.ListSharesResponse) []householdShareListRow {
	t.Helper()
	out := make([]householdShareListRow, 0, len(resp.GetSharedByMe()))
	for _, r := range resp.GetSharedByMe() {
		out = append(out, householdShareListRow{
			shareKind: r.GetShareKind(), targetKind: r.GetTargetKind(),
			targetID: r.GetTargetId(), targetName: r.GetTargetName(), boardID: r.GetBoardId(),
			sharedWithName: r.GetSharedWithDisplayName(), access: r.GetAccess(), viewOnly: r.GetViewOnly(),
			householdShareID: r.GetHouseholdShareId(), since: r.GetSince().AsTime(),
		})
	}
	return out
}

func householdShareSortedIDs(ids []int64) []int64 {
	out := append([]int64(nil), ids...)
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func householdShareValidTo(t *testing.T, pool *pgxpool.Pool, shareID int64) *time.Time {
	t.Helper()
	var validTo *time.Time
	require.NoError(t, pool.QueryRow(context.Background(),
		`SELECT valid_to FROM household_share WHERE household_share_id = $1`, shareID).Scan(&validTo))
	return validTo
}

func householdShareOpenOwnershipID(t *testing.T, pool *pgxpool.Pool, boardID int64) int64 {
	t.Helper()
	var id int64
	require.NoError(t, pool.QueryRow(context.Background(),
		`SELECT board_owner_history_id FROM board_owner_history WHERE board_id = $1 AND valid_to IS NULL`, boardID).Scan(&id))
	return id
}

func householdShareBoardByID(t *testing.T, boards []*pb.BoardWithState, boardID int64) *pb.BoardWithState {
	t.Helper()
	for _, b := range boards {
		if b.GetBoardId() == boardID {
			return b
		}
	}
	require.Failf(t, "board missing", "board %d is not in the listing", boardID)
	return nil
}

func householdShareSensorByID(t *testing.T, sensors []*pb.SensorSummary, sensorID int64) *pb.SensorSummary {
	t.Helper()
	for _, s := range sensors {
		if s.GetSensorId() == sensorID {
			return s
		}
	}
	require.Failf(t, "sensor missing", "sensor %d is not in the listing", sensorID)
	return nil
}

func householdShareNotFoundShape(err error, id int64) string {
	return strings.ReplaceAll(status.Convert(err).Message(), fmt.Sprint(id), "N")
}

// householdShareExport runs one ExportReadings call and returns the CSV text
// and the chunks it sent.
func householdShareExport(t *testing.T, srv *LeafLabAPIServer, ctx context.Context, req *pb.ExportReadingsRequest) (string, []*pb.ExportReadingsChunk, error) {
	t.Helper()
	stream := &integrationExportStream{ctx: ctx}
	err := srv.ExportReadings(req, stream)
	return string(stream.payload()), stream.chunks, err
}

// TestHouseholdShare_RealDB_ShareListWithdrawKeepsHistory runs the whole share
// lifecycle for one board and one location: share, list both directions, the
// DB record, withdraw, and the ended row kept and never reopened.
func TestHouseholdShare_RealDB_ShareListWithdrawKeepsHistory(t *testing.T) {
	s := newHouseholdShareScene(t)

	shared, err := s.srv.ShareWithHousehold(s.ownerCtx, &pb.ShareWithHouseholdRequest{
		Target: &pb.ShareWithHouseholdRequest_BoardId{BoardId: s.boardID},
	})
	require.NoError(t, err)
	require.NotZero(t, shared.GetHouseholdShareId())
	require.NotNil(t, shared.GetSince())
	boardShareID := shared.GetHouseholdShareId()

	// The grant names the owner's household, binds the board's open ownership
	// period, records who made it, and is open.
	var (
		householdID, creatorID, boardID, ownershipID int64
		regionID                                     *int64
		validTo                                      *time.Time
		endedBy                                      *int64
	)
	require.NoError(t, s.pool.QueryRow(s.ctx, `
		SELECT household_id, board_id, board_owner_history_id, region_id,
		       created_by_leaflab_user_id, valid_to, ended_by_leaflab_user_id
		FROM household_share WHERE household_share_id = $1
	`, boardShareID).Scan(&householdID, &boardID, &ownershipID, &regionID, &creatorID, &validTo, &endedBy))
	assert.Equal(t, s.householdID, householdID)
	assert.Equal(t, s.boardID, boardID)
	assert.Nil(t, regionID)
	assert.Equal(t, s.ownerID, creatorID)
	assert.Nil(t, validTo)
	assert.Nil(t, endedBy)
	assert.Equal(t, 1, householdIntegCount(t, s.pool, `
		SELECT count(*) FROM board_owner_history
		WHERE board_owner_history_id = $1 AND board_id = $2 AND leaflab_user_id = $3 AND valid_to IS NULL
	`, ownershipID, s.boardID, s.ownerID), "the grant binds the board's open ownership period")

	// A second open share of the same board with the same household is refused
	// and writes no row.
	_, err = s.srv.ShareWithHousehold(s.ownerCtx, &pb.ShareWithHouseholdRequest{
		Target: &pb.ShareWithHouseholdRequest_BoardId{BoardId: s.boardID},
	})
	require.Equal(t, codes.AlreadyExists, status.Code(err))
	assert.Equal(t, 1, householdIntegCount(t, s.pool, `SELECT count(*) FROM household_share`))

	// One location the owner owns can be shared the same way.
	locationShared, err := s.srv.ShareWithHousehold(s.ownerCtx, &pb.ShareWithHouseholdRequest{
		Target: &pb.ShareWithHouseholdRequest_RegionId{RegionId: s.regionID},
	})
	require.NoError(t, err)
	locationShareID := locationShared.GetHouseholdShareId()
	require.NotZero(t, locationShareID)
	var locationRegionID, locationBoardID *int64
	require.NoError(t, s.pool.QueryRow(s.ctx, `
		SELECT region_id, board_id FROM household_share WHERE household_share_id = $1
	`, locationShareID).Scan(&locationRegionID, &locationBoardID))
	require.NotNil(t, locationRegionID)
	assert.Equal(t, s.regionID, *locationRegionID)
	assert.Nil(t, locationBoardID)

	// A board created after the share never becomes shared by itself.
	newBoard := sharingIntegBoard(t, s.pool, "hh-share-new-board", "New Board", s.ownerID)
	assert.Zero(t, householdIntegCount(t, s.pool, `SELECT count(*) FROM household_share WHERE board_id = $1`, newBoard))
	assert.NotContains(t, s.boardIDs(s.memberCtx, true), newBoard)
	assert.NotContains(t, s.boardIDs(s.memberCtx, true), newBoard)

	// Both directions of ListShares name the item, the other person, what kind
	// of grant it is and how far it goes.
	ownerList, err := s.srv.ListShares(s.ownerCtx, &pb.ListSharesRequest{})
	require.NoError(t, err)
	byMe := householdShareByMeRows(t, ownerList)
	require.Len(t, byMe, 2)
	byMeByID := map[int64]householdShareListRow{}
	for _, row := range byMe {
		byMeByID[row.householdShareID] = row
	}
	boardByMe := byMeByID[boardShareID]
	assert.Equal(t, pb.ShareKind_SHARE_KIND_HOUSEHOLD, boardByMe.shareKind)
	assert.Equal(t, pb.ShareTargetKind_SHARE_TARGET_KIND_BOARD, boardByMe.targetKind)
	assert.Equal(t, s.boardID, boardByMe.targetID)
	assert.Equal(t, householdShareBoardName, boardByMe.targetName)
	assert.Equal(t, pb.SharedAccess_SHARED_ACCESS_HELP_RUN, boardByMe.access)
	assert.False(t, boardByMe.viewOnly)
	assert.Equal(t, householdShareManagerName, boardByMe.sharedWithName, "shared with the household, named by its manager")
	assert.WithinDuration(t, shared.GetSince().AsTime(), boardByMe.since, time.Second)

	locationByMe := byMeByID[locationShareID]
	assert.Equal(t, pb.ShareKind_SHARE_KIND_HOUSEHOLD, locationByMe.shareKind)
	assert.Equal(t, pb.ShareTargetKind_SHARE_TARGET_KIND_LOCATION, locationByMe.targetKind)
	assert.Equal(t, s.regionID, locationByMe.targetID)
	assert.Equal(t, householdShareRegionName, locationByMe.targetName)
	assert.Equal(t, pb.SharedAccess_SHARED_ACCESS_VIEW, locationByMe.access)
	assert.True(t, locationByMe.viewOnly)
	assert.Equal(t, householdShareManagerName, locationByMe.sharedWithName)
	assert.WithinDuration(t, locationShared.GetSince().AsTime(), locationByMe.since, time.Second)

	memberList, err := s.srv.ListShares(s.memberCtx, &pb.ListSharesRequest{})
	require.NoError(t, err)
	withMe := householdShareWithMeRows(t, memberList)
	require.Len(t, withMe, 2)
	withMeByID := map[int64]householdShareListRow{}
	for _, row := range withMe {
		withMeByID[row.householdShareID] = row
	}
	boardWithMe := withMeByID[boardShareID]
	assert.Equal(t, pb.ShareKind_SHARE_KIND_HOUSEHOLD, boardWithMe.shareKind)
	assert.Equal(t, pb.ShareTargetKind_SHARE_TARGET_KIND_BOARD, boardWithMe.targetKind)
	assert.Equal(t, s.boardID, boardWithMe.targetID)
	assert.Equal(t, s.boardID, boardWithMe.boardID)
	assert.Equal(t, householdShareBoardName, boardWithMe.targetName)
	assert.Equal(t, householdShareOwnerName, boardWithMe.ownerName)
	assert.Equal(t, pb.SharedAccess_SHARED_ACCESS_HELP_RUN, boardWithMe.access)
	assert.False(t, boardWithMe.viewOnly)
	assert.WithinDuration(t, shared.GetSince().AsTime(), boardWithMe.since, time.Second)

	locationWithMe := withMeByID[locationShareID]
	assert.Equal(t, pb.ShareTargetKind_SHARE_TARGET_KIND_LOCATION, locationWithMe.targetKind)
	assert.Equal(t, s.regionID, locationWithMe.targetID)
	assert.Equal(t, householdShareRegionName, locationWithMe.targetName)
	assert.Equal(t, householdShareOwnerName, locationWithMe.ownerName)
	assert.Equal(t, pb.SharedAccess_SHARED_ACCESS_VIEW, locationWithMe.access)
	assert.True(t, locationWithMe.viewOnly)

	// Nobody outside the household sees either share.
	for _, c := range []context.Context{s.friendCtx, s.strangerCtx} {
		list, err := s.srv.ListShares(c, &pb.ListSharesRequest{})
		require.NoError(t, err)
		assert.Empty(t, list.GetSharedWithMe())
		assert.Empty(t, list.GetSharedByMe())
	}

	// The member sees the shared board before withdrawal.
	require.Contains(t, s.boardIDs(s.memberCtx, true), s.boardID)

	// Withdrawing closes the row, keeps it with its ender, and ends access at once.
	_, err = s.srv.EndHouseholdShare(s.ownerCtx, &pb.EndHouseholdShareRequest{HouseholdShareId: boardShareID})
	require.NoError(t, err)
	validTo = householdShareValidTo(t, s.pool, boardShareID)
	require.NotNil(t, validTo, "the ended row is kept, never deleted")
	require.NoError(t, s.pool.QueryRow(s.ctx,
		`SELECT ended_by_leaflab_user_id FROM household_share WHERE household_share_id = $1`, boardShareID).Scan(&endedBy))
	require.NotNil(t, endedBy)
	assert.Equal(t, s.ownerID, *endedBy)
	assert.Equal(t, 2, householdIntegCount(t, s.pool, `SELECT count(*) FROM household_share`))

	// A second withdraw is NotFound; a household member is told the share
	// belongs to the owner, and a stranger's withdraw is NotFound; neither
	// closes anything.
	_, err = s.srv.EndHouseholdShare(s.ownerCtx, &pb.EndHouseholdShareRequest{HouseholdShareId: boardShareID})
	assert.Equal(t, codes.NotFound, status.Code(err))
	_, err = s.srv.EndHouseholdShare(s.memberCtx, &pb.EndHouseholdShareRequest{HouseholdShareId: locationShareID})
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	assert.Contains(t, status.Convert(err).Message(), "belongs to the owner")
	_, err = s.srv.EndHouseholdShare(s.strangerCtx, &pb.EndHouseholdShareRequest{HouseholdShareId: locationShareID})
	assert.Equal(t, codes.NotFound, status.Code(err))
	assert.Nil(t, householdShareValidTo(t, s.pool, locationShareID), "a refused withdraw ends nothing")

	// Both lists lose the withdrawn board; the location share stays.
	memberList, err = s.srv.ListShares(s.memberCtx, &pb.ListSharesRequest{})
	require.NoError(t, err)
	require.Len(t, memberList.GetSharedWithMe(), 1)
	assert.Equal(t, locationShareID, memberList.GetSharedWithMe()[0].GetHouseholdShareId())
	ownerList, err = s.srv.ListShares(s.ownerCtx, &pb.ListSharesRequest{})
	require.NoError(t, err)
	require.Len(t, ownerList.GetSharedByMe(), 1)
	assert.Equal(t, locationShareID, ownerList.GetSharedByMe()[0].GetHouseholdShareId())

	// The withdrawn board is gone for the member and looks nonexistent.
	assert.NotContains(t, s.boardIDs(s.memberCtx, true), s.boardID)
	_, err = s.srv.GetBoardDetail(s.memberCtx, &pb.GetBoardDetailRequest{BoardId: s.boardID})
	assert.Equal(t, codes.NotFound, status.Code(err))
	now := time.Now()
	hist, err := s.srv.GetSensorReadingHistory(s.memberCtx, &pb.GetSensorReadingHistoryRequest{
		SensorId: s.sensorID, From: timestamppb.New(now.Add(-time.Hour)), To: timestamppb.New(now.Add(time.Hour)),
	})
	require.NoError(t, err, "the still-open location share gives view access to the sensor")
	assert.Equal(t, string(AccessView), hist.GetAccessLevel())
	assert.Equal(t, householdShareOwnerName, hist.GetOwnerDisplayName())

	// Sharing again opens a new row; the withdrawn one never reopens.
	reshared := s.shareBoard(s.boardID)
	assert.NotEqual(t, boardShareID, reshared)
	assert.Nil(t, householdShareValidTo(t, s.pool, reshared))
	assert.NotNil(t, householdShareValidTo(t, s.pool, boardShareID), "the withdrawn row stays ended")
	assert.Equal(t, 3, householdIntegCount(t, s.pool, `SELECT count(*) FROM household_share`))
	assert.Contains(t, s.boardIDs(s.memberCtx, true), s.boardID)
}

// TestHouseholdShare_RealDB_MemberReadsBoardAsOwner covers every read as the
// owner, a household member, a former member, a friend who is also a member,
// a friend only and an unrelated user, including the placement masking of a
// location the household has not also been shared.
func TestHouseholdShare_RealDB_MemberReadsBoardAsOwner(t *testing.T) {
	s := newHouseholdShareScene(t)
	now := time.Now()

	// Something for each owner-visible read to answer with.
	_, err := s.pool.Exec(s.ctx, `
		INSERT INTO device_config (board_id, version, config_json, accepted) VALUES ($1, 1, '{}', TRUE)`, s.boardID)
	require.NoError(t, err)
	_, err = s.pool.Exec(s.ctx, `
		INSERT INTO sensor_hw_history (sensor_id, i2c_address, mux_path, valid_from, valid_to)
		VALUES ($1, $2, '[]', $3, NULL)`, s.sensorID, householdShareSensorAddress, s.ownerHistoryStart.Add(-24*time.Hour))
	require.NoError(t, err)
	var changeID int64
	require.NoError(t, s.pool.QueryRow(s.ctx, `
		INSERT INTO sensor_change (board_id, kind, chip_type, i2c_address, sensors, submitted_at, submitted_by_user_id)
		VALUES ($1, 'add', 'SHT3x', 68, $2::jsonb, $3, $4) RETURNING sensor_change_id
	`, s.boardID, fmt.Sprintf(`[{"sensor_id": %d, "sensor_type": "temperature", "name": "hh-share-change"}]`, s.sensorID),
		now, s.ownerID).Scan(&changeID))
	require.NoError(t, err)
	release := releaseTestInsert(t, s.repo, 5, "esp32")
	_, err = s.pool.Exec(s.ctx, `
		INSERT INTO board_firmware_report (board_id, reported_at, running_build, hardware_target, login_kind)
		VALUES ($1, $2, 5, 'esp32', 'own')`, s.boardID, now)
	require.NoError(t, err)

	// A board handed to the owner from another user: readings from the earlier
	// ownership must stay withheld.
	typeID := seedSensorType(t, s.pool, "temperature")
	handedBoard := seedBoard(t, s.pool, householdShareHandedDevice)
	openBoardOwnerHistory(t, s.pool, handedBoard, s.strangerID)
	handedSensor := seedSensor(t, s.pool, handedBoard, typeID, householdShareHandedProbe)
	seedReading(t, s.pool, handedSensor, now.Add(-48*time.Hour), true)
	closeBoardOwnerHistory(t, s.pool, handedBoard)
	openBoardOwnerHistory(t, s.pool, handedBoard, s.ownerID)
	var handedStart time.Time
	require.NoError(t, s.pool.QueryRow(s.ctx,
		`SELECT valid_from FROM board_owner_history WHERE board_id = $1 AND valid_to IS NULL`, handedBoard).Scan(&handedStart))
	seedReading(t, s.pool, handedSensor, time.Now(), true)

	// The friend-only caller holds a friend share; the friend+member caller
	// holds both a friend share and the household grant.
	_, err = s.repo.CreateBoardShare(s.ctx, s.boardID, s.friendID, s.ownerID)
	require.NoError(t, err)
	_, err = s.repo.CreateBoardShare(s.ctx, s.boardID, s.bothID, s.ownerID)
	require.NoError(t, err)
	s.shareBoard(s.boardID)
	s.shareBoard(handedBoard)

	t.Run("owner", func(t *testing.T) {
		resp, err := s.srv.ListBoardsWithState(s.ownerCtx, &pb.ListBoardsWithStateRequest{})
		require.NoError(t, err)
		assert.Equal(t, householdShareSortedIDs([]int64{s.boardID, handedBoard}), s.boardIDs(s.ownerCtx, false))
		row := householdShareBoardByID(t, resp.GetBoards(), s.boardID)
		assert.True(t, row.GetOwnedByCaller())
		assert.NotNil(t, row.RecordedRegionId)
		assert.Equal(t, householdShareRegionName, row.GetRecordedRegionName())
		assert.False(t, row.GetPlacedSomewhereNotShared())
		assert.NotNil(t, row.GetOwner(), "the owner sees their own account")

		detail, err := s.srv.GetBoardDetail(s.ownerCtx, &pb.GetBoardDetailRequest{BoardId: s.boardID})
		require.NoError(t, err)
		assert.NotNil(t, detail.RecordedRegionId)
		assert.Equal(t, householdShareRegionName, detail.GetRecordedRegionName())
		assert.False(t, detail.GetPlacedSomewhereNotShared())
		require.Len(t, detail.GetSensors(), 1)
		assert.NotNil(t, detail.GetSensors()[0].RegionId)
		assert.Equal(t, householdShareRegionName, detail.GetSensors()[0].GetRegionName())
		assert.False(t, detail.GetSensors()[0].GetPlacedSomewhereNotShared())
	})

	t.Run("member", func(t *testing.T) {
		// The own-only default leaves shared boards out and says so.
		leftOut, err := s.srv.ListBoardsWithState(s.memberCtx, &pb.ListBoardsWithStateRequest{})
		require.NoError(t, err)
		assert.Empty(t, leftOut.GetBoards())
		assert.True(t, leftOut.GetSharedLeftOut())

		boards, err := s.srv.ListBoardsWithState(s.memberCtx, &pb.ListBoardsWithStateRequest{IncludeShared: true})
		require.NoError(t, err)
		assert.False(t, boards.GetSharedLeftOut())
		assert.Equal(t, householdShareSortedIDs([]int64{s.boardID, handedBoard}), s.boardIDs(s.memberCtx, true))

		row := householdShareBoardByID(t, boards.GetBoards(), s.boardID)
		assert.Equal(t, householdShareBoardName, row.GetBoardName())
		assert.Equal(t, householdShareOwnerName, row.GetOwnerDisplayName())
		assert.Equal(t, string(AccessChange), row.GetAccessLevel())
		assert.False(t, row.GetOwnedByCaller())
		assert.Nil(t, row.GetOwner(), "a member is given no owner contact details")
		assert.Nil(t, row.RecordedRegionId)
		assert.Empty(t, row.GetRecordedRegionName())
		assert.True(t, row.GetPlacedSomewhereNotShared(), "a location the household was not shared is not named")
		assert.Equal(t, pb.ReportingState_REPORTING_STATE_REPORTING, row.GetReportingState())
		require.NotNil(t, row.GetLastReadingAt())
		unplaced := householdShareBoardByID(t, boards.GetBoards(), handedBoard)
		assert.Nil(t, unplaced.RecordedRegionId)
		assert.False(t, unplaced.GetPlacedSomewhereNotShared(), "a board with no recorded location is unplaced, not placed elsewhere")
		assert.NotContains(t, protojson.Format(boards), householdShareRegionName)

		// ListBoards: same opt-in and owner names.
		boardList, err := s.srv.ListBoards(s.memberCtx, &pb.ListBoardsRequest{IncludeShared: true})
		require.NoError(t, err)
		require.Len(t, boardList.GetBoards(), 2)
		for _, b := range boardList.GetBoards() {
			assert.Equal(t, householdShareOwnerName, b.GetOwnerDisplayName())
			assert.Equal(t, string(AccessChange), b.GetAccessLevel())
		}
		ownerOmitted, err := s.srv.ListBoards(s.memberCtx, &pb.ListBoardsRequest{})
		require.NoError(t, err)
		assert.Empty(t, ownerOmitted.GetBoards())
		assert.True(t, ownerOmitted.GetSharedLeftOut())

		// GetBoardDetail: name, sensors, latest reading and wiring as the owner
		// sees them, with the unshared location masked.
		detail, err := s.srv.GetBoardDetail(s.memberCtx, &pb.GetBoardDetailRequest{BoardId: s.boardID})
		require.NoError(t, err)
		assert.Equal(t, householdShareBoardName, detail.GetBoardName())
		assert.Equal(t, householdShareOwnerName, detail.GetOwnerDisplayName())
		assert.Equal(t, string(AccessChange), detail.GetAccessLevel())
		assert.False(t, detail.GetOwnedByCaller())
		assert.Nil(t, detail.GetOwner())
		assert.Nil(t, detail.RecordedRegionId)
		assert.Empty(t, detail.GetRecordedRegionName())
		assert.True(t, detail.GetPlacedSomewhereNotShared())
		require.Len(t, detail.GetSensors(), 1)
		sd := detail.GetSensors()[0]
		assert.Equal(t, householdShareProbeName, sd.GetSensorName())
		assert.Equal(t, householdShareSensorAddress, sd.GetI2CAddress(), "a member sees the wiring as the owner does")
		assert.Nil(t, sd.RegionId)
		assert.Empty(t, sd.GetRegionName())
		assert.True(t, sd.GetPlacedSomewhereNotShared())
		require.NotNil(t, sd.GetLatestReading())
		assert.InDelta(t, 2.0, sd.GetLatestReading().GetValue(), 1e-9)
		renderedDetail := protojson.Format(detail)
		assert.NotContains(t, renderedDetail, householdShareRegionName)
		assert.NotContains(t, renderedDetail, householdShareOwnerEmail)

		// ListSensors: opt-in default, named board, owner names, placement mask.
		sensors, err := s.srv.ListSensors(s.memberCtx, &pb.ListSensorsRequest{IncludeShared: true})
		require.NoError(t, err)
		require.Len(t, sensors.GetSensors(), 2)
		probe := householdShareSensorByID(t, sensors.GetSensors(), s.sensorID)
		assert.Equal(t, householdShareBoardName, probe.GetBoardName())
		assert.Equal(t, householdShareOwnerName, probe.GetOwnerDisplayName())
		assert.Equal(t, string(AccessChange), probe.GetAccessLevel())
		assert.Nil(t, probe.RegionId)
		assert.Empty(t, probe.GetCurrentLocationPath())
		assert.True(t, probe.GetPlacedSomewhereNotShared())
		assert.NotContains(t, protojson.Format(sensors), householdShareRegionName)
		unplacedProbe := householdShareSensorByID(t, sensors.GetSensors(), handedSensor)
		assert.Nil(t, unplacedProbe.RegionId)
		assert.False(t, unplacedProbe.GetPlacedSomewhereNotShared())

		omitted, err := s.srv.ListSensors(s.memberCtx, &pb.ListSensorsRequest{})
		require.NoError(t, err)
		assert.Empty(t, omitted.GetSensors())
		assert.True(t, omitted.GetSharedLeftOut())

		named, err := s.srv.ListSensors(s.memberCtx, &pb.ListSensorsRequest{BoardId: &s.boardID})
		require.NoError(t, err)
		require.Len(t, named.GetSensors(), 1)
		assert.False(t, named.GetSharedLeftOut(), "naming the shared board needs no include_shared")

		// Readings: the current ownership only, owner name and view level.
		hist, err := s.srv.GetSensorReadingHistory(s.memberCtx, &pb.GetSensorReadingHistoryRequest{
			SensorId: s.sensorID, From: timestamppb.New(now.Add(-72 * time.Hour)), To: timestamppb.New(now.Add(time.Hour)),
		})
		require.NoError(t, err)
		require.Len(t, hist.GetPoints(), 1)
		assert.Equal(t, householdShareOwnerName, hist.GetOwnerDisplayName())
		assert.Equal(t, string(AccessChange), hist.GetAccessLevel())

		handedHist, err := s.srv.GetSensorReadingHistory(s.memberCtx, &pb.GetSensorReadingHistoryRequest{
			SensorId: handedSensor, From: timestamppb.New(now.Add(-72 * time.Hour)), To: timestamppb.New(now.Add(time.Hour)),
		})
		require.NoError(t, err)
		require.Len(t, handedHist.GetPoints(), 1, "a reading from an earlier ownership is withheld")
		assert.False(t, handedHist.GetPoints()[0].GetRecordedAt().AsTime().Before(handedStart))

		// QueryReadings: include_shared adds the member's shared boards.
		series, err := s.srv.QueryReadings(s.memberCtx, &pb.QueryReadingsRequest{
			Filter: &pb.ReadingFilter{SensorTypes: []string{"temperature"}},
			From:   timestamppb.New(now.Add(-72 * time.Hour)), To: timestamppb.New(now.Add(time.Hour)),
			IncludeShared: true,
		})
		require.NoError(t, err)
		bySensor := map[int64]*pb.ReadingSeries{}
		for _, sr := range series.GetSeries() {
			bySensor[sr.GetSensorId()] = sr
		}
		require.Contains(t, bySensor, s.sensorID)
		assert.Equal(t, householdShareBoardName, bySensor[s.sensorID].GetBoardName())
		assert.Equal(t, householdShareOwnerName, bySensor[s.sensorID].GetOwnerDisplayName())
		assert.Equal(t, string(AccessChange), bySensor[s.sensorID].GetAccessLevel())
		assert.Empty(t, bySensor[s.sensorID].GetLocationPaths(), "an unshared location is not named")
		require.Len(t, bySensor[s.sensorID].GetPoints(), 1)
		require.Contains(t, bySensor, handedSensor)
		assert.Len(t, bySensor[handedSensor].GetPoints(), 1, "only the current ownership's readings")
		assert.NotContains(t, protojson.Format(series), householdShareRegionName)

		queryOmitted, err := s.srv.QueryReadings(s.memberCtx, &pb.QueryReadingsRequest{
			Filter: &pb.ReadingFilter{SensorTypes: []string{"temperature"}},
			From:   timestamppb.New(now.Add(-72 * time.Hour)), To: timestamppb.New(now.Add(time.Hour)),
		})
		require.NoError(t, err)
		assert.Empty(t, queryOmitted.GetSeries())
		assert.True(t, queryOmitted.GetSharedLeftOut())

		// ExportReadings: the member's rows carry no unshared location name.
		memberCSV, _, err := householdShareExport(t, s.srv, s.memberCtx, &pb.ExportReadingsRequest{
			Filter:        &pb.ReadingFilter{SensorTypes: []string{"temperature"}},
			From:          timestamppb.New(now.Add(-72 * time.Hour)),
			To:            timestamppb.New(now.Add(time.Hour)),
			Format:        pb.ExportFormat_EXPORT_FORMAT_CSV,
			IncludeShared: true,
		})
		require.NoError(t, err)
		assert.Contains(t, memberCSV, householdShareProbeName)
		assert.Contains(t, memberCSV, householdShareBoardName)
		assert.Contains(t, memberCSV, householdShareOwnerName)
		assert.NotContains(t, memberCSV, householdShareRegionName)
		_, _, err = householdShareExport(t, s.srv, s.memberCtx, &pb.ExportReadingsRequest{
			Filter: &pb.ReadingFilter{SensorTypes: []string{"temperature"}},
			From:   timestamppb.New(now.Add(-72 * time.Hour)), To: timestamppb.New(now.Add(time.Hour)),
			Format: pb.ExportFormat_EXPORT_FORMAT_CSV,
		})
		require.NoError(t, err)

		// Wiring: history, timeline and board detail all read as the owner does.
		wiring, err := s.srv.GetSensorWiringHistory(s.memberCtx, &pb.GetSensorWiringHistoryRequest{SensorId: s.sensorID})
		require.NoError(t, err)
		require.NotEmpty(t, wiring.GetPeriods())
		assert.Equal(t, householdShareSensorAddress, wiring.GetPeriods()[0].GetI2CAddress())

		timeline, err := s.srv.GetBoardSensorTimeline(s.memberCtx, &pb.GetBoardSensorTimelineRequest{BoardId: s.boardID})
		require.NoError(t, err)
		assert.Equal(t, householdShareOwnerName, timeline.GetOwnerDisplayName())
		assert.Equal(t, string(AccessChange), timeline.GetAccessLevel())
		require.Len(t, timeline.GetSensors(), 1)
		assert.Empty(t, timeline.GetSensors()[0].GetRegionName(), "an unshared location is not named")
		require.NotEmpty(t, timeline.GetSensors()[0].GetPeriods())
		assert.Equal(t, householdShareSensorAddress, timeline.GetSensors()[0].GetPeriods()[0].GetI2CAddress())
		assert.NotContains(t, protojson.Format(timeline), householdShareRegionName)

		// Configuration, sensor changes and firmware status.
		config, err := s.srv.GetDeviceConfig(s.memberCtx, &pb.GetDeviceConfigRequest{DeviceId: householdShareDevice})
		require.NoError(t, err)
		assert.True(t, config.GetFound(), "a member reads the board's configuration as the owner does")

		changes, err := s.srv.ListSensorChanges(s.memberCtx, &pb.ListSensorChangesRequest{BoardId: s.boardID})
		require.NoError(t, err)
		require.Len(t, changes.GetChanges(), 1)
		assert.Equal(t, changeID, changes.GetChanges()[0].GetChangeId())
		change, err := s.srv.GetSensorChange(s.memberCtx, &pb.GetSensorChangeRequest{ChangeId: changeID})
		require.NoError(t, err)
		assert.Equal(t, changeID, change.GetChange().GetChangeId())

		firmware, err := s.srv.GetBoardFirmwareStatus(s.memberCtx, &pb.GetBoardFirmwareStatusRequest{BoardId: s.boardID})
		require.NoError(t, err)
		assert.True(t, firmware.GetReported())
		assert.Equal(t, int64(5), firmware.GetRunningBuild())

		firmwareHistory, err := s.srv.GetBoardFirmwareHistory(s.memberCtx, &pb.GetBoardFirmwareHistoryRequest{BoardId: s.boardID})
		require.NoError(t, err)
		require.NotEmpty(t, firmwareHistory.GetReleases())
		assert.Equal(t, int64(5), firmwareHistory.GetReleases()[0].GetRelease().GetBuildNumber())
		assert.Equal(t, release.BuildNumber, firmwareHistory.GetReleases()[0].GetRelease().GetBuildNumber())

		// Locations stay the owner's: the member's region tree names none of them.
		tree, err := s.srv.GetRegionTree(s.memberCtx, &pb.GetRegionTreeRequest{})
		require.NoError(t, err)
		assert.NotContains(t, protojson.Format(tree), householdShareRegionName)
	})

	t.Run("friend", func(t *testing.T) {
		boards, err := s.srv.ListBoardsWithState(s.friendCtx, &pb.ListBoardsWithStateRequest{IncludeShared: true})
		require.NoError(t, err)
		row := householdShareBoardByID(t, boards.GetBoards(), s.boardID)
		assert.Equal(t, householdShareOwnerName, row.GetOwnerDisplayName())
		assert.Equal(t, string(AccessView), row.GetAccessLevel())
		assert.Nil(t, row.GetOwner())
		assert.Nil(t, row.RecordedRegionId)
		assert.Empty(t, row.GetRecordedRegionName())
		assert.False(t, row.GetPlacedSomewhereNotShared(), "a friend is never told a placement exists")

		detail, err := s.srv.GetBoardDetail(s.friendCtx, &pb.GetBoardDetailRequest{BoardId: s.boardID})
		require.NoError(t, err)
		require.Len(t, detail.GetSensors(), 1)
		sd := detail.GetSensors()[0]
		assert.Equal(t, householdShareProbeName, sd.GetSensorName())
		assert.Nil(t, sd.I2CAddress, "a friend never sees wiring")
		assert.False(t, sd.GetPlacedSomewhereNotShared())
		assert.Nil(t, sd.RegionId)
		require.NotNil(t, sd.GetLatestReading())

		config, err := s.srv.GetDeviceConfig(s.friendCtx, &pb.GetDeviceConfigRequest{DeviceId: householdShareDevice})
		require.NoError(t, err)
		assert.False(t, config.GetFound(), "a friend never sees configuration")
		for _, err := range []error{
			func() error {
				_, err := s.srv.GetSensorWiringHistory(s.friendCtx, &pb.GetSensorWiringHistoryRequest{SensorId: s.sensorID})
				return err
			}(),
			func() error {
				_, err := s.srv.ListSensorChanges(s.friendCtx, &pb.ListSensorChangesRequest{BoardId: s.boardID})
				return err
			}(),
			func() error {
				_, err := s.srv.GetBoardFirmwareStatus(s.friendCtx, &pb.GetBoardFirmwareStatusRequest{BoardId: s.boardID})
				return err
			}(),
		} {
			require.Error(t, err)
			assert.Equal(t, codes.NotFound, status.Code(err))
		}
	})

	t.Run("friend and member gets the wider view", func(t *testing.T) {
		detail, err := s.srv.GetBoardDetail(s.bothCtx, &pb.GetBoardDetailRequest{BoardId: s.boardID})
		require.NoError(t, err)
		require.Len(t, detail.GetSensors(), 1)
		sd := detail.GetSensors()[0]
		assert.Equal(t, householdShareSensorAddress, sd.GetI2CAddress(), "the household grant is wider than the friend share")
		assert.True(t, sd.GetPlacedSomewhereNotShared())
		config, err := s.srv.GetDeviceConfig(s.bothCtx, &pb.GetDeviceConfigRequest{DeviceId: householdShareDevice})
		require.NoError(t, err)
		assert.True(t, config.GetFound())
	})

	t.Run("former member", func(t *testing.T) {
		_, err := s.srv.RemoveMember(s.managerCtx, &pb.RemoveMemberRequest{LeaflabUserId: s.memberID})
		require.NoError(t, err)

		// A member who has left loses every read; the board looks nonexistent.
		assert.Empty(t, s.boardIDs(s.memberCtx, true))
		_, err = s.srv.GetBoardDetail(s.memberCtx, &pb.GetBoardDetailRequest{BoardId: s.boardID})
		require.Equal(t, codes.NotFound, status.Code(err))
		_, unknownErr := s.srv.GetBoardDetail(s.memberCtx, &pb.GetBoardDetailRequest{BoardId: 987654321})
		require.Error(t, unknownErr)
		assert.Equal(t, householdShareNotFoundShape(unknownErr, 987654321),
			householdShareNotFoundShape(err, s.boardID), "a removed member's board reads like an unknown id")
		_, err = s.srv.GetSensorReadingHistory(s.memberCtx, &pb.GetSensorReadingHistoryRequest{
			SensorId: s.sensorID, From: timestamppb.New(now.Add(-72 * time.Hour)), To: timestamppb.New(now.Add(time.Hour)),
		})
		assert.Equal(t, codes.NotFound, status.Code(err))
		_, err = s.srv.GetBoardSensorTimeline(s.memberCtx, &pb.GetBoardSensorTimelineRequest{BoardId: s.boardID})
		assert.Equal(t, codes.NotFound, status.Code(err))
		_, err = s.srv.GetSensorWiringHistory(s.memberCtx, &pb.GetSensorWiringHistoryRequest{SensorId: s.sensorID})
		assert.Equal(t, codes.NotFound, status.Code(err))
		_, err = s.srv.ListSensorChanges(s.memberCtx, &pb.ListSensorChangesRequest{BoardId: s.boardID})
		assert.Equal(t, codes.NotFound, status.Code(err))
		_, err = s.srv.GetBoardFirmwareStatus(s.memberCtx, &pb.GetBoardFirmwareStatusRequest{BoardId: s.boardID})
		assert.Equal(t, codes.NotFound, status.Code(err))
		config, err := s.srv.GetDeviceConfig(s.memberCtx, &pb.GetDeviceConfigRequest{DeviceId: householdShareDevice})
		require.NoError(t, err)
		assert.False(t, config.GetFound())

		// Both share lists are empty and an export sends no row.
		list, err := s.srv.ListShares(s.memberCtx, &pb.ListSharesRequest{})
		require.NoError(t, err)
		assert.Empty(t, list.GetSharedWithMe())
		_, _, err = householdShareExport(t, s.srv, s.memberCtx, &pb.ExportReadingsRequest{
			Filter: &pb.ReadingFilter{BoardIds: []int64{s.boardID}},
			From:   timestamppb.New(now.Add(-72 * time.Hour)), To: timestamppb.New(now.Add(time.Hour)),
			Format: pb.ExportFormat_EXPORT_FORMAT_CSV, IncludeShared: true,
		})
		require.Error(t, err, "a removed member's export of the board is refused")
		assert.Equal(t, codes.NotFound, status.Code(err))
	})

	t.Run("unrelated", func(t *testing.T) {
		assert.Empty(t, s.boardIDs(s.strangerCtx, true))
		_, err := s.srv.GetBoardDetail(s.strangerCtx, &pb.GetBoardDetailRequest{BoardId: s.boardID})
		require.Equal(t, codes.NotFound, status.Code(err))
		_, unknownErr := s.srv.GetBoardDetail(s.strangerCtx, &pb.GetBoardDetailRequest{BoardId: 987654321})
		require.Error(t, unknownErr)
		assert.Equal(t, householdShareNotFoundShape(unknownErr, 987654321), householdShareNotFoundShape(err, s.boardID))

		sensors, err := s.srv.ListSensors(s.strangerCtx, &pb.ListSensorsRequest{IncludeShared: true})
		require.NoError(t, err)
		assert.Empty(t, sensors.GetSensors())
		boards, err := s.srv.ListBoards(s.strangerCtx, &pb.ListBoardsRequest{IncludeShared: true})
		require.NoError(t, err)
		assert.Empty(t, boards.GetBoards())
		list, err := s.srv.ListShares(s.strangerCtx, &pb.ListSharesRequest{})
		require.NoError(t, err)
		assert.Empty(t, list.GetSharedWithMe())
		assert.Empty(t, list.GetSharedByMe())

		_, err = s.srv.GetSensorReadingHistory(s.strangerCtx, &pb.GetSensorReadingHistoryRequest{
			SensorId: s.sensorID, From: timestamppb.New(now.Add(-72 * time.Hour)), To: timestamppb.New(now.Add(time.Hour)),
		})
		assert.Equal(t, codes.NotFound, status.Code(err))
		for _, err := range []error{
			func() error {
				_, err := s.srv.GetSensorWiringHistory(s.strangerCtx, &pb.GetSensorWiringHistoryRequest{SensorId: s.sensorID})
				return err
			}(),
			func() error {
				_, err := s.srv.ListSensorChanges(s.strangerCtx, &pb.ListSensorChangesRequest{BoardId: s.boardID})
				return err
			}(),
			func() error {
				_, err := s.srv.GetBoardFirmwareStatus(s.strangerCtx, &pb.GetBoardFirmwareStatusRequest{BoardId: s.boardID})
				return err
			}(),
			func() error {
				_, err := s.srv.GetBoardSensorTimeline(s.strangerCtx, &pb.GetBoardSensorTimelineRequest{BoardId: s.boardID})
				return err
			}(),
		} {
			require.Error(t, err)
			assert.Equal(t, codes.NotFound, status.Code(err))
		}
		config, err := s.srv.GetDeviceConfig(s.strangerCtx, &pb.GetDeviceConfigRequest{DeviceId: householdShareDevice})
		require.NoError(t, err)
		assert.False(t, config.GetFound())

		_, err = s.srv.QueryReadings(s.strangerCtx, &pb.QueryReadingsRequest{
			Filter: &pb.ReadingFilter{BoardIds: []int64{s.boardID}},
			From:   timestamppb.New(now.Add(-72 * time.Hour)), To: timestamppb.New(now.Add(time.Hour)),
			IncludeShared: true,
		})
		require.Error(t, err, "an unrelated caller naming the shared board is refused")
		assert.Equal(t, codes.NotFound, status.Code(err))
		_, _, err = householdShareExport(t, s.srv, s.strangerCtx, &pb.ExportReadingsRequest{
			Filter: &pb.ReadingFilter{BoardIds: []int64{s.boardID}},
			From:   timestamppb.New(now.Add(-72 * time.Hour)), To: timestamppb.New(now.Add(time.Hour)),
			Format: pb.ExportFormat_EXPORT_FORMAT_CSV, IncludeShared: true,
		})
		require.Error(t, err, "an unrelated caller's export of the board is refused")
		assert.Equal(t, codes.NotFound, status.Code(err))

		tree, err := s.srv.GetRegionTree(s.strangerCtx, &pb.GetRegionTreeRequest{})
		require.NoError(t, err)
		assert.NotContains(t, protojson.Format(tree), householdShareRegionName)
	})
}

// TestHouseholdShare_RealDB_EndingPaths covers every way a household share
// ends without being withdrawn, and that a closed share never revives.
func TestHouseholdShare_RealDB_EndingPaths(t *testing.T) {
	t.Run("owner removed from the household", func(t *testing.T) {
		s := newHouseholdShareScene(t)
		shareID := s.shareBoard(s.boardID)
		require.Contains(t, s.boardIDs(s.memberCtx, true), s.boardID)

		_, err := s.srv.RemoveMember(s.managerCtx, &pb.RemoveMemberRequest{LeaflabUserId: s.ownerID})
		require.NoError(t, err)

		// The share ends in the same transaction as the membership, names no
		// ender, and the ended row is kept.
		shareValidTo := householdShareValidTo(t, s.pool, shareID)
		require.NotNil(t, shareValidTo)
		var membershipValidTo *time.Time
		require.NoError(t, s.pool.QueryRow(s.ctx, `
			SELECT valid_to FROM household_membership
			WHERE leaflab_user_id = $1 ORDER BY household_membership_id DESC LIMIT 1
		`, s.ownerID).Scan(&membershipValidTo))
		require.NotNil(t, membershipValidTo)
		assert.True(t, shareValidTo.Equal(*membershipValidTo), "the share ends when the membership does")
		var endedBy *int64
		require.NoError(t, s.pool.QueryRow(s.ctx,
			`SELECT ended_by_leaflab_user_id FROM household_share WHERE household_share_id = $1`, shareID).Scan(&endedBy))
		assert.Nil(t, endedBy, "a share the system ends names no ender")

		// The member loses access at once.
		assert.NotContains(t, s.boardIDs(s.memberCtx, true), s.boardID)
		_, err = s.srv.GetBoardDetail(s.memberCtx, &pb.GetBoardDetailRequest{BoardId: s.boardID})
		assert.Equal(t, codes.NotFound, status.Code(err))

		// Rejoining never revives the closed share; the owner must share again.
		inv, err := s.srv.InviteToHousehold(s.managerCtx, &pb.InviteToHouseholdRequest{RecipientEmail: householdShareOwnerEmail})
		require.NoError(t, err)
		_, err = s.srv.RespondToInvitation(s.ownerCtx, &pb.RespondToInvitationRequest{
			HouseholdInvitationId: inv.GetHouseholdInvitationId(), Accept: true,
		})
		require.NoError(t, err)
		assert.Zero(t, householdIntegCount(t, s.pool,
			`SELECT count(*) FROM household_share WHERE household_id = $1 AND valid_to IS NULL`, s.householdID))
		assert.NotContains(t, s.boardIDs(s.memberCtx, true), s.boardID)

		reshared := s.shareBoard(s.boardID)
		assert.NotEqual(t, shareID, reshared)
		assert.Contains(t, s.boardIDs(s.memberCtx, true), s.boardID)
	})

	t.Run("owner leaves the household", func(t *testing.T) {
		s := newHouseholdShareScene(t)
		shareID := s.shareBoard(s.boardID)
		_, err := s.srv.LeaveHousehold(s.ownerCtx, &pb.LeaveHouseholdRequest{})
		require.NoError(t, err)
		require.NotNil(t, householdShareValidTo(t, s.pool, shareID))
		assert.NotContains(t, s.boardIDs(s.memberCtx, true), s.boardID)

		// Rejoining does not reopen it.
		inv, err := s.srv.InviteToHousehold(s.managerCtx, &pb.InviteToHouseholdRequest{RecipientEmail: householdShareOwnerEmail})
		require.NoError(t, err)
		_, err = s.srv.RespondToInvitation(s.ownerCtx, &pb.RespondToInvitationRequest{
			HouseholdInvitationId: inv.GetHouseholdInvitationId(), Accept: true,
		})
		require.NoError(t, err)
		assert.Zero(t, householdIntegCount(t, s.pool,
			`SELECT count(*) FROM household_share WHERE household_id = $1 AND valid_to IS NULL`, s.householdID))
		assert.NotContains(t, s.boardIDs(s.memberCtx, true), s.boardID)
	})

	t.Run("dissolving the household", func(t *testing.T) {
		s := newHouseholdShareScene(t)
		boardShareID := s.shareBoard(s.boardID)
		locationShareID := s.shareRegion(s.regionID)

		// The manager leaving dissolves the household: every share of it ends.
		_, err := s.srv.LeaveHousehold(s.managerCtx, &pb.LeaveHouseholdRequest{})
		require.NoError(t, err)
		assert.Zero(t, householdIntegCount(t, s.pool,
			`SELECT count(*) FROM household_share WHERE household_id = $1 AND valid_to IS NULL`, s.householdID))
		assert.NotNil(t, householdShareValidTo(t, s.pool, boardShareID), "the ended row is kept")
		assert.NotNil(t, householdShareValidTo(t, s.pool, locationShareID), "the ended row is kept")

		// Members lose access and their share lists.
		assert.NotContains(t, s.boardIDs(s.memberCtx, true), s.boardID)
		_, err = s.srv.GetBoardDetail(s.memberCtx, &pb.GetBoardDetailRequest{BoardId: s.boardID})
		assert.Equal(t, codes.NotFound, status.Code(err))
		list, err := s.srv.ListShares(s.memberCtx, &pb.ListSharesRequest{})
		require.NoError(t, err)
		assert.Empty(t, list.GetSharedWithMe())
		assert.Empty(t, list.GetSharedByMe())

		// The owner is in no household, so sharing with one is refused.
		_, err = s.srv.ShareWithHousehold(s.ownerCtx, &pb.ShareWithHouseholdRequest{
			Target: &pb.ShareWithHouseholdRequest_BoardId{BoardId: s.boardID},
		})
		assert.Equal(t, codes.FailedPrecondition, status.Code(err))
	})

	t.Run("ownership change", func(t *testing.T) {
		s := newHouseholdShareScene(t)
		shareID := s.shareBoard(s.boardID)
		adminID := householdIntegSeedUser(t, s.pool, householdShareAdminSub, "Household Admin", "hh-share-admin@example.com", true)
		require.NoError(t, s.repo.GrantRole(s.ctx, adminID, adminRole))
		adminCtx := householdIntegCtx(householdShareAdminSub)

		require.Contains(t, s.boardIDs(s.memberCtx, true), s.boardID)
		_, err := s.srv.ReassignBoardOwner(adminCtx, &pb.ReassignBoardOwnerRequest{
			BoardId: s.boardID, NewOwnerLeaflabUserId: s.strangerID,
		})
		require.NoError(t, err)

		// The board's household share ends with the ownership period it bound.
		shareValidTo := householdShareValidTo(t, s.pool, shareID)
		require.NotNil(t, shareValidTo)
		var ownershipValidTo *time.Time
		require.NoError(t, s.pool.QueryRow(s.ctx, `
			SELECT valid_to FROM board_owner_history WHERE board_id = $1 AND leaflab_user_id = $2
		`, s.boardID, s.ownerID).Scan(&ownershipValidTo))
		require.NotNil(t, ownershipValidTo)
		assert.Equal(t, *ownershipValidTo, *shareValidTo)

		// The member and the former owner get nothing; the board looks nonexistent.
		assert.NotContains(t, s.boardIDs(s.memberCtx, true), s.boardID)
		_, err = s.srv.GetBoardDetail(s.memberCtx, &pb.GetBoardDetailRequest{BoardId: s.boardID})
		assert.Equal(t, codes.NotFound, status.Code(err))
		_, err = s.srv.GetBoardDetail(s.ownerCtx, &pb.GetBoardDetailRequest{BoardId: s.boardID})
		assert.Equal(t, codes.NotFound, status.Code(err))
		list, err := s.srv.ListShares(s.memberCtx, &pb.ListSharesRequest{})
		require.NoError(t, err)
		assert.Empty(t, list.GetSharedWithMe())

		// The new owner sees the board as its owner; the ended share stays ended.
		detail, err := s.srv.GetBoardDetail(s.strangerCtx, &pb.GetBoardDetailRequest{BoardId: s.boardID})
		require.NoError(t, err)
		assert.True(t, detail.GetOwnedByCaller())
		assert.NotNil(t, householdShareValidTo(t, s.pool, shareID))
	})

	t.Run("same-owner repair or re-enrolment ends nothing", func(t *testing.T) {
		s := newHouseholdShareScene(t)
		shareID := s.shareBoard(s.boardID)
		ownershipID := householdShareOpenOwnershipID(t, s.pool, s.boardID)

		// A re-pair by the same owner replaces only the board's device
		// credential; board_owner_history stays open, so the share stays open.
		_, err := s.srv.CreateRepairCode(s.ownerCtx, &pb.CreateRepairCodeRequest{BoardId: s.boardID})
		require.NoError(t, err)
		_, err = s.srv.CreateEnrolmentCode(s.ownerCtx, &pb.CreateEnrolmentCodeRequest{})
		require.NoError(t, err)
		_, err = s.pool.Exec(s.ctx, `UPDATE device_credential SET valid_to = NOW() WHERE board_id = $1 AND valid_to IS NULL`, s.boardID)
		require.NoError(t, err)
		_, err = s.pool.Exec(s.ctx, `
			INSERT INTO device_credential (board_id, credential_hash, valid_from) VALUES ($1, 'hh-share-repair', NOW())`, s.boardID)
		require.NoError(t, err)

		assert.Nil(t, householdShareValidTo(t, s.pool, shareID), "a same-owner re-enrolment must not end the share")
		assert.Equal(t, ownershipID, householdShareOpenOwnershipID(t, s.pool, s.boardID),
			"the same owner's ownership period is untouched")
		assert.Contains(t, s.boardIDs(s.memberCtx, true), s.boardID)
	})
}

// TestHouseholdShare_RealDB_MemberOwnerOnlyWritesRefused: a household member
// gets no owner-only or trust action, by any route, and nothing is written.
func TestHouseholdShare_RealDB_MemberOwnerOnlyWritesRefused(t *testing.T) {
	s := newHouseholdShareScene(t)
	boardShareID := s.shareBoard(s.boardID)
	locationShareID := s.shareRegion(s.regionID)
	release := releaseTestInsert(t, s.repo, 5, "esp32")
	friendShare, err := s.repo.CreateBoardShare(s.ctx, s.boardID, s.friendID, s.ownerID)
	require.NoError(t, err)
	regionID := s.regionID

	cases := []struct {
		who  string
		code codes.Code
		call func(context.Context) error
	}{
		{"release the shared board", codes.PermissionDenied, func(ctx context.Context) error {
			_, err := s.srv.ReleaseBoard(ctx, &pb.ReleaseBoardRequest{BoardId: s.boardID})
			return err
		}},
		{"create a repair code", codes.PermissionDenied, func(ctx context.Context) error {
			_, err := s.srv.CreateRepairCode(ctx, &pb.CreateRepairCodeRequest{BoardId: s.boardID})
			return err
		}},
		{"approve firmware", codes.PermissionDenied, func(ctx context.Context) error {
			_, err := s.srv.ApproveRelease(ctx, &pb.ApproveReleaseRequest{BoardId: s.boardID, ReleaseId: release.ReleaseID})
			return err
		}},
		{"queue a development build", codes.PermissionDenied, func(ctx context.Context) error {
			_, err := s.srv.QueueDevOffer(ctx, &pb.QueueDevOfferRequest{BoardId: s.boardID, Build: 100, Size: 10, Sha256: twoOwnerOwnershipSHA})
			return err
		}},
		{"request a development upload", codes.PermissionDenied, func(ctx context.Context) error {
			_, err := s.srv.RequestDevUpload(ctx, &pb.RequestDevUploadRequest{BoardId: s.boardID, Build: 100, Size: 10})
			return err
		}},
		{"share the board with a friend", codes.PermissionDenied, func(ctx context.Context) error {
			_, err := s.srv.ShareBoard(ctx, &pb.ShareBoardRequest{BoardId: s.boardID, RecipientEmail: householdShareStrangerEmail})
			return err
		}},
		{"end the owner's friend share", codes.PermissionDenied, func(ctx context.Context) error {
			_, err := s.srv.EndBoardShare(ctx, &pb.EndBoardShareRequest{BoardShareId: friendShare.BoardShareID})
			return err
		}},
		{"share the board with the household again", codes.PermissionDenied, func(ctx context.Context) error {
			_, err := s.srv.ShareWithHousehold(ctx, &pb.ShareWithHouseholdRequest{
				Target: &pb.ShareWithHouseholdRequest_BoardId{BoardId: s.boardID},
			})
			return err
		}},
		{"share the owner's location with the household", codes.PermissionDenied, func(ctx context.Context) error {
			_, err := s.srv.ShareWithHousehold(ctx, &pb.ShareWithHouseholdRequest{
				Target: &pb.ShareWithHouseholdRequest_RegionId{RegionId: regionID},
			})
			return err
		}},
		{"withdraw the owner's household share", codes.PermissionDenied, func(ctx context.Context) error {
			_, err := s.srv.EndHouseholdShare(ctx, &pb.EndHouseholdShareRequest{HouseholdShareId: boardShareID})
			return err
		}},
		{"rename the owner's location", codes.PermissionDenied, func(ctx context.Context) error {
			_, err := s.srv.RenameRegion(ctx, &pb.RenameRegionRequest{RegionId: regionID, Name: "hh-share-hijacked"})
			return err
		}},
		{"move the owner's location", codes.PermissionDenied, func(ctx context.Context) error {
			_, err := s.srv.ReparentRegion(ctx, &pb.ReparentRegionRequest{RegionId: regionID, ParentRegionId: 0})
			return err
		}},
		{"create a location under the owner's", codes.PermissionDenied, func(ctx context.Context) error {
			_, err := s.srv.CreateRegion(ctx, &pb.CreateRegionRequest{Name: "hh-share-child", ParentRegionId: regionID})
			return err
		}},
	}
	for _, c := range cases {
		t.Run(c.who, func(t *testing.T) {
			before := credentialScopeSnapshot(t, s.pool)
			err := c.call(s.memberCtx)
			require.Error(t, err, c.who)
			assert.Equal(t, c.code, status.Code(err), "%s: %v", c.who, err)
			if c.code == codes.PermissionDenied {
				assert.Contains(t, status.Convert(err).Message(), "belongs to the owner", c.who)
			}
			assert.Equal(t, before, credentialScopeSnapshot(t, s.pool), "%s changed the database on refusal", c.who)
		})
	}
	// The owner's location share is untouched by all of the above.
	assert.Nil(t, householdShareValidTo(t, s.pool, locationShareID))
}

// TestHouseholdShare_RealDB_MemberHelpRunWritesAllowed: M17-07 opens the
// help-run change set to a current household member, and every change is
// recorded under the member, not the owner. The owner-only actions above stay
// refused for good.
func TestHouseholdShare_RealDB_MemberHelpRunWritesAllowed(t *testing.T) {
	s := newHouseholdShareScene(t)
	s.shareBoard(s.boardID)
	s.shareRegion(s.regionID)
	childID, err := s.repo.CreateRegion(s.ctx, "hh-share-child-room", &s.regionID, s.ownerID)
	require.NoError(t, err)

	_, err = s.srv.RenameBoard(s.memberCtx, &pb.RenameBoardRequest{BoardId: s.boardID, Name: "hh-share-renamed"})
	require.NoError(t, err)
	_, err = s.srv.RenameSensor(s.memberCtx, &pb.RenameSensorRequest{SensorId: s.sensorID, Name: "hh-share-renamed-probe"})
	require.NoError(t, err)
	_, err = s.srv.PushDeviceConfig(s.memberCtx, &pb.PushDeviceConfigRequest{DeviceId: householdShareDevice})
	require.NoError(t, err)
	_, err = s.srv.PlaceSensor(s.memberCtx, &pb.PlaceSensorRequest{SensorId: s.sensorID, RegionId: childID})
	require.NoError(t, err)
	_, err = s.srv.SetBoardRegion(s.memberCtx, &pb.SetBoardRegionRequest{BoardId: s.boardID, RegionId: &childID})
	require.NoError(t, err)
	_, err = s.srv.RetireSensor(s.memberCtx, &pb.RetireSensorRequest{SensorId: s.sensorID})
	require.NoError(t, err)

	detail, err := s.srv.GetBoardDetail(s.memberCtx, &pb.GetBoardDetailRequest{BoardId: s.boardID})
	require.NoError(t, err)
	assert.Equal(t, "hh-share-renamed", detail.GetBoardName())
	assert.Equal(t, householdShareOwnerName, detail.GetOwnerDisplayName(), "the board stays the owner's")

	records, err := s.repo.ListBoardChanges(s.ctx, s.boardID, boardChangeMaxLimit)
	require.NoError(t, err)
	require.NotEmpty(t, records)
	kinds := map[string]bool{}
	for _, rec := range records {
		assert.Equal(t, s.memberID, rec.ActorUserID, "change %s must be recorded under the member", rec.ChangeKind)
		kinds[rec.ChangeKind] = true
	}
	for _, kind := range []string{
		boardChangeKindRename, boardChangeKindSensorRename, boardChangeKindConfigPush,
		boardChangeKindSensorPlacement, boardChangeKindBoardPlacement, boardChangeKindSensorRetire,
	} {
		assert.True(t, kinds[kind], "expected a %s row", kind)
	}
}

// householdShareWithdrawingExportStream withdraws the share once the first
// export chunk has been sent, so the open stream spans the withdrawal.
type householdShareWithdrawingExportStream struct {
	integrationExportStream
	onFirstChunk func()
	sentChunks   int
}

func (s *householdShareWithdrawingExportStream) Send(chunk *pb.ExportReadingsChunk) error {
	if err := s.integrationExportStream.Send(chunk); err != nil {
		return err
	}
	s.sentChunks++
	if s.sentChunks == 1 && s.onFirstChunk != nil {
		s.onFirstChunk()
	}
	return nil
}

// TestHouseholdShare_RealDB_OpenExportStreamAcrossWithdrawal: an export stream
// already open when the share is withdrawn stops, and a later request gets
// nothing.
func TestHouseholdShare_RealDB_OpenExportStreamAcrossWithdrawal(t *testing.T) {
	s := newHouseholdShareScene(t)
	shareID := s.shareBoard(s.boardID)
	now := time.Now()

	// Move the ownership window back so every seeded reading is inside it, then
	// seed enough readings that the CSV export flushes more than one 64 KiB chunk.
	_, err := s.pool.Exec(s.ctx, `
		UPDATE board_owner_history SET valid_from = NOW() - INTERVAL '3 hours'
		WHERE board_id = $1 AND valid_to IS NULL`, s.boardID)
	require.NoError(t, err)
	_, err = s.pool.Exec(s.ctx, `
		INSERT INTO sensor_reading (sensor_id, region_id, value, valid, uptime_s, recorded_at)
		SELECT $1, $2, 21.5, TRUE, g, $3::timestamptz + (g || ' seconds')::interval
		FROM generate_series(1, 1500) AS g
	`, s.sensorID, s.regionID, now.Add(-2*time.Hour))
	require.NoError(t, err)

	var withdrawErr error
	withdrew := false
	stream := &householdShareWithdrawingExportStream{
		integrationExportStream: integrationExportStream{ctx: s.memberCtx},
	}
	stream.onFirstChunk = func() {
		if withdrew {
			return
		}
		withdrew = true
		_, withdrawErr = s.srv.EndHouseholdShare(s.ownerCtx, &pb.EndHouseholdShareRequest{HouseholdShareId: shareID})
	}
	err = s.srv.ExportReadings(&pb.ExportReadingsRequest{
		Filter:        &pb.ReadingFilter{SensorTypes: []string{"temperature"}},
		From:          timestamppb.New(now.Add(-3 * time.Hour)),
		To:            timestamppb.New(now.Add(time.Hour)),
		Format:        pb.ExportFormat_EXPORT_FORMAT_CSV,
		IncludeShared: true,
	}, stream)
	require.Error(t, err, "an open export must not keep sending after the share is withdrawn")
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	assert.Contains(t, status.Convert(err).Message(), "access to exported content ended")
	require.True(t, withdrew, "the first chunk arrived before the withdrawal")
	require.NoError(t, withdrawErr)
	assert.Equal(t, 1, stream.sentChunks, "no chunk follows the withdrawal")
	assert.NotNil(t, householdShareValidTo(t, s.pool, shareID))

	// A fresh request gets nothing: naming the board reads as an unknown board,
	// and a sensor-type filter finds no visible sensor type at all.
	_, _, err = householdShareExport(t, s.srv, s.memberCtx, &pb.ExportReadingsRequest{
		Filter: &pb.ReadingFilter{BoardIds: []int64{s.boardID}},
		From:   timestamppb.New(now.Add(-3 * time.Hour)), To: timestamppb.New(now.Add(time.Hour)),
		Format: pb.ExportFormat_EXPORT_FORMAT_CSV, IncludeShared: true,
	})
	require.Error(t, err)
	assert.Equal(t, codes.NotFound, status.Code(err), "a withdrawn board's export looks like an unknown board")
	_, _, err = householdShareExport(t, s.srv, s.memberCtx, &pb.ExportReadingsRequest{
		Filter: &pb.ReadingFilter{SensorTypes: []string{"temperature"}},
		From:   timestamppb.New(now.Add(-3 * time.Hour)), To: timestamppb.New(now.Add(time.Hour)),
		Format: pb.ExportFormat_EXPORT_FORMAT_CSV, IncludeShared: true,
	})
	require.Error(t, err, "no sensor type is visible to the member after withdrawal")
	assert.Equal(t, codes.NotFound, status.Code(err))
}
