package handlers

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/whale-net/everything/libs/go/s3"
	"github.com/whale-net/everything/tools/app_registry/server/repository"
)

// SweepStore lists and deletes objects for the orphan-blob sweeper.
type SweepStore interface {
	ListObjects(ctx context.Context, prefix string) ([]s3.ObjectInfo, error)
	Delete(ctx context.Context, key string) error
}

const (
	blobKeyPrefix = "blobs/sha256/"
	// blobSweepGrace is extra time past the upload window before an
	// uncommitted object is deleted, so a commit racing the sweep survives.
	blobSweepGrace = 10 * time.Minute
)

// BlobSweeper deletes CAS objects with no blob row once the upload window has
// passed.
type BlobSweeper struct {
	Repo  repository.Registry
	Store SweepStore
	Now   func() time.Time
}

// SweepOnce deletes uncommitted objects older than the window plus grace and
// returns how many it deleted.
func (b *BlobSweeper) SweepOnce(ctx context.Context) (int, error) {
	now := time.Now
	if b.Now != nil {
		now = b.Now
	}
	objs, err := b.Store.ListObjects(ctx, blobKeyPrefix)
	if err != nil {
		return 0, err
	}
	cutoff := now().Add(-(blobUploadTTL + blobSweepGrace))
	deleted := 0
	for _, o := range objs {
		if !o.LastModified.Before(cutoff) {
			continue
		}
		digest := "sha256:" + strings.TrimPrefix(o.Key, blobKeyPrefix)
		if _, err := repository.ParseDigest(digest); err != nil {
			continue
		}
		if _, err := b.Repo.Artifacts().GetBlob(ctx, digest); err == nil {
			continue
		} else if err != repository.ErrNotFound {
			slog.ErrorContext(ctx, "blob sweep lookup failed", "key", o.Key, "error", err)
			continue
		}
		if err := b.Store.Delete(ctx, o.Key); err != nil {
			slog.ErrorContext(ctx, "blob sweep delete failed", "key", o.Key, "error", err)
			continue
		}
		deleted++
	}
	if deleted > 0 {
		slog.InfoContext(ctx, "swept uncommitted blobs", "deleted", deleted)
	}
	return deleted, nil
}

// Run sweeps every interval until ctx is cancelled.
func (b *BlobSweeper) Run(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if _, err := b.SweepOnce(ctx); err != nil {
				slog.ErrorContext(ctx, "blob sweep failed", "error", err)
			}
		}
	}
}

// NewS3BlobSweeper builds a sweeper over the release-tools bucket.
func NewS3BlobSweeper(ctx context.Context, repo repository.Registry, bucket, endpoint, publicEndpoint, region, accessKey, secretKey string) (*BlobSweeper, error) {
	c, err := s3.NewClient(ctx, s3.Config{Bucket: bucket, Endpoint: cmpOr(endpoint, publicEndpoint), PublicEndpoint: publicEndpoint, Region: region, AccessKey: accessKey, SecretKey: secretKey})
	if err != nil {
		return nil, err
	}
	return &BlobSweeper{Repo: repo, Store: c}, nil
}
