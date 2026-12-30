package session

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
)

// errContextArchiveNotImplemented marks scaffold stubs in this file.
var errContextArchiveNotImplemented = errors.New("context archive not implemented")

// ContextArchiveObjectKey returns the cold-tier object key for a session's
// context records: "sessions/{session_id}/context.jsonl.gz".
func ContextArchiveObjectKey(sessionID uuid.UUID) string {
	return fmt.Sprintf("sessions/%s/context.jsonl.gz", sessionID)
}

// EncodeContextArchive encodes records as gzipped JSON Lines, preserving each
// record's exact identity and verbatim payload bytes.
func EncodeContextArchive(records []ContextRecord) ([]byte, error) {
	return nil, errContextArchiveNotImplemented
}

// DecodeContextArchive decodes a gzipped JSON Lines context archive object
// back into its records.
func DecodeContextArchive(data []byte) ([]ContextRecord, error) {
	return nil, errContextArchiveNotImplemented
}

// hydrateContextArchive loads requested records from the session's cold
// context archive when they are absent from hot context_record rows.
func (s contextStore) hydrateContextArchive(ctx context.Context, sessionID uuid.UUID, ids []uuid.UUID) ([]ContextRecord, error) {
	return nil, errContextArchiveNotImplemented
}
