package handlers

import (
	"context"
	"net/url"
	"strings"
	"testing"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
	"github.com/whale-net/everything/tools/app_registry/server/repository"
	"github.com/whale-net/everything/tools/app_registry/server/repository/fake"
	appmetapb "github.com/whale-net/everything/tools/appmeta/proto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type binaryReadFixture struct {
	srv     *ArtifactServer
	repo    repository.Registry
	buildID string
}

func newBinaryReadFixture(t *testing.T) *binaryReadFixture {
	t.Helper()
	repo := fake.New()
	if _, err := NewAppServer(repo).ReconcileApps(authedCtx(), &pb.ReconcileAppsRequest{
		Manifests: manifestSet([]*appmetapb.AppManifest{
			{Domain: "alpha", Name: "tool", DeployUnit: appmetapb.DeployUnit_DEPLOY_UNIT_NONE},
			{Domain: "beta", Name: "tool", DeployUnit: appmetapb.DeployUnit_DEPLOY_UNIT_NONE},
			{Domain: "beta", Name: "noart", DeployUnit: appmetapb.DeployUnit_DEPLOY_UNIT_NONE},
		}, nil),
		IdempotencyKey: "binread-setup",
	}); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	srv := NewArtifactServer(repo, WithReleaseToolsS3("bkt", "https://s3.example.com/", "us-east-1", "ak", "sk"))
	return &binaryReadFixture{srv: srv, repo: repo, buildID: recordBuild(t, srv, "run-binread").BuildId}
}

func (f *binaryReadFixture) publish(t *testing.T, owner, version string, plats []*pb.BinaryPlatform) {
	t.Helper()
	ctx := authedCtx()
	key := owner + version
	if _, err := f.srv.BeginPublish(ctx, &pb.BeginPublishRequest{
		BuildId: f.buildID, Kind: pb.ArtifactKind_ARTIFACT_KIND_BINARY, OwnerFullName: owner,
		Version: version, Repository: "s3://bkt", IdempotencyKey: key + "-b",
	}); err != nil {
		t.Fatalf("BeginPublish: %v", err)
	}
	if _, err := f.srv.RecordArtifact(ctx, &pb.RecordArtifactRequest{
		BuildId: f.buildID, Kind: pb.ArtifactKind_ARTIFACT_KIND_BINARY, OwnerFullName: owner,
		Digest: "sha256:artifactdigest", Version: version, Platforms: plats, IdempotencyKey: key + "-r",
	}); err != nil {
		t.Fatalf("RecordArtifact: %v", err)
	}
}

// binaryKeyFromOwner maps a "domain-name" test owner to the domain/name key
// at its first dash.
func binaryKeyFromOwner(owner string) string {
	i := strings.Index(owner, "-")
	return repository.BinaryTargetKey(owner[:i], owner[i+1:])
}

func (f *binaryReadFixture) promote(t *testing.T, env, owner, version string) {
	t.Helper()
	e, _, err := f.repo.Environments().Upsert(context.Background(), repository.Environment{Key: env})
	if err != nil {
		t.Fatalf("env: %v", err)
	}
	if _, _, err := f.repo.Promotions().Promote(context.Background(), repository.Promotion{
		EnvironmentID: e.EnvironmentID, TargetKey: binaryKeyFromOwner(owner),
		Kind: repository.ArtifactKindBinary, Version: version,
	}); err != nil {
		t.Fatalf("promote: %v", err)
	}
}

func plat(osName, arch, sha, key string) *pb.BinaryPlatform {
	return &pb.BinaryPlatform{Os: osName, Arch: arch, Sha256: sha, ObjectKey: key}
}

func seedBinaries(t *testing.T) *binaryReadFixture {
	f := newBinaryReadFixture(t)
	// alpha: legacy bare-name prefix; beta: domain-separated prefix.
	f.publish(t, "alpha-tool", "v1.0.0", []*pb.BinaryPlatform{plat("linux", "amd64", "sha-alpha", "tool/v1.0.0/tool-linux-amd64")})
	f.publish(t, "beta-tool", "v2.0.0", []*pb.BinaryPlatform{
		plat("linux", "amd64", "sha-beta-l", "beta/tool/v2.0.0/linux_amd64"),
		plat("darwin", "arm64", "sha-beta-d", "beta/tool/v2.0.0/darwin_arm64"),
	})
	return f
}

func TestListBinaries_DomainQualifiedAndSameNameDistinct(t *testing.T) {
	f := seedBinaries(t)
	resp, err := f.srv.ListBinaries(context.Background(), &pb.ListBinariesRequest{})
	if err != nil {
		t.Fatalf("ListBinaries: %v", err)
	}
	if len(resp.Binaries) != 2 || resp.Binaries[0].Binary != "alpha/tool" || resp.Binaries[1].Binary != "beta/tool" {
		t.Fatalf("unexpected binaries: %v", resp.Binaries)
	}
	if n := len(resp.Binaries[1].Versions[0].Platforms); n != 2 {
		t.Fatalf("beta/tool platforms = %d, want 2", n)
	}
	if resp.Binaries[0].Versions[0].Platforms[0].ObjectKey != "" {
		t.Fatalf("object key must not be exposed in listing")
	}
}

func TestResolveBinary_LegacyAndNewPrefixAndDomainIsolation(t *testing.T) {
	f := seedBinaries(t)
	ctx := context.Background()
	cases := []struct{ binary, version, os, arch, sha, path string }{
		{"alpha/tool", "v1.0.0", "linux", "amd64", "sha-alpha", "/tool/v1.0.0/tool-linux-amd64"},
		{"beta/tool", "v2.0.0", "darwin", "arm64", "sha-beta-d", "/beta/tool/v2.0.0/darwin_arm64"},
	}
	for _, c := range cases {
		resp, err := f.srv.ResolveBinary(ctx, &pb.ResolveBinaryRequest{Binary: c.binary, Version: c.version, Os: c.os, Arch: c.arch})
		if err != nil {
			t.Fatalf("%s: %v", c.binary, err)
		}
		if resp.Sha256 != c.sha {
			t.Fatalf("%s sha = %q, want %q (must be platform sha, not artifact digest)", c.binary, resp.Sha256, c.sha)
		}
		u, err := url.Parse(resp.DownloadUrl)
		if err != nil || !strings.HasSuffix(u.Path, c.path) || u.Query().Get("X-Amz-Signature") == "" {
			t.Fatalf("%s url = %q", c.binary, resp.DownloadUrl)
		}
	}
	// alpha/tool never published v2.0.0 even though beta/tool did.
	_, err := f.srv.ResolveBinary(ctx, &pb.ResolveBinaryRequest{Binary: "alpha/tool", Version: "v2.0.0", Os: "linux", Arch: "amd64"})
	if status.Code(err) != codes.NotFound {
		t.Fatalf("cross-domain version leak: %v", err)
	}
}

func TestResolveBinary_MissingPlatformNamesRequestedAndPublished(t *testing.T) {
	f := seedBinaries(t)
	_, err := f.srv.ResolveBinary(context.Background(), &pb.ResolveBinaryRequest{Binary: "beta/tool", Version: "v2.0.0", Os: "windows", Arch: "amd64"})
	if status.Code(err) != codes.NotFound {
		t.Fatalf("want NotFound, got %v", err)
	}
	for _, want := range []string{"windows/amd64", "linux/amd64", "darwin/arm64"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q missing %q", err, want)
		}
	}
}

func TestResolveBinary_UnknownBinary(t *testing.T) {
	f := seedBinaries(t)
	_, err := f.srv.ResolveBinary(context.Background(), &pb.ResolveBinaryRequest{Binary: "gamma/tool", Version: "v1", Os: "linux", Arch: "amd64"})
	if status.Code(err) != codes.NotFound || !strings.Contains(err.Error(), "gamma/tool") {
		t.Fatalf("want NotFound naming gamma/tool, got %v", err)
	}
	_, err = f.srv.ResolveBinary(context.Background(), &pb.ResolveBinaryRequest{Binary: "bare", Version: "v1", Os: "linux", Arch: "amd64"})
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("want InvalidArgument for bare name, got %v", err)
	}
}

func TestResolvePromotedBinary(t *testing.T) {
	f := seedBinaries(t)
	ctx := context.Background()
	f.promote(t, "prod", "beta-tool", "v2.0.0")

	resp, err := f.srv.ResolvePromotedBinary(ctx, &pb.ResolvePromotedBinaryRequest{Binary: "beta/tool", Environment: "prod", Os: "linux", Arch: "amd64"})
	if err != nil {
		t.Fatalf("ResolvePromotedBinary: %v", err)
	}
	if resp.Version != "v2.0.0" || resp.Sha256 != "sha-beta-l" || resp.DownloadUrl == "" {
		t.Fatalf("unexpected response: %v", resp)
	}
	// Without a platform only the version is returned.
	resp, err = f.srv.ResolvePromotedBinary(ctx, &pb.ResolvePromotedBinaryRequest{Binary: "beta/tool", Environment: "prod"})
	if err != nil || resp.Version != "v2.0.0" || resp.DownloadUrl != "" {
		t.Fatalf("version-only: %v, %v", resp, err)
	}
	// Same-name app in another domain is not promoted.
	_, err = f.srv.ResolvePromotedBinary(ctx, &pb.ResolvePromotedBinaryRequest{Binary: "alpha/tool", Environment: "prod"})
	if status.Code(err) != codes.NotFound || !strings.Contains(err.Error(), "alpha/tool") || !strings.Contains(err.Error(), "prod") {
		t.Fatalf("want NotFound naming binary and env, got %v", err)
	}
	// Unknown environment also names both.
	_, err = f.srv.ResolvePromotedBinary(ctx, &pb.ResolvePromotedBinaryRequest{Binary: "beta/tool", Environment: "nope"})
	if status.Code(err) != codes.NotFound || !strings.Contains(err.Error(), "beta/tool") || !strings.Contains(err.Error(), "nope") {
		t.Fatalf("unknown env: %v", err)
	}
	// Unknown binary.
	_, err = f.srv.ResolvePromotedBinary(ctx, &pb.ResolvePromotedBinaryRequest{Binary: "gamma/x", Environment: "prod"})
	if status.Code(err) != codes.NotFound || !strings.Contains(err.Error(), "gamma/x") {
		t.Fatalf("unknown binary: %v", err)
	}
}

// Domain "a-b"/app "c" and domain "a"/app "b-c" share FullName "a-b-c"; each
// must resolve only its own promotion.
func TestResolvePromotedBinary_CollidingFullNames(t *testing.T) {
	repo := fake.New()
	if _, err := NewAppServer(repo).ReconcileApps(authedCtx(), &pb.ReconcileAppsRequest{
		Manifests: manifestSet([]*appmetapb.AppManifest{
			{Domain: "a-b", Name: "c", DeployUnit: appmetapb.DeployUnit_DEPLOY_UNIT_NONE},
			{Domain: "a", Name: "b-c", DeployUnit: appmetapb.DeployUnit_DEPLOY_UNIT_NONE},
		}, nil),
		IdempotencyKey: "collide-setup",
	}); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	srv := NewArtifactServer(repo)
	ctx := context.Background()
	appID := func(domain, name string) string {
		app, err := repo.Apps().GetAppByFullName(ctx, domain+"-"+name)
		if err != nil {
			t.Fatalf("lookup %s/%s: %v", domain, name, err)
		}
		return app.AppID
	}
	env, _, err := repo.Environments().Upsert(ctx, repository.Environment{Key: "prod"})
	if err != nil {
		t.Fatalf("env: %v", err)
	}
	promote := func(domain, name, version string) {
		if _, _, err := repo.Promotions().Promote(ctx, repository.Promotion{
			EnvironmentID: env.EnvironmentID, TargetKey: repository.BinaryTargetKey(domain, name),
			Kind: repository.ArtifactKindBinary, Version: version, AppID: appID(domain, name),
		}); err != nil {
			t.Fatalf("promote: %v", err)
		}
	}
	promote("a-b", "c", "v1")
	resp, err := srv.ResolvePromotedBinary(ctx, &pb.ResolvePromotedBinaryRequest{Binary: "a-b/c", Environment: "prod"})
	if err != nil || resp.Version != "v1" {
		t.Fatalf("a-b/c: resp=%v err=%v", resp, err)
	}
	if _, err := srv.ResolvePromotedBinary(ctx, &pb.ResolvePromotedBinaryRequest{Binary: "a/b-c", Environment: "prod"}); status.Code(err) != codes.NotFound {
		t.Fatalf("a/b-c must not see a-b/c's promotion: %v", err)
	}
	promote("a", "b-c", "v2")
	for bin, want := range map[string]string{"a-b/c": "v1", "a/b-c": "v2"} {
		resp, err := srv.ResolvePromotedBinary(ctx, &pb.ResolvePromotedBinaryRequest{Binary: bin, Environment: "prod"})
		if err != nil || resp.Version != want {
			t.Fatalf("%s: want %s, resp=%v err=%v", bin, want, resp, err)
		}
	}
}
