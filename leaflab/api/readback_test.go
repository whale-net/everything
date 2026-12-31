package main

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/apitoken"
	"github.com/whale-net/everything/libs/go/grpcauth"
)

// readbackCredentialCtx is a call made with an API token owned by subject.
func readbackCredentialCtx(subject string) context.Context {
	return grpcauth.ContextWithClaims(context.Background(), &grpcauth.Claims{Issuer: apitoken.Issuer, Subject: subject})
}

// readbackRepo has board 100 owned by "owner" and heard from just now, and
// board 200 owned by someone else and long silent.
func readbackRepo() *fakeRepository {
	repo := newFakeRepository()
	repo.users["owner"], repo.users["other"] = 1, 2
	repo.owners[100], repo.owners[200] = 1, 2
	repo.devices["mine"], repo.devices["theirs"] = 100, 200
	now, old := time.Now(), time.Now().Add(-time.Hour)
	repo.boardIdentity[100] = BoardIdentity{LastSeenAt: &now, Owner: &OwnerRow{LeafLabUserID: 1}}
	repo.boardIdentity[200] = BoardIdentity{LastSeenAt: &old, Owner: &OwnerRow{LeafLabUserID: 2}}
	repo.boardsWithState = []BoardWithReadingRow{
		{BoardID: 100, DeviceID: "mine", Owner: &OwnerRow{LeafLabUserID: 1}, LastHeardAt: &now},
		{BoardID: 200, DeviceID: "theirs", Owner: &OwnerRow{LeafLabUserID: 2}, LastHeardAt: &old},
		{BoardID: 300, DeviceID: "unowned"},
	}
	return repo
}

func TestReadback_CredentialSeesOnlyItsOwnersBoards(t *testing.T) {
	srv := newOwnershipTestServer(readbackRepo(), &fakePublisher{})
	ctx := readbackCredentialCtx("owner")

	withState, err := srv.ListBoardsWithState(ctx, &pb.ListBoardsWithStateRequest{})
	require.NoError(t, err)
	require.Len(t, withState.Boards, 1)
	assert.Equal(t, "mine", withState.Boards[0].DeviceId)
	assert.True(t, withState.Boards[0].Online)

	boards, err := srv.ListBoards(ctx, &pb.ListBoardsRequest{})
	require.NoError(t, err)
	require.Len(t, boards.Boards, 1)
	assert.Equal(t, "mine", boards.Boards[0].DeviceId)

	detail, err := srv.GetBoardDetail(ctx, &pb.GetBoardDetailRequest{BoardId: 100})
	require.NoError(t, err)
	assert.True(t, detail.Online)
	_, err = srv.ListSensorChanges(ctx, &pb.ListSensorChangesRequest{BoardId: 100})
	require.NoError(t, err)

	_, err = srv.GetBoardDetail(ctx, &pb.GetBoardDetailRequest{BoardId: 200})
	assert.Equal(t, codes.NotFound, status.Code(err))
	_, err = srv.ListSensorChanges(ctx, &pb.ListSensorChangesRequest{BoardId: 200})
	assert.Equal(t, codes.NotFound, status.Code(err))
}

func TestReadback_SignedInUserSeesOnlyOwnBoards(t *testing.T) {
	srv := newOwnershipTestServer(readbackRepo(), &fakePublisher{})

	withState, err := srv.ListBoardsWithState(claimsCtx("owner"), &pb.ListBoardsWithStateRequest{})
	require.NoError(t, err)
	require.Len(t, withState.Boards, 1)
	assert.Equal(t, "mine", withState.Boards[0].DeviceId)

	_, err = srv.GetBoardDetail(claimsCtx("owner"), &pb.GetBoardDetailRequest{BoardId: 200})
	assert.Equal(t, codes.NotFound, status.Code(err))
}

func TestGetEnrolmentCodeStatus(t *testing.T) {
	past, soon := time.Now().Add(-time.Minute), time.Now().Add(time.Minute)
	ownedSince := time.Now().Add(-time.Hour)
	board := int64(100)
	for name, tc := range map[string]struct {
		row       EnrolmentCodeRow
		state     pb.EnrolmentCodeState
		reporting pb.ReportingState
		// shown is whether the board id and device id may be returned.
		shown bool
	}{
		"unused":     {row: EnrolmentCodeRow{ExpiresAt: soon}, state: pb.EnrolmentCodeState_ENROLMENT_CODE_STATE_UNUSED},
		"expired":    {row: EnrolmentCodeRow{ExpiresAt: past}, state: pb.EnrolmentCodeState_ENROLMENT_CODE_STATE_EXPIRED},
		"locked out": {row: EnrolmentCodeRow{ExpiresAt: past, InvalidatedAt: &past}, state: pb.EnrolmentCodeState_ENROLMENT_CODE_STATE_LOCKED_OUT},
		"used and reporting": {
			row:       EnrolmentCodeRow{ExpiresAt: past, ConsumedAt: &past, BoardID: &board, DeviceID: "mine", IssuerOwnsBoard: true, LastReadingAt: &past},
			state:     pb.EnrolmentCodeState_ENROLMENT_CODE_STATE_USED,
			reporting: pb.ReportingState_REPORTING_STATE_REPORTING,
			shown:     true,
		},
		"used and silent": {
			row:       EnrolmentCodeRow{ExpiresAt: past, ConsumedAt: &past, BoardID: &board, DeviceID: "mine", IssuerOwnsBoard: true},
			state:     pb.EnrolmentCodeState_ENROLMENT_CODE_STATE_USED,
			reporting: pb.ReportingState_REPORTING_STATE_NEVER_REPORTED,
			shown:     true,
		},
		"used, reading from before the current ownership": {
			row: EnrolmentCodeRow{ExpiresAt: past, ConsumedAt: &past, BoardID: &board, DeviceID: "mine", IssuerOwnsBoard: true,
				HistoryFrom: &ownedSince, LastReadingAt: timePtr(ownedSince.Add(-time.Minute))},
			state:     pb.EnrolmentCodeState_ENROLMENT_CODE_STATE_USED,
			reporting: pb.ReportingState_REPORTING_STATE_NEVER_REPORTED,
			shown:     true,
		},
		"used, reading inside the current ownership": {
			row: EnrolmentCodeRow{ExpiresAt: past, ConsumedAt: &past, BoardID: &board, DeviceID: "mine", IssuerOwnsBoard: true,
				HistoryFrom: &ownedSince, LastReadingAt: &past},
			state:     pb.EnrolmentCodeState_ENROLMENT_CODE_STATE_USED,
			reporting: pb.ReportingState_REPORTING_STATE_REPORTING,
			shown:     true,
		},
		"used, board since handed over": {
			row:   EnrolmentCodeRow{ExpiresAt: past, ConsumedAt: &past, BoardID: &board, DeviceID: "mine", LastReadingAt: &past},
			state: pb.EnrolmentCodeState_ENROLMENT_CODE_STATE_USED,
		},
	} {
		t.Run(name, func(t *testing.T) {
			repo := readbackRepo()
			srv := newOwnershipTestServer(repo, &fakePublisher{})
			created, err := srv.CreateEnrolmentCode(readbackCredentialCtx("owner"), &pb.CreateEnrolmentCodeRequest{})
			require.NoError(t, err)
			repo.enrolmentCodes = map[int64]EnrolmentCodeRow{created.CodeId: tc.row}
			req := &pb.GetEnrolmentCodeStatusRequest{CodeId: created.CodeId}

			got, err := srv.GetEnrolmentCodeStatus(readbackCredentialCtx("owner"), req)
			require.NoError(t, err)
			assert.Equal(t, tc.state, got.State)
			assert.Equal(t, tc.reporting, got.ReportingState)
			if tc.shown {
				assert.Equal(t, tc.row.DeviceID, got.DeviceId)
				assert.Equal(t, tc.row.BoardID, got.BoardId)
			} else {
				assert.Empty(t, got.DeviceId, "a board the issuer no longer owns must not be named")
				assert.Nil(t, got.BoardId)
			}

			_, err = srv.GetEnrolmentCodeStatus(readbackCredentialCtx("other"), req)
			assert.Equal(t, codes.NotFound, status.Code(err))
		})
	}
}

func TestGetSensorWiringHistory_OnlyOwnersSensorsForEveryCaller(t *testing.T) {
	repo := readbackRepo()
	repo.users["admin"] = 3
	repo.admins[3] = true
	repo.sensorBoards[10], repo.sensorBoards[20], repo.sensorBoards[30] = 100, 200, 300
	srv := newOwnershipTestServer(repo, &fakePublisher{})
	read := func(ctx context.Context, sensorID int64) codes.Code {
		_, err := srv.GetSensorWiringHistory(ctx, &pb.GetSensorWiringHistoryRequest{SensorId: sensorID})
		return status.Code(err)
	}

	assert.Equal(t, codes.OK, read(readbackCredentialCtx("owner"), 10))
	assert.Equal(t, codes.OK, read(claimsCtx("owner"), 10), "signed-in owner")
	assert.Equal(t, codes.NotFound, read(readbackCredentialCtx("owner"), 20), "another owner's sensor")
	assert.Equal(t, codes.NotFound, read(readbackCredentialCtx("owner"), 30), "unowned board")
	assert.Equal(t, codes.NotFound, read(readbackCredentialCtx("admin"), 20), "no admin bypass")
	assert.Equal(t, codes.NotFound, read(claimsCtx("owner"), 20), "signed-in non-owner")
	assert.Equal(t, codes.NotFound, read(readbackCredentialCtx("owner"), 999), "unknown sensor")
}
