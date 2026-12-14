//go:build integration

package postgres

import (
	"context"
	"errors"
	"testing"

	"github.com/whale-net/everything/tools/app_registry/server/repository"
)

func TestBinaryPlatforms_RecordIdempotentAndListed_Postgres(t *testing.T) {
	reg, pool := newTestRegistry(t)
	ctx := context.Background()
	appID := seedApp(t, pool, "acme", "tool", "none")
	buildID := seedBuild(t, pool, "run-binplat")

	bin := repository.Artifact{
		Kind: repository.ArtifactKindBinary, AppID: appID,
		Repository: "s3://bin/acme", Version: "v1.0.0",
		Digest: "sha256:binary1", BuildID: buildID,
	}
	art, _, err := recordArtifactTx(t, reg, bin, nil)
	if err != nil {
		t.Fatalf("record binary: %v", err)
	}
	plats := []repository.BinaryPlatform{
		{OS: "linux", Arch: "amd64", SHA256: "aaa", ObjectKey: "acme/tool/v1.0.0/linux_amd64"},
		{OS: "darwin", Arch: "arm64", SHA256: "bbb", ObjectKey: "acme/tool/v1.0.0/darwin_arm64"},
	}
	for i := 0; i < 2; i++ { // second call proves idempotent re-record
		if err := reg.Artifacts().RecordBinaryPlatforms(ctx, art.ArtifactID, "acme/tool/v1.0.0/", plats); err != nil {
			t.Fatalf("RecordBinaryPlatforms #%d: %v", i, err)
		}
	}
	got, err := reg.Artifacts().ListBinaryPlatforms(ctx, art.ArtifactID)
	if err != nil || len(got) != 2 || got[0].OS != "darwin" {
		t.Fatalf("ListBinaryPlatforms = %+v, %v", got, err)
	}
	byApp, err := reg.Artifacts().ListBinaryArtifactsByApp(ctx, "acme", "tool")
	if err != nil || len(byApp) != 1 || byApp[0].StoragePrefix != "acme/tool/v1.0.0/" || len(byApp[0].Platforms) != 2 {
		t.Fatalf("ListBinaryArtifactsByApp = %+v, %v", byApp, err)
	}
	if byApp[0].Artifact.Digest != "sha256:binary1" {
		t.Fatalf("artifact.digest altered: %q", byApp[0].Artifact.Digest)
	}

	// Platforms on a non-binary artifact are rejected.
	img := repository.Artifact{
		Kind: repository.ArtifactKindImage, AppID: appID, Repository: "ghcr.io/acme/tool",
		Version: "v1.0.0", Digest: "sha256:img1", BuildID: buildID,
	}
	imgArt, _, err := recordArtifactTx(t, reg, img, nil)
	if err != nil {
		t.Fatalf("record image: %v", err)
	}
	if err := reg.Artifacts().RecordBinaryPlatforms(ctx, imgArt.ArtifactID, "", plats); !errors.Is(err, repository.ErrInvalidArgument) {
		t.Fatalf("want ErrInvalidArgument for image, got %v", err)
	}
}
