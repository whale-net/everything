package archivedelete

import (
	"context"
	"errors"
	"fmt"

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

// Delete implements Adapter.
func (a *S3CASAdapter) Delete(ctx context.Context, candidate repository.ArchiveCandidate) (DeleteResult, error) {
	return DeleteResult{}, fmt.Errorf("%w: s3 delete %s", ErrNotImplemented, candidate.TargetReference)
}
