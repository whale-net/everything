package handlers

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
	"github.com/whale-net/everything/tools/app_registry/server/auth"
	"github.com/whale-net/everything/tools/app_registry/server/repository"
	"github.com/whale-net/everything/tools/app_registry/server/repository/fake"
	appmetapb "github.com/whale-net/everything/tools/appmeta/proto"
	"google.golang.org/grpc/codes"
)

func newFirmwareServer(t *testing.T) *ArtifactServer {
	t.Helper()
	repo := fake.New()
	if _, err := NewAppServer(repo).ReconcileApps(authedCtx(), &pb.ReconcileAppsRequest{
		Manifests:      manifestSet([]*appmetapb.AppManifest{oneApp("leaflab", "fw")}, nil),
		IdempotencyKey: "fw-setup",
	}); err != nil {
		t.Fatal(err)
	}
	return NewArtifactServer(repo)
}

func fwReq(build int64, sha string) *pb.RecordFirmwareArtifactRequest {
	return &pb.RecordFirmwareArtifactRequest{
		Owner: "leaflab/fw", BuildNumber: build, GitCommit: "abc", SignatureDigest: "sig",
		KeySlotId: "slot0", Channel: "prod", HardwareTarget: "esp32s3", ImageSize: 100,
		ImageSha256: sha, StorageBucket: "blobs", StorageKey: "blobs/sha256/" + sha,
	}
}

func TestRecordFirmwareArtifact_MissingFields(t *testing.T) {
	cases := map[string]func(*pb.RecordFirmwareArtifactRequest){
		"git_commit":       func(r *pb.RecordFirmwareArtifactRequest) { r.GitCommit = "" },
		"signature_digest": func(r *pb.RecordFirmwareArtifactRequest) { r.SignatureDigest = "" },
		"key_slot_id":      func(r *pb.RecordFirmwareArtifactRequest) { r.KeySlotId = "" },
		"channel":          func(r *pb.RecordFirmwareArtifactRequest) { r.Channel = "" },
		"hardware_target":  func(r *pb.RecordFirmwareArtifactRequest) { r.HardwareTarget = "" },
		"image_size":       func(r *pb.RecordFirmwareArtifactRequest) { r.ImageSize = 0 },
		"image_sha256":     func(r *pb.RecordFirmwareArtifactRequest) { r.ImageSha256 = "" },
		"storage_bucket":   func(r *pb.RecordFirmwareArtifactRequest) { r.StorageBucket = "" },
		"storage_key":      func(r *pb.RecordFirmwareArtifactRequest) { r.StorageKey = "" },
	}
	for field, mut := range cases {
		t.Run(field, func(t *testing.T) {
			srv := newFirmwareServer(t)
			req := fwReq(7, "aa")
			mut(req)
			_, err := srv.RecordFirmwareArtifact(ctxWithRoles(auth.RoleFirmwarePublisher), req)
			requireCode(t, err, codes.InvalidArgument, "RecordFirmwareArtifact")
			if m := err.Error(); !strings.Contains(m, field) || !strings.Contains(m, "7") {
				t.Fatalf("error %q should name %s and build 7", m, field)
			}
			if arts, _, _ := srv.repo.Artifacts().ListArtifacts(authedCtx(), repository.ArtifactListFilter{}, 100, ""); len(arts) != 0 {
				t.Fatalf("recorded %d artifacts on rejection", len(arts))
			}
		})
	}
}

func TestRecordFirmwareArtifact_OptionalMarker(t *testing.T) {
	srv := newFirmwareServer(t)
	m := "anchor"
	req := fwReq(1, "aa")
	req.TrustAnchorMarker = &m
	if _, err := srv.RecordFirmwareArtifact(ctxWithRoles(auth.RoleFirmwarePublisher), req); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.RecordFirmwareArtifact(ctxWithRoles(auth.RoleFirmwarePublisher), fwReq(2, "bb")); err != nil {
		t.Fatalf("absent marker rejected: %v", err)
	}
}

func TestRecordFirmwareArtifact_DevChannelRejected(t *testing.T) {
	srv := newFirmwareServer(t)
	req := fwReq(3, "aa")
	req.Channel = "dev"
	_, err := srv.RecordFirmwareArtifact(ctxWithRoles(auth.RoleFirmwarePublisher), req)
	requireCode(t, err, codes.InvalidArgument, "RecordFirmwareArtifact")
	if !strings.Contains(err.Error(), `"dev"`) {
		t.Fatalf("error %q should name channel", err)
	}
}

func TestRecordFirmwareArtifact_NonProdChannelRejected(t *testing.T) {
	srv := newFirmwareServer(t)
	for _, ch := range []string{"stable", "beta", "staging", "Dev", "PROD"} {
		req := fwReq(5, "aa")
		req.Channel = ch
		_, err := srv.RecordFirmwareArtifact(ctxWithRoles(auth.RoleFirmwarePublisher), req)
		requireCode(t, err, codes.InvalidArgument, "RecordFirmwareArtifact")
	}
}

func TestRecordFirmwareArtifact_RetryIsIdempotentAndNeverPromotes(t *testing.T) {
	srv := newFirmwareServer(t)
	ctx := ctxWithRoles(auth.RoleFirmwarePublisher)
	first, err := srv.RecordFirmwareArtifact(ctx, fwReq(20, "dd"))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		again, err := srv.RecordFirmwareArtifact(ctx, fwReq(20, "dd"))
		if err != nil || !again.AlreadyRecorded || again.Artifact.ArtifactId != first.Artifact.ArtifactId {
			t.Fatalf("retry %d: %+v %v", i, again, err)
		}
	}
	if arts, _, _ := srv.repo.Artifacts().ListArtifacts(authedCtx(), repository.ArtifactListFilter{}, 100, ""); len(arts) != 1 {
		t.Fatalf("got %d artifacts, want 1", len(arts))
	}
	proms, _, err := srv.repo.Promotions().ListPromotions(authedCtx(), repository.PromotionListFilter{}, 100, "")
	if err != nil || len(proms) != 0 {
		t.Fatalf("promotions after record: %d, %v; want none", len(proms), err)
	}
}

func TestRecordFirmwareArtifact_ReplayConflictAndLowerBuild(t *testing.T) {
	srv := newFirmwareServer(t)
	ctx := ctxWithRoles(auth.RoleFirmwarePublisher)
	first, err := srv.RecordFirmwareArtifact(ctx, fwReq(10, "aa"))
	if err != nil || first.AlreadyRecorded {
		t.Fatalf("first: %+v %v", first, err)
	}
	again, err := srv.RecordFirmwareArtifact(ctx, fwReq(10, "aa"))
	if err != nil || !again.AlreadyRecorded || again.Artifact.ArtifactId != first.Artifact.ArtifactId {
		t.Fatalf("replay: %+v %v", again, err)
	}
	_, err = srv.RecordFirmwareArtifact(ctx, fwReq(10, "bb"))
	requireCode(t, err, codes.AlreadyExists, "RecordFirmwareArtifact")
	if !strings.Contains(err.Error(), "10") {
		t.Fatalf("conflict error %q should name build 10", err)
	}
	if !strings.Contains(err.Error(), "image_sha256 aa") {
		t.Fatalf("conflict error %q should name recorded sha256 aa", err)
	}
	if arts, _, _ := srv.repo.Artifacts().ListArtifacts(authedCtx(), repository.ArtifactListFilter{}, 100, ""); len(arts) != 1 {
		t.Fatalf("got %d artifacts after replay and conflict, want 1", len(arts))
	}
	low, err := srv.RecordFirmwareArtifact(ctx, fwReq(4, "cc"))
	if err != nil || low.AlreadyRecorded {
		t.Fatalf("lower build: %+v %v", low, err)
	}
}

func TestRecordFirmwareArtifact_Authorization(t *testing.T) {
	srv := newFirmwareServer(t)
	for _, role := range []string{auth.RoleBuilder, auth.RoleAdmin, auth.RolePromoterProd} {
		_, err := srv.RecordFirmwareArtifact(ctxWithRoles(role), fwReq(1, "aa"))
		requireCode(t, err, codes.PermissionDenied, "RecordFirmwareArtifact as "+role)
	}
	_, err := srv.RecordFirmwareArtifact(ctxWithRoles(auth.RoleFirmwarePublisher), fwReq(1, "aa"))
	if err != nil {
		t.Fatal(err)
	}
	// The publisher role must not unlock other record paths.
	_, err = srv.RecordBuild(ctxWithRoles(auth.RoleFirmwarePublisher), &pb.RecordBuildRequest{GitSha: "a", WorkflowRunId: "r", IdempotencyKey: "k"})
	requireCode(t, err, codes.PermissionDenied, "RecordBuild")
}

func TestRecordFirmwareArtifact_SameSHAUnderTwoBuilds(t *testing.T) {
	srv := newFirmwareServer(t)
	ctx := ctxWithRoles(auth.RoleFirmwarePublisher)
	if _, err := srv.RecordFirmwareArtifact(ctx, fwReq(5, "aa")); err != nil {
		t.Fatal(err)
	}
	_, err := srv.RecordFirmwareArtifact(ctx, fwReq(6, "aa"))
	requireCode(t, err, codes.AlreadyExists, "RecordFirmwareArtifact")
	if m := err.Error(); !strings.Contains(m, "build 6") || !strings.Contains(m, "build 5") {
		t.Fatalf("error %q should name both builds", m)
	}
	if arts, _, _ := srv.repo.Artifacts().ListArtifacts(authedCtx(), repository.ArtifactListFilter{}, 100, ""); len(arts) != 1 {
		t.Fatalf("got %d artifacts, want 1", len(arts))
	}
}

func recordFw(t *testing.T, srv *ArtifactServer, build int64, sha string) {
	t.Helper()
	if _, err := srv.RecordFirmwareArtifact(ctxWithRoles(auth.RoleFirmwarePublisher), fwReq(build, sha)); err != nil {
		t.Fatal(err)
	}
}

func TestGetFirmwareArtifact(t *testing.T) {
	srv := newFirmwareServer(t)
	recordFw(t, srv, 5, "aa")
	byBuild, err := srv.GetFirmwareArtifact(authedCtx(), &pb.GetFirmwareArtifactRequest{Key: &pb.GetFirmwareArtifactRequest_Build{Build: &pb.FirmwareBuildKey{Owner: "leaflab/fw", BuildNumber: 5}}})
	if err != nil {
		t.Fatal(err)
	}
	bySHA, err := srv.GetFirmwareArtifact(authedCtx(), &pb.GetFirmwareArtifactRequest{Key: &pb.GetFirmwareArtifactRequest_ImageSha256{ImageSha256: "aa"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, fw := range []*pb.FirmwareArtifact{byBuild.Firmware, bySHA.Firmware} {
		if fw.Owner != "leaflab/fw" || fw.BuildNumber != 5 || fw.GitCommit != "abc" || fw.SignatureDigest != "sig" ||
			fw.KeySlotId != "slot0" || fw.Channel != "prod" || fw.HardwareTarget != "esp32s3" || fw.ImageSize != 100 ||
			fw.ImageSha256 != "aa" || fw.StorageBucket != "blobs" || fw.StorageKey != "blobs/sha256/aa" {
			t.Fatalf("incomplete record: %v", fw)
		}
		if strings.Contains(fw.String(), "http") || strings.Contains(fw.String(), "X-Amz") {
			t.Fatalf("response carries a URL: %v", fw)
		}
	}
}

func TestGetFirmwareArtifact_Unknown(t *testing.T) {
	srv := newFirmwareServer(t)
	recordFw(t, srv, 5, "aa")
	_, err := srv.GetFirmwareArtifact(authedCtx(), &pb.GetFirmwareArtifactRequest{Key: &pb.GetFirmwareArtifactRequest_Build{Build: &pb.FirmwareBuildKey{Owner: "leaflab/fw", BuildNumber: 9}}})
	requireCode(t, err, codes.NotFound, "unknown build")
	if !strings.Contains(err.Error(), "build 9") {
		t.Fatalf("error %q should name the build", err)
	}
	_, err = srv.GetFirmwareArtifact(authedCtx(), &pb.GetFirmwareArtifactRequest{Key: &pb.GetFirmwareArtifactRequest_ImageSha256{ImageSha256: "zz"}})
	requireCode(t, err, codes.NotFound, "unknown sha")
	if !strings.Contains(err.Error(), "zz") {
		t.Fatalf("error %q should name the hash", err)
	}
	_, err = srv.GetFirmwareArtifact(authedCtx(), &pb.GetFirmwareArtifactRequest{})
	requireCode(t, err, codes.InvalidArgument, "no key")
}

func TestListFirmwareArtifacts_CursorAndPaging(t *testing.T) {
	srv := newFirmwareServer(t)
	recordFw(t, srv, 10, "a10")
	recordFw(t, srv, 2, "a2")
	recordFw(t, srv, 30, "a30")
	// Build 5 recorded last, below cursor 10: must not appear.
	recordFw(t, srv, 5, "a5")

	resp, err := srv.ListFirmwareArtifacts(authedCtx(), &pb.ListFirmwareArtifactsRequest{Owner: "leaflab/fw", AfterBuildNumber: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Firmware) != 1 || resp.Firmware[0].BuildNumber != 30 {
		t.Fatalf("after 10 want [30], got %v", resp.Firmware)
	}

	var got []int64
	tok := ""
	for i := 0; i < 5; i++ {
		r, err := srv.ListFirmwareArtifacts(authedCtx(), &pb.ListFirmwareArtifactsRequest{Owner: "leaflab/fw", PageSize: 2, PageToken: tok})
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range r.Firmware {
			got = append(got, f.BuildNumber)
		}
		if tok = r.NextPageToken; tok == "" {
			break
		}
	}
	if len(got) != 4 || got[0] != 2 || got[1] != 5 || got[2] != 10 || got[3] != 30 {
		t.Fatalf("paged order = %v, want [2 5 10 30]", got)
	}
}

func TestListFirmwareArtifacts_UnknownApp(t *testing.T) {
	srv := newFirmwareServer(t)
	_, err := srv.ListFirmwareArtifacts(authedCtx(), &pb.ListFirmwareArtifactsRequest{Owner: "leaflab/nope"})
	requireCode(t, err, codes.NotFound, "unknown app")
}

func TestListFirmwareArtifacts_ReturnsEveryChannel(t *testing.T) {
	srv := newFirmwareServer(t)
	app, err := srv.repo.Apps().GetAppByFullName(authedCtx(), "leaflab-fw")
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range []int64{1, 2, 3} {
		sha := "d" + string(rune('0'+b))
		build, _, err := srv.repo.Builds().RecordBuild(authedCtx(), repository.Build{
			GitSHA: "abc", WorkflowRunID: "dev-" + sha, WorkflowAttempt: 1, Actor: "t",
		})
		if err != nil {
			t.Fatal(err)
		}
		repo := "s3://blobs/" + sha
		if _, err := srv.repo.Artifacts().BeginPublish(authedCtx(), repository.ArtifactKindFirmware, app.AppID,
			firmwareVersion(b), build.BuildID, repo, repository.VersionSourceTag); err != nil {
			t.Fatal(err)
		}
		art, _, err := srv.repo.Artifacts().RecordArtifact(authedCtx(), repository.Artifact{
			Kind: repository.ArtifactKindFirmware, AppID: app.AppID, Repository: repo,
			Version: firmwareVersion(b), Digest: "sha256:" + sha, BuildID: build.BuildID,
		}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := srv.repo.Artifacts().InsertFirmwareProvenance(authedCtx(), repository.FirmwareProvenance{
			ArtifactID: art.ArtifactID, AppID: app.AppID, BuildNumber: b, Channel: "dev", ImageSHA256: sha,
		}); err != nil {
			t.Fatal(err)
		}
	}
	recordFw(t, srv, 4, "a4")
	recordFw(t, srv, 5, "a5")
	recordFw(t, srv, 6, "a6")

	var got []int64
	tok := ""
	for i := 0; i < 6; i++ {
		r, err := srv.ListFirmwareArtifacts(authedCtx(), &pb.ListFirmwareArtifactsRequest{Owner: "leaflab/fw", PageSize: 2, PageToken: tok})
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range r.Firmware {
			got = append(got, f.BuildNumber)
		}
		if tok = r.NextPageToken; tok == "" {
			break
		}
	}
	want := []int64{1, 2, 3, 4, 5, 6}
	if len(got) != len(want) {
		t.Fatalf("builds = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("builds = %v, want %v", got, want)
		}
	}
}

func TestRecordFirmwareArtifact_LinksWorkflowRun(t *testing.T) {
	srv := newFirmwareServer(t)
	req := fwReq(9, "bb")
	req.WorkflowRunId = "run-4242"
	if _, err := srv.RecordFirmwareArtifact(ctxWithRoles(auth.RoleFirmwarePublisher), req); err != nil {
		t.Fatal(err)
	}
	if b, err := srv.repo.Builds().GetBuildByWorkflowRun(authedCtx(), "run-4242", 1); err != nil || b.GitSHA != "abc" {
		t.Fatalf("build for workflow run not linked: %v %v", b, err)
	}
}

func TestRecordFirmwareArtifact_BucketMustMatchRegistry(t *testing.T) {
	ctx := ctxWithRoles(auth.RoleFirmwarePublisher)
	newSrv := func(t *testing.T) *ArtifactServer {
		srv := newFirmwareServer(t)
		WithReleaseToolsS3("blobs", "", "", "", "")(srv)
		return srv
	}
	t.Run("matching", func(t *testing.T) {
		if _, err := newSrv(t).RecordFirmwareArtifact(ctx, fwReq(7, "aa")); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("empty derived", func(t *testing.T) {
		req := fwReq(7, "aa")
		req.StorageBucket = ""
		if _, err := newSrv(t).RecordFirmwareArtifact(ctx, req); err != nil {
			t.Fatal(err)
		}
		if req.StorageBucket != "blobs" {
			t.Fatalf("bucket = %q, want blobs", req.StorageBucket)
		}
	})
	t.Run("mismatch rejected", func(t *testing.T) {
		srv := newSrv(t)
		req := fwReq(7, "aa")
		req.StorageBucket = "other"
		_, err := srv.RecordFirmwareArtifact(ctx, req)
		requireCode(t, err, codes.InvalidArgument, "RecordFirmwareArtifact")
		if m := err.Error(); !strings.Contains(m, "other") || !strings.Contains(m, "blobs") {
			t.Fatalf("error %q should name both buckets", m)
		}
		if arts, _, _ := srv.repo.Artifacts().ListArtifacts(authedCtx(), repository.ArtifactListFilter{}, 100, ""); len(arts) != 0 {
			t.Fatalf("recorded %d artifacts on rejection", len(arts))
		}
	})
}

func newDownloadServer(t *testing.T, bucket string) (*ArtifactServer, string) {
	t.Helper()
	srv := newFirmwareServer(t)
	recordFw(t, srv, 5, "aa")
	WithReleaseToolsS3(bucket, "https://s3.example.com/", "us-east-1", "ak", "sk")(srv)
	arts, _, err := srv.repo.Artifacts().ListArtifacts(authedCtx(), repository.ArtifactListFilter{}, 100, "")
	if err != nil || len(arts) != 1 {
		t.Fatalf("list artifacts: %v (%d)", err, len(arts))
	}
	return srv, arts[0].ArtifactID
}

func TestDownloadFirmware_PresignsStoredKeyInConfiguredBucket(t *testing.T) {
	srv, id := newDownloadServer(t, "blobs")
	resp, err := srv.DownloadFirmware(authedCtx(), &pb.DownloadFirmwareRequest{ArtifactId: id})
	if err != nil {
		t.Fatal(err)
	}
	assertPresignedURL(t, "url", resp.Url, "blobs.s3.example.com", "/blobs/sha256/aa")
	if resp.Sha256 != "aa" || resp.SizeBytes != 100 {
		t.Fatalf("sha/size = %q/%d", resp.Sha256, resp.SizeBytes)
	}
	if got := resp.ExpiresAt - time.Now().Unix(); got < 14*60 || got > 15*60 {
		t.Fatalf("expires in %ds, want ~15m", got)
	}
	u, _ := url.Parse(resp.Url)
	if u.Query().Get("X-Amz-Expires") != "900" {
		t.Fatalf("X-Amz-Expires = %q, want 900", u.Query().Get("X-Amz-Expires"))
	}
}

func TestDownloadFirmware_BucketMismatchFailedPrecondition(t *testing.T) {
	srv, id := newDownloadServer(t, "other")
	resp, err := srv.DownloadFirmware(authedCtx(), &pb.DownloadFirmwareRequest{ArtifactId: id})
	requireCode(t, err, codes.FailedPrecondition, "DownloadFirmware")
	if resp != nil {
		t.Fatalf("got a response on mismatch: %v", resp)
	}
}

func TestDownloadFirmware_Errors(t *testing.T) {
	srv, _ := newDownloadServer(t, "blobs")
	_, err := srv.DownloadFirmware(authedCtx(), &pb.DownloadFirmwareRequest{})
	requireCode(t, err, codes.InvalidArgument, "empty id")
	_, err = srv.DownloadFirmware(authedCtx(), &pb.DownloadFirmwareRequest{ArtifactId: "00000000-0000-0000-0000-000000000000"})
	requireCode(t, err, codes.NotFound, "unknown id")

	f := seedBinaries(t)
	arts, _, _ := f.repo.Artifacts().ListArtifacts(authedCtx(), repository.ArtifactListFilter{}, 100, "")
	if len(arts) == 0 {
		t.Fatal("no binary artifacts seeded")
	}
	_, err = f.srv.DownloadFirmware(authedCtx(), &pb.DownloadFirmwareRequest{ArtifactId: arts[0].ArtifactID})
	requireCode(t, err, codes.InvalidArgument, "non-firmware")
}

func TestDownloadFirmware_PresignClientFailureIsInternal(t *testing.T) {
	srv, id := newDownloadServer(t, "blobs")
	// Unparseable endpoint: presigning fails.
	WithReleaseToolsS3("blobs", "://bad", "us-east-1", "ak", "sk")(srv)
	resp, err := srv.DownloadFirmware(authedCtx(), &pb.DownloadFirmwareRequest{ArtifactId: id})
	requireCode(t, err, codes.Internal, "DownloadFirmware")
	if resp != nil {
		t.Fatalf("got a response on failure: %v", resp)
	}
}

func TestDownloadFirmware_Authorization(t *testing.T) {
	srv, id := newDownloadServer(t, "blobs")
	// Any authenticated caller, even with no roles, may download.
	if _, err := srv.DownloadFirmware(ctxWithRoles(), &pb.DownloadFirmwareRequest{ArtifactId: id}); err != nil {
		t.Fatalf("role-less caller denied: %v", err)
	}
}

func newResolveFirmwareFixture(t *testing.T, bucket string) *promotionFixture {
	t.Helper()
	f := fwProdFixture(t)
	WithReleaseToolsS3(bucket, "https://s3.example.com/", "us-east-1", "ak", "sk")(f.art)
	return f
}

func TestResolvePromotedFirmware_PerEnvironmentNoFallback(t *testing.T) {
	f := newResolveFirmwareFixture(t, "blobs")
	// Build 9 is recorded but unpromoted everywhere; 5 is promoted to dev only.
	if _, err := fwPromote(f, "dev", 5, "p-dev"); err != nil {
		t.Fatal(err)
	}
	anon := context.Background()
	resp, err := f.art.ResolvePromotedFirmware(anon, &pb.ResolvePromotedFirmwareRequest{Domain: "leaflab", Name: "fw", Environment: "dev"})
	if err != nil {
		t.Fatal(err)
	}
	if resp.BuildNumber != 5 || resp.Version != "b5" || resp.Sha256 != "aa" || resp.SizeBytes != 100 {
		t.Fatalf("unexpected response %+v", resp)
	}
	assertPresignedURL(t, "url", resp.Url, "blobs.s3.example.com", "/blobs/sha256/aa")
	if got := resp.ExpiresAt - time.Now().Unix(); got < 14*60 || got > 15*60 {
		t.Fatalf("expires in %ds, want ~15m", got)
	}
	// Nothing promoted to prod: NotFound, no fallback to dev's build.
	_, err = f.art.ResolvePromotedFirmware(anon, &pb.ResolvePromotedFirmwareRequest{Domain: "leaflab", Name: "fw", Environment: "prod"})
	requireCode(t, err, codes.NotFound, "prod unpromoted")
	// Prod promotion does not leak into dev.
	if _, err := fwPromote(f, "prod", 7, "p-prod"); err != nil {
		t.Fatal(err)
	}
	resp, err = f.art.ResolvePromotedFirmware(anon, &pb.ResolvePromotedFirmwareRequest{Domain: "leaflab", Name: "fw", Environment: "prod"})
	if err != nil || resp.BuildNumber != 7 {
		t.Fatalf("prod: %v, %v", resp, err)
	}
	resp, err = f.art.ResolvePromotedFirmware(anon, &pb.ResolvePromotedFirmwareRequest{Domain: "leaflab", Name: "fw", Environment: "dev"})
	if err != nil || resp.BuildNumber != 5 {
		t.Fatalf("dev: %v, %v", resp, err)
	}
}

func TestResolvePromotedFirmware_AnonymousAuthorization(t *testing.T) {
	f := newResolveFirmwareFixture(t, "blobs")
	if _, err := fwPromote(f, "dev", 5, "p-dev"); err != nil {
		t.Fatal(err)
	}
	req := &pb.ResolvePromotedFirmwareRequest{Domain: "leaflab", Name: "fw", Environment: "dev"}
	// No principal at all, and an authenticated caller with no roles, both succeed.
	for name, ctx := range map[string]context.Context{"anonymous": context.Background(), "roleless": ctxWithRoles()} {
		if _, err := f.art.ResolvePromotedFirmware(ctx, req); err != nil {
			t.Fatalf("%s caller denied: %v", name, err)
		}
	}
}

func TestResolvePromotedFirmware_RecordedButUnpromotedIsNotFound(t *testing.T) {
	f := newResolveFirmwareFixture(t, "blobs")
	recordFwBuild(t, f, 4, "dd")
	for _, env := range []string{"dev", "prod", "nope"} {
		_, err := f.art.ResolvePromotedFirmware(context.Background(), &pb.ResolvePromotedFirmwareRequest{Domain: "leaflab", Name: "fw", Environment: env})
		requireCode(t, err, codes.NotFound, env)
	}
}

func TestResolvePromotedFirmware_Errors(t *testing.T) {
	f := newResolveFirmwareFixture(t, "blobs")
	ctx := context.Background()
	_, err := f.art.ResolvePromotedFirmware(ctx, &pb.ResolvePromotedFirmwareRequest{Domain: "leaflab", Name: "fw"})
	requireCode(t, err, codes.InvalidArgument, "no env")
	_, err = f.art.ResolvePromotedFirmware(ctx, &pb.ResolvePromotedFirmwareRequest{Name: "fw", Environment: "dev"})
	requireCode(t, err, codes.InvalidArgument, "no domain")

	if _, err := fwPromote(f, "dev", 5, "p-dev"); err != nil {
		t.Fatal(err)
	}
	req := &pb.ResolvePromotedFirmwareRequest{Domain: "leaflab", Name: "fw", Environment: "dev"}
	WithReleaseToolsS3("other", "https://s3.example.com/", "us-east-1", "ak", "sk")(f.art)
	_, err = f.art.ResolvePromotedFirmware(ctx, req)
	requireCode(t, err, codes.FailedPrecondition, "bucket mismatch")
	WithReleaseToolsS3("blobs", "://bad", "us-east-1", "ak", "sk")(f.art)
	_, err = f.art.ResolvePromotedFirmware(ctx, req)
	requireCode(t, err, codes.Internal, "presign failure")
}
