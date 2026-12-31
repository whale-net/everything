//go:build integration

// Adding and rewiring a chip with an API token, reading the result back, and
// following an enrolment code, over the real schema.
//
//	bazel test //leaflab/api:api_integration_test --test_arg=-test.run=TestCredentialConfig --test_output=all
package main

import (
	"context"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	configpb "github.com/whale-net/everything/firmware/proto/config"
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
	// Reported name and mux position, and a location set by token, for the detail read.
	b.refusalExec(`UPDATE sensor SET mux_path = '[{"muxAddress":112,"muxChannel":3}]' WHERE name = 'light'`)
	b.refusalExec(`INSERT INTO sensor_name_history (sensor_id, name) VALUES ($1, 'light')`, light)
	region, err := credentialConfigCall(t, store, write, "CreateRegion", func(ctx context.Context) (*pb.CreateRegionResponse, error) {
		return b.srv.CreateRegion(ctx, &pb.CreateRegionRequest{Name: "config-bed"})
	})
	require.NoError(t, err)
	_, err = credentialConfigCall(t, store, write, "PlaceSensor", func(ctx context.Context) (*pb.PlaceSensorResponse, error) {
		return b.srv.PlaceSensor(ctx, &pb.PlaceSensorRequest{SensorId: light, RegionId: region.RegionId})
	})
	require.NoError(t, err)

	detail, err := credentialConfigCall(t, store, read, "GetBoardDetail", func(ctx context.Context) (*pb.GetBoardDetailResponse, error) {
		return b.srv.GetBoardDetail(ctx, &pb.GetBoardDetailRequest{BoardId: b.boardID})
	})
	require.NoError(t, err)
	assert.True(t, detail.Online)
	i := slices.IndexFunc(detail.Sensors, func(s *pb.SensorDetail) bool { return s.SensorId == light })
	require.GreaterOrEqual(t, i, 0)
	got := detail.Sensors[i]
	assert.Equal(t, "light", got.SensorName)
	assert.Equal(t, configpb.ChipType_CHIP_TYPE_BH1750, got.ChipType)
	assert.Equal(t, uint32(0x23), got.GetI2CAddress(), "the reported address, not the one still waiting")
	require.Len(t, got.MuxPath, 1)
	assert.Equal(t, uint32(0x70), got.MuxPath[0].GetMuxAddress())
	assert.Equal(t, uint32(3), got.MuxPath[0].GetMuxChannel())
	assert.Equal(t, "config-bed", got.RegionName)

	chips, err := credentialConfigCall(t, store, read, "ListChipTypes", func(ctx context.Context) (*pb.ListChipTypesResponse, error) {
		return b.srv.ListChipTypes(ctx, &pb.ListChipTypesRequest{})
	})
	require.NoError(t, err)
	c := slices.IndexFunc(chips.ChipTypes, func(c *pb.ChipTypeInfo) bool { return c.ChipType == refusalSHT3x })
	require.GreaterOrEqual(t, c, 0)
	assert.NotEmpty(t, chips.ChipTypes[c].Measurements)
	var addresses []uint32
	for _, a := range chips.ChipTypes[c].Addresses {
		addresses = append(addresses, a.I2CAddress)
	}
	assert.Subset(t, addresses, []uint32{0x44, 0x45})

	// The list carries each submitted change with its time, status and reason.
	b.refusalExec(`UPDATE sensor_change SET answered_at = NOW(), accepted = FALSE, answer_reason = 'too_many_sensors'
		WHERE sensor_change_id = $1`, added.ChangeId)
	changes, err := credentialConfigCall(t, store, read, "ListSensorChanges", func(ctx context.Context) (*pb.ListSensorChangesResponse, error) {
		return b.srv.ListSensorChanges(ctx, &pb.ListSensorChangesRequest{BoardId: b.boardID})
	})
	require.NoError(t, err)
	require.Len(t, changes.Changes, 2)
	assert.Equal(t, rewired.ChangeId, changes.Changes[0].ChangeId, "newest first")
	assert.NotNil(t, changes.Changes[1].SubmittedAt)
	assert.Equal(t, pb.SensorChangeStatus_SENSOR_CHANGE_STATUS_REJECTED, changes.Changes[1].Status)
	assert.Equal(t, "too_many_sensors", changes.Changes[1].RejectionReason)

	seedLeafLabUser(t, b.pool, "config-stranger")
	stranger, _, err := store.MintTokensPage(ctx, "config-stranger", "stranger", true)
	require.NoError(t, err)
	_, err = credentialConfigCall(t, store, stranger, "GetSensorChange", func(ctx context.Context) (*pb.GetSensorChangeResponse, error) {
		return b.srv.GetSensorChange(ctx, &pb.GetSensorChangeRequest{ChangeId: added.ChangeId})
	})
	assert.Equal(t, codes.NotFound, status.Code(err))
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

// An owner's write token pushes the board's config, and the owner's read
// token lists the board it pushed to.
func TestCredentialConfig_OwnerTokenPushAndListBoards(t *testing.T) {
	b := newOwnerPushBoard(t)
	ctx := context.Background()
	store, err := apitoken.NewStore(ctx, b.pool)
	require.NoError(t, err)
	write, _, err := store.MintTokensPage(ctx, "owner-push-sub", "write", true)
	require.NoError(t, err)
	read, _, err := store.MintTokensPage(ctx, "owner-push-sub", "read", false)
	require.NoError(t, err)

	pushed, err := credentialConfigCall(t, store, write, "PushDeviceConfig", func(ctx context.Context) (*pb.PushDeviceConfigResponse, error) {
		return b.srv.PushDeviceConfig(ctx, &pb.PushDeviceConfigRequest{DeviceId: ownerPushDevice,
			Sensors: []*configpb.SensorConfig{{I2CAddress: 0x23, Name: "canopy"}}})
	})
	require.NoError(t, err)
	assert.NotZero(t, pushed.Version)

	boards, err := credentialConfigCall(t, store, read, "ListBoards", func(ctx context.Context) (*pb.ListBoardsResponse, error) {
		return b.srv.ListBoards(ctx, &pb.ListBoardsRequest{})
	})
	require.NoError(t, err)
	require.Len(t, boards.Boards, 1)
	assert.Equal(t, ownerPushDevice, boards.Boards[0].DeviceId)
	assert.Equal(t, b.boardID, boards.Boards[0].BoardId)
}

// Under Tilt (GRPC_AUTH_MODE=none) every caller is the "dev-user" subject. The
// emulator's boards arrive owned by dev-user, so that subject must list and
// push to a board it owns.
func TestCredentialConfig_DevUserOwnsEmulatorBoardAndPushes(t *testing.T) {
	repo, pool := newTestRepository(t)
	boardID := seedBoard(t, pool, "dev-emulator-board")
	openBoardOwnerHistory(t, pool, boardID, seedLeafLabUser(t, pool, "dev-user"))
	srv := NewLeafLabAPIServer(repo, boardRegionNopPublisher{}, slog.Default())
	ctx := boardRegionCallerCtx("dev-user")

	boards, err := srv.ListBoards(ctx, &pb.ListBoardsRequest{})
	require.NoError(t, err)
	require.Len(t, boards.Boards, 1)
	assert.Equal(t, "dev-emulator-board", boards.Boards[0].DeviceId)

	_, err = srv.PushDeviceConfig(ctx, &pb.PushDeviceConfigRequest{DeviceId: "dev-emulator-board",
		Sensors: []*configpb.SensorConfig{{I2CAddress: 0x23, Name: "canopy"}}})
	require.NoError(t, err)
}
