package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	arpb "github.com/whale-net/everything/tools/app_registry/protos"
)

func TestUnpromotedRelease_HiddenUnlessDevUpdates(t *testing.T) {
	repo, srv := needsApprovalFixture()
	repo.unpromoted = map[int64]bool{approveReleaseID: true}

	assert.Zero(t, needsApprovalOffered(t, srv))
	assert.Empty(t, statusReleases(t, srv).GetApprovableReleases())
	history, err := srv.GetBoardFirmwareHistory(claimsCtx("owner"), &pb.GetBoardFirmwareHistoryRequest{BoardId: approveBoardID})
	require.NoError(t, err)
	assert.Empty(t, history.GetReleases())
	_, err = approve(srv, "owner", approveBoardID, approveReleaseID)
	assert.Equal(t, codes.FailedPrecondition, status.Code(err))
	assert.ErrorContains(t, err, "not promoted")
	assert.Empty(t, repo.approvals)

	needsApprovalSetReport(repo, func(r *FirmwareStatusRow) { r.DevOTA = true })
	assert.EqualValues(t, 5, needsApprovalOffered(t, srv))
	history, err = srv.GetBoardFirmwareHistory(claimsCtx("owner"), &pb.GetBoardFirmwareHistoryRequest{BoardId: approveBoardID})
	require.NoError(t, err)
	require.Len(t, history.GetReleases(), 1)
	assert.True(t, history.GetReleases()[0].GetApprovable())
	_, err = approve(srv, "owner", approveBoardID, approveReleaseID)
	require.NoError(t, err)
}

// A rollback keeps the approval, shown as on hold.
func TestPendingRelease_OnHoldAfterRollback(t *testing.T) {
	repo, srv := needsApprovalFixture()
	_, err := approve(srv, "owner", approveBoardID, approveReleaseID)
	require.NoError(t, err)
	assert.False(t, statusReleases(t, srv).GetPendingReleaseOnHold())

	repo.unpromoted = map[int64]bool{approveReleaseID: true}
	resp := statusReleases(t, srv)
	assert.EqualValues(t, 5, resp.GetPendingRelease().GetBuildNumber())
	assert.True(t, resp.GetPendingReleaseOnHold())
	history, err := srv.GetBoardFirmwareHistory(claimsCtx("owner"), &pb.GetBoardFirmwareHistoryRequest{BoardId: approveBoardID})
	require.NoError(t, err)
	require.Len(t, history.GetReleases(), 1, "a release the board approved stays listed")
	assert.False(t, history.GetReleases()[0].GetApprovable())

	repo.unpromoted = nil
	assert.False(t, statusReleases(t, srv).GetPendingReleaseOnHold())
}

type fakePromotions struct {
	mu     sync.Mutex
	err    error
	reads  int
	stored [][]firmwarePromotion
}

func (f *fakePromotions) ListFirmwarePromotions(context.Context, string) ([]firmwarePromotion, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	return []firmwarePromotion{{PromotionID: "p"}}, f.err
}

func (f *fakePromotions) ReplaceFirmwarePromotions(_ context.Context, p []firmwarePromotion) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stored = append(f.stored, p)
	return nil
}

func (f *fakePromotions) counts() (reads, stores int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reads, len(f.stored)
}

func TestPromotionSync_ReadsOnStartAndTrigger(t *testing.T) {
	f := &fakePromotions{}
	s := newPromotionSync(f, f, "dev", time.Hour, slog.Default())
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })

	require.Eventually(t, func() bool { _, n := f.counts(); return n == 1 }, time.Second, time.Millisecond)
	s.Trigger()
	require.Eventually(t, func() bool { _, n := f.counts(); return n == 2 }, time.Second, time.Millisecond)
}

func TestPromotionSync_FailedReadStoresNothing(t *testing.T) {
	f := &fakePromotions{err: errors.New("registry down")}
	s := newPromotionSync(f, f, "dev", time.Millisecond, slog.Default())
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()

	require.Eventually(t, func() bool { n, _ := f.counts(); return n >= 2 }, time.Second, time.Millisecond, "retries")
	cancel()
	<-done
	_, stores := f.counts()
	assert.Zero(t, stores)
}

type promotionRegistry struct {
	arpb.UnimplementedPromotionRegistryServer
	requests []*arpb.ListPromotionsRequest
}

func (r *promotionRegistry) ListPromotions(_ context.Context, req *arpb.ListPromotionsRequest) (*arpb.ListPromotionsResponse, error) {
	r.requests = append(r.requests, req)
	if req.GetPage().GetPageToken() == "" {
		return &arpb.ListPromotionsResponse{
			Promotions: []*arpb.Promotion{
				{PromotionId: "p3", ArtifactId: "a7", Version: "b7", State: arpb.PromotionState_PROMOTION_STATE_PENDING_APPROVAL, ValidFrom: 300},
				{PromotionId: "p2", ArtifactId: "a6", Version: "b6", State: arpb.PromotionState_PROMOTION_STATE_ACTIVE, ValidFrom: 200},
			},
			Page: &arpb.PageResponse{NextPageToken: "more"},
		}, nil
	}
	return &arpb.ListPromotionsResponse{Promotions: []*arpb.Promotion{
		{PromotionId: "p1", ArtifactId: "a5", Version: "b5", State: arpb.PromotionState_PROMOTION_STATE_ACTIVE, ValidFrom: 100, ValidTo: 200},
	}}, nil
}

func TestListFirmwarePromotions_PagesTheEnvironmentHistory(t *testing.T) {
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	server := grpc.NewServer()
	registry := &promotionRegistry{}
	arpb.RegisterPromotionRegistryServer(server, registry)
	go server.Serve(lis) //nolint:errcheck
	t.Cleanup(server.Stop)

	client := newAppRegistryFirmware(lis.Addr().String(), "leaflab/sensorboard",
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	got, err := client.ListFirmwarePromotions(context.Background(), "dev")
	require.NoError(t, err)

	require.Len(t, got, 2, "a promotion awaiting approval is left out")
	assert.Equal(t, []int64{6, 5}, []int64{got[0].BuildNumber, got[1].BuildNumber})
	assert.Nil(t, got[0].ValidTo)
	require.NotNil(t, got[1].ValidTo)
	require.Len(t, registry.requests, 2)
	assert.Equal(t, "dev", registry.requests[0].GetEnvironmentKey())
	assert.Equal(t, "leaflab-sensorboard", registry.requests[0].GetOwnerFullName())
	assert.True(t, registry.requests[0].GetIncludeHistory())
}
