package backfill

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"testing"

	"github.com/whale-net/everything/tools/app_registry/server/repository"
	"github.com/whale-net/everything/tools/app_registry/server/repository/fake"
)

type casStore struct {
	objs    map[string][]byte
	uploads int
	failKey string
}

func (s *casStore) Download(_ context.Context, key string) ([]byte, error) {
	v, ok := s.objs[key]
	if !ok {
		return nil, errors.New("not found")
	}
	return v, nil
}

func (s *casStore) Upload(_ context.Context, key string, data []byte) error {
	if key == s.failKey {
		return errors.New("boom")
	}
	s.uploads++
	s.objs[key] = data
	return nil
}

func hexSum(b string) string { h := sha256.Sum256([]byte(b)); return hex.EncodeToString(h[:]) }

func casSeed(reg *fake.Registry, version string, plats ...repository.BinaryPlatform) Target {
	a := reg.SeedArtifact(repository.Artifact{Kind: repository.ArtifactKindBinary, Version: version, Digest: "sha256:orig"})
	_ = reg.RecordBinaryPlatforms(context.Background(), a.ArtifactID, "", plats)
	return Target{ArtifactID: a.ArtifactID, App: "tool", Version: version}
}

func TestRunCASBothLayoutsAndIdempotent(t *testing.T) {
	ctx := context.Background()
	reg := fake.New()
	store := &casStore{objs: map[string][]byte{
		"tool/v1/tool-linux-amd64":      []byte("A"), // bare layout
		"pfx/tool/v2/tool-darwin-arm64": []byte("B"), // prefixed layout
	}}
	t1 := casSeed(reg, "v1", repository.BinaryPlatform{OS: "linux", Arch: "amd64", SHA256: hexSum("A"), ObjectKey: "tool/v1/tool-linux-amd64"})
	t2 := casSeed(reg, "v2", repository.BinaryPlatform{OS: "darwin", Arch: "arm64", SHA256: "sha256:" + hexSum("B"), ObjectKey: "pfx/tool/v2/tool-darwin-arm64"})
	targets := []Target{t1, t2}

	res, err := RunCAS(ctx, reg.Artifacts(), store, targets)
	if err != nil || res.Migrated != 2 || res.Failed != 0 {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	key, _ := repository.CASKey("sha256:" + hexSum("A"))
	if string(store.objs[key]) != "A" || string(store.objs["tool/v1/tool-linux-amd64"]) != "A" {
		t.Fatal("CAS copy missing or legacy object altered")
	}
	refs, _ := reg.ListVersionBlobRefs(ctx, t1.ArtifactID)
	if len(refs) != 1 || refs[0].Role != "linux-amd64" {
		t.Fatalf("refs=%+v", refs)
	}

	up := store.uploads
	res, err = RunCAS(ctx, reg.Artifacts(), store, targets)
	if err != nil || res.Skipped != 2 || res.Migrated != 0 || store.uploads != up {
		t.Fatalf("rerun res=%+v err=%v uploads=%d", res, err, store.uploads)
	}
}

func TestRunCASMismatchFailsAndSkips(t *testing.T) {
	ctx := context.Background()
	reg := fake.New()
	store := &casStore{objs: map[string][]byte{"tool/v1/tool-linux-amd64": []byte("tampered")}}
	tg := casSeed(reg, "v1", repository.BinaryPlatform{OS: "linux", Arch: "amd64", SHA256: hexSum("A"), ObjectKey: "tool/v1/tool-linux-amd64"})
	res, err := RunCAS(ctx, reg.Artifacts(), store, []Target{tg})
	if err != nil || res.Failed != 1 || res.Migrated != 0 || store.uploads != 0 {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if refs, _ := reg.ListVersionBlobRefs(ctx, tg.ArtifactID); len(refs) != 0 {
		t.Fatalf("refs=%+v", refs)
	}
}

func TestRunCASResumesAfterInterruption(t *testing.T) {
	ctx := context.Background()
	reg := fake.New()
	store := &casStore{objs: map[string][]byte{"k1": []byte("A"), "k2": []byte("B")}}
	t1 := casSeed(reg, "v1", repository.BinaryPlatform{OS: "linux", Arch: "amd64", SHA256: hexSum("A"), ObjectKey: "k1"})
	t2 := casSeed(reg, "v2", repository.BinaryPlatform{OS: "linux", Arch: "amd64", SHA256: hexSum("B"), ObjectKey: "k2"})
	bk, _ := repository.CASKey("sha256:" + hexSum("B"))
	store.failKey = bk

	res, _ := RunCAS(ctx, reg.Artifacts(), store, []Target{t1, t2})
	if res.Migrated != 1 || res.Failed != 1 {
		t.Fatalf("first res=%+v", res)
	}
	store.failKey = ""
	res, _ = RunCAS(ctx, reg.Artifacts(), store, []Target{t1, t2})
	if res.Migrated != 1 || res.Skipped != 1 || res.Failed != 0 {
		t.Fatalf("second res=%+v", res)
	}
}
