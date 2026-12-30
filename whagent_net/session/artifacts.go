package session

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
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
	// LinkArtifactsToEvent sets event_id on the given artifacts of sessionID
	// only where it is currently NULL; retries are no-ops.
	LinkArtifactsToEvent(ctx context.Context, sessionID, eventID uuid.UUID, artifactIDs []uuid.UUID) error
	// ListArtifactsByEventID returns every artifact of sessionID linked to
	// eventID, ordered by (created_at, id).
	ListArtifactsByEventID(ctx context.Context, sessionID, eventID uuid.UUID) ([]ArtifactRef, error)
}

type artifactStore struct {
	pool *pgxpool.Pool
	s3   *s3.Client
}

var _ ArtifactStore = artifactStore{}

const artifactColumns = `id, session_id, event_id, virtual_path, s3_bucket, s3_key, content_type, size_bytes, sha256, created_at`

func scanArtifactRef(row pgx.Row) (ArtifactRef, error) {
	var ref ArtifactRef
	if err := row.Scan(
		&ref.ID,
		&ref.SessionID,
		&ref.EventID,
		&ref.VirtualPath,
		&ref.S3Bucket,
		&ref.S3Key,
		&ref.ContentType,
		&ref.SizeBytes,
		&ref.SHA256,
		&ref.CreatedAt,
	); err != nil {
		return ArtifactRef{}, err
	}
	return ref, nil
}

// PutArtifact uploads in.Data to S3 under sessions/{session_id}/artifacts/{id}
// and inserts the corresponding metadata row into session_artifacts. If the
// metadata insert fails, it attempts a best-effort delete of the uploaded S3
// object so failed writes do not leave orphan blobs.
func (s artifactStore) PutArtifact(ctx context.Context, in PutArtifactInput) (ArtifactRef, error) {
	if s.s3 == nil {
		return ArtifactRef{}, ErrArtifactStoreNotConfigured
	}
	if in.SessionID == uuid.Nil {
		return ArtifactRef{}, errors.New("put artifact: session_id is required")
	}
	if in.VirtualPath == "" {
		return ArtifactRef{}, errors.New("put artifact: virtual_path is required")
	}

	id := in.ID
	if id == uuid.Nil {
		id = uuid.New()
	}
	contentType := in.ContentType
	if contentType == "" {
		contentType = "application/octet-stream"
	}

	key := ArtifactObjectKey(in.SessionID, id)
	bucket := s.s3.GetBucket()
	sum := sha256.Sum256(in.Data)
	shaHex := hex.EncodeToString(sum[:])
	sizeBytes := int64(len(in.Data))

	if _, err := s.s3.Upload(ctx, key, in.Data, &s3.UploadOptions{
		ContentType: contentType,
	}); err != nil {
		return ArtifactRef{}, fmt.Errorf("put artifact upload %s: %w", key, err)
	}

	ref, err := scanArtifactRef(s.pool.QueryRow(ctx, `
		INSERT INTO session_artifacts (
			id, session_id, event_id, virtual_path, s3_bucket, s3_key, content_type, size_bytes, sha256
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		RETURNING `+artifactColumns,
		id, in.SessionID, in.EventID, in.VirtualPath, bucket, key, contentType, sizeBytes, shaHex,
	))
	if err != nil {
		// Best-effort cleanup so a rejected insert does not leak an orphan object.
		_ = s.s3.Delete(ctx, key)
		return ArtifactRef{}, fmt.Errorf("put artifact insert metadata: %w", err)
	}
	return ref, nil
}

// GetArtifact loads the artifact metadata row for (sessionID, artifactID) and
// downloads its blob body from S3.
func (s artifactStore) GetArtifact(ctx context.Context, sessionID, artifactID uuid.UUID) (ArtifactRef, []byte, error) {
	if s.s3 == nil {
		return ArtifactRef{}, nil, ErrArtifactStoreNotConfigured
	}

	ref, err := scanArtifactRef(s.pool.QueryRow(ctx, `
		SELECT `+artifactColumns+`
		FROM session_artifacts
		WHERE session_id = $1 AND id = $2
	`, sessionID, artifactID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ArtifactRef{}, nil, fmt.Errorf("get artifact %s for session %s: %w", artifactID, sessionID, pgx.ErrNoRows)
		}
		return ArtifactRef{}, nil, fmt.Errorf("get artifact metadata: %w", err)
	}

	data, err := s.s3.Download(ctx, ref.S3Key)
	if err != nil {
		return ArtifactRef{}, nil, fmt.Errorf("get artifact download %s: %w", ref.S3Key, err)
	}
	return ref, data, nil
}

// ListSessionArtifacts returns all artifact metadata rows for sessionID ordered
// by (created_at, id) without accessing S3 or downloading blob bodies.
func (s artifactStore) ListSessionArtifacts(ctx context.Context, sessionID uuid.UUID) ([]ArtifactRef, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+artifactColumns+`
		FROM session_artifacts
		WHERE session_id = $1
		ORDER BY created_at ASC, id ASC
	`, sessionID)
	if err != nil {
		return nil, fmt.Errorf("list session artifacts: %w", err)
	}
	defer rows.Close()

	var refs []ArtifactRef
	for rows.Next() {
		ref, err := scanArtifactRef(rows)
		if err != nil {
			return nil, fmt.Errorf("scan session artifact: %w", err)
		}
		refs = append(refs, ref)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list session artifacts rows: %w", err)
	}
	return refs, nil
}

// LinkArtifactsToEvent records eventID as the originating transcript event for
// each of artifactIDs within sessionID. Rows that already carry an event_id are
// left untouched, so retries are no-ops.
func (s artifactStore) LinkArtifactsToEvent(ctx context.Context, sessionID, eventID uuid.UUID, artifactIDs []uuid.UUID) error {
	if len(artifactIDs) == 0 {
		return nil
	}
	if sessionID == uuid.Nil {
		return errors.New("link artifacts to event: session_id is required")
	}
	if eventID == uuid.Nil {
		return errors.New("link artifacts to event: event_id is required")
	}

	if _, err := s.pool.Exec(ctx, `
		UPDATE session_artifacts
		SET event_id = $3
		WHERE session_id = $1 AND event_id IS NULL AND id = ANY($2)
	`, sessionID, artifactIDs, eventID); err != nil {
		return fmt.Errorf("link artifacts to event: %w", err)
	}
	return nil
}

// ListArtifactsByEventID returns the metadata rows for sessionID linked to
// eventID ordered by (created_at, id), without touching S3.
func (s artifactStore) ListArtifactsByEventID(ctx context.Context, sessionID, eventID uuid.UUID) ([]ArtifactRef, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+artifactColumns+`
		FROM session_artifacts
		WHERE session_id = $1 AND event_id = $2
		ORDER BY created_at ASC, id ASC
	`, sessionID, eventID)
	if err != nil {
		return nil, fmt.Errorf("list artifacts by event: %w", err)
	}
	defer rows.Close()

	var refs []ArtifactRef
	for rows.Next() {
		ref, err := scanArtifactRef(rows)
		if err != nil {
			return nil, fmt.Errorf("scan artifact by event: %w", err)
		}
		refs = append(refs, ref)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list artifacts by event rows: %w", err)
	}
	return refs, nil
}
