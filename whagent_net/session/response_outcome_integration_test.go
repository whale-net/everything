//go:build integration

package session_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/whagent_net/events"
	"github.com/whale-net/everything/whagent_net/session"
)

func testResponseUsage() session.TurnUsage {
	return session.TurnUsage{
		Model:            "test-model",
		PromptTokens:     12,
		CompletionTokens: 8,
		CostUSD:          0.002,
	}
}

func TestStore_CommitResponseOutcome_AcceptedCommitsOneAssistantAnswer(t *testing.T) {
	ctx := context.Background()
	s, db := newStore(t)
	sess := createTestSession(t, ctx, s)
	assignNewAgent(t, ctx, s, sess, "response-contract-agent")

	accepted := events.AcceptedResponseOutcome(`{"ok":true,"count":2}`)
	params := session.CommitResponseOutcomeParams{
		SessionID: sess.SessionID,
		Turn:      1,
		Outcome:   accepted,
		Usage:     testResponseUsage(),
	}

	first, err := s.CommitResponseOutcome(ctx, params)
	require.NoError(t, err)
	assert.Equal(t, events.EventTypeAssistantMessage, first.Type)

	var payload struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	}
	require.NoError(t, json.Unmarshal(first.Payload, &payload))
	assert.Equal(t, "assistant", payload.Role)
	assert.Equal(t, `{"ok":true,"count":2}`, payload.Content)

	progress, outcome, ok := events.ResponseEventPayload(first.Type, first.Payload)
	require.True(t, ok)
	assert.Nil(t, progress)
	require.NotNil(t, outcome)
	require.NotNil(t, outcome.AcceptedJSON)
	assert.Equal(t, `{"ok":true,"count":2}`, *outcome.AcceptedJSON)
	assert.Nil(t, outcome.Failure)

	// Retrying the same terminal outcome must return the same event, not a
	// second answer event.
	second, err := s.CommitResponseOutcome(ctx, params)
	require.NoError(t, err)
	assert.Equal(t, first.EventID, second.EventID)
	assert.Equal(t, first.Seq, second.Seq)

	var assistantCount, outcomeCount int
	require.NoError(t, db.Pool.QueryRow(ctx, `
		SELECT count(*) FROM transcript_event
		WHERE session_id = $1 AND turn = 1 AND type = $2
	`, sess.SessionID, events.EventTypeAssistantMessage).Scan(&assistantCount))
	require.NoError(t, db.Pool.QueryRow(ctx, `
		SELECT count(*) FROM transcript_event
		WHERE session_id = $1 AND turn = 1 AND type = $2
	`, sess.SessionID, events.EventTypeResponseOutcome).Scan(&outcomeCount))
	assert.Equal(t, 1, assistantCount, "one accepted assistant answer")
	assert.Zero(t, outcomeCount, "no duplicate response_outcome answer event")

	got, err := s.Transcript().Read(ctx, sess.SessionID, 1, 100)
	require.NoError(t, err)
	require.Len(t, got, 1)
	progress, outcome, ok = events.ResponseEventPayload(got[0].Type, got[0].Payload)
	assert.True(t, ok)
	assert.Nil(t, progress)
	require.NotNil(t, outcome)
	assert.Equal(t, `{"ok":true,"count":2}`, *outcome.AcceptedJSON)
}

func TestStore_CommitResponseOutcome_ExhaustionCommitsNoAssistantAnswer(t *testing.T) {
	ctx := context.Background()
	s, db := newStore(t)
	sess := createTestSession(t, ctx, s)
	assignNewAgent(t, ctx, s, sess, "response-contract-agent")

	canary := "candidate-secret-canary-value"
	failure := events.ExhaustedResponseOutcome(3, 3, "root", "malformed json")
	params := session.CommitResponseOutcomeParams{
		SessionID: sess.SessionID,
		Turn:      1,
		Outcome:   failure,
		Usage:     testResponseUsage(),
	}

	first, err := s.CommitResponseOutcome(ctx, params)
	require.NoError(t, err)
	assert.Equal(t, events.EventTypeResponseOutcome, first.Type)
	assert.NotContains(t, string(first.Payload), canary)

	_, outcome, ok := events.ResponseEventPayload(first.Type, first.Payload)
	require.True(t, ok)
	require.NotNil(t, outcome)
	require.NotNil(t, outcome.Failure)
	assert.Equal(t, events.ResponseValidationExhaustedCode, outcome.Failure.Code)
	assert.Equal(t, int32(3), outcome.Failure.AttemptsUsed)
	assert.Equal(t, int32(3), outcome.Failure.AttemptLimit)
	assert.Equal(t, "root", outcome.Failure.Path)
	assert.Equal(t, "malformed json", outcome.Failure.Reason)
	assert.Nil(t, outcome.AcceptedJSON)

	second, err := s.CommitResponseOutcome(ctx, params)
	require.NoError(t, err)
	assert.Equal(t, first.EventID, second.EventID)
	assert.Equal(t, first.Seq, second.Seq)

	var assistantCount, outcomeCount int
	require.NoError(t, db.Pool.QueryRow(ctx, `
		SELECT count(*) FROM transcript_event
		WHERE session_id = $1 AND turn = 1 AND type = $2
	`, sess.SessionID, events.EventTypeAssistantMessage).Scan(&assistantCount))
	require.NoError(t, db.Pool.QueryRow(ctx, `
		SELECT count(*) FROM transcript_event
		WHERE session_id = $1 AND turn = 1 AND type = $2
	`, sess.SessionID, events.EventTypeResponseOutcome).Scan(&outcomeCount))
	assert.Zero(t, assistantCount, "failure publishes no assistant answer")
	assert.Equal(t, 1, outcomeCount)
}

func TestStore_RecordResponseProgress_SafeIdempotentAndOrdered(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	sess := createTestSession(t, ctx, s)

	p1 := events.ResponseProgress{Attempt: 1, AttemptLimit: 3}
	ev1, err := s.RecordResponseProgress(ctx, sess.SessionID, 1, p1)
	require.NoError(t, err)
	assert.Equal(t, events.ResponseProgressEventType(1), events.EventTypeResponseProgress+":1")
	assert.Equal(t, events.ResponseProgressEventType(1), ev1.Type)

	retry, err := s.RecordResponseProgress(ctx, sess.SessionID, 1, p1)
	require.NoError(t, err)
	assert.Equal(t, ev1.EventID, retry.EventID, "retrying the same attempt must not duplicate progress")
	assert.Equal(t, ev1.Seq, retry.Seq)

	p2 := events.ResponseProgress{Attempt: 2, AttemptLimit: 3}
	ev2, err := s.RecordResponseProgress(ctx, sess.SessionID, 1, p2)
	require.NoError(t, err)
	assert.Greater(t, ev2.Seq, ev1.Seq, "next attempt is a new progress event")

	progress, _, ok := events.ResponseEventPayload(ev2.Type, ev2.Payload)
	require.True(t, ok)
	require.NotNil(t, progress)
	assert.Equal(t, int32(2), progress.Attempt)
	assert.Equal(t, int32(3), progress.AttemptLimit)
	assert.NotContains(t, string(ev2.Payload), "secret")

	// Invalid progress is rejected before any write.
	_, err = s.RecordResponseProgress(ctx, sess.SessionID, 1, events.ResponseProgress{Attempt: 4, AttemptLimit: 3})
	require.Error(t, err)

	all, err := s.Transcript().Read(ctx, sess.SessionID, 1, 100)
	require.NoError(t, err)
	require.Len(t, all, 2)
}

func TestStore_RecordResponseProgress_RejectedAfterTerminalOutcome(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	sess := createTestSession(t, ctx, s)
	assignNewAgent(t, ctx, s, sess, "response-contract-agent")

	_, err := s.CommitResponseOutcome(ctx, session.CommitResponseOutcomeParams{
		SessionID: sess.SessionID,
		Turn:      1,
		Outcome:   events.ExhaustedResponseOutcome(1, 1, "root", "malformed json"),
		Usage:     testResponseUsage(),
	})
	require.NoError(t, err)

	_, err = s.RecordResponseProgress(ctx, sess.SessionID, 1, events.ResponseProgress{Attempt: 1, AttemptLimit: 1})
	require.Error(t, err, "no progress may be published after the terminal outcome")

	all, err := s.Transcript().Read(ctx, sess.SessionID, 1, 100)
	require.NoError(t, err)
	require.Len(t, all, 1)
}

func TestStore_CommitTurn_ResponseOutcomeDropsRejectedCandidatePayload(t *testing.T) {
	ctx := context.Background()
	s, db := newStore(t)
	sess := createTestSession(t, ctx, s)
	assignNewAgent(t, ctx, s, sess, "response-contract-agent")

	canary := "rejected-candidate-canary"
	accepted := events.AcceptedResponseOutcome(`{"ok":true}`)
	committed, err := s.CommitTurn(ctx, session.CommitTurnParams{
		SessionID:       sess.SessionID,
		Turn:            1,
		EventType:       events.EventTypeAssistantMessage,
		Payload:         json.RawMessage(`{"role":"assistant","content":"` + canary + `"}`),
		Usage:           testResponseUsage(),
		ResponseOutcome: &accepted,
	})
	require.NoError(t, err)
	assert.NotContains(t, string(committed.Payload), canary)

	var payload struct {
		Content string `json:"content"`
	}
	require.NoError(t, json.Unmarshal(committed.Payload, &payload))
	assert.Equal(t, `{"ok":true}`, payload.Content)

	var stored int
	require.NoError(t, db.Pool.QueryRow(ctx, `
		SELECT count(*) FROM transcript_event
		WHERE session_id = $1 AND turn = 1 AND payload::text LIKE '%' || $2 || '%'
	`, sess.SessionID, canary).Scan(&stored))
	assert.Zero(t, stored, "rejected candidate must never be persisted")
}

func TestStore_ResponseOutcome_ReplayDoesNotRegenerateEvents(t *testing.T) {
	ctx := context.Background()
	s, db := newStore(t)
	sess := createTestSession(t, ctx, s)
	assignNewAgent(t, ctx, s, sess, "response-contract-agent")

	committed, err := s.CommitResponseOutcome(ctx, session.CommitResponseOutcomeParams{
		SessionID: sess.SessionID,
		Turn:      1,
		Outcome:   events.ExhaustedResponseOutcome(3, 3, "root", "malformed json"),
		Usage:     testResponseUsage(),
	})
	require.NoError(t, err)

	// Retrying the same terminal outcome and reading the transcript twice
	// must return the identical event and never append a new row.
	retry, err := s.CommitResponseOutcome(ctx, session.CommitResponseOutcomeParams{
		SessionID: sess.SessionID,
		Turn:      1,
		Outcome:   events.ExhaustedResponseOutcome(3, 3, "root", "malformed json"),
		Usage:     testResponseUsage(),
	})
	require.NoError(t, err)
	assert.Equal(t, committed.EventID, retry.EventID)

	first, err := s.Transcript().Read(ctx, sess.SessionID, 1, 100)
	require.NoError(t, err)
	second, err := s.Transcript().Read(ctx, sess.SessionID, 1, 100)
	require.NoError(t, err)
	require.Len(t, first, 1)
	require.Len(t, second, 1)
	assert.Equal(t, first[0].EventID, second[0].EventID)
	assert.Equal(t, first[0].Seq, second[0].Seq)

	var rows int
	require.NoError(t, db.Pool.QueryRow(ctx, `
		SELECT count(*) FROM transcript_event WHERE session_id = $1 AND turn = 1
	`, sess.SessionID).Scan(&rows))
	assert.Equal(t, 1, rows)
}

func TestStore_ResponseOutcome_ArchivedReadMatchesLiveOutcome(t *testing.T) {
	ctx := context.Background()
	s, db := newStore(t)
	sess := createTestSession(t, ctx, s)
	assignNewAgent(t, ctx, s, sess, "response-contract-agent")

	committed, err := s.CommitResponseOutcome(ctx, session.CommitResponseOutcomeParams{
		SessionID: sess.SessionID,
		Turn:      1,
		Outcome:   events.ExhaustedResponseOutcome(2, 2, "root.value", "expected string"),
		Usage:     testResponseUsage(),
	})
	require.NoError(t, err)

	client := startArchiveMinIO(ctx, t)
	uploadArchiveObject(t, ctx, client, sess.SessionID, []events.Event{committed})
	err = s.Archive().Put(ctx, session.ArchiveIndex{
		SessionID:  sess.SessionID,
		S3Bucket:   archiveTestBucket,
		S3Key:      archiveObjectKey(sess.SessionID),
		EventCount: 1,
		MinSeq:     committed.Seq,
		MaxSeq:     committed.Seq,
	})
	require.NoError(t, err)
	deleteHotRows(t, ctx, db, sess.SessionID, -1)

	reader := session.New(db.Pool, nil, session.WithS3(client))
	got, err := reader.Transcript().Read(ctx, sess.SessionID, 1, archiveTestReadLimit)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, committed.EventID, got[0].EventID)
	assert.Equal(t, committed.Type, got[0].Type)
	_, outcome, ok := events.ResponseEventPayload(got[0].Type, got[0].Payload)
	require.True(t, ok)
	require.NotNil(t, outcome)
	require.NotNil(t, outcome.Failure)
	assert.Equal(t, "root.value", outcome.Failure.Path)
	assert.Equal(t, "expected string", outcome.Failure.Reason)
}
