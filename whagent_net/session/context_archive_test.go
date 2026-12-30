package session

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestContextArchiveObjectKey_SiblingOfTranscriptObject(t *testing.T) {
	sessionID := uuid.New()
	assert.Equal(t, "sessions/"+sessionID.String()+"/context.jsonl.gz", ContextArchiveObjectKey(sessionID))
	assert.NotEqual(t, "sessions/"+sessionID.String()+".jsonl.gz", ContextArchiveObjectKey(sessionID),
		"context records must never share the transcript cold object (LB1)")
}

func TestEncodeDecodeContextArchive_RoundTripsIdentityVerbatim(t *testing.T) {
	sessionID := uuid.New()
	parentID := uuid.New()
	refA := uuid.New()
	refB := uuid.New()
	createdAt := time.Date(2026, 3, 4, 5, 6, 7, 123456789, time.UTC)

	rootPayload := []byte{0x00, 0xff, 0xfe, 'r', '\n', 0x00, 0x7f}
	rootSum := sha256.Sum256(rootPayload)
	childPayload := []byte("child payload")
	childSum := sha256.Sum256(childPayload)
	emptySum := sha256.Sum256(nil)

	records := []ContextRecord{
		{
			ID:         uuid.New(),
			SessionID:  sessionID,
			Kind:       "turn.input",
			Payload:    rootPayload,
			ByteSize:   int64(len(rootPayload)),
			SHA256:     hex.EncodeToString(rootSum[:]),
			CreatedAt:  createdAt,
		},
		{
			ID:           uuid.New(),
			SessionID:    sessionID,
			Kind:         "tool.result",
			ParentHeadID: &parentID,
			Payload:      childPayload,
			ByteSize:     int64(len(childPayload)),
			SHA256:       hex.EncodeToString(childSum[:]),
			CreatedAt:    createdAt.Add(time.Second),
		},
		{
			ID:             uuid.New(),
			SessionID:      sessionID,
			Kind:           "turn.input",
			ExplicitRefIDs: []uuid.UUID{refA, refB},
			Payload:        nil,
			ByteSize:       0,
			SHA256:         hex.EncodeToString(emptySum[:]),
			CreatedAt:      createdAt.Add(2 * time.Second),
		},
	}

	encoded, err := EncodeContextArchive(records)
	require.NoError(t, err)

	decoded, err := DecodeContextArchive(encoded)
	require.NoError(t, err)
	require.Len(t, decoded, len(records))
	for i, want := range records {
		got := decoded[i]
		assert.Equal(t, want.ID, got.ID, "record[%d].ID", i)
		assert.Equal(t, want.SessionID, got.SessionID, "record[%d].SessionID", i)
		assert.Equal(t, want.Kind, got.Kind, "record[%d].Kind", i)
		assert.Equal(t, want.ByteSize, got.ByteSize, "record[%d].ByteSize", i)
		assert.Equal(t, want.SHA256, got.SHA256, "record[%d].SHA256", i)
		assert.Equal(t, want.ParentHeadID, got.ParentHeadID, "record[%d].ParentHeadID", i)
		assert.Equal(t, want.ExplicitRefIDs, got.ExplicitRefIDs, "record[%d].ExplicitRefIDs", i)
		if i == 2 {
			assert.Empty(t, got.Payload, "record[%d].Payload", i)
		} else {
			assert.Equal(t, want.Payload, got.Payload, "record[%d].Payload must be verbatim", i)
		}
		assert.True(t, want.CreatedAt.Equal(got.CreatedAt),
			"record[%d].CreatedAt: want %s, got %s", i, want.CreatedAt, got.CreatedAt)
	}
}

func TestDecodeContextArchive_RejectsCorruptObject(t *testing.T) {
	_, err := DecodeContextArchive([]byte("definitely not gzip"))
	require.Error(t, err, "a non-gzip object must fail decode rather than return an empty archive")

	encoded, err := EncodeContextArchive([]ContextRecord{{
		ID:        uuid.New(),
		SessionID: uuid.New(),
		Kind:      "turn.input",
		Payload:   []byte("ok"),
		CreatedAt: time.Now().UTC(),
	}})
	require.NoError(t, err)

	corrupt := append([]byte(nil), encoded[:len(encoded)/2]...)
	_, err = DecodeContextArchive(corrupt)
	require.Error(t, err, "a truncated gzip object must fail decode")
}
