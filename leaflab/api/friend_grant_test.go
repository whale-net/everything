package main

import (
	"bytes"
	"context"
	"encoding/csv"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/apitoken"
	"github.com/whale-net/everything/libs/go/grpcauth"
	"github.com/whale-net/everything/libs/go/whagent"
)

var (
	friendGrantOwnerSub    = "friend-owner"
	friendGrantFriendSub   = "friend-bob"
	friendGrantFormerSub   = "friend-former"
	friendGrantStrangerSub = "friend-stranger"
)

const (
	friendGrantOwnerID    int64 = 1
	friendGrantFriendID   int64 = 2
	friendGrantFormerID   int64 = 3
	friendGrantStrangerID int64 = 4
	friendGrantBoardID    int64 = 10
	friendGrantOwnBoardID int64 = 20
	friendGrantSensorID   int64 = 1
	friendGrantHiddenID   int64 = 2
	friendGrantOwnSensor  int64 = 3
	friendGrantRegionID   int64 = 50
)

// friendAnswer mirrors the friend branch of the real access rule.
func friendAnswer(userID int64, thing Thing, b VisibleBoard) AccessAnswer {
	ans := AccessAnswer{
		UserID:           userID,
		Thing:            thing,
		MaySee:           true,
		MayChange:        false,
		Level:            AccessView,
		Disclose:         friendFieldClasses(),
		Grant:            &GrantRef{Kind: GrantFriend, ID: 9001},
		OwnerDisplayName: b.OwnerDisplayName,
	}
	if !b.HistoryFrom.IsZero() {
		ans.Earliest = b.HistoryFrom
		ans.ReadingLimit = &ReadingLimit{From: b.HistoryFrom}
	}
	return ans
}

// ListSensors backs ListSensors/ListSensorTypes with the fixture rows.
func (q *queryFakeRepo) ListSensors(_ context.Context, filter SensorFilter) ([]SensorSummaryRow, error) {
	out := make([]SensorSummaryRow, 0, len(q.sensorRows))
	for _, row := range q.sensorRows {
		if filter.BoardID != nil && row.BoardID != *filter.BoardID {
			continue
		}
		if filter.SensorType != nil && row.SensorType != *filter.SensorType {
			continue
		}
		if filter.NameQuery != nil && !strings.Contains(strings.ToLower(row.SensorName), strings.ToLower(*filter.NameQuery)) {
			continue
		}
		out = append(out, row)
	}
	return out, nil
}

type friendGrantFixture struct {
	repo *queryFakeRepo
	srv  *LeafLabAPIServer
	from time.Time
	to   time.Time
	now  time.Time
}

func newFriendGrantFixture(t *testing.T) *friendGrantFixture {
	t.Helper()
	q := newQueryFakeRepo()
	q.users = map[string]int64{
		friendGrantOwnerSub:    friendGrantOwnerID,
		friendGrantFriendSub:   friendGrantFriendID,
		friendGrantFormerSub:   friendGrantFormerID,
		friendGrantStrangerSub: friendGrantStrangerID,
	}
	q.owners[friendGrantBoardID] = friendGrantOwnerID
	q.owners[friendGrantOwnBoardID] = friendGrantOwnerID
	q.devices["shared-dev"] = friendGrantBoardID
	q.devices["own-dev"] = friendGrantOwnBoardID
	q.sensorBoards[friendGrantSensorID] = friendGrantBoardID
	q.sensorBoards[friendGrantHiddenID] = friendGrantBoardID
	q.sensorBoards[friendGrantOwnSensor] = friendGrantOwnBoardID

	now := time.Now().UTC()
	windowStart := now.Add(-2 * time.Hour)
	recent := now.Add(-time.Minute)
	from := windowStart.Add(-time.Hour)
	to := now

	owner := &OwnerRow{LeafLabUserID: friendGrantOwnerID, DisplayName: "Owner Alice", PreferredUsername: "alice", Email: "owner@example.com"}
	regionID := friendGrantRegionID
	q.regions[regionID] = RegionIdentity{RegionID: regionID, Name: "Owner Shed", OwnerLeaflabUserID: int64Ptr(friendGrantOwnerID)}
	q.boardIdentity[friendGrantBoardID] = BoardIdentity{
		DeviceID:           "shared-dev",
		BoardName:          strPtr("Shared Bench"),
		Owner:              owner,
		RecordedRegionID:   &regionID,
		RecordedRegionName: "Owner Shed",
		LastSeenAt:         &recent,
	}
	q.boardIdentity[friendGrantOwnBoardID] = BoardIdentity{
		DeviceID:  "own-dev",
		BoardName: strPtr("Own Bench"),
		Owner:     owner,
	}

	latestValue := 21.5
	latestValid := true
	addr := uint32(0x44)
	q.sensorDetails[friendGrantBoardID] = []SensorDetailRow{
		{
			SensorID:          friendGrantSensorID,
			SensorName:        "Soil",
			Unit:              "C",
			SensorTypeName:    "temperature",
			LatestValue:       &latestValue,
			LatestRecordedAt:  &recent,
			LatestValid:       &latestValid,
			RegionID:          &regionID,
			RegionName:        "Owner Shed",
			ChipName:          "temperature-chip",
			I2CAddress:        &addr,
			MissingFromReport: false,
		},
		{
			SensorID:       friendGrantHiddenID,
			SensorName:     "Retired",
			Unit:           "C",
			SensorTypeName: "temperature",
		},
	}
	q.sensorDetails[friendGrantOwnBoardID] = []SensorDetailRow{
		{SensorID: friendGrantOwnSensor, SensorName: "Own Soil", Unit: "C", SensorTypeName: "temperature"},
	}
	q.sensorHistory[friendGrantSensorID] = &SensorReadingHistory{
		Points: []ReadingPoint{{RecordedAt: recent, Value: 21.5}},
	}
	q.hiddenSensors = map[int64]bool{friendGrantHiddenID: true}

	q.boardsWithState = []BoardWithReadingRow{
		{
			BoardID:            friendGrantBoardID,
			DeviceID:           "shared-dev",
			LastReadingAt:      &recent,
			BoardName:          strPtr("Shared Bench"),
			Owner:              owner,
			RecordedRegionID:   &regionID,
			RecordedRegionName: "Owner Shed",
			LastHeardAt:        &recent,
		},
		{
			BoardID:   friendGrantOwnBoardID,
			DeviceID:  "own-dev",
			BoardName: strPtr("Own Bench"),
			Owner:     owner,
		},
	}
	q.sensorRows = []SensorSummaryRow{
		{
			SensorID: friendGrantSensorID, SensorName: "Soil", BoardID: friendGrantBoardID, BoardName: "Shared Bench",
			SensorType: "temperature", Unit: "C", CurrentLocationPath: "Owner Shed", RegionID: &regionID, LastHeardAt: &recent,
		},
		{
			SensorID: friendGrantHiddenID, SensorName: "Retired", BoardID: friendGrantBoardID, BoardName: "Shared Bench",
			SensorType: "temperature", Unit: "C", CurrentLocationPath: "Owner Shed", RegionID: &regionID,
		},
		{
			SensorID: friendGrantOwnSensor, SensorName: "Own Soil", BoardID: friendGrantOwnBoardID, BoardName: "Own Bench",
			SensorType: "temperature", Unit: "C",
		},
	}

	q.sensors = map[int64]querySensor{
		friendGrantSensorID:  {SensorID: friendGrantSensorID, BoardID: friendGrantBoardID, BoardName: "Shared Bench", Name: "Soil", SensorType: "temperature", Unit: "C"},
		friendGrantHiddenID:  {SensorID: friendGrantHiddenID, BoardID: friendGrantBoardID, BoardName: "Shared Bench", Name: "Retired", SensorType: "temperature", Unit: "C"},
		friendGrantOwnSensor: {SensorID: friendGrantOwnSensor, BoardID: friendGrantOwnBoardID, BoardName: "Own Bench", Name: "Own Soil", SensorType: "temperature", Unit: "C"},
	}
	q.knownBoards[friendGrantBoardID] = struct{}{}
	q.knownBoards[friendGrantOwnBoardID] = struct{}{}
	q.knownRegions[friendGrantRegionID] = struct{}{}
	q.knownTypes["temperature"] = struct{}{}
	q.boardOwners = map[int64]int64{friendGrantBoardID: friendGrantOwnerID, friendGrantOwnBoardID: friendGrantOwnerID}
	q.boardHistoryFrom = map[int64]time.Time{friendGrantBoardID: windowStart, friendGrantOwnBoardID: windowStart}
	q.intervals[friendGrantSensorID] = []measureInterval{{
		SensorID: friendGrantSensorID, SensorType: "temperature", Unit: "C", ValidFrom: windowStart, ValidTo: to,
	}}
	readingAt := windowStart.Add(10 * time.Minute)
	q.readings[friendGrantSensorID] = []queryFakeReading{{RecordedAt: readingAt, Value: 21.5, Valid: true}}
	q.raw[friendGrantSensorID] = []ReadingPoint{{RecordedAt: readingAt, Value: 21.5}}
	q.validCounts[friendGrantSensorID] = 1

	q.friendBoards = map[int64]map[int64]VisibleBoard{
		friendGrantFriendID: {
			friendGrantBoardID: {
				BoardID:          friendGrantBoardID,
				DeviceID:         "shared-dev",
				HistoryFrom:      windowStart,
				OwnerDisplayName: "Owner Alice",
				AccessLevel:      AccessView,
				Shared:           true,
			},
		},
	}

	srv := NewLeafLabAPIServer(q, &fakePublisher{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	srv.now = func() time.Time { return now }
	return &friendGrantFixture{repo: q, srv: srv, from: from, to: to, now: now}
}

func friendGrantReadCtx(sub string) context.Context {
	return grpcauth.ContextWithClaims(context.Background(), &grpcauth.Claims{
		Issuer:  "https://keycloak.test/realms/leaflab",
		Subject: sub,
	})
}

func TestFriendGrant_ListBoardsOwnOnlyDefaultAndSharedDisclosure(t *testing.T) {
	f := newFriendGrantFixture(t)
	friend := friendGrantReadCtx(friendGrantFriendSub)
	owner := friendGrantReadCtx(friendGrantOwnerSub)
	former := friendGrantReadCtx(friendGrantFormerSub)
	stranger := friendGrantReadCtx(friendGrantStrangerSub)

	leftOut, err := f.srv.ListBoards(friend, &pb.ListBoardsRequest{})
	require.NoError(t, err)
	assert.Empty(t, leftOut.Boards)
	assert.True(t, leftOut.SharedLeftOut)

	shared, err := f.srv.ListBoards(friend, &pb.ListBoardsRequest{IncludeShared: true})
	require.NoError(t, err)
	require.Len(t, shared.Boards, 1)
	assert.Equal(t, friendGrantBoardID, shared.Boards[0].BoardId)
	assert.Equal(t, "shared-dev", shared.Boards[0].DeviceId)
	assert.Equal(t, "Owner Alice", shared.Boards[0].OwnerDisplayName)
	assert.Equal(t, "view", shared.Boards[0].AccessLevel)
	assert.False(t, shared.SharedLeftOut)

	owned, err := f.srv.ListBoards(owner, &pb.ListBoardsRequest{})
	require.NoError(t, err)
	require.Len(t, owned.Boards, 2)
	for _, b := range owned.Boards {
		assert.Equal(t, "Owner Alice", b.OwnerDisplayName)
		assert.Equal(t, "change", b.AccessLevel)
	}

	for _, ctx := range []context.Context{former, stranger} {
		resp, err := f.srv.ListBoards(ctx, &pb.ListBoardsRequest{IncludeShared: true})
		require.NoError(t, err)
		assert.Empty(t, resp.Boards)
		assert.False(t, resp.SharedLeftOut)
	}
}

func TestFriendGrant_ListBoardsWithStateFriendView(t *testing.T) {
	f := newFriendGrantFixture(t)
	friend := friendGrantReadCtx(friendGrantFriendSub)

	leftOut, err := f.srv.ListBoardsWithState(friend, &pb.ListBoardsWithStateRequest{})
	require.NoError(t, err)
	assert.Empty(t, leftOut.Boards)
	assert.True(t, leftOut.SharedLeftOut)

	shared, err := f.srv.ListBoardsWithState(friend, &pb.ListBoardsWithStateRequest{IncludeShared: true})
	require.NoError(t, err)
	require.Len(t, shared.Boards, 1)
	b := shared.Boards[0]
	assert.Equal(t, friendGrantBoardID, b.BoardId)
	assert.Equal(t, "Shared Bench", b.BoardName)
	assert.Equal(t, "Owner Alice", b.OwnerDisplayName)
	assert.Equal(t, "view", b.AccessLevel)
	assert.Nil(t, b.Owner, "owner contact is never disclosed to a friend")
	assert.False(t, b.OwnedByCaller)
	assert.True(t, b.Online)
	assert.Nil(t, b.RecordedRegionId, "a friend never sees the owner's locations")
	assert.Empty(t, b.RecordedRegionName)
	assert.False(t, shared.SharedLeftOut)
}

func TestFriendGrant_GetBoardDetailLimitedDisclosure(t *testing.T) {
	f := newFriendGrantFixture(t)
	friend := friendGrantReadCtx(friendGrantFriendSub)

	resp, err := f.srv.GetBoardDetail(friend, &pb.GetBoardDetailRequest{BoardId: friendGrantBoardID})
	require.NoError(t, err)
	assert.Equal(t, "Owner Alice", resp.OwnerDisplayName)
	assert.Equal(t, "view", resp.AccessLevel)
	assert.Nil(t, resp.Owner, "owner contact is never disclosed")
	assert.False(t, resp.OwnedByCaller)
	assert.Nil(t, resp.RecordedRegionId)
	require.Len(t, resp.Sensors, 1)
	sd := resp.Sensors[0]
	assert.Equal(t, friendGrantSensorID, sd.SensorId)
	assert.Equal(t, "Soil", sd.SensorName)
	assert.Equal(t, "temperature", sd.SensorTypeName)
	assert.Equal(t, "C", sd.Unit)
	require.NotNil(t, sd.LatestReading)
	assert.Equal(t, 21.5, sd.LatestReading.Value)
	assert.Nil(t, sd.RegionId)
	assert.Empty(t, sd.RegionName)
	assert.Zero(t, sd.ChipType)
	assert.Zero(t, sd.I2CAddress)
	assert.Empty(t, sd.MuxPath)
	assert.False(t, sd.Disabled)

	for _, sub := range []string{friendGrantFormerSub, friendGrantStrangerSub} {
		_, err := f.srv.GetBoardDetail(friendGrantReadCtx(sub), &pb.GetBoardDetailRequest{BoardId: friendGrantBoardID})
		assert.Equal(t, codes.NotFound, status.Code(err), sub)
		_, unknown := f.srv.GetBoardDetail(friendGrantReadCtx(sub), &pb.GetBoardDetailRequest{BoardId: 9999})
		assert.Equal(t, codes.NotFound, status.Code(unknown), sub)
	}
}

func TestFriendGrant_ListSensorsAndTypesOwnOnlyDefault(t *testing.T) {
	f := newFriendGrantFixture(t)
	friend := friendGrantReadCtx(friendGrantFriendSub)

	leftOut, err := f.srv.ListSensors(friend, &pb.ListSensorsRequest{})
	require.NoError(t, err)
	assert.Empty(t, leftOut.Sensors)
	assert.True(t, leftOut.SharedLeftOut)

	shared, err := f.srv.ListSensors(friend, &pb.ListSensorsRequest{IncludeShared: true})
	require.NoError(t, err)
	require.Len(t, shared.Sensors, 1)
	s := shared.Sensors[0]
	assert.Equal(t, friendGrantSensorID, s.SensorId)
	assert.Equal(t, "Owner Alice", s.OwnerDisplayName)
	assert.Equal(t, "view", s.AccessLevel)
	assert.Nil(t, s.RegionId)
	assert.Empty(t, s.CurrentLocationPath)
	assert.False(t, shared.SharedLeftOut)

	byBoard, err := f.srv.ListSensors(friend, &pb.ListSensorsRequest{BoardId: int64Ptr(friendGrantBoardID)})
	require.NoError(t, err)
	require.Len(t, byBoard.Sensors, 1, "naming a shared board covers it without include_shared")

	_, err = f.srv.ListSensors(friend, &pb.ListSensorsRequest{RegionId: int64Ptr(friendGrantRegionID), IncludeShared: true})
	assert.Equal(t, codes.NotFound, status.Code(err), "region filters stay owner-only")

	typesLeftOut, err := f.srv.ListSensorTypes(friend, &pb.ListSensorTypesRequest{})
	require.NoError(t, err)
	assert.Empty(t, typesLeftOut.SensorTypes)
	assert.True(t, typesLeftOut.SharedLeftOut)

	types, err := f.srv.ListSensorTypes(friend, &pb.ListSensorTypesRequest{IncludeShared: true})
	require.NoError(t, err)
	assert.Equal(t, []string{"temperature"}, types.SensorTypes)
	assert.False(t, types.SharedLeftOut)

	for _, sub := range []string{friendGrantFormerSub, friendGrantStrangerSub} {
		resp, err := f.srv.ListSensors(friendGrantReadCtx(sub), &pb.ListSensorsRequest{IncludeShared: true})
		require.NoError(t, err, sub)
		assert.Empty(t, resp.Sensors, sub)
		assert.False(t, resp.SharedLeftOut, sub)
	}
}

func TestFriendGrant_HistoryTimelineAndRestrictedReads(t *testing.T) {
	f := newFriendGrantFixture(t)
	friend := friendGrantReadCtx(friendGrantFriendSub)
	fromPB := timestamppbForFriendGrant(f.from)
	toPB := timestamppbForFriendGrant(f.to)

	hist, err := f.srv.GetSensorReadingHistory(friend, &pb.GetSensorReadingHistoryRequest{
		SensorId: friendGrantSensorID, From: fromPB, To: toPB,
	})
	require.NoError(t, err)
	assert.Equal(t, "Owner Alice", hist.OwnerDisplayName)
	assert.Equal(t, "view", hist.AccessLevel)
	require.Len(t, hist.Points, 1)

	_, err = f.srv.GetSensorReadingHistory(friend, &pb.GetSensorReadingHistoryRequest{
		SensorId: friendGrantHiddenID, From: fromPB, To: toPB,
	})
	assert.Equal(t, codes.NotFound, status.Code(err), "hidden sensor is not found to a friend")

	_, err = f.srv.GetSensorWiringHistory(friend, &pb.GetSensorWiringHistoryRequest{SensorId: friendGrantSensorID})
	assert.Equal(t, codes.NotFound, status.Code(err))

	_, err = f.srv.GetBoardFirmwareStatus(friend, &pb.GetBoardFirmwareStatusRequest{BoardId: friendGrantBoardID})
	assert.Equal(t, codes.NotFound, status.Code(err))

	_, err = f.srv.GetBoardFirmwareHistory(friend, &pb.GetBoardFirmwareHistoryRequest{BoardId: friendGrantBoardID})
	assert.Equal(t, codes.NotFound, status.Code(err))

	_, err = f.srv.ListSensorChanges(friend, &pb.ListSensorChangesRequest{BoardId: friendGrantBoardID})
	assert.Equal(t, codes.NotFound, status.Code(err))

	cfg, err := f.srv.GetDeviceConfig(friend, &pb.GetDeviceConfigRequest{DeviceId: "shared-dev"})
	require.NoError(t, err)
	assert.False(t, cfg.Found)

	timeline, err := f.srv.GetBoardSensorTimeline(friend, &pb.GetBoardSensorTimelineRequest{BoardId: friendGrantBoardID})
	require.NoError(t, err)
	assert.Equal(t, "Owner Alice", timeline.OwnerDisplayName)
	assert.Equal(t, "view", timeline.AccessLevel)
	require.Len(t, timeline.Sensors, 1)
	assert.Empty(t, timeline.Sensors[0].RegionName)
	for _, p := range timeline.Sensors[0].Periods {
		assert.Zero(t, p.I2CAddress)
		assert.Empty(t, p.MuxPath)
		assert.Empty(t, p.RegionName)
	}

	for _, sub := range []string{friendGrantFormerSub, friendGrantStrangerSub} {
		_, err := f.srv.GetSensorReadingHistory(friendGrantReadCtx(sub), &pb.GetSensorReadingHistoryRequest{
			SensorId: friendGrantSensorID, From: fromPB, To: toPB,
		})
		assert.Equal(t, codes.NotFound, status.Code(err), sub)
	}
}

func TestFriendGrant_QueryReadingsOwnOnlyDefaultAndShared(t *testing.T) {
	f := newFriendGrantFixture(t)
	friend := friendGrantReadCtx(friendGrantFriendSub)
	fromPB := timestamppbForFriendGrant(f.from)
	toPB := timestamppbForFriendGrant(f.to)
	req := func(includeShared bool, filter *pb.ReadingFilter) *pb.QueryReadingsRequest {
		return &pb.QueryReadingsRequest{Filter: filter, From: fromPB, To: toPB, IncludeShared: includeShared}
	}

	leftOut, err := f.srv.QueryReadings(friend, req(false, &pb.ReadingFilter{SensorTypes: []string{"temperature"}}))
	require.NoError(t, err)
	assert.Empty(t, leftOut.Series)
	assert.True(t, leftOut.SharedLeftOut)
	assert.Empty(t, leftOut.Owners)

	shared, err := f.srv.QueryReadings(friend, req(true, &pb.ReadingFilter{SensorTypes: []string{"temperature"}}))
	require.NoError(t, err)
	require.Len(t, shared.Series, 1)
	series := shared.Series[0]
	assert.Equal(t, friendGrantSensorID, series.SensorId)
	assert.Equal(t, "Owner Alice", series.OwnerDisplayName)
	assert.Equal(t, "view", series.AccessLevel)
	assert.False(t, shared.SharedLeftOut)
	require.Len(t, shared.Owners, 1)
	assert.Equal(t, "Owner Alice", shared.Owners[0].OwnerDisplayName)
	assert.Equal(t, "view", shared.Owners[0].AccessLevel)
	require.NotEmpty(t, series.Points)

	namedSensor, err := f.srv.QueryReadings(friend, req(false, &pb.ReadingFilter{SensorIds: []int64{friendGrantSensorID}}))
	require.NoError(t, err)
	require.Len(t, namedSensor.Series, 1, "naming a shared sensor covers it without include_shared")
	assert.Equal(t, "Owner Alice", namedSensor.Series[0].OwnerDisplayName)
	assert.NotNil(t, namedSensor.Owners[0].GetOwnerDisplayName())

	namedBoard, err := f.srv.QueryReadings(friend, req(false, &pb.ReadingFilter{BoardIds: []int64{friendGrantBoardID}}))
	require.NoError(t, err)
	require.Len(t, namedBoard.Series, 1, "naming a shared board covers it without include_shared")

	_, err = f.srv.QueryReadings(friend, req(true, &pb.ReadingFilter{RegionIds: []int64{friendGrantRegionID}}))
	assert.Equal(t, codes.NotFound, status.Code(err), "region filters stay owner-only")

	for _, sub := range []string{friendGrantFormerSub, friendGrantStrangerSub} {
		_, err := f.srv.QueryReadings(friendGrantReadCtx(sub), req(true, &pb.ReadingFilter{SensorTypes: []string{"temperature"}}))
		assert.Equal(t, codes.NotFound, status.Code(err), sub)
		_, err = f.srv.QueryReadings(friendGrantReadCtx(sub), req(false, &pb.ReadingFilter{SensorIds: []int64{friendGrantSensorID}}))
		assert.Equal(t, codes.NotFound, status.Code(err), sub)
	}
}

func TestFriendGrant_WritesRefusedWithoutChangingAnything(t *testing.T) {
	f := newFriendGrantFixture(t)
	friend := friendGrantReadCtx(friendGrantFriendSub)

	denied := []struct {
		name string
		call func() error
	}{
		{"PushDeviceConfig", func() error {
			_, err := f.srv.PushDeviceConfig(friend, &pb.PushDeviceConfigRequest{DeviceId: "shared-dev"})
			return err
		}},
		{"CreateRepairCode", func() error {
			_, err := f.srv.CreateRepairCode(friend, &pb.CreateRepairCodeRequest{BoardId: friendGrantBoardID})
			return err
		}},
		{"RequestDevUpload", func() error {
			_, err := f.srv.RequestDevUpload(friend, &pb.RequestDevUploadRequest{BoardId: friendGrantBoardID, Build: 1, Size: 1})
			return err
		}},
		{"QueueDevOffer", func() error {
			_, err := f.srv.QueueDevOffer(friend, &pb.QueueDevOfferRequest{
				BoardId: friendGrantBoardID, Build: 1, Size: 1, Sha256: strings.Repeat("a", 64),
			})
			return err
		}},
		{"ApproveRelease", func() error {
			_, err := f.srv.ApproveRelease(friend, &pb.ApproveReleaseRequest{BoardId: friendGrantBoardID, ReleaseId: 1})
			return err
		}},
		{"RenameBoard", func() error {
			_, err := f.srv.RenameBoard(friend, &pb.RenameBoardRequest{BoardId: friendGrantBoardID, Name: "Hijacked"})
			return err
		}},
		{"RenameSensor", func() error {
			_, err := f.srv.RenameSensor(friend, &pb.RenameSensorRequest{SensorId: friendGrantSensorID, Name: "Hijacked"})
			return err
		}},
		{"PlaceSensor", func() error {
			_, err := f.srv.PlaceSensor(friend, &pb.PlaceSensorRequest{SensorId: friendGrantSensorID, RegionId: friendGrantRegionID})
			return err
		}},
		{"SetBoardRegion", func() error {
			_, err := f.srv.SetBoardRegion(friend, &pb.SetBoardRegionRequest{BoardId: friendGrantBoardID, RegionId: int64Ptr(friendGrantRegionID)})
			return err
		}},
		{"RetireSensor", func() error {
			_, err := f.srv.RetireSensor(friend, &pb.RetireSensorRequest{SensorId: friendGrantSensorID})
			return err
		}},
		{"ReleaseBoard", func() error {
			_, err := f.srv.ReleaseBoard(friend, &pb.ReleaseBoardRequest{BoardId: friendGrantBoardID})
			return err
		}},
		{"AddSensorChip", func() error {
			_, err := f.srv.AddSensorChip(friend, &pb.AddSensorChipRequest{BoardId: friendGrantBoardID})
			return err
		}},
		{"RewireChip", func() error {
			_, err := f.srv.RewireChip(friend, &pb.RewireChipRequest{SensorId: friendGrantSensorID, I2CAddress: 0x44})
			return err
		}},
	}
	for _, tc := range denied {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.call()
			require.Error(t, err)
			assert.Equal(t, codes.PermissionDenied, status.Code(err), tc.name)
		})
	}
	assert.Empty(t, f.repo.insertedConfigs)
	assert.Empty(t, f.repo.issuedCodes)
	assert.Empty(t, f.repo.queuedOffers)
	assert.Empty(t, f.repo.approvals)
	assert.Empty(t, f.repo.renamedBoards)
	assert.Empty(t, f.repo.renamedSensors)
	assert.Empty(t, f.repo.placedSensors)
	assert.Empty(t, f.repo.setBoardRegionCalls)
	assert.Equal(t, friendGrantOwnerID, f.repo.owners[friendGrantBoardID], "ownership did not change")
}

func TestFriendGrant_NonWebAndClaimCallersStillRefusedWrites(t *testing.T) {
	// ShareBoard/EndBoardShare credential refusals stay independent of a
	// friend's view access. A friend cannot change sharing of someone else's
	// board; the board is simply not theirs to share.
	f := newFriendGrantFixture(t)
	ctx := grpcauth.ContextWithClaims(context.Background(), &grpcauth.Claims{
		Issuer: apitoken.Issuer, Subject: friendGrantFriendSub, Roles: []string{adminRole},
	})
	_, err := f.srv.ShareBoard(ctx, &pb.ShareBoardRequest{BoardId: friendGrantBoardID, RecipientEmail: "x@example.com"})
	assert.Equal(t, codes.PermissionDenied, status.Code(err))

	claimCtx := withClaimCaller(friendGrantReadCtx(friendGrantFriendSub), &whagent.Claim{})
	_, err = f.srv.ShareBoard(claimCtx, &pb.ShareBoardRequest{BoardId: friendGrantBoardID, RecipientEmail: "x@example.com"})
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
}

func timestamppbForFriendGrant(t time.Time) *timestamppb.Timestamp {
	return timestamppb.New(t)
}

func newFriendGrantExportRepo(t *testing.T) (*exportFakeRepo, time.Time, time.Time) {
	t.Helper()
	now := time.Now().UTC()
	windowStart := now.Add(-2 * time.Hour)
	readingAt := windowStart.Add(10 * time.Minute)

	repo := newExportFakeRepo()
	repo.users = map[string]int64{
		friendGrantOwnerSub:    friendGrantOwnerID,
		friendGrantFriendSub:   friendGrantFriendID,
		friendGrantFormerSub:   friendGrantFormerID,
		friendGrantStrangerSub: friendGrantStrangerID,
	}
	repo.sensors[friendGrantSensorID] = querySensor{
		SensorID: friendGrantSensorID, BoardID: friendGrantBoardID, BoardName: "Shared Bench",
		Name: "Soil", SensorType: "temperature", Unit: "C",
	}
	repo.knownBoards[friendGrantBoardID] = struct{}{}
	repo.knownTypes["temperature"] = struct{}{}
	repo.boardOwners = map[int64]int64{friendGrantBoardID: friendGrantOwnerID}
	repo.boardHistoryFrom = map[int64]time.Time{friendGrantBoardID: windowStart}
	repo.regionRows[friendGrantRegionID] = ownedRegionRow{
		RegionID: friendGrantRegionID, Name: "Owner Shed", OwnerDisplayName: "Owner Alice",
	}
	repo.regionOwners = map[int64]int64{friendGrantRegionID: friendGrantOwnerID}
	repo.intervals = map[int64][]measureInterval{}
	repo.readings = map[int64][]queryFakeReading{}
	repo.intervals[friendGrantSensorID] = []measureInterval{{
		SensorID: friendGrantSensorID, SensorType: "temperature", Unit: "C",
		ValidFrom: windowStart, ValidTo: now,
	}}
	repo.readings[friendGrantSensorID] = []queryFakeReading{{RecordedAt: readingAt, Value: 21.5, Valid: true}}
	repo.rows = []ExportRow{{
		RecordedAt: readingAt, Value: 21.5, Unit: "C", SensorType: "temperature",
		SensorID: friendGrantSensorID, SensorName: "Soil",
		BoardID: friendGrantBoardID, BoardName: "Shared Bench",
	}}
	repo.friendBoards = map[int64]map[int64]VisibleBoard{
		friendGrantFriendID: {
			friendGrantBoardID: {
				BoardID:          friendGrantBoardID,
				DeviceID:         "shared-dev",
				HistoryFrom:      windowStart,
				OwnerDisplayName: "Owner Alice",
				AccessLevel:      AccessView,
				Shared:           true,
			},
		},
	}
	return repo, windowStart, now.Add(time.Minute)
}

func runFriendGrantExport(t *testing.T, repo *exportFakeRepo, sub string, req *pb.ExportReadingsRequest, now time.Time) (*fakeExportStream, error) {
	t.Helper()
	srv := newExportTestServer(repo, now)
	stream := newFakeExportStream(exportAuthCtx(sub))
	return stream, srv.ExportReadings(req, stream)
}

func friendGrantExportReq(from, to time.Time, includeShared bool, filter *pb.ReadingFilter) *pb.ExportReadingsRequest {
	return &pb.ExportReadingsRequest{
		Filter:        filter,
		From:          timestamppb.New(from),
		To:            timestamppb.New(to),
		Format:        pb.ExportFormat_EXPORT_FORMAT_CSV,
		IncludeShared: includeShared,
	}
}

func TestFriendGrant_ExportReadingsOwnOnlyDefaultAndShared(t *testing.T) {
	repo, from, to := newFriendGrantExportRepo(t)
	now := to.Add(-time.Minute)

	stream, err := runFriendGrantExport(t, repo, friendGrantFriendSub,
		friendGrantExportReq(from, to, false, &pb.ReadingFilter{SensorTypes: []string{"temperature"}}), now)
	require.NoError(t, err)
	assert.Equal(t, int64(0), stream.totalRowCount())
	require.NotEmpty(t, stream.chunks)
	assert.True(t, stream.chunks[0].SharedLeftOut)
	assert.Empty(t, stream.chunks[0].Owners)

	stream, err = runFriendGrantExport(t, repo, friendGrantFriendSub,
		friendGrantExportReq(from, to, true, &pb.ReadingFilter{SensorTypes: []string{"temperature"}}), now)
	require.NoError(t, err)
	assert.Equal(t, int64(1), stream.totalRowCount())
	require.NotEmpty(t, stream.chunks)
	assert.False(t, stream.chunks[0].SharedLeftOut)
	require.Len(t, stream.chunks[0].Owners, 1)
	assert.Equal(t, "Owner Alice", stream.chunks[0].Owners[0].OwnerDisplayName)
	assert.Equal(t, "view", stream.chunks[0].Owners[0].AccessLevel)
	records, err := csv.NewReader(bytes.NewReader(stream.payloadBytes())).ReadAll()
	require.NoError(t, err)
	require.Len(t, records, 2)
	assert.Equal(t, exportColumns, records[0])
	assert.Equal(t, "Owner Alice", records[1][10], "each shared row names the owner it covers")
	assert.Equal(t, "", records[1][8], "a friend never sees the owner's location")

	named, err := runFriendGrantExport(t, repo, friendGrantFriendSub,
		friendGrantExportReq(from, to, false, &pb.ReadingFilter{BoardIds: []int64{friendGrantBoardID}}), now)
	require.NoError(t, err)
	assert.Equal(t, int64(1), named.totalRowCount(), "naming a shared board covers it without include_shared")

	_, err = runFriendGrantExport(t, repo, friendGrantFriendSub,
		friendGrantExportReq(from, to, true, &pb.ReadingFilter{RegionIds: []int64{friendGrantRegionID}}), now)
	assert.Equal(t, codes.NotFound, status.Code(err), "region filters stay owner-only")

	for _, sub := range []string{friendGrantFormerSub, friendGrantStrangerSub} {
		_, err := runFriendGrantExport(t, repo, sub,
			friendGrantExportReq(from, to, false, &pb.ReadingFilter{BoardIds: []int64{friendGrantBoardID}}), now)
		assert.Equal(t, codes.NotFound, status.Code(err), sub)
		_, err = runFriendGrantExport(t, repo, sub,
			friendGrantExportReq(from, to, true, &pb.ReadingFilter{SensorTypes: []string{"temperature"}}), now)
		assert.Equal(t, codes.NotFound, status.Code(err), sub)
	}
}

func TestFriendGrant_ExportReadingsEndedAccessMidStreamFailsNotTruncates(t *testing.T) {
	repo, from, to := newFriendGrantExportRepo(t)
	now := time.Now().UTC()
	srv := newExportTestServer(repo, now)
	stream := newFakeExportStream(friendGrantReadCtx(friendGrantFriendSub))

	revoked := false
	chunksAtRevocation := 0
	repo.streamFn = func(_ context.Context, _ exportQueryParams, emit func(ExportRow) error) error {
		for i := 0; i < 500; i++ {
			row := ExportRow{
				RecordedAt: from.Add(time.Duration(i) * time.Second), Value: float64(i),
				Unit: "C", SensorType: "temperature",
				SensorID: friendGrantSensorID, SensorName: strings.Repeat("x", 1024),
				BoardID: friendGrantBoardID, BoardName: strings.Repeat("y", 1024),
			}
			if err := emit(row); err != nil {
				return err
			}
			if !revoked {
				stream.mu.Lock()
				sent := len(stream.chunks)
				stream.mu.Unlock()
				if sent > 0 {
					revoked = true
					chunksAtRevocation = sent
					delete(repo.friendBoards[friendGrantFriendID], friendGrantBoardID)
				}
			}
		}
		return nil
	}

	err := srv.ExportReadings(
		friendGrantExportReq(from, to, true, &pb.ReadingFilter{BoardIds: []int64{friendGrantBoardID}}),
		stream,
	)
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	assert.True(t, revoked, "a chunk was sent before access ended")
	stream.mu.Lock()
	sent := len(stream.chunks)
	stream.mu.Unlock()
	assert.Equal(t, chunksAtRevocation, sent, "no further content is sent after access ends")
}

func TestFriendGrant_QueryReadingsAverageExtremesNameOwners(t *testing.T) {
	f := newFriendGrantFixture(t)
	q := f.repo
	const friendBoardID, friendSensorID = 30, 4
	windowStart := f.now.Add(-2 * time.Hour)

	q.owners[friendBoardID] = friendGrantFriendID
	q.boardOwners[friendBoardID] = friendGrantFriendID
	q.boardHistoryFrom[friendBoardID] = windowStart
	q.boardIdentity[friendBoardID] = BoardIdentity{
		DeviceID: "friend-dev",
		Owner:    &OwnerRow{LeafLabUserID: friendGrantFriendID, DisplayName: "Friend Bob"},
	}
	q.sensors[friendSensorID] = querySensor{
		SensorID: friendSensorID, BoardID: friendBoardID, BoardName: "Friend Bench",
		Name: "Friend Soil", SensorType: "temperature", Unit: "C",
	}
	q.intervals[friendSensorID] = []measureInterval{{
		SensorID: friendSensorID, SensorType: "temperature", Unit: "C", ValidFrom: windowStart, ValidTo: f.to,
	}}
	q.readings[friendSensorID] = []queryFakeReading{{
		RecordedAt: windowStart.Add(15 * time.Minute), Value: 30, Valid: true,
	}}
	q.raw[friendSensorID] = []ReadingPoint{{RecordedAt: windowStart.Add(15 * time.Minute), Value: 30}}
	q.buckets[friendGrantSensorID] = []bucketAgg{{
		Index: 0, Avg: 21.5, Min: 21.5, MinTime: windowStart.Add(10 * time.Minute),
		Max: 21.5, MaxTime: windowStart.Add(10 * time.Minute), Count: 1,
	}}
	q.buckets[friendSensorID] = []bucketAgg{{
		Index: 0, Avg: 30, Min: 30, MinTime: windowStart.Add(15 * time.Minute),
		Max: 30, MaxTime: windowStart.Add(15 * time.Minute), Count: 1,
	}}
	q.invalidCounts[friendGrantSensorID] = 0
	q.invalidCounts[friendSensorID] = 0

	resp, err := f.srv.QueryReadings(friendGrantReadCtx(friendGrantFriendSub), &pb.QueryReadingsRequest{
		Filter:        &pb.ReadingFilter{SensorTypes: []string{"temperature"}},
		From:          timestamppbForFriendGrant(f.from),
		To:            timestamppbForFriendGrant(f.to),
		IncludeShared: true,
		Grouping:      pb.Grouping_GROUPING_AVERAGE,
	})
	require.NoError(t, err)
	require.Len(t, resp.Series, 1)
	require.NotEmpty(t, resp.Series[0].Points)
	pt := resp.Series[0].Points[0]
	assert.Equal(t, "Owner Alice", pt.MinOwnerDisplayName)
	assert.Equal(t, "Friend Bob", pt.MaxOwnerDisplayName)

	owners := map[string]string{}
	for _, o := range resp.Owners {
		owners[o.OwnerDisplayName] = o.AccessLevel
	}
	assert.Equal(t, map[string]string{"Owner Alice": "view", "Friend Bob": "change"}, owners)
}
