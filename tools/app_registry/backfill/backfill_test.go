package backfill

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/whale-net/everything/tools/app_registry/server/repository"
	"github.com/whale-net/everything/tools/app_registry/server/repository/fake"
)

var errNotFound = errors.New("not found")

type fakeStore map[string]string

func (f fakeStore) List(_ context.Context, prefix string) ([]string, error) {
	var out []string
	for k := range f {
		if strings.HasPrefix(k, prefix) {
			out = append(out, k)
		}
	}
	return out, nil
}

func (f fakeStore) Download(_ context.Context, key string) ([]byte, error) {
	v, ok := f[key]
	if !ok {
		return nil, errNotFound
	}
	return []byte(v), nil
}

func (fakeStore) IsNotFound(err error) bool { return errors.Is(err, errNotFound) }

const checksums = "aaa  tool-linux-amd64\nbbb  tool-darwin-arm64\n"

func seed(reg *fake.Registry, version string) Target {
	a := reg.SeedArtifact(repository.Artifact{Kind: repository.ArtifactKindBinary, Version: version, Digest: "sha256:orig"})
	return Target{ArtifactID: a.ArtifactID, App: "tool", Version: version}
}

func TestRunBackfillsAndIsIdempotent(t *testing.T) {
	ctx := context.Background()
	reg := fake.New()
	tg := seed(reg, "v1")
	store := fakeStore{
		"tool/v1/checksums.txt":      checksums,
		"tool/v1/tool-linux-amd64":   "x",
		"tool/v1/tool-darwin-arm64":  "x",
		"tool/v1/tool-linux-unknown": "x", // no checksum entry: skipped
	}

	res, err := Run(ctx, reg.Artifacts(), store, []Target{tg})
	if err != nil || res.Backfilled != 1 {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	ps, _ := reg.ListBinaryPlatforms(ctx, tg.ArtifactID)
	if len(ps) != 2 || ps[0].OS != "darwin" || ps[0].SHA256 != "bbb" || ps[1].ObjectKey != "tool/v1/tool-linux-amd64" {
		t.Fatalf("platforms=%+v", ps)
	}

	res, err = Run(ctx, reg.Artifacts(), store, []Target{tg})
	if err != nil || res.Skipped != 1 || res.Backfilled != 0 {
		t.Fatalf("rerun res=%+v err=%v", res, err)
	}
	ps2, _ := reg.ListBinaryPlatforms(ctx, tg.ArtifactID)
	if len(ps2) != 2 {
		t.Fatalf("rerun changed platforms: %+v", ps2)
	}
}

func TestRunMissingObjectsSkippedNotFatal(t *testing.T) {
	ctx := context.Background()
	reg := fake.New()
	missing := seed(reg, "v0")
	ok := seed(reg, "v1")
	store := fakeStore{"tool/v1/checksums.txt": checksums, "tool/v1/tool-linux-amd64": "x"}

	res, err := Run(ctx, reg.Artifacts(), store, []Target{missing, ok})
	if err != nil || res.Missing != 1 || res.Backfilled != 1 {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if ps, _ := reg.ListBinaryPlatforms(ctx, missing.ArtifactID); len(ps) != 0 {
		t.Fatalf("missing version got platforms: %+v", ps)
	}
}

func TestParseChecksums(t *testing.T) {
	m := parseChecksums([]byte("abc  *f1\n\nbad line here\ndef  f2\n"))
	if m["f1"] != "abc" || m["f2"] != "def" || len(m) != 2 {
		t.Fatalf("m=%v", m)
	}
}
