package backfill

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"strings"

	"github.com/whale-net/everything/tools/app_registry/server/repository"
)

// CASStore is the object surface the CAS backfill needs: read a legacy key,
// write a CAS key.
type CASStore interface {
	Download(ctx context.Context, key string) ([]byte, error)
	Upload(ctx context.Context, key string, data []byte) error
}

// CASResult summarizes a CAS backfill run.
type CASResult struct {
	Migrated int // platform rows newly referenced to a blob
	Skipped  int // already referenced
	Failed   int // missing object, checksum mismatch, or write error
}

// PlatformRole is the version-blob role for a platform row.
func PlatformRole(p repository.BinaryPlatform) string { return p.OS + "-" + p.Arch }

// RunCAS copies each published platform binary to its CAS key and records the
// blob and version reference. Legacy objects are never modified. Idempotent and
// resumable; per-row failures are counted and the run continues.
func RunCAS(ctx context.Context, repo repository.ArtifactRepository, store CASStore, targets []Target) (CASResult, error) {
	var res CASResult
	for _, t := range targets {
		plats, err := repo.ListBinaryPlatforms(ctx, t.ArtifactID)
		if err != nil {
			return res, fmt.Errorf("list platforms for %s %s: %w", t.App, t.Version, err)
		}
		refs, err := repo.ListVersionBlobRefs(ctx, t.ArtifactID)
		if err != nil {
			return res, fmt.Errorf("list blob refs for %s %s: %w", t.App, t.Version, err)
		}
		have := map[string]bool{}
		for _, r := range refs {
			have[r.Role] = true
		}
		for _, p := range plats {
			role := PlatformRole(p)
			if have[role] {
				res.Skipped++
				continue
			}
			if err := migrateOne(ctx, repo, store, t, p, role); err != nil {
				slog.Error("backfill cas: row failed", "app", t.App, "version", t.Version, "role", role, "key", p.ObjectKey, "error", err)
				res.Failed++
				continue
			}
			res.Migrated++
		}
	}
	slog.Info("backfill cas finished", "migrated", res.Migrated, "skipped", res.Skipped, "failed", res.Failed)
	return res, nil
}

func migrateOne(ctx context.Context, repo repository.ArtifactRepository, store CASStore, t Target, p repository.BinaryPlatform, role string) error {
	data, err := store.Download(ctx, p.ObjectKey)
	if err != nil {
		return fmt.Errorf("download legacy object: %w", err)
	}
	sum := sha256.Sum256(data)
	digest := "sha256:" + hex.EncodeToString(sum[:])
	want := strings.TrimPrefix(strings.ToLower(p.SHA256), "sha256:")
	if "sha256:"+want != digest {
		return fmt.Errorf("sha256 mismatch: recorded %s, object %s", p.SHA256, digest)
	}
	key, err := repository.CASKey(digest)
	if err != nil {
		return err
	}
	if _, err := repo.GetBlob(ctx, digest); err != nil {
		if err != repository.ErrNotFound {
			return fmt.Errorf("get blob: %w", err)
		}
		if err := store.Upload(ctx, key, data); err != nil {
			return fmt.Errorf("copy to %s: %w", key, err)
		}
		if err := repo.InsertBlob(ctx, repository.Blob{Digest: digest, SizeBytes: int64(len(data)), MediaKind: "binary"}); err != nil {
			return fmt.Errorf("insert blob: %w", err)
		}
	}
	return repo.UpsertVersionBlobRef(ctx, repository.VersionBlobRef{ArtifactID: t.ArtifactID, Role: role, BlobDigest: digest})
}
