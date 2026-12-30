package archivedelete

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/whale-net/everything/libs/go/s3"
	"github.com/whale-net/everything/tools/app_registry/server/repository"
)

// BlobRefCounter checks whether an S3/CAS blob is still referenced by another
// artifact, across both artifact_version_blob and
// firmware_provenance.storage_key (FR-8).
type BlobRefCounter interface {
	// CountOtherBlobReferences returns the number of references to digest
	// (artifact_version_blob.blob_digest) or storageKey
	// (firmware_provenance.storage_key) held by artifacts other than
	// excludeArtifactID.
	CountOtherBlobReferences(ctx context.Context, digest, storageKey, excludeArtifactID string) (int, error)
}

// ObjectDeleter deletes one object key from the S3/CAS bucket.
type ObjectDeleter interface {
	Delete(ctx context.Context, key string) error
}

// S3CASConfig configures the S3/CAS deletion adapter.
type S3CASConfig struct {
	Bucket string
}

// S3CASAdapter deletes unreferenced firmware/binary blobs from S3/CAS (FR-8).
type S3CASAdapter struct {
	cfg     S3CASConfig
	refs    BlobRefCounter
	objects ObjectDeleter
}

// NewS3CASAdapter validates cfg and returns an S3/CAS adapter.
func NewS3CASAdapter(cfg S3CASConfig, refs BlobRefCounter, objects ObjectDeleter) (*S3CASAdapter, error) {
	if cfg.Bucket == "" {
		return nil, errors.New("s3 bucket is required")
	}
	if refs == nil {
		return nil, errors.New("blob reference counter is required")
	}
	if objects == nil {
		return nil, errors.New("object deleter is required")
	}
	return &S3CASAdapter{cfg: cfg, refs: refs, objects: objects}, nil
}

// Backend implements Adapter.
func (a *S3CASAdapter) Backend() repository.StorageBackend {
	return repository.StorageBackendS3
}

// Delete implements Adapter. Before deleting, it checks for other references
// across artifact_version_blob and firmware_provenance.storage_key; a shared
// blob is retained and reported as skipped (FR-8). A missing object is an
// idempotent success (FR-11).
func (a *S3CASAdapter) Delete(ctx context.Context, candidate repository.ArchiveCandidate) (DeleteResult, error) {
	op := "s3:" + candidate.ArtifactID
	digest, storageKey, err := resolveCASReference(candidate.TargetReference)
	if err != nil {
		return DeleteResult{}, permanentError(op, err)
	}

	count, err := a.refs.CountOtherBlobReferences(ctx, digest, storageKey, candidate.ArtifactID)
	if err != nil {
		return DeleteResult{}, transientError(op, fmt.Errorf("count blob references: %w", err))
	}
	if count > 0 {
		slog.InfoContext(ctx, "s3/cas blob retained; still referenced",
			"artifact_id", candidate.ArtifactID,
			"storage_key", storageKey,
			"references", count,
		)
		return DeleteResult{
			Status:     OutcomeSkipped,
			SkipReason: fmt.Sprintf("blob %s is still referenced by %d other artifact(s)", storageKey, count),
		}, nil
	}

	if err := a.objects.Delete(ctx, storageKey); err != nil {
		if s3.IsNoSuchKey(err) {
			return DeleteResult{Status: OutcomeDeleted}, nil
		}
		return DeleteResult{}, classifyS3DeleteError(op, err)
	}

	slog.InfoContext(ctx, "s3/cas blob deleted",
		"artifact_id", candidate.ArtifactID,
		"storage_key", storageKey,
	)
	return DeleteResult{Status: OutcomeDeleted}, nil
}

// resolveCASReference accepts a CAS digest (sha256:<hex>), a CAS object key
// (blobs/sha256/<hex>), an s3:// URL, or a bare hex digest and returns both the
// digest and storage-key forms used by the refcount query.
func resolveCASReference(ref string) (digest, storageKey string, err error) {
	raw := strings.TrimSpace(ref)
	if raw == "" {
		return "", "", errors.New("s3 target reference is empty")
	}
	if strings.HasPrefix(raw, "s3://") {
		rest := strings.TrimPrefix(raw, "s3://")
		slash := strings.Index(rest, "/")
		if slash < 0 || slash == len(rest)-1 {
			return "", "", fmt.Errorf("s3 target reference %q has no object key", ref)
		}
		raw = rest[slash+1:]
	}
	if strings.HasPrefix(raw, "sha256:") {
		d, perr := repository.ParseDigest(raw)
		if perr != nil {
			return "", "", perr
		}
		key, perr := repository.CASKey(d)
		if perr != nil {
			return "", "", perr
		}
		return d, key, nil
	}
	const blobKeyPrefix = "blobs/sha256/"
	if strings.HasPrefix(raw, blobKeyPrefix) {
		d, perr := repository.ParseDigest("sha256:" + strings.TrimPrefix(raw, blobKeyPrefix))
		if perr != nil {
			return "", "", perr
		}
		return d, raw, nil
	}
	if d, perr := repository.ParseDigest("sha256:" + raw); perr == nil {
		key, kerr := repository.CASKey(d)
		if kerr != nil {
			return "", "", kerr
		}
		return d, key, nil
	}
	// An opaque storage key still needs the firmware_provenance lookup.
	return "", raw, nil
}

func classifyS3DeleteError(op string, err error) *DeleteError {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return transientError(op, err)
	}
	msg := strings.ToLower(err.Error())
	for _, hint := range []string{
		"statuscode: 5", "status code: 5", "http 5",
		"statuscode: 429", "status code: 429", "http 429",
		"timeout", "timed out", "temporarily", "throttl",
		"slowdown", "serviceunavailable", "connection reset",
		"connection refused", "broken pipe", "unexpected eof", "i/o timeout",
	} {
		if strings.Contains(msg, hint) {
			return transientError(op, err)
		}
	}
	return permanentError(op, err)
}
