//go:build integration

// Real-Postgres coverage for the scheduled speech cost warning check
// (speech_cost.go): one WARNING per stale NULL-cost speech_usage row,
// across repeated runs, a worker restart, and concurrent workers, plus
// batching and the young/priced exclusions.
package main

import (
	"context"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/libs/go/dbtest"
	"github.com/whale-net/everything/whagent_net/session"
)

func speechCostSession(t *testing.T, ctx context.Context, store *session.Store) *session.Session {
	t.Helper()
	sess := newTestSessionRow(t, ctx, store)
	model := "speech-cost-model"
	def := &session.AgentDefinition{
		AgentID:  "speech-cost-agent-" + uuid.NewString(),
		Model:    &model,
		MaxTurns: 10,
	}
	require.NoError(t, store.AgentDefinitions().Upsert(ctx, def))
	require.NoError(t, store.AgentDefinitions().AssignToSession(ctx, sess.SessionID, def.ID))
	return sess
}

func speechCostSeedUsage(t *testing.T, ctx context.Context, store *session.Store, db *dbtest.Postgres, sessionID uuid.UUID, direction session.SpeechDirection, model string, at time.Time, generationID *string, cost *float64) uuid.UUID {
	t.Helper()
	payer := session.Subject{
		Iss:  "https://issuer.example.com",
		Sub:  "speech-cost-payer-" + uuid.NewString(),
		Kind: session.SubjectKindHuman,
	}
	id, err := store.Speech().BeginRequest(ctx, sessionID, payer, direction, model)
	require.NoError(t, err)
	require.NoError(t, store.Speech().SettleRequest(ctx, id, generationID, cost))
	_, err = db.Pool.Exec(ctx, `UPDATE speech_usage SET requested_at = $2 WHERE id = $1`, id, at)
	require.NoError(t, err)
	return id
}

func speechCostFlaggedAt(t *testing.T, ctx context.Context, db *dbtest.Postgres, id uuid.UUID) *time.Time {
	t.Helper()
	var flagged *time.Time
	require.NoError(t, db.Pool.QueryRow(ctx, `
		SELECT unknown_cost_flagged_at FROM speech_usage WHERE id = $1
	`, id).Scan(&flagged))
	return flagged
}

func speechCostRecordAttrs(r slog.Record) map[string]any {
	attrs := map[string]any{}
	r.Attrs(func(a slog.Attr) bool {
		attrs[a.Key] = a.Value.Any()
		return true
	})
	return attrs
}

func TestRunSpeechCostCheck_FlagsStaleUnknownOnceAcrossRunsRestartsAndWorkers(t *testing.T) {
	ctx := context.Background()
	store, db := newTestStore(t)
	sess := speechCostSession(t, ctx, store)
	old := time.Now().Add(-25 * time.Hour).UTC().Truncate(time.Microsecond)

	gen := "gen-speech-cost"
	withGen := speechCostSeedUsage(t, ctx, store, db, sess.SessionID, session.SpeechToText, "stt-model", old, &gen, nil)
	noGen := speechCostSeedUsage(t, ctx, store, db, sess.SessionID, session.TextToSpeech, "tts-model", old.Add(time.Minute), nil, nil)

	warnings := captureWarnings(t)
	res, err := (&Activities{Store: store}).RunSpeechCostCheck(ctx)
	require.NoError(t, err)
	assert.Equal(t, 2, res.Flagged)

	recs := warnings()
	require.Len(t, recs, 2)

	byRecord := map[uuid.UUID]map[string]any{}
	for _, r := range recs {
		assert.Equal(t, SpeechCostUnknownMessage, r.Message)
		attrs := speechCostRecordAttrs(r)
		id, ok := attrs["record_id"].(uuid.UUID)
		require.True(t, ok, "record_id must be logged as a uuid, got %T", attrs["record_id"])
		byRecord[id] = attrs
	}
	require.Contains(t, byRecord, withGen)
	require.Contains(t, byRecord, noGen)

	genAttrs := byRecord[withGen]
	assert.Equal(t, sess.SessionID, genAttrs["session_id"])
	assert.Equal(t, "stt-model", genAttrs["model"])
	assert.Equal(t, string(session.SpeechToText), genAttrs["direction"])
	reqAt, ok := genAttrs["requested_at"].(time.Time)
	require.True(t, ok, "requested_at must be logged as a time.Time, got %T", genAttrs["requested_at"])
	assert.WithinDuration(t, old, reqAt, time.Second)
	assert.Equal(t, gen, genAttrs["generation_id"])

	noGenAttrs := byRecord[noGen]
	assert.Equal(t, sess.SessionID, noGenAttrs["session_id"])
	assert.Equal(t, "tts-model", noGenAttrs["model"])
	assert.Equal(t, string(session.TextToSpeech), noGenAttrs["direction"])
	assert.NotContains(t, noGenAttrs, "generation_id", "a missing generation id must be omitted, not logged empty")

	assert.NotNil(t, speechCostFlaggedAt(t, ctx, db, withGen))
	assert.NotNil(t, speechCostFlaggedAt(t, ctx, db, noGen))

	res, err = (&Activities{Store: store}).RunSpeechCostCheck(ctx)
	require.NoError(t, err)
	assert.Zero(t, res.Flagged, "repeated runs must not re-flag already-warned records")
	assert.Len(t, warnings(), 2)

	restarted := session.New(db.Pool, nil)
	res, err = (&Activities{Store: restarted}).RunSpeechCostCheck(ctx)
	require.NoError(t, err)
	assert.Zero(t, res.Flagged, "a worker restart must not re-flag already-warned records")
	assert.Len(t, warnings(), 2)

	raced := speechCostSeedUsage(t, ctx, store, db, sess.SessionID, session.SpeechToText, "stt-model", old.Add(2*time.Minute), nil, nil)
	stores := []*session.Store{session.New(db.Pool, nil), session.New(db.Pool, nil)}
	results := make([]SpeechCostCheckResult, 2)
	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i, s := range stores {
		wg.Add(1)
		go func(i int, s *session.Store) {
			defer wg.Done()
			results[i], errs[i] = (&Activities{Store: s}).RunSpeechCostCheck(ctx)
		}(i, s)
	}
	wg.Wait()
	require.NoError(t, errs[0])
	require.NoError(t, errs[1])
	assert.Equal(t, 1, results[0].Flagged+results[1].Flagged, "concurrent workers must split the single raced record")

	recs = warnings()
	require.Len(t, recs, 3)
	racedWarnings := 0
	for _, r := range recs {
		if speechCostRecordAttrs(r)["record_id"] == raced {
			racedWarnings++
			assert.Equal(t, SpeechCostUnknownMessage, r.Message)
		}
	}
	assert.Equal(t, 1, racedWarnings, "the raced record must be logged exactly once across both workers")
	assert.NotNil(t, speechCostFlaggedAt(t, ctx, db, raced))
}

func TestRunSpeechCostCheck_IgnoresYoungAndPricedRecords(t *testing.T) {
	ctx := context.Background()
	store, db := newTestStore(t)
	sess := speechCostSession(t, ctx, store)
	old := time.Now().Add(-25 * time.Hour).UTC()
	young := time.Now().Add(-time.Hour).UTC()
	almostOld := time.Now().Add(-23*time.Hour - 55*time.Minute).UTC()

	youngID := speechCostSeedUsage(t, ctx, store, db, sess.SessionID, session.SpeechToText, "m", young, nil, nil)
	almostID := speechCostSeedUsage(t, ctx, store, db, sess.SessionID, session.SpeechToText, "m", almostOld, nil, nil)
	nonZeroCost := 0.25
	pricedID := speechCostSeedUsage(t, ctx, store, db, sess.SessionID, session.SpeechToText, "m", old, nil, &nonZeroCost)
	zeroCost := 0.0
	zeroPricedID := speechCostSeedUsage(t, ctx, store, db, sess.SessionID, session.SpeechToText, "m", old, nil, &zeroCost)
	control := speechCostSeedUsage(t, ctx, store, db, sess.SessionID, session.SpeechToText, "m", old.Add(time.Minute), nil, nil)

	warnings := captureWarnings(t)
	res, err := (&Activities{Store: store}).RunSpeechCostCheck(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, res.Flagged)

	recs := warnings()
	require.Len(t, recs, 1)
	assert.Equal(t, control, speechCostRecordAttrs(recs[0])["record_id"])

	for _, id := range []uuid.UUID{youngID, almostID, pricedID, zeroPricedID} {
		assert.Nil(t, speechCostFlaggedAt(t, ctx, db, id), "record %s is under 24h old or has a cost and must not be flagged", id)
	}
	assert.NotNil(t, speechCostFlaggedAt(t, ctx, db, control))
}

func TestRunSpeechCostCheck_ReportsMoreThanOneBatchInOneRun(t *testing.T) {
	ctx := context.Background()
	store, db := newTestStore(t)
	sess := speechCostSession(t, ctx, store)
	old := time.Now().Add(-25 * time.Hour).UTC()

	total := SpeechCostBatchSize + 5
	want := make(map[uuid.UUID]bool, total)
	for i := 0; i < total; i++ {
		at := old.Add(time.Duration(i) * time.Second)
		id := speechCostSeedUsage(t, ctx, store, db, sess.SessionID, session.SpeechToText, "batch-model", at, nil, nil)
		want[id] = true
	}

	warnings := captureWarnings(t)
	res, err := (&Activities{Store: store}).RunSpeechCostCheck(ctx)
	require.NoError(t, err)
	assert.Equal(t, total, res.Flagged, "one run must work through every batch")

	recs := warnings()
	require.Len(t, recs, total)
	got := make(map[uuid.UUID]int, total)
	for _, r := range recs {
		assert.Equal(t, SpeechCostUnknownMessage, r.Message)
		id, ok := speechCostRecordAttrs(r)["record_id"].(uuid.UUID)
		require.True(t, ok, "record_id must be logged as a uuid, got %T", id)
		got[id]++
	}
	for id := range want {
		assert.Equal(t, 1, got[id], "record %s must be reported exactly once", id)
	}
}
