package main

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/whagent_net/events"
	"github.com/whale-net/everything/whagent_net/session"
)

func TestArchiveContextConfigFromEnv_DefaultsAndOverrides(t *testing.T) {
	t.Setenv("WHAGENT_S3_BUCKET", "")
	t.Setenv("WHAGENT_TRANSCRIPT_TTL", "")
	t.Setenv("WHAGENT_ARCHIVE_BATCH_SIZE", "")

	cfg, err := ArchiveConfigFromEnv()
	require.NoError(t, err)
	assert.Empty(t, cfg.S3Bucket)
	assert.Equal(t, DefaultTranscriptTTL, cfg.TranscriptTTL)
	assert.Equal(t, DefaultArchiveBatchSize, cfg.BatchSize)

	t.Setenv("WHAGENT_S3_BUCKET", "archive-bucket")
	t.Setenv("WHAGENT_TRANSCRIPT_TTL", "36h")
	t.Setenv("WHAGENT_ARCHIVE_BATCH_SIZE", "7")

	cfg, err = ArchiveConfigFromEnv()
	require.NoError(t, err)
	assert.Equal(t, "archive-bucket", cfg.S3Bucket)
	assert.Equal(t, 36*time.Hour, cfg.TranscriptTTL)
	assert.Equal(t, 7, cfg.BatchSize)

	t.Setenv("WHAGENT_TRANSCRIPT_TTL", "not-a-duration")
	_, err = ArchiveConfigFromEnv()
	require.Error(t, err, "a malformed TTL must fail loudly rather than fall back")

	t.Setenv("WHAGENT_TRANSCRIPT_TTL", "36h")
	t.Setenv("WHAGENT_ARCHIVE_BATCH_SIZE", "0")
	_, err = ArchiveConfigFromEnv()
	require.Error(t, err, "a non-positive batch size must be rejected")

	t.Setenv("WHAGENT_ARCHIVE_INTERVAL", "90s")
	interval, err := ArchiveInterval()
	require.NoError(t, err)
	assert.Equal(t, 90*time.Second, interval)

	t.Setenv("WHAGENT_ARCHIVE_INTERVAL", "bogus")
	_, err = ArchiveInterval()
	require.Error(t, err)
}

func TestEncodeArchiveObject_TranscriptFormatRoundTrips(t *testing.T) {
	sessionID := uuid.New()
	committedAt := time.Date(2026, 5, 6, 7, 8, 9, 0, time.UTC)
	evs := []events.Event{
		{
			EventID:     uuid.New(),
			SessionID:   sessionID,
			Seq:         1,
			Turn:        1,
			Type:        "turn.input",
			Payload:     json.RawMessage(`{"text":"hello"}`),
			CommittedAt: committedAt,
		},
		{
			EventID:     uuid.New(),
			SessionID:   sessionID,
			Seq:         2,
			Turn:        1,
			Type:        "turn.output",
			Payload:     json.RawMessage(`{"text":"world"}`),
			CommittedAt: committedAt.Add(time.Second),
		},
	}

	body, err := encodeArchiveObject(evs)
	require.NoError(t, err)

	decoded, err := session.DecodeArchiveObject(body)
	require.NoError(t, err)
	require.Len(t, decoded, len(evs))
	for i, want := range evs {
		got := decoded[i]
		assert.Equal(t, want.EventID, got.EventID, "event[%d].EventID", i)
		assert.Equal(t, want.SessionID, got.SessionID, "event[%d].SessionID", i)
		assert.Equal(t, want.Seq, got.Seq, "event[%d].Seq", i)
		assert.Equal(t, want.Turn, got.Turn, "event[%d].Turn", i)
		assert.Equal(t, want.Type, got.Type, "event[%d].Type", i)
		assert.JSONEq(t, string(want.Payload), string(got.Payload), "event[%d].Payload", i)
		assert.True(t, want.CommittedAt.Equal(got.CommittedAt), "event[%d].CommittedAt", i)
	}
}
