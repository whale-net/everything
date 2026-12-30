//go:build integration

// Adding and rewiring a chip with an API token, reading the result back, and
// following an enrolment code, over the real schema.
//
//	bazel test //leaflab/api:api_integration_test --test_arg=-test.run=TestCredentialConfig --test_output=all
package main

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/apitoken"
	"github.com/whale-net/everything/leaflab/enrolment"
)

// credentialConfigCall runs call as the bearer of raw, through the interceptor.
func credentialConfigCall[T any](t *testing.T, store *apitoken.Store, raw, method string, call func(context.Context) (T, error)) (T, error) {
	t.Helper()
	var out T
	_, err := selectiveUnaryInterceptor(nil, store)(
		metadata.NewIncomingContext(context.Background(), metadata.Pairs("authorization", "Bearer "+raw)), nil,
		&grpc.UnaryServerInfo{FullMethod: "/leaflab.api.v1.LeafLabAPI/" + method},
		func(ctx context.Context, _ any) (any, error) {
			res, err := call(ctx)
			out = res
			return res, err
		})
	return out, err
}

func TestCredentialConfig_AddRewireAndReadBack(t *testing.T) {
	b := newSubmitBoard(t)
	b.acceptedConfig()
	ctx := context.Background()
	store, err := apitoken.NewStore(ctx, b.pool)
	require.NoError(t, err)
	write, _, err := store.MintTokensPage(ctx, "owner-push-sub", "write", true)
	require.NoError(t, err)
	read, _, err := store.MintTokensPage(ctx, "owner-push-sub", "read", false)
	require.NoError(t, err)

	added, err := credentialConfigCall(t, store, write, "AddSensorChip", func(ctx context.Context) (*pb.AddSensorChipResponse, error) {
		return b.srv.AddSensorChip(ctx, &pb.AddSensorChipRequest{BoardId: b.boardID, ChipType: refusalSHT3x,
			I2CAddress: 0x44, Sensors: []*pb.ChipSensorName{{Name: " air ", SensorType: refusalTemp}}})
	})
	require.NoError(t, err)
	assertWired(t, b.lastSent()["air"], 0x44)

	light := int64(0)
	require.NoError(t, b.pool.QueryRow(ctx, `SELECT sensor_id FROM sensor WHERE name = 'light'`).Scan(&light))
	rewired, err := credentialConfigCall(t, store, write, "RewireChip", func(ctx context.Context) (*pb.RewireChipResponse, error) {
		return b.srv.RewireChip(ctx, &pb.RewireChipRequest{SensorId: light, I2CAddress: 0x5c})
	})
	require.NoError(t, err)
	assertWired(t, b.lastSent()["light"], 0x5c)

	// A read-only token reads each change by the id submitting it returned.
	for _, id := range []int64{added.ChangeId, rewired.ChangeId} {
		got, err := credentialConfigCall(t, store, read, "GetSensorChange", func(ctx context.Context) (*pb.GetSensorChangeResponse, error) {
			return b.srv.GetSensorChange(ctx, &pb.GetSensorChangeRequest{ChangeId: id})
		})
		require.NoError(t, err)
		assert.Equal(t, pb.SensorChangeStatus_SENSOR_CHANGE_STATUS_WAITING, got.Change.Status)
		assert.NotNil(t, got.Change.SubmittedAt)
	}
	boards, err := credentialConfigCall(t, store, read, "ListBoardsWithState", func(ctx context.Context) (*pb.ListBoardsWithStateResponse, error) {
		return b.srv.ListBoardsWithState(ctx, &pb.ListBoardsWithStateRequest{})
	})
	require.NoError(t, err)
	require.Len(t, boards.Boards, 1)
	assert.True(t, boards.Boards[0].Online)
	detail, err := credentialConfigCall(t, store, read, "GetBoardDetail", func(ctx context.Context) (*pb.GetBoardDetailResponse, error) {
		return b.srv.GetBoardDetail(ctx, &pb.GetBoardDetailRequest{BoardId: b.boardID})
	})
	require.NoError(t, err)
	assert.True(t, detail.Online)
	assert.NotEmpty(t, detail.Sensors)

	seedLeafLabUser(t, b.pool, "config-stranger")
	stranger, _, err := store.MintTokensPage(ctx, "config-stranger", "stranger", true)
	require.NoError(t, err)
	_, err = credentialConfigCall(t, store, stranger, "GetSensorChange", func(ctx context.Context) (*pb.GetSensorChangeResponse, error) {
		return b.srv.GetSensorChange(ctx, &pb.GetSensorChangeRequest{ChangeId: added.ChangeId})
	})
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
}

func TestCredentialConfig_EnrolmentCodeStatus(t *testing.T) {
	repo, pool := newTestRepository(t)
	ctx := context.Background()
	srv := NewLeafLabAPIServer(repo, boardRegionNopPublisher{}, slog.Default())
	user := seedLeafLabUser(t, pool, "code-sub")
	seedLeafLabUser(t, pool, "code-stranger")
	store, err := apitoken.NewStore(ctx, pool)
	require.NoError(t, err)
	write, _, err := store.MintTokensPage(ctx, "code-sub", "write", true)
	require.NoError(t, err)

	created, err := credentialConfigCall(t, store, write, "CreateEnrolmentCode", func(ctx context.Context) (*pb.CreateEnrolmentCodeResponse, error) {
		return srv.CreateEnrolmentCode(ctx, &pb.CreateEnrolmentCodeRequest{})
	})
	require.NoError(t, err)
	require.NotZero(t, created.CodeId)

	statusOf := func(sub string) (*pb.GetEnrolmentCodeStatusResponse, error) {
		return srv.GetEnrolmentCodeStatus(boardRegionCallerCtx(sub), &pb.GetEnrolmentCodeStatusRequest{CodeId: created.CodeId})
	}
	got, err := statusOf("code-sub")
	require.NoError(t, err)
	assert.Equal(t, pb.EnrolmentCodeState_ENROLMENT_CODE_STATE_UNUSED, got.State)
	_, err = statusOf("code-stranger")
	assert.Equal(t, codes.NotFound, status.Code(err))

	boardID := seedBoard(t, pool, "dev-enrolled")
	openBoardOwnerHistory(t, pool, boardID, user)
	require.NoError(t, enrolment.Consume(ctx, pool, created.CodeId, time.Now()))
	require.NoError(t, enrolment.RecordBoard(ctx, pool, created.CodeId, boardID))
	got, err = statusOf("code-sub")
	require.NoError(t, err)
	assert.Equal(t, pb.EnrolmentCodeState_ENROLMENT_CODE_STATE_USED, got.State)
	assert.Equal(t, boardID, got.GetBoardId())
	assert.Equal(t, "dev-enrolled", got.DeviceId)
	assert.Equal(t, pb.ReportingState_REPORTING_STATE_NEVER_REPORTED, got.ReportingState)
}
