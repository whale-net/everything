//go:build integration

package postgres

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/google/uuid"

	"github.com/whale-net/everything/tools/app_registry/server/repository"
)

func TestFirmwareProvenance_Postgres(t *testing.T) {
	reg, pool := newTestRegistry(t)
	ctx := context.Background()
	appID := seedApp(t, pool, "leaflab", "fw", "none")
	repo := reg.Artifacts()

	mk := func(build int64, marker *string) repository.FirmwareProvenance {
		buildID := seedBuild(t, pool, fmt.Sprintf("run-fw-%d-%s", build, uuid.NewString()))
		art, _, err := recordArtifactTx(t, reg, repository.Artifact{
			Kind: repository.ArtifactKindFirmware, AppID: appID,
			Repository: "s3://fw/leaflab", Version: fmt.Sprintf("b%d", build),
			Digest: fmt.Sprintf("opaque-%d", build), BuildID: buildID,
		}, nil)
		if err != nil {
			t.Fatalf("record firmware artifact: %v", err)
		}
		return repository.FirmwareProvenance{
			ArtifactID: art.ArtifactID, AppID: appID, BuildNumber: build,
			GitCommit: "abc", SignatureDigest: "sig", KeySlotID: "slot0", Channel: "stable",
			HardwareTarget: " ESP32-S3 ", ImageSize: 1024, TrustAnchorMarker: marker,
			ImageSHA256:   fmt.Sprintf("%064x", build),
			StorageBucket: "blobs", StorageKey: fmt.Sprintf("blobs/sha256/%064x", build),
		}
	}

	marker := "anchor-1"
	empty := ""
	p10, p2, p5 := mk(10, &marker), mk(2, nil), mk(5, &empty)
	for _, p := range []repository.FirmwareProvenance{p10, p2, p5} {
		if err := repo.InsertFirmwareProvenance(ctx, p); err != nil {
			t.Fatalf("insert build %d: %v", p.BuildNumber, err)
		}
	}

	dup := mk(10, nil)
	if err := repo.InsertFirmwareProvenance(ctx, dup); !errors.Is(err, repository.ErrAlreadyExists) {
		t.Fatalf("duplicate (app, build) err = %v", err)
	}
	if err := repo.InsertFirmwareProvenance(ctx, p10); !errors.Is(err, repository.ErrAlreadyExists) {
		t.Fatalf("duplicate artifact err = %v", err)
	}

	got, err := repo.GetFirmwareProvenanceByBuild(ctx, appID, 10)
	if err != nil || got.TrustAnchorMarker == nil || *got.TrustAnchorMarker != "anchor-1" || got.HardwareTarget != " ESP32-S3 " {
		t.Fatalf("GetByBuild = %+v, %v", got, err)
	}
	if got, err = repo.GetFirmwareProvenanceByBuild(ctx, appID, 2); err != nil || got.TrustAnchorMarker != nil {
		t.Fatalf("NULL marker = %+v, %v", got, err)
	}
	if got, err = repo.GetFirmwareProvenanceByBuild(ctx, appID, 5); err != nil || got.TrustAnchorMarker == nil || *got.TrustAnchorMarker != "" {
		t.Fatalf("empty marker must stay distinct from NULL: %+v, %v", got, err)
	}
	if _, err = repo.GetFirmwareProvenanceByBuild(ctx, appID, 99); !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("missing build err = %v", err)
	}
	if got, err = repo.GetFirmwareProvenanceBySHA256(ctx, p5.ImageSHA256); err != nil || got.BuildNumber != 5 {
		t.Fatalf("GetBySHA256 = %+v, %v", got, err)
	}

	list, err := repo.ListFirmwareProvenanceAfterBuild(ctx, appID, 2, 10)
	if err != nil || len(list) != 2 || list[0].BuildNumber != 5 || list[1].BuildNumber != 10 {
		t.Fatalf("ListAfterBuild(2) = %+v, %v", list, err)
	}
	if list, err = repo.ListFirmwareProvenanceAfterBuild(ctx, appID, 0, 2); err != nil || len(list) != 2 || list[0].BuildNumber != 2 {
		t.Fatalf("limit = %+v, %v", list, err)
	}
	if list, err = repo.ListFirmwareProvenanceAfterBuild(ctx, appID, 10, 10); err != nil || len(list) != 0 {
		t.Fatalf("past cursor = %+v, %v", list, err)
	}
}
