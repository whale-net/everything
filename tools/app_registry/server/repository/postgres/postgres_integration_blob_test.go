//go:build integration

package postgres

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/whale-net/everything/tools/app_registry/server/repository"
)

func TestBlobs_InsertIdempotentAndVersionRefs_Postgres(t *testing.T) {
	reg, pool := newTestRegistry(t)
	ctx := context.Background()
	appID := seedApp(t, pool, "acme", "tool", "none")
	buildID := seedBuild(t, pool, "run-blob")
	art, _, err := recordArtifactTx(t, reg, repository.Artifact{
		Kind: repository.ArtifactKindBinary, AppID: appID,
		Repository: "s3://bin/acme", Version: "v1.0.0",
		Digest: "sha256:checksums-digest", BuildID: buildID,
	}, nil)
	if err != nil {
		t.Fatalf("record binary: %v", err)
	}
	d1 := "sha256:" + strings.Repeat("a", 64)
	d2 := "sha256:" + strings.Repeat("b", 64)
	repo := reg.Artifacts()

	if _, err := repo.GetBlob(ctx, d1); !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("GetBlob missing err = %v", err)
	}
	for i := 0; i < 2; i++ {
		if err := repo.InsertBlob(ctx, repository.Blob{Digest: d1, SizeBytes: 10, MediaKind: "binary"}); err != nil {
			t.Fatalf("InsertBlob #%d: %v", i, err)
		}
	}
	if err := repo.InsertBlob(ctx, repository.Blob{Digest: d2, SizeBytes: 5, MediaKind: "text"}); err != nil {
		t.Fatal(err)
	}
	if b, err := repo.GetBlob(ctx, d1); err != nil || b.SizeBytes != 10 || b.MediaKind != "binary" {
		t.Fatalf("GetBlob = %+v, %v", b, err)
	}
	if err := repo.InsertBlob(ctx, repository.Blob{Digest: "sha256:ABC", SizeBytes: 1}); !errors.Is(err, repository.ErrInvalidArgument) {
		t.Fatalf("invalid digest err = %v", err)
	}

	for i := 0; i < 2; i++ {
		for _, r := range []repository.VersionBlobRef{
			{ArtifactID: art.ArtifactID, Role: "linux_amd64", BlobDigest: d1},
			{ArtifactID: art.ArtifactID, Role: "checksums.txt", BlobDigest: d2},
		} {
			if err := repo.UpsertVersionBlobRef(ctx, r); err != nil {
				t.Fatalf("UpsertVersionBlobRef #%d: %v", i, err)
			}
		}
	}
	refs, err := repo.ListVersionBlobRefs(ctx, art.ArtifactID)
	if err != nil || len(refs) != 2 || refs[0].Role != "checksums.txt" || refs[1].BlobDigest != d1 {
		t.Fatalf("ListVersionBlobRefs = %+v, %v", refs, err)
	}
	missing := "sha256:" + strings.Repeat("c", 64)
	if err := repo.UpsertVersionBlobRef(ctx, repository.VersionBlobRef{ArtifactID: art.ArtifactID, Role: "x", BlobDigest: missing}); !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("missing blob err = %v", err)
	}
	got, err := repo.GetArtifact(ctx, repository.ArtifactLookup{ArtifactID: art.ArtifactID})
	if err != nil || got.Digest != "sha256:checksums-digest" {
		t.Fatalf("artifact.digest changed: %+v, %v", got, err)
	}
}
