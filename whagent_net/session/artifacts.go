package session

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/whale-net/everything/libs/go/s3"
)

// ErrArtifactStoreNotConfigured is returned when an S3-backed artifact
// operation is invoked on a Store created without WithS3.
var ErrArtifactStoreNotConfigured = errors.New("artifact store S3 client not configured")

// ArtifactRef is a `session_artifacts` row pointing at a blob stored in S3
// under sessions/{session_id}/artifacts/{artifact_id}.
type ArtifactRef struct {
	ID          uuid.UUID
	SessionID   uuid.UUID
	EventID     *uuid.UUID
	VirtualPath string
	S3Bucket    string
	S3Key       string
	ContentType string
	SizeBytes   int64
	SHA256      string
	CreatedAt   time.Time
}

// PutArtifactInput carries the payload and metadata for storing a new
// session artifact. If ID is uuid.Nil, PutArtifact generates a new UUID.
type PutArtifactInput struct {
	ID          uuid.UUID
	SessionID   uuid.UUID
	EventID     *uuid.UUID
	VirtualPath string
	ContentType string
	Data        []byte
}

// ArtifactObjectKey returns the S3 key for an artifact, coexisting with the
// cold transcript archive at sessions/{session_id}.jsonl.gz.
func ArtifactObjectKey(sessionID, artifactID uuid.UUID) string {
	return fmt.Sprintf("sessions/%s/artifacts/%s", sessionID, artifactID)
}

// ArtifactStore persists session-scoped artifacts in S3 and tracks their
// metadata rows in `session_artifacts`.
type ArtifactStore interface {
	PutArtifact(ctx context.Context, in PutArtifactInput) (ArtifactRef, error)
	GetArtifact(ctx context.Context, sessionID, artifactID uuid.UUID) (ArtifactRef, []byte, error)
	ListSessionArtifacts(ctx context.Context, sessionID uuid.UUID) ([]ArtifactRef, error)
}

type artifactStore struct {
	pool *pgxpool.Pool
	s3   *s3.Client
}

var _ ArtifactStore = artifactStore{}

func (s artifactStore) PutArtifact(ctx context.Context, in PutArtifactInput) (ArtifactRef, error) {
	return ArtifactRef{}, errors.New("not implemented")
}

func (s artifactStore) GetArtifact(ctx context.Context, sessionID, artifactID uuid.UUID) (ArtifactRef, []byte, error) {
	return ArtifactRef{}, nil, errors.New("not implemented")
}

func (s artifactStore) ListSessionArtifacts(ctx context.Context, sessionID uuid.UUID) ([]ArtifactRef, error) {
	return nil, errors.New("not implemented")
}
