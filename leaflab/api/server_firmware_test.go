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
)

const goodSHA = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func firmwareFixture() (*fakeRepository, *LeafLabAPIServer) {
	repo := newFakeRepository()
	repo.users["owner"] = 1
	repo.users["other"] = 2
	repo.boardIdentity[100] = BoardIdentity{DeviceID: "leaflab-aa"}
	repo.owners[100] = 1
	return repo, newOwnershipTestServer(repo, &fakePublisher{})
}

func offerReq(build int64) *pb.QueueDevOfferRequest {
	return &pb.QueueDevOfferRequest{BoardId: 100, Build: build, Sha256: goodSHA, Size: 1024, Location: "ignored/by/server.ota"}
}

func TestQueueDevOffer_OwnerQueuesAndNewerQueuedAgain(t *testing.T) {
	repo, srv := firmwareFixture()
	_, err := srv.QueueDevOffer(claimsCtx("owner"), offerReq(1))
	require.NoError(t, err)
	_, err = srv.QueueDevOffer(claimsCtx("owner"), offerReq(2))
	require.NoError(t, err)
	require.Len(t, repo.queuedOffers, 2)
	assert.EqualValues(t, 1, repo.queuedOffers[0].by)
	assert.EqualValues(t, 2, repo.queuedOffers[1].in.Build)
	assert.Equal(t, "leaflab/firmware/dev/leaflab-aa/2.ota", repo.queuedOffers[1].in.Location)
}

func TestQueueDevOffer_NonOwnerUnownedMissingRefused(t *testing.T) {
	repo, srv := firmwareFixture()
	_, err := srv.QueueDevOffer(claimsCtx("other"), offerReq(1))
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	repo.owners = map[int64]int64{}
	_, err = srv.QueueDevOffer(claimsCtx("owner"), offerReq(1))
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	r := offerReq(1)
	r.BoardId = 999
	_, err = srv.QueueDevOffer(claimsCtx("owner"), r)
	assert.Equal(t, codes.NotFound, status.Code(err))
	assert.Empty(t, repo.queuedOffers)
}

func TestQueueDevOffer_InvalidInput(t *testing.T) {
	repo, srv := firmwareFixture()
	for name, mut := range map[string]func(*pb.QueueDevOfferRequest){
		"build": func(r *pb.QueueDevOfferRequest) { r.Build = 0 },
		"size":  func(r *pb.QueueDevOfferRequest) { r.Size = 0 },
		"sha":   func(r *pb.QueueDevOfferRequest) { r.Sha256 = "abc" },
	} {
		r := offerReq(1)
		mut(r)
		_, err := srv.QueueDevOffer(claimsCtx("owner"), r)
		assert.Equal(t, codes.InvalidArgument, status.Code(err), name)
	}
	assert.Empty(t, repo.queuedOffers)
}

func TestGetBoardFirmwareStatus(t *testing.T) {
	repo, srv := firmwareFixture()

	_, err := srv.GetBoardFirmwareStatus(claimsCtx("other"), &pb.GetBoardFirmwareStatusRequest{BoardId: 100})
	assert.Equal(t, codes.PermissionDenied, status.Code(err))

	resp, err := srv.GetBoardFirmwareStatus(claimsCtx("owner"), &pb.GetBoardFirmwareStatusRequest{BoardId: 100})
	require.NoError(t, err)
	assert.False(t, resp.Reported)

	build, res, reason := int64(42), "rejected", "bad signature"
	at := time.Unix(1_700_000_000, 0)
	repo.firmwareReports[100] = FirmwareStatusRow{
		ReportedAt: at, RunningBuild: &build, DevOTA: true, LastUpdateResult: &res,
		LastUpdateReason: &reason, LoginKind: "own", LastConnectAt: &at,
	}
	resp, err = srv.GetBoardFirmwareStatus(claimsCtx("owner"), &pb.GetBoardFirmwareStatusRequest{BoardId: 100})
	require.NoError(t, err)
	assert.True(t, resp.Reported)
	assert.EqualValues(t, 42, resp.RunningBuild)
	assert.True(t, resp.DevOta)
	assert.Equal(t, "rejected", resp.LastUpdateResult)
	assert.Equal(t, "bad signature", resp.LastUpdateReason)
	assert.Equal(t, "own", resp.LoginKind)
	assert.True(t, at.Equal(resp.LastConnectAt.AsTime()))
}

func TestFirmwareRPCsRequireAuthentication(t *testing.T) {
	assert.True(t, authenticatedMethods["/leaflab.api.v1.LeafLabAPI/QueueDevOffer"])
	assert.True(t, authenticatedMethods["/leaflab.api.v1.LeafLabAPI/GetBoardFirmwareStatus"])
}

func TestRequestDevUpload_PresignsDerivedKey(t *testing.T) {
	repo, srv := firmwareFixture()
	pre := &fakeDevUploads{url: "https://signed.invalid/x"}
	srv.WithDevUploads(pre)
	resp, err := srv.RequestDevUpload(claimsCtx("owner"), &pb.RequestDevUploadRequest{BoardId: 100, Build: 5, Size: 10})
	require.NoError(t, err)
	assert.Equal(t, "https://signed.invalid/x", resp.UploadUrl)
	assert.Equal(t, "leaflab/firmware/dev/leaflab-aa/5.ota", pre.key)
	assert.Equal(t, devUploadTTL, pre.ttl)
	assert.Empty(t, repo.queuedOffers)
}

func TestRequestDevUpload_RefusesNonOwnerAndUnconfigured(t *testing.T) {
	_, srv := firmwareFixture()
	_, err := srv.RequestDevUpload(claimsCtx("other"), &pb.RequestDevUploadRequest{BoardId: 100, Build: 5, Size: 10})
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	_, err = srv.RequestDevUpload(claimsCtx("owner"), &pb.RequestDevUploadRequest{BoardId: 100, Build: 5, Size: 10})
	assert.Equal(t, codes.FailedPrecondition, status.Code(err))
}

func TestQueueDevOffer_NudgesBoardAndRecordsCommit(t *testing.T) {
	repo, srv := firmwareFixture()
	pub := &fakePublisher{}
	srv.publisher = pub
	r := offerReq(3)
	r.GitCommit = "deadbeef-dirty"
	_, err := srv.QueueDevOffer(claimsCtx("owner"), r)
	require.NoError(t, err)
	require.Len(t, repo.queuedOffers, 1)
	assert.Equal(t, "deadbeef-dirty", repo.queuedOffers[0].in.GitCommit)
	require.Len(t, pub.published, 1)
	assert.Equal(t, "amq.topic", pub.published[0].exchange)
	assert.Equal(t, "leaflab.leaflab-aa.command", pub.published[0].routingKey)
}

type fakeDevUploads struct {
	url string
	key string
	ttl time.Duration
}

func (f *fakeDevUploads) PresignPut(_ context.Context, key string, ttl time.Duration) (string, error) {
	f.key, f.ttl = key, ttl
	return f.url, nil
}
