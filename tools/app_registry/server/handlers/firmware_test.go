package handlers

import (
	"strings"
	"testing"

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
		KeySlotId: "slot0", Channel: "stable", HardwareTarget: "esp32s3", ImageSize: 100,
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
