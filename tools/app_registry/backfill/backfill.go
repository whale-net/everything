// Package backfill records platforms, SHA-256s and the legacy storage prefix
// for binary artifact versions published before platforms were tracked.
package backfill

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"

	"github.com/whale-net/everything/tools/app_registry/server/repository"
)

// ObjectStore is the S3 surface the backfill needs.
type ObjectStore interface {
	// List returns every object key under prefix.
	List(ctx context.Context, prefix string) ([]string, error)
	// Download returns the object's bytes; a missing key satisfies IsNotFound.
	Download(ctx context.Context, key string) ([]byte, error)
	IsNotFound(err error) bool
}

// Target is one recorded binary artifact version. App is the S3 key app name.
type Target struct {
	ArtifactID string
	App        string
	Version    string
}

// Result summarizes a run.
type Result struct {
	Backfilled int
	Skipped    int // already had platforms
	Missing    int // S3 objects absent; logged and skipped
}

// Run backfills every target that has no platforms. Idempotent: a target with
// platforms is skipped, and artifact.digest is never touched.
func Run(ctx context.Context, repo repository.ArtifactRepository, store ObjectStore, targets []Target) (Result, error) {
	var res Result
	for _, t := range targets {
		existing, err := repo.ListBinaryPlatforms(ctx, t.ArtifactID)
		if err != nil {
			return res, fmt.Errorf("list platforms for %s %s: %w", t.App, t.Version, err)
		}
		if len(existing) > 0 {
			res.Skipped++
			continue
		}
		prefix := fmt.Sprintf("%s/%s/", t.App, t.Version)
		platforms, err := discover(ctx, store, t, prefix)
		if err != nil {
			return res, err
		}
		if len(platforms) == 0 {
			slog.Warn("backfill: no platform objects in S3, skipping", "app", t.App, "version", t.Version, "prefix", prefix)
			res.Missing++
			continue
		}
		if err := repo.RecordBinaryPlatforms(ctx, t.ArtifactID, prefix, platforms); err != nil {
			return res, fmt.Errorf("record platforms for %s %s: %w", t.App, t.Version, err)
		}
		res.Backfilled++
	}
	return res, nil
}

// discover builds the platform rows for one version from its S3 listing and
// checksums.txt. An empty result means the version's objects are missing.
func discover(ctx context.Context, store ObjectStore, t Target, prefix string) ([]repository.BinaryPlatform, error) {
	data, err := store.Download(ctx, prefix+"checksums.txt")
	if err != nil {
		if store.IsNotFound(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("download %schecksums.txt: %w", prefix, err)
	}
	sums := parseChecksums(data)
	keys, err := store.List(ctx, prefix)
	if err != nil {
		return nil, fmt.Errorf("list %s: %w", prefix, err)
	}
	sort.Strings(keys)
	binPrefix := t.App + "-"
	var out []repository.BinaryPlatform
	for _, key := range keys {
		name := strings.TrimPrefix(key, prefix)
		if name == key || !strings.HasPrefix(name, binPrefix) {
			continue
		}
		osArch := strings.SplitN(strings.TrimPrefix(name, binPrefix), "-", 2)
		if len(osArch) != 2 || osArch[0] == "" || osArch[1] == "" {
			continue
		}
		sum, ok := sums[name]
		if !ok {
			slog.Warn("backfill: object has no checksums.txt entry, skipping", "key", key)
			continue
		}
		out = append(out, repository.BinaryPlatform{OS: osArch[0], Arch: osArch[1], SHA256: sum, ObjectKey: key})
	}
	return out, nil
}

// parseChecksums reads sha256sum-style "<hex>  <file>" lines.
func parseChecksums(data []byte) map[string]string {
	m := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		f := strings.Fields(line)
		if len(f) == 2 {
			m[strings.TrimPrefix(f[1], "*")] = f[0]
		}
	}
	return m
}
