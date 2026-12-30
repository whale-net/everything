package session

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrNoContextArchiveIndex is returned by ContextArchiveStore.TrimHot when a
// session has no committed context_archive row -- the index-commit-before-trim
// ordering is enforced in code, not just by convention.
var ErrNoContextArchiveIndex = errors.New("no context archive index row")

// ContextArchiveObjectKey returns the cold-tier object key for a session's
// context records: "sessions/{session_id}/context.jsonl.gz". Kept separate
// from the transcript archive's sessions/{session_id}.jsonl.gz (LB1).
func ContextArchiveObjectKey(sessionID uuid.UUID) string {
	return fmt.Sprintf("sessions/%s/context.jsonl.gz", sessionID)
}

// ContextArchiveIndex is a `context_archive` row: the cold-tier pointer for a
// session's context records, separate from `transcript_archive` so context
// records are never mixed into the transcript cold object.
type ContextArchiveIndex struct {
	SessionID    uuid.UUID
	S3Bucket     string
	S3Key        string
	RecordCount  int64
	MinID        uuid.UUID
	MaxID        uuid.UUID
	ArchivedAt   time.Time
	HotTrimmedAt *time.Time
}

// ContextArchiveStore is the `context_archive` table's repository plus the
// hot-tier record listing/trimming operations the archive writer needs.
type ContextArchiveStore interface {
	// Get returns the archive index row for sessionID, or nil if the session
	// has never been archived -- not an error.
	Get(ctx context.Context, sessionID uuid.UUID) (*ContextArchiveIndex, error)
	// Put inserts or updates the archive index row for a session the writer
	// has just uploaded to S3.
	Put(ctx context.Context, idx ContextArchiveIndex) error
	// ListHotRecords returns sessionID's hot context_record rows in archive
	// order (created_at asc, id asc).
	ListHotRecords(ctx context.Context, sessionID uuid.UUID) ([]ContextRecord, error)
	// TrimHot deletes sessionID's hot context_record rows. It refuses to run
	// without an existing context_archive row (ErrNoContextArchiveIndex).
	TrimHot(ctx context.Context, sessionID uuid.UUID) (int64, error)
	// MarkHotTrimmed sets hot_trimmed_at. Returns pgx.ErrNoRows if sessionID
	// has no context_archive row yet.
	MarkHotTrimmed(ctx context.Context, sessionID uuid.UUID) error
}

type contextArchiveStore struct{ pool *pgxpool.Pool }

var _ ContextArchiveStore = contextArchiveStore{}

const contextArchiveIndexColumns = `session_id, s3_bucket, s3_key, record_count, min_id, max_id, archived_at, hot_trimmed_at`

func scanContextArchiveIndex(row pgx.Row) (ContextArchiveIndex, error) {
	var idx ContextArchiveIndex
	if err := row.Scan(
		&idx.SessionID, &idx.S3Bucket, &idx.S3Key, &idx.RecordCount,
		&idx.MinID, &idx.MaxID, &idx.ArchivedAt, &idx.HotTrimmedAt,
	); err != nil {
		return ContextArchiveIndex{}, err
	}
	return idx, nil
}

// Get returns nil (not an error) when sessionID has no archive row.
func (s contextArchiveStore) Get(ctx context.Context, sessionID uuid.UUID) (*ContextArchiveIndex, error) {
	idx, err := scanContextArchiveIndex(s.pool.QueryRow(ctx, `
		SELECT `+contextArchiveIndexColumns+`
		FROM context_archive
		WHERE session_id = $1
	`, sessionID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("get context archive index: %w", err)
	}
	return &idx, nil
}

// Put upserts the archive index row. On conflict it refreshes the object
// pointer/counts but leaves hot_trimmed_at untouched.
func (s contextArchiveStore) Put(ctx context.Context, idx ContextArchiveIndex) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO context_archive (
			session_id, s3_bucket, s3_key, record_count, min_id, max_id, archived_at, hot_trimmed_at
		) VALUES ($1, $2, $3, $4, $5, $6, NOW(), NULL)
		ON CONFLICT (session_id) DO UPDATE SET
			s3_bucket = EXCLUDED.s3_bucket,
			s3_key = EXCLUDED.s3_key,
			record_count = EXCLUDED.record_count,
			min_id = EXCLUDED.min_id,
			max_id = EXCLUDED.max_id,
			archived_at = EXCLUDED.archived_at
	`, idx.SessionID, idx.S3Bucket, idx.S3Key, idx.RecordCount, idx.MinID, idx.MaxID)
	if err != nil {
		return fmt.Errorf("put context archive index: %w", err)
	}
	return nil
}

func (s contextArchiveStore) ListHotRecords(ctx context.Context, sessionID uuid.UUID) ([]ContextRecord, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+contextRecordColumns+`
		FROM context_record
		WHERE session_id = $1
		ORDER BY created_at ASC, id ASC
	`, sessionID)
	if err != nil {
		return nil, fmt.Errorf("list hot context records: %w", err)
	}
	defer rows.Close()

	var records []ContextRecord
	for rows.Next() {
		rec, err := scanContextRecord(rows)
		if err != nil {
			return nil, fmt.Errorf("scan context record: %w", err)
		}
		records = append(records, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list hot context records: %w", err)
	}
	return records, nil
}

// TrimHot deletes sessionID's hot context_record rows, refusing to run until a
// context_archive row is durably committed.
func (s contextArchiveStore) TrimHot(ctx context.Context, sessionID uuid.UUID) (int64, error) {
	idx, err := s.Get(ctx, sessionID)
	if err != nil {
		return 0, err
	}
	if idx == nil {
		return 0, ErrNoContextArchiveIndex
	}
	tag, err := s.pool.Exec(ctx, `DELETE FROM context_record WHERE session_id = $1`, sessionID)
	if err != nil {
		return 0, fmt.Errorf("trim hot context records: %w", err)
	}
	return tag.RowsAffected(), nil
}

// MarkHotTrimmed returns pgx.ErrNoRows if sessionID has no archive row.
func (s contextArchiveStore) MarkHotTrimmed(ctx context.Context, sessionID uuid.UUID) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE context_archive SET hot_trimmed_at = NOW() WHERE session_id = $1
	`, sessionID)
	if err != nil {
		return fmt.Errorf("mark context archive hot-trimmed: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return pgx.ErrNoRows
	}
	return nil
}

// contextArchiveLine is the JSON shape stored per line in the cold object;
// payload bytes are base64-encoded by encoding/json and round-trip verbatim.
type contextArchiveLine struct {
	ID             uuid.UUID   `json:"id"`
	SessionID      uuid.UUID   `json:"session_id"`
	Kind           string      `json:"kind"`
	ParentHeadID   *uuid.UUID  `json:"parent_head_id,omitempty"`
	ExplicitRefIDs []uuid.UUID `json:"explicit_ref_ids,omitempty"`
	Payload        []byte      `json:"payload"`
	ByteSize       int64       `json:"byte_size"`
	SHA256         string      `json:"sha256"`
	CreatedAt      time.Time   `json:"created_at"`
}

func newContextArchiveLine(rec ContextRecord) contextArchiveLine {
	return contextArchiveLine{
		ID:             rec.ID,
		SessionID:      rec.SessionID,
		Kind:           rec.Kind,
		ParentHeadID:   rec.ParentHeadID,
		ExplicitRefIDs: rec.ExplicitRefIDs,
		Payload:        rec.Payload,
		ByteSize:       rec.ByteSize,
		SHA256:         rec.SHA256,
		CreatedAt:      rec.CreatedAt,
	}
}

func (l contextArchiveLine) toContextRecord() ContextRecord {
	return ContextRecord{
		ID:             l.ID,
		SessionID:      l.SessionID,
		Kind:           l.Kind,
		ParentHeadID:   l.ParentHeadID,
		ExplicitRefIDs: l.ExplicitRefIDs,
		Payload:        l.Payload,
		ByteSize:       l.ByteSize,
		SHA256:         l.SHA256,
		CreatedAt:      l.CreatedAt,
	}
}

// EncodeContextArchive encodes records as gzipped JSON Lines, preserving each
// record's exact identity, metadata, and verbatim payload bytes.
func EncodeContextArchive(records []ContextRecord) ([]byte, error) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	for _, rec := range records {
		line, err := json.Marshal(newContextArchiveLine(rec))
		if err != nil {
			_ = gz.Close()
			return nil, fmt.Errorf("marshal context record %s: %w", rec.ID, err)
		}
		if _, err := gz.Write(line); err != nil {
			_ = gz.Close()
			return nil, fmt.Errorf("write context archive line: %w", err)
		}
		if _, err := gz.Write([]byte("\n")); err != nil {
			_ = gz.Close()
			return nil, fmt.Errorf("write context archive line: %w", err)
		}
	}
	if err := gz.Close(); err != nil {
		return nil, fmt.Errorf("close context archive gzip writer: %w", err)
	}
	return buf.Bytes(), nil
}

// DecodeContextArchive decodes a gzipped JSON Lines context archive object
// back into its records, in file order.
func DecodeContextArchive(data []byte) ([]ContextRecord, error) {
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("open context archive object: %w", err)
	}
	defer zr.Close()

	var records []ContextRecord
	scanner := bufio.NewScanner(zr)
	// Same widened line limit as transcript decoding: a context record's
	// payload can be a large tool result.
	scanner.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var parsed contextArchiveLine
		if err := json.Unmarshal(line, &parsed); err != nil {
			return nil, fmt.Errorf("decode context archive line: %w", err)
		}
		records = append(records, parsed.toContextRecord())
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read context archive object: %w", err)
	}
	return records, nil
}

// hydrateContextArchive loads records from the session's cold context archive
// when requested IDs are absent from hot context_record rows. ids == nil means
// "every record in the archive". No archive row or no S3 client returns nil
// records (hot-only fallback, mirroring transcriptStore.Read).
func (s contextStore) hydrateContextArchive(ctx context.Context, sessionID uuid.UUID, ids []uuid.UUID) ([]ContextRecord, error) {
	if ids != nil && len(ids) == 0 {
		return nil, nil
	}

	idx, err := (contextArchiveStore{pool: s.pool}).Get(ctx, sessionID)
	if err != nil {
		return nil, fmt.Errorf("hydrate context archive: %w", err)
	}
	if idx == nil || s.s3 == nil {
		return nil, nil
	}

	all, err := s.loadContextArchiveObject(ctx, sessionID, *idx)
	if err != nil {
		return nil, err
	}
	if ids == nil {
		return all, nil
	}

	want := make(map[uuid.UUID]bool, len(ids))
	for _, id := range ids {
		want[id] = true
	}
	out := make([]ContextRecord, 0, len(ids))
	for _, rec := range all {
		if want[rec.ID] {
			out = append(out, rec)
			delete(want, rec.ID)
		}
	}
	return out, nil
}

// loadContextArchiveObject downloads and decodes idx's cold object. A download
// or decode failure is logged at ERROR and returned as an error, never
// silently swallowed into a truncated result.
func (s contextStore) loadContextArchiveObject(ctx context.Context, sessionID uuid.UUID, idx ContextArchiveIndex) ([]ContextRecord, error) {
	data, err := s.s3.Download(ctx, idx.S3Key)
	if err != nil {
		slog.ErrorContext(ctx, "hydrate archived context records: download failed",
			"session_id", sessionID, "s3_bucket", idx.S3Bucket, "s3_key", idx.S3Key, "error", err)
		return nil, fmt.Errorf("hydrate archived context records for session %s: %w", sessionID, err)
	}
	records, err := DecodeContextArchive(data)
	if err != nil {
		slog.ErrorContext(ctx, "hydrate archived context records: decode failed",
			"session_id", sessionID, "s3_bucket", idx.S3Bucket, "s3_key", idx.S3Key, "error", err)
		return nil, fmt.Errorf("hydrate archived context records for session %s: %w", sessionID, err)
	}
	return records, nil
}
