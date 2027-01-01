//go:build integration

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

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/libs/go/grpcauth"
)

const (
	friendAPIOwnerSub    = "friend-api-owner"
	friendAPIFriendSub   = "friend-api-friend"
	friendAPIOutsiderSub = "friend-api-outside"
)

func friendAPIUser(t *testing.T, pool *pgxpool.Pool, sub, display string) int64 {
	t.Helper()
	id := seedLeafLabUser(t, pool, sub)
	_, err := pool.Exec(context.Background(), `UPDATE leaflab_user SET display_name = $1 WHERE leaflab_user_id = $2`, display, id)
	require.NoError(t, err)
	return id
}

func friendAPICtx(sub string) context.Context {
	return grpcauth.ContextWithClaims(context.Background(), &grpcauth.Claims{
		Issuer:  "https://keycloak.test/realms/leaflab",
		Subject: sub,
	})
}

func TestFriendGrantAPI_ReadsWritesAndWithdrawalAgainstPostgres(t *testing.T) {
	ctx := context.Background()
	repo, pool := newTestRepository(t)
	srv := NewLeafLabAPIServer(repo, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))

	ownerID := friendAPIUser(t, pool, friendAPIOwnerSub, "Owner Alice")
	friendID := friendAPIUser(t, pool, friendAPIFriendSub, "Friend Bob")
	outsiderID := friendAPIUser(t, pool, friendAPIOutsiderSub, "Outsider")
	_ = outsiderID

	t0 := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
	boardID := seedBoard(t, pool, "friend-api-board")
	_, err := pool.Exec(ctx, `UPDATE board SET name = 'Shared Bench' WHERE board_id = $1`, boardID)
	require.NoError(t, err)
	historyID := accessRuleSeedHistory(t, pool, boardID, ownerID, t0, false)
	shareID := accessRuleSeedShare(t, pool, boardID, friendID, historyID, ownerID)

	typeID := seedSensorType(t, pool, "temperature")
	sensorID := seedSensor(t, pool, boardID, typeID, "Soil")
	hiddenSensorID := seedSensor(t, pool, boardID, typeID, "Retired Before")
	accessRuleRetire(t, pool, hiddenSensorID, t0.Add(-time.Hour))

	_, err = pool.Exec(ctx, `
		INSERT INTO sensor_reading (sensor_id, value, valid, uptime_s, recorded_at)
		VALUES ($1, 1.0, TRUE, 1, $2), ($1, 2.0, TRUE, 2, $3)`,
		sensorID, t0.Add(-30*time.Minute), t0.Add(10*time.Minute))
	require.NoError(t, err)

	// A sensor added after the share is covered, with its history kept.
	addedSensorID := seedSensor(t, pool, boardID, typeID, "Added Later")
	_, err = pool.Exec(ctx, `
		INSERT INTO sensor_reading (sensor_id, value, valid, uptime_s, recorded_at)
		VALUES ($1, 3.0, TRUE, 1, $2)`, addedSensorID, t0.Add(20*time.Minute))
	require.NoError(t, err)

	ownerCtx := friendAPICtx(friendAPIOwnerSub)
	friendCtx := friendAPICtx(friendAPIFriendSub)
	outsiderCtx := friendAPICtx(friendAPIOutsiderSub)
	fromPB := timestamppb.New(t0.Add(-time.Hour))
	toPB := timestamppb.New(t0.Add(30 * time.Minute))

	// Owner sees the board with change access and the owner display name.
	ownerBoards, err := srv.ListBoards(ownerCtx, &pb.ListBoardsRequest{})
	require.NoError(t, err)
	require.Len(t, ownerBoards.Boards, 1)
	assert.Equal(t, "Owner Alice", ownerBoards.Boards[0].OwnerDisplayName)
	assert.Equal(t, "change", ownerBoards.Boards[0].AccessLevel)

	// Friend: own-only default leaves shared content out and says so.
	leftOut, err := srv.ListBoards(friendCtx, &pb.ListBoardsRequest{})
	require.NoError(t, err)
	assert.Empty(t, leftOut.Boards)
	assert.True(t, leftOut.SharedLeftOut)

	sharedBoards, err := srv.ListBoards(friendCtx, &pb.ListBoardsRequest{IncludeShared: true})
	require.NoError(t, err)
	require.Len(t, sharedBoards.Boards, 1)
	assert.Equal(t, boardID, sharedBoards.Boards[0].BoardId)
	assert.Equal(t, "Owner Alice", sharedBoards.Boards[0].OwnerDisplayName)
	assert.Equal(t, "view", sharedBoards.Boards[0].AccessLevel)

	detail, err := srv.GetBoardDetail(friendCtx, &pb.GetBoardDetailRequest{BoardId: boardID})
	require.NoError(t, err)
	assert.Equal(t, "Owner Alice", detail.OwnerDisplayName)
	assert.Equal(t, "view", detail.AccessLevel)
	assert.Nil(t, detail.Owner)
	names := map[string]bool{}
	for _, s := range detail.Sensors {
		names[s.SensorName] = true
		assert.Nil(t, s.RegionId)
		assert.Empty(t, s.RegionName)
		assert.Zero(t, s.ChipType)
		assert.Zero(t, s.I2CAddress)
		for _, mux := range s.MuxPath {
			assert.Nil(t, mux)
		}
	}
	assert.True(t, names["Soil"])
	assert.True(t, names["Added Later"])
	assert.False(t, names["Retired Before"], "earlier-retired sensors stay hidden")

	sensors, err := srv.ListSensors(friendCtx, &pb.ListSensorsRequest{IncludeShared: true})
	require.NoError(t, err)
	require.Len(t, sensors.Sensors, 2)
	for _, s := range sensors.Sensors {
		assert.Equal(t, "Owner Alice", s.OwnerDisplayName)
		assert.Equal(t, "view", s.AccessLevel)
		assert.Empty(t, s.CurrentLocationPath)
	}

	hist, err := srv.GetSensorReadingHistory(friendCtx, &pb.GetSensorReadingHistoryRequest{
		SensorId: sensorID, From: fromPB, To: toPB,
	})
	require.NoError(t, err)
	assert.Equal(t, "Owner Alice", hist.OwnerDisplayName)
	assert.Equal(t, "view", hist.AccessLevel)
	require.Len(t, hist.Points, 1, "readings before the ownership window are clamped away")

	queryResp, err := srv.QueryReadings(friendCtx, &pb.QueryReadingsRequest{
		Filter: &pb.ReadingFilter{SensorTypes: []string{"temperature"}}, From: fromPB, To: toPB,
	})
	require.NoError(t, err)
	assert.True(t, queryResp.SharedLeftOut)
	assert.Empty(t, queryResp.Series)

	sharedQuery, err := srv.QueryReadings(friendCtx, &pb.QueryReadingsRequest{
		Filter: &pb.ReadingFilter{SensorTypes: []string{"temperature"}}, From: fromPB, To: toPB, IncludeShared: true,
	})
	require.NoError(t, err)
	require.NotEmpty(t, sharedQuery.Series)
	assert.False(t, sharedQuery.SharedLeftOut)
	require.NotEmpty(t, sharedQuery.Owners)
	assert.Equal(t, "Owner Alice", sharedQuery.Owners[0].OwnerDisplayName)
	assert.Equal(t, "view", sharedQuery.Owners[0].AccessLevel)

	exportStream := &integrationExportStream{ctx: friendCtx}
	require.NoError(t, srv.ExportReadings(&pb.ExportReadingsRequest{
		Filter: &pb.ReadingFilter{BoardIds: []int64{boardID}}, From: fromPB, To: toPB,
		Format: pb.ExportFormat_EXPORT_FORMAT_CSV, IncludeShared: true,
	}, exportStream))
	require.NotEmpty(t, exportStream.chunks)
	require.NotEmpty(t, exportStream.chunks[0].Owners)
	assert.Equal(t, "Owner Alice", exportStream.chunks[0].Owners[0].OwnerDisplayName)
	assert.Equal(t, "view", exportStream.chunks[0].Owners[0].AccessLevel)
	records, err := csv.NewReader(bytes.NewReader(exportStream.payload())).ReadAll()
	require.NoError(t, err)
	require.Len(t, records, 3, "header plus both in-window readings")
	assert.Equal(t, "Owner Alice", records[1][10])

	// Region filters stay owner-only for a friend.
	regionID := int64(0)
	require.NoError(t, pool.QueryRow(ctx,
		`INSERT INTO region (name, owner_leaflab_user_id) VALUES ('Owner Shed', $1) RETURNING region_id`, ownerID).Scan(&regionID))
	_, err = srv.QueryReadings(friendCtx, &pb.QueryReadingsRequest{
		Filter: &pb.ReadingFilter{RegionIds: []int64{regionID}}, From: fromPB, To: toPB, IncludeShared: true,
	})
	assert.Equal(t, codes.NotFound, status.Code(err))

	// Every write route refuses a friend and changes nothing.
	var codesBefore int64
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM enrolment_code`).Scan(&codesBefore))
	writeCalls := []struct {
		name string
		call func() error
	}{
		{"PushDeviceConfig", func() error {
			_, err := srv.PushDeviceConfig(friendCtx, &pb.PushDeviceConfigRequest{DeviceId: "friend-api-board"})
			return err
		}},
		{"CreateRepairCode", func() error {
			_, err := srv.CreateRepairCode(friendCtx, &pb.CreateRepairCodeRequest{BoardId: boardID})
			return err
		}},
		{"RequestDevUpload", func() error {
			_, err := srv.RequestDevUpload(friendCtx, &pb.RequestDevUploadRequest{BoardId: boardID, Build: 1, Size: 1})
			return err
		}},
		{"QueueDevOffer", func() error {
			_, err := srv.QueueDevOffer(friendCtx, &pb.QueueDevOfferRequest{
				BoardId: boardID, Build: 1, Size: 1, Sha256: strings.Repeat("a", 64),
			})
			return err
		}},
		{"ApproveRelease", func() error {
			_, err := srv.ApproveRelease(friendCtx, &pb.ApproveReleaseRequest{BoardId: boardID, ReleaseId: 1})
			return err
		}},
		{"RenameBoard", func() error {
			_, err := srv.RenameBoard(friendCtx, &pb.RenameBoardRequest{BoardId: boardID, Name: "Hijacked"})
			return err
		}},
		{"RenameSensor", func() error {
			_, err := srv.RenameSensor(friendCtx, &pb.RenameSensorRequest{SensorId: sensorID, Name: "Hijacked"})
			return err
		}},
		{"PlaceSensor", func() error {
			_, err := srv.PlaceSensor(friendCtx, &pb.PlaceSensorRequest{SensorId: sensorID, RegionId: regionID})
			return err
		}},
		{"SetBoardRegion", func() error {
			_, err := srv.SetBoardRegion(friendCtx, &pb.SetBoardRegionRequest{BoardId: boardID, RegionId: &regionID})
			return err
		}},
		{"RetireSensor", func() error {
			_, err := srv.RetireSensor(friendCtx, &pb.RetireSensorRequest{SensorId: sensorID})
			return err
		}},
		{"ReleaseBoard", func() error {
			_, err := srv.ReleaseBoard(friendCtx, &pb.ReleaseBoardRequest{BoardId: boardID})
			return err
		}},
		{"AddSensorChip", func() error {
			_, err := srv.AddSensorChip(friendCtx, &pb.AddSensorChipRequest{BoardId: boardID})
			return err
		}},
		{"RewireChip", func() error {
			_, err := srv.RewireChip(friendCtx, &pb.RewireChipRequest{SensorId: sensorID, I2CAddress: 0x44})
			return err
		}},
	}
	for _, tc := range writeCalls {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.call()
			require.Error(t, err)
			assert.Equal(t, codes.PermissionDenied, status.Code(err), tc.name)
		})
	}
	var boardName string
	require.NoError(t, pool.QueryRow(ctx, `SELECT name FROM board WHERE board_id = $1`, boardID).Scan(&boardName))
	assert.Equal(t, "Shared Bench", boardName)
	var sensorName string
	require.NoError(t, pool.QueryRow(ctx, `SELECT name FROM sensor WHERE sensor_id = $1`, sensorID).Scan(&sensorName))
	assert.Equal(t, "Soil", sensorName)
	var codesAfter int64
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM enrolment_code`).Scan(&codesAfter))
	assert.Equal(t, codesBefore, codesAfter)
	currentOwner, owned, err := repo.GetCurrentBoardOwner(ctx, boardID)
	require.NoError(t, err)
	assert.True(t, owned)
	assert.Equal(t, ownerID, currentOwner)

	// Outsider gets nothing and NotFound everywhere.
	_, err = srv.GetBoardDetail(outsiderCtx, &pb.GetBoardDetailRequest{BoardId: boardID})
	assert.Equal(t, codes.NotFound, status.Code(err))
	_, err = srv.QueryReadings(outsiderCtx, &pb.QueryReadingsRequest{
		Filter: &pb.ReadingFilter{SensorIds: []int64{sensorID}}, From: fromPB, To: toPB,
	})
	assert.Equal(t, codes.NotFound, status.Code(err))

	// Ending the share stops the very next request from every route, with the
	// same friend context.
	_, err = pool.Exec(ctx, `UPDATE board_share SET valid_to = NOW() WHERE board_share_id = $1`, shareID)
	require.NoError(t, err)
	afterEnd, err := srv.ListBoards(friendCtx, &pb.ListBoardsRequest{IncludeShared: true})
	require.NoError(t, err)
	assert.Empty(t, afterEnd.Boards)
	_, err = srv.GetBoardDetail(friendCtx, &pb.GetBoardDetailRequest{BoardId: boardID})
	assert.Equal(t, codes.NotFound, status.Code(err))
	_, err = srv.QueryReadings(friendCtx, &pb.QueryReadingsRequest{
		Filter: &pb.ReadingFilter{SensorIds: []int64{sensorID}}, From: fromPB, To: toPB,
	})
	assert.Equal(t, codes.NotFound, status.Code(err))
	err = srv.ExportReadings(&pb.ExportReadingsRequest{
		Filter: &pb.ReadingFilter{BoardIds: []int64{boardID}}, From: fromPB, To: toPB,
		Format: pb.ExportFormat_EXPORT_FORMAT_CSV, IncludeShared: true,
	}, &integrationExportStream{ctx: friendCtx})
	assert.Equal(t, codes.NotFound, status.Code(err))
	_, err = srv.GetSensorReadingHistory(friendCtx, &pb.GetSensorReadingHistoryRequest{
		SensorId: sensorID, From: fromPB, To: toPB,
	})
	assert.Equal(t, codes.NotFound, status.Code(err))
}
