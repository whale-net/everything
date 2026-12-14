package fake

import (
	"context"
	"errors"
	"testing"

	"github.com/whale-net/everything/tools/app_registry/server/repository"
)

func TestFirmwareProvenanceFake(t *testing.T) {
	r := New()
	ctx := context.Background()
	for _, id := range []string{"a1", "a2", "a3"} {
		r.state.Artifacts[id] = repository.Artifact{ArtifactID: id, Kind: repository.ArtifactKindFirmware}
	}
	m := "m"
	mk := func(art string, build int64, marker *string, sha string) repository.FirmwareProvenance {
		return repository.FirmwareProvenance{ArtifactID: art, AppID: "app", BuildNumber: build, TrustAnchorMarker: marker, ImageSHA256: sha}
	}
	for _, p := range []repository.FirmwareProvenance{mk("a1", 10, &m, "s10"), mk("a2", 2, nil, "s2")} {
		if err := r.InsertFirmwareProvenance(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.InsertFirmwareProvenance(ctx, mk("a3", 10, nil, "x")); !errors.Is(err, repository.ErrAlreadyExists) {
		t.Fatalf("dup build err = %v", err)
	}
	if p, err := r.GetFirmwareProvenanceByBuild(ctx, "app", 2); err != nil || p.TrustAnchorMarker != nil {
		t.Fatalf("nil marker: %+v %v", p, err)
	}
	if p, err := r.GetFirmwareProvenanceBySHA256(ctx, "s10"); err != nil || p.BuildNumber != 10 {
		t.Fatalf("by sha: %+v %v", p, err)
	}
	l, err := r.ListFirmwareProvenanceAfterBuild(ctx, "app", 2, 10)
	if err != nil || len(l) != 1 || l[0].BuildNumber != 10 {
		t.Fatalf("list = %+v %v", l, err)
	}
	if l, _ = r.ListFirmwareProvenanceAfterBuild(ctx, "app", 0, 10); len(l) != 2 || l[0].BuildNumber != 2 {
		t.Fatalf("ascending = %+v", l)
	}
}
