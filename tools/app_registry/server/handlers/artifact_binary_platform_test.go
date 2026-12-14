package handlers

import (
	"context"
	"testing"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
	"github.com/whale-net/everything/tools/app_registry/server/repository"
	"github.com/whale-net/everything/tools/app_registry/server/repository/fake"
	appmetapb "github.com/whale-net/everything/tools/appmeta/proto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func binarySetup(t *testing.T) (*ArtifactServer, repository.Registry, string) {
	t.Helper()
	repo := fake.New()
	if _, err := NewAppServer(repo).ReconcileApps(authedCtx(), &pb.ReconcileAppsRequest{
		Manifests: manifestSet([]*appmetapb.AppManifest{
			{Domain: "demo", Name: "tool", DeployUnit: appmetapb.DeployUnit_DEPLOY_UNIT_NONE},
		}, nil),
		IdempotencyKey: "bin-setup",
	}); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	srv := NewArtifactServer(repo)
	return srv, repo, recordBuild(t, srv, "run-bin").BuildId
}

func recordBin(t *testing.T, srv *ArtifactServer, buildID, key string, kind pb.ArtifactKind, plats []*pb.BinaryPlatform, prefix string) (*pb.RecordArtifactResponse, error) {
	t.Helper()
	ctx := authedCtx()
	if _, err := srv.BeginPublish(ctx, &pb.BeginPublishRequest{
		BuildId: buildID, Kind: kind, OwnerFullName: "demo-tool", Version: "v1.0.0",
		Repository: "s3://bin/demo", IdempotencyKey: key + "-begin",
	}); err != nil {
		t.Fatalf("BeginPublish: %v", err)
	}
	return srv.RecordArtifact(ctx, &pb.RecordArtifactRequest{
		BuildId: buildID, Kind: kind, OwnerFullName: "demo-tool",
		Digest: "sha256:binarydigest", Version: "v1.0.0",
		Platforms: plats, StoragePrefix: prefix, IdempotencyKey: key,
	})
}

func TestRecordArtifact_BinaryPlatformsPersistedDigestUntouched(t *testing.T) {
	srv, repo, buildID := binarySetup(t)
	plats := []*pb.BinaryPlatform{
		{Os: "linux", Arch: "amd64", Sha256: "aaa", ObjectKey: "demo/tool/v1.0.0/linux_amd64"},
		{Os: "darwin", Arch: "arm64", Sha256: "bbb", ObjectKey: "demo/tool/v1.0.0/darwin_arm64"},
	}
	resp, err := recordBin(t, srv, buildID, "bin1", pb.ArtifactKind_ARTIFACT_KIND_BINARY, plats, "demo/tool/v1.0.0/")
	if err != nil {
		t.Fatalf("RecordArtifact: %v", err)
	}
	if resp.Artifact.Digest != "sha256:binarydigest" {
		t.Fatalf("artifact.digest changed: %q", resp.Artifact.Digest)
	}
	got, err := repo.Artifacts().ListBinaryArtifactsByApp(context.Background(), "demo", "tool")
	if err != nil || len(got) != 1 {
		t.Fatalf("ListBinaryArtifactsByApp = %v, %v", got, err)
	}
	if got[0].StoragePrefix != "demo/tool/v1.0.0/" || len(got[0].Platforms) != 2 {
		t.Fatalf("unexpected binary artifact: %+v", got[0])
	}
	if got[0].Platforms[0].OS != "darwin" || got[0].Platforms[1].SHA256 != "aaa" {
		t.Fatalf("platforms not stored/ordered: %+v", got[0].Platforms)
	}
	// Re-recording the same platforms is idempotent.
	if err := repo.Artifacts().RecordBinaryPlatforms(context.Background(), got[0].Artifact.ArtifactID, "", []repository.BinaryPlatform{{OS: "linux", Arch: "amd64", SHA256: "aaa", ObjectKey: "k"}}); err != nil {
		t.Fatalf("re-record: %v", err)
	}
	again, _ := repo.Artifacts().ListBinaryPlatforms(context.Background(), got[0].Artifact.ArtifactID)
	if len(again) != 2 {
		t.Fatalf("re-record duplicated platforms: %+v", again)
	}
}

func TestRecordArtifact_PlatformsRejectedOnNonBinary(t *testing.T) {
	srv, _, buildID := binarySetup(t)
	plats := []*pb.BinaryPlatform{{Os: "linux", Arch: "amd64", Sha256: "a", ObjectKey: "k"}}
	_, err := recordBin(t, srv, buildID, "img1", pb.ArtifactKind_ARTIFACT_KIND_IMAGE, plats, "")
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("want InvalidArgument, got %v", err)
	}
}

func TestRecordArtifact_PlatformMissingFieldRejected(t *testing.T) {
	srv, _, buildID := binarySetup(t)
	plats := []*pb.BinaryPlatform{{Os: "linux", Arch: "amd64", ObjectKey: "k"}}
	_, err := recordBin(t, srv, buildID, "bin2", pb.ArtifactKind_ARTIFACT_KIND_BINARY, plats, "")
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("want InvalidArgument, got %v", err)
	}
}
