package handlers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"time"

	"github.com/whale-net/everything/libs/go/s3"
	"github.com/whale-net/everything/tools/app_registry/apierrors"
	pb "github.com/whale-net/everything/tools/app_registry/protos"
	"github.com/whale-net/everything/tools/app_registry/server/auth"
	"github.com/whale-net/everything/tools/app_registry/server/repository"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// BlobStore is the object storage the brokered upload flow signs and verifies
// against, using the registry's own credential.
type BlobStore interface {
	PresignPut(ctx context.Context, key string, size int64, ttl time.Duration) (string, error)
	Open(ctx context.Context, key string) (io.ReadCloser, error)
	Delete(ctx context.Context, key string) error
	// IsNotFound reports whether err from Open means the object is absent.
	IsNotFound(err error) bool
}

// blobUploadTTL is how long a presigned upload URL stays valid.
const blobUploadTTL = 60 * time.Minute

// WithBlobStore overrides the storage backing the blob upload RPCs; by
// default they use the release-tools S3 client configured via
// WithReleaseToolsS3.
func WithBlobStore(b BlobStore) ArtifactServerOption {
	return func(s *ArtifactServer) { s.blobStore = b }
}

type s3BlobStore struct{ c *s3.Client }

func (b s3BlobStore) PresignPut(ctx context.Context, key string, size int64, ttl time.Duration) (string, error) {
	return b.c.PresignPublicPutObject(ctx, key, s3.PresignPutOptions{ContentLength: size}, ttl)
}
func (b s3BlobStore) Open(ctx context.Context, key string) (io.ReadCloser, error) {
	return b.c.Open(ctx, key)
}
func (b s3BlobStore) Delete(ctx context.Context, key string) error { return b.c.Delete(ctx, key) }
func (b s3BlobStore) IsNotFound(err error) bool                    { return s3.IsNoSuchKey(err) }

func (s *ArtifactServer) blobs() (BlobStore, error) {
	if s.blobStore != nil {
		return s.blobStore, nil
	}
	c, err := s.releaseToolsS3PresignClient()
	if err != nil {
		return nil, err
	}
	return s3BlobStore{c}, nil
}

// RequestBlobUpload returns a fresh presigned PUT for the digest's CAS key,
// or exists=true with no URL when the blob is already stored.
func (s *ArtifactServer) RequestBlobUpload(ctx context.Context, req *pb.RequestBlobUploadRequest) (*pb.RequestBlobUploadResponse, error) {
	if err := auth.RequireAny(ctx, auth.RoleBuilder, auth.RoleFirmwarePublisher); err != nil {
		return nil, err
	}
	key, err := repository.CASKey(req.Digest)
	if err != nil {
		return nil, mapRepoErr(err)
	}
	if req.Size <= 0 {
		return nil, status.Error(codes.InvalidArgument, "size must be positive")
	}
	if _, err := s.repo.Artifacts().GetBlob(ctx, req.Digest); err == nil {
		return &pb.RequestBlobUploadResponse{Exists: true}, nil
	} else if !errors.Is(err, repository.ErrNotFound) {
		return nil, mapRepoErr(err)
	}
	store, err := s.blobs()
	if err != nil {
		return nil, err
	}
	url, err := store.PresignPut(ctx, key, req.Size, blobUploadTTL)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "presign upload: %v", err)
	}
	return &pb.RequestBlobUploadResponse{UploadUrl: url, ExpiresAt: time.Now().Add(blobUploadTTL).Unix()}, nil
}

// CommitBlobUpload recomputes the stored object's SHA-256 and size; on a
// mismatch it deletes the object and fails with ReasonDigestMismatch.
func (s *ArtifactServer) CommitBlobUpload(ctx context.Context, req *pb.CommitBlobUploadRequest) (*pb.CommitBlobUploadResponse, error) {
	if err := auth.RequireAny(ctx, auth.RoleBuilder, auth.RoleFirmwarePublisher); err != nil {
		return nil, err
	}
	key, err := repository.CASKey(req.Digest)
	if err != nil {
		return nil, mapRepoErr(err)
	}
	if _, err := s.repo.Artifacts().GetBlob(ctx, req.Digest); err == nil {
		return &pb.CommitBlobUploadResponse{}, nil
	} else if !errors.Is(err, repository.ErrNotFound) {
		return nil, mapRepoErr(err)
	}
	store, err := s.blobs()
	if err != nil {
		return nil, err
	}
	rc, err := store.Open(ctx, key)
	if err != nil {
		if store.IsNotFound(err) {
			return nil, status.Error(codes.FailedPrecondition, "blob object has not been uploaded")
		}
		return nil, status.Errorf(codes.Internal, "open blob: %v", err)
	}
	h := sha256.New()
	n, err := io.Copy(h, rc)
	rc.Close()
	if err != nil {
		return nil, status.Errorf(codes.Internal, "read blob: %v", err)
	}
	if got := "sha256:" + hex.EncodeToString(h.Sum(nil)); got != req.Digest || n != req.Size {
		if derr := store.Delete(ctx, key); derr != nil {
			slog.ErrorContext(ctx, "delete mismatched blob", "key", key, "error", derr)
		}
		st := status.Newf(codes.InvalidArgument, "blob digest/size mismatch: stored %s (%d bytes), declared %s (%d bytes)", got, n, req.Digest, req.Size)
		if d, derr := st.WithDetails(&errdetails.ErrorInfo{Reason: apierrors.ReasonDigestMismatch, Domain: apierrors.ErrorDomain}); derr == nil {
			st = d
		}
		return nil, st.Err()
	}
	if err := s.repo.Artifacts().InsertBlob(ctx, repository.Blob{Digest: req.Digest, SizeBytes: n, MediaKind: req.MediaKind}); err != nil {
		return nil, mapRepoErr(err)
	}
	return &pb.CommitBlobUploadResponse{}, nil
}

// SetArtifactVersionBlobs upserts each (role, digest) ref; re-running
// converges on the same refs.
func (s *ArtifactServer) SetArtifactVersionBlobs(ctx context.Context, req *pb.SetArtifactVersionBlobsRequest) (*pb.SetArtifactVersionBlobsResponse, error) {
	if err := auth.Require(ctx, auth.RoleBuilder); err != nil {
		return nil, err
	}
	if req.ArtifactId == "" {
		return nil, status.Error(codes.InvalidArgument, "artifact_id is required")
	}
	for _, r := range req.Refs {
		if r.Role == "" {
			return nil, status.Error(codes.InvalidArgument, "ref role is required")
		}
		if _, err := repository.ParseDigest(r.Digest); err != nil {
			return nil, mapRepoErr(err)
		}
	}
	for _, r := range req.Refs {
		if err := s.repo.Artifacts().UpsertVersionBlobRef(ctx, repository.VersionBlobRef{ArtifactID: req.ArtifactId, Role: r.Role, BlobDigest: r.Digest}); err != nil {
			return nil, mapRepoErr(err)
		}
	}
	return &pb.SetArtifactVersionBlobsResponse{}, nil
}
