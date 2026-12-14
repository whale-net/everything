package handlers

import (
	"context"
	"strings"
	"testing"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
	"github.com/whale-net/everything/tools/app_registry/server/repository"
)

const (
	casBinDigest = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	casSumDigest = "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

// addBlobRefs attaches blobs (role -> digest) to beta/tool v2.0.0.
func addBlobRefs(t *testing.T, f *binaryReadFixture, refs map[string]string) {
	t.Helper()
	ctx := context.Background()
	arts, err := f.repo.Artifacts().ListBinaryArtifactsByApp(ctx, "beta", "tool")
	if err != nil || len(arts) == 0 {
		t.Fatalf("list: %v", err)
	}
	for role, d := range refs {
		if err := f.repo.Artifacts().InsertBlob(ctx, repository.Blob{Digest: d, SizeBytes: 1, MediaKind: "binary"}); err != nil {
			t.Fatal(err)
		}
		if err := f.repo.Artifacts().UpsertVersionBlobRef(ctx, repository.VersionBlobRef{ArtifactID: arts[0].Artifact.ArtifactID, Role: role, BlobDigest: d}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestResolveBinary_CASBlobServedWithDigest(t *testing.T) {
	f := seedBinaries(t)
	addBlobRefs(t, f, map[string]string{"darwin-arm64": casBinDigest, "checksums.txt": casSumDigest})

	resp, err := f.srv.ResolveBinary(context.Background(), &pb.ResolveBinaryRequest{Binary: "beta/tool", Version: "v2.0.0", Os: "darwin", Arch: "arm64"})
	if err != nil {
		t.Fatal(err)
	}
	if want := strings.Repeat("a", 64); resp.Sha256 != want {
		t.Errorf("sha256 = %q, want bare hex %q", resp.Sha256, want)
	}
	assertPresignedURL(t, "download_url", resp.DownloadUrl, "bkt.s3.example.com", "/blobs/sha256/"+strings.Repeat("a", 64))

	u, err := f.srv.ResolveBinaryURL(authedCtx(), &pb.ResolveBinaryURLRequest{Binary: "beta/tool", Version: "v2.0.0", Os: "darwin", Arch: "arm64"})
	if err != nil {
		t.Fatal(err)
	}
	assertPresignedURL(t, "download_url", u.DownloadUrl, "bkt.s3.example.com", "/blobs/sha256/"+strings.Repeat("a", 64))
	assertPresignedURL(t, "checksum_manifest_url", u.ChecksumManifestUrl, "bkt.s3.example.com", "/blobs/sha256/"+strings.Repeat("b", 64))
}

func TestResolveBinary_PartialCASFallsBackPerRole(t *testing.T) {
	f := seedBinaries(t)
	addBlobRefs(t, f, map[string]string{"darwin-arm64": casBinDigest})

	// linux/amd64 has no ref: legacy key and platform sha.
	resp, err := f.srv.ResolveBinary(context.Background(), &pb.ResolveBinaryRequest{Binary: "beta/tool", Version: "v2.0.0", Os: "linux", Arch: "amd64"})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Sha256 != "sha-beta-l" {
		t.Errorf("sha256 = %q, want legacy sha-beta-l", resp.Sha256)
	}
	assertPresignedURL(t, "download_url", resp.DownloadUrl, "bkt.s3.example.com", "/beta/tool/v2.0.0/linux_amd64")

	// CAS binary without a checksums.txt ref keeps the legacy manifest URL.
	u, err := f.srv.ResolveBinaryURL(authedCtx(), &pb.ResolveBinaryURLRequest{Binary: "beta/tool", Version: "v2.0.0", Os: "darwin", Arch: "arm64"})
	if err != nil {
		t.Fatal(err)
	}
	assertPresignedURL(t, "checksum_manifest_url", u.ChecksumManifestUrl, "bkt.s3.example.com", "/beta/tool/v2.0.0/checksums.txt")
}

func TestResolvePromotedBinary_BareHexOnCASAndLegacy(t *testing.T) {
	f := seedBinaries(t)
	addBlobRefs(t, f, map[string]string{"darwin-arm64": casBinDigest})
	f.promote(t, "prod", "beta-tool", "v2.0.0")

	cas, err := f.srv.ResolvePromotedBinary(context.Background(), &pb.ResolvePromotedBinaryRequest{Binary: "beta/tool", Environment: "prod", Os: "darwin", Arch: "arm64"})
	if err != nil {
		t.Fatal(err)
	}
	if want := strings.Repeat("a", 64); cas.Sha256 != want {
		t.Errorf("CAS sha256 = %q, want %q", cas.Sha256, want)
	}
	legacy, err := f.srv.ResolvePromotedBinary(context.Background(), &pb.ResolvePromotedBinaryRequest{Binary: "beta/tool", Environment: "prod", Os: "linux", Arch: "amd64"})
	if err != nil {
		t.Fatal(err)
	}
	if legacy.Sha256 != "sha-beta-l" {
		t.Errorf("legacy sha256 = %q, want sha-beta-l", legacy.Sha256)
	}
}
