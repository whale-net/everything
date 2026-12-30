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

// Default chain traversal bounds pinned by Q-CTX-2.
const (
	DefaultMaxChainHops  = 1024
	DefaultMaxChainBytes = 33554432 // 32 MiB
)

// ErrContextNotFound reports the IDs requested by GetRecordsByIDs that do
// not exist within the session.
type ErrContextNotFound struct {
	MissingIDs []uuid.UUID
}

func (e *ErrContextNotFound) Error() string {
	return fmt.Sprintf("context records not found: %v", e.MissingIDs)
}

// Sentinel errors returned by ResolveHeadChain.
var (
	ErrContextCycle              = errors.New("context chain cycle detected")
	ErrContextChainLimitExceeded = errors.New("context chain limit exceeded")
	ErrContextMissingLink        = errors.New("context chain link missing")
)

// ErrContextArchiveNotConfigured is returned by ArchiveSessionRecords when the
// Store was constructed without WithS3.
var ErrContextArchiveNotConfigured = errors.New("context archive S3 client not configured")

// ContextRecord is an immutable row in `context_record`. A record links to
// prior context through at most one mode: a single parent head ID or an
// explicit list of referenced IDs.
type ContextRecord struct {
	ID             uuid.UUID
	SessionID      uuid.UUID
	Kind           string
	ParentHeadID   *uuid.UUID
	ExplicitRefIDs []uuid.UUID
	Payload        []byte
	ByteSize       int64
	SHA256         string
	CreatedAt      time.Time
}

// PutContextRecordInput carries the payload and link metadata for storing a
// new immutable context record.
type PutContextRecordInput struct {
	SessionID      uuid.UUID
	Kind           string
	ParentHeadID   *uuid.UUID
	ExplicitRefIDs []uuid.UUID
	Payload        []byte
}

// ChainLimits bounds ResolveHeadChain traversal. MaxHops is the maximum number
// of parent links followed (0 means unlimited); MaxBytes is the maximum sum of
// ByteSize across the returned records (0 means unlimited).
type ChainLimits struct {
	MaxHops  int
	MaxBytes int64
}

// DefaultChainLimits returns the pinned default traversal bounds.
func DefaultChainLimits() ChainLimits {
	return ChainLimits{MaxHops: DefaultMaxChainHops, MaxBytes: DefaultMaxChainBytes}
}

// ContextStore is the only write/read surface for context records. Records
// are immutable after creation: no update or delete operations exist.
type ContextStore interface {
	PutRecord(ctx context.Context, in PutContextRecordInput) (ContextRecord, error)
	GetRecordsByIDs(ctx context.Context, sessionID uuid.UUID, ids []uuid.UUID) ([]ContextRecord, error)
	ResolveHeadChain(ctx context.Context, sessionID, headID uuid.UUID, limits ChainLimits) ([]ContextRecord, error)
	ArchiveSessionRecords(ctx context.Context, sessionID uuid.UUID) error
}

type contextStore struct {
	pool *pgxpool.Pool
	s3   *s3.Client
}

var _ ContextStore = contextStore{}

const contextRecordColumns = `id, session_id, kind, parent_head_id, explicit_ref_ids::text[], payload, byte_size, sha256, created_at`

func scanContextRecord(row pgx.Row) (ContextRecord, error) {
	var rec ContextRecord
	var refIDs []string
	if err := row.Scan(
		&rec.ID,
		&rec.SessionID,
		&rec.Kind,
		&rec.ParentHeadID,
		&refIDs,
		&rec.Payload,
		&rec.ByteSize,
		&rec.SHA256,
		&rec.CreatedAt,
	); err != nil {
		return ContextRecord{}, err
	}
	if refIDs != nil {
		rec.ExplicitRefIDs = make([]uuid.UUID, len(refIDs))
		for i, raw := range refIDs {
			id, err := uuid.Parse(raw)
			if err != nil {
				return ContextRecord{}, fmt.Errorf("parse explicit ref id %q: %w", raw, err)
			}
			rec.ExplicitRefIDs[i] = id
		}
	}
	return rec, nil
}

func uuidStrings(ids []uuid.UUID) []string {
	if len(ids) == 0 {
		// nil so pgx writes SQL NULL rather than an empty array; the
		// single-link-mode check constraint requires NULL for the unused mode.
		return nil
	}
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = id.String()
	}
	return out
}

// PutRecord inserts a new immutable context record with a fresh time-ordered
// UUIDv7, storing the caller's payload bytes verbatim along with their
// byte_size and sha256.
func (s contextStore) PutRecord(ctx context.Context, in PutContextRecordInput) (ContextRecord, error) {
	if in.SessionID == uuid.Nil {
		return ContextRecord{}, errors.New("put context record: session_id is required")
	}
	if in.Kind == "" {
		return ContextRecord{}, errors.New("put context record: kind is required")
	}
	if in.ParentHeadID != nil && in.ExplicitRefIDs != nil {
		return ContextRecord{}, errors.New("put context record: parent_head_id and explicit_ref_ids are mutually exclusive")
	}

	id, err := uuid.NewV7()
	if err != nil {
		return ContextRecord{}, fmt.Errorf("put context record: generate id: %w", err)
	}
	payload := in.Payload
	if payload == nil {
		payload = []byte{}
	}
	sum := sha256.Sum256(payload)
	shaHex := hex.EncodeToString(sum[:])
	sizeBytes := int64(len(payload))

	rec, err := scanContextRecord(s.pool.QueryRow(ctx, `
		INSERT INTO context_record (
			id, session_id, kind, parent_head_id, explicit_ref_ids, payload, byte_size, sha256
		) VALUES ($1, $2, $3, $4, $5::uuid[], $6, $7, $8)
		RETURNING `+contextRecordColumns,
		id, in.SessionID, in.Kind, in.ParentHeadID, uuidStrings(in.ExplicitRefIDs), payload, sizeBytes, shaHex,
	))
	if err != nil {
		return ContextRecord{}, fmt.Errorf("put context record: %w", err)
	}
	return rec, nil
}

// GetRecordsByIDs returns the requested records in first-seen request order,
// deduplicating repeated IDs. Any requested ID absent from the session is
// reported via ErrContextNotFound rather than silently omitted.
func (s contextStore) GetRecordsByIDs(ctx context.Context, sessionID uuid.UUID, ids []uuid.UUID) ([]ContextRecord, error) {
	if len(ids) == 0 {
		return []ContextRecord{}, nil
	}

	seen := make(map[uuid.UUID]bool, len(ids))
	unique := make([]uuid.UUID, 0, len(ids))
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		unique = append(unique, id)
	}

	rows, err := s.pool.Query(ctx, `
		SELECT `+contextRecordColumns+`
		FROM context_record
		WHERE session_id = $1 AND id = ANY($2::uuid[])
	`, sessionID, uuidStrings(unique))
	if err != nil {
		return nil, fmt.Errorf("get context records: %w", err)
	}
	defer rows.Close()

	byID := make(map[uuid.UUID]ContextRecord, len(unique))
	for rows.Next() {
		rec, err := scanContextRecord(rows)
		if err != nil {
			return nil, fmt.Errorf("scan context record: %w", err)
		}
		byID[rec.ID] = rec
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("get context records: %w", err)
	}

	var missing []uuid.UUID
	for _, id := range unique {
		if _, ok := byID[id]; !ok {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		hydrated, err := s.hydrateContextArchive(ctx, sessionID, missing)
		if err != nil {
			return nil, fmt.Errorf("get context records: %w", err)
		}
		for _, rec := range hydrated {
			if _, ok := byID[rec.ID]; !ok {
				byID[rec.ID] = rec
			}
		}
		missing = missing[:0]
		for _, id := range unique {
			if _, ok := byID[id]; !ok {
				missing = append(missing, id)
			}
		}
		if len(missing) > 0 {
			return nil, &ErrContextNotFound{MissingIDs: missing}
		}
	}

	out := make([]ContextRecord, 0, len(unique))
	for _, id := range unique {
		out = append(out, byID[id])
	}
	return out, nil
}

// ResolveHeadChain walks parent_head_id links iteratively from headID to the
// chain root. Returned records are ordered oldest-first (root before head).
// A repeated ID is ErrContextCycle; a missing head or parent row is
// ErrContextMissingLink; exceeding limits is ErrContextChainLimitExceeded.
func (s contextStore) ResolveHeadChain(ctx context.Context, sessionID, headID uuid.UUID, limits ChainLimits) ([]ContextRecord, error) {
	if sessionID == uuid.Nil || headID == uuid.Nil {
		return nil, errors.New("resolve head chain: session_id and head_id are required")
	}

	visited := make(map[uuid.UUID]bool)
	var chain []ContextRecord
	var totalBytes int64
	hops := 0
	current := headID
	var coldByID map[uuid.UUID]ContextRecord
	coldLoaded := false

	for {
		if visited[current] {
			return nil, fmt.Errorf("%w: %s", ErrContextCycle, current)
		}
		visited[current] = true

		rec, err := scanContextRecord(s.pool.QueryRow(ctx, `
			SELECT `+contextRecordColumns+`
			FROM context_record
			WHERE session_id = $1 AND id = $2
		`, sessionID, current))
		if err != nil {
			if !errors.Is(err, pgx.ErrNoRows) {
				return nil, fmt.Errorf("resolve head chain: load %s: %w", current, err)
			}
			if !coldLoaded {
				coldRecords, herr := s.hydrateContextArchive(ctx, sessionID, nil)
				if herr != nil {
					return nil, fmt.Errorf("resolve head chain: load %s: %w", current, herr)
				}
				coldByID = make(map[uuid.UUID]ContextRecord, len(coldRecords))
				for _, cr := range coldRecords {
					coldByID[cr.ID] = cr
				}
				coldLoaded = true
			}
			coldRec, ok := coldByID[current]
			if !ok {
				return nil, fmt.Errorf("%w: %s", ErrContextMissingLink, current)
			}
			rec = coldRec
		}

		chain = append(chain, rec)
		totalBytes += rec.ByteSize
		if limits.MaxBytes > 0 && totalBytes > limits.MaxBytes {
			return nil, fmt.Errorf("%w: byte limit %d exceeded at record %s", ErrContextChainLimitExceeded, limits.MaxBytes, rec.ID)
		}

		if rec.ParentHeadID == nil {
			break
		}
		if limits.MaxHops > 0 && hops >= limits.MaxHops {
			return nil, fmt.Errorf("%w: hop limit %d exceeded at record %s", ErrContextChainLimitExceeded, limits.MaxHops, rec.ID)
		}
		hops++
		current = *rec.ParentHeadID
	}

	// Reverse to oldest-first so callers read the context in creation order.
	for i, j := 0, len(chain)-1; i < j; i, j = i+1, j-1 {
		chain[i], chain[j] = chain[j], chain[i]
	}
	return chain, nil
}

// ArchiveSessionRecords writes a session's context records to the cold tier as
// gzipped JSON Lines (same record shape, verbatim payload bytes) and records
// the index row in `context_archive`. Record rows stay hot; no trimming is
// performed here.
func (s contextStore) ArchiveSessionRecords(ctx context.Context, sessionID uuid.UUID) error {
	if s.s3 == nil {
		return ErrContextArchiveNotConfigured
	}
	if sessionID == uuid.Nil {
		return errors.New("archive context records: session_id is required")
	}

	store := contextArchiveStore{pool: s.pool}
	records, err := store.ListHotRecords(ctx, sessionID)
	if err != nil {
		return fmt.Errorf("archive context records: %w", err)
	}
	if len(records) == 0 {
		return nil
	}

	body, err := EncodeContextArchive(records)
	if err != nil {
		return fmt.Errorf("archive context records: %w", err)
	}

	key := ContextArchiveObjectKey(sessionID)
	if _, err := s.s3.Upload(ctx, key, body, &s3.UploadOptions{ContentType: "application/gzip"}); err != nil {
		return fmt.Errorf("archive context records: upload %s: %w", key, err)
	}

	idx := ContextArchiveIndex{
		SessionID:   sessionID,
		S3Bucket:    s.s3.GetBucket(),
		S3Key:       key,
		RecordCount: int64(len(records)),
		MinID:       records[0].ID,
		MaxID:       records[len(records)-1].ID,
	}
	if err := store.Put(ctx, idx); err != nil {
		return fmt.Errorf("archive context records: %w", err)
	}
	return nil
}
