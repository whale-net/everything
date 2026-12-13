// Package backfill records platforms, SHA-256s and the legacy storage prefix
// for binary artifact versions published before platforms were tracked.
package backfill

import (
	"context"
	"errors"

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

// Run backfills every target that has no platforms. Idempotent.
func Run(ctx context.Context, repo repository.ArtifactRepository, store ObjectStore, targets []Target) (Result, error) {
	return Result{}, errors.New("backfill: not implemented")
}
