package handlers

import (
	"context"
	"io"
	"time"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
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

func (s *ArtifactServer) RequestBlobUpload(ctx context.Context, req *pb.RequestBlobUploadRequest) (*pb.RequestBlobUploadResponse, error) {
	return nil, status.Error(codes.Unimplemented, "scaffold")
}

func (s *ArtifactServer) CommitBlobUpload(ctx context.Context, req *pb.CommitBlobUploadRequest) (*pb.CommitBlobUploadResponse, error) {
	return nil, status.Error(codes.Unimplemented, "scaffold")
}

func (s *ArtifactServer) SetArtifactVersionBlobs(ctx context.Context, req *pb.SetArtifactVersionBlobsRequest) (*pb.SetArtifactVersionBlobsResponse, error) {
	return nil, status.Error(codes.Unimplemented, "scaffold")
}
