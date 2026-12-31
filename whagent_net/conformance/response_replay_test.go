package conformance

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/whagent_net/events"
	"github.com/whale-net/everything/whagent_net/responsecontract"
)

const replayCanary = "rejected-candidate-canary-value-9f3c2a"

func replayOutcomeEvent(t *testing.T, eventType string, payload json.RawMessage) events.ResponseOutcome {
	t.Helper()
	_, outcome, ok := events.ResponseEventPayload(eventType, payload)
	require.True(t, ok, "payload must decode on first replay read")
	require.NotNil(t, outcome)
	return *outcome
}

func assertNoCanary(t *testing.T, label string, data []byte) {
	t.Helper()
	assert.NotContains(t, string(data), replayCanary, "%s leaked rejected candidate content", label)
}

func TestResponseReplay_AcceptedOutcomeIdenticalAcrossReconnect(t *testing.T) {
	accepted := `{"answer":"ok","count":2}`
	messagePayload, err := json.Marshal(map[string]any{
		"role": "assistant", "content": accepted,
	})
	require.NoError(t, err)
	payload, err := events.AttachResponseOutcome(messagePayload, events.AcceptedResponseOutcome(accepted))
	require.NoError(t, err)
	assertNoCanary(t, "accepted outcome payload", payload)

	eventType := events.EventTypeAssistantMessage
	first := replayOutcomeEvent(t, eventType, payload)
	require.NotNil(t, first.AcceptedJSON)
	assert.Equal(t, accepted, *first.AcceptedJSON)
	assert.Nil(t, first.Failure)

	// Reconnecting replays the stored bytes; repeated reads are identical and
	// never require rerunning or mutating the stored event.
	for round := 0; round < 5; round++ {
		copied := json.RawMessage(append([]byte(nil), payload...))
		replayed := replayOutcomeEvent(t, eventType, copied)
		require.NotNil(t, replayed.AcceptedJSON)
		assert.Equal(t, *first.AcceptedJSON, *replayed.AcceptedJSON)
		assert.Equal(t, first.Failure, replayed.Failure)
		if round > 0 {
			assert.Equal(t, payload, copied)
		}
	}

	// The accepted answer is still readable as ordinary assistant content.
	_, outcome, ok := events.ResponseEventPayload(eventType, payload)
	require.True(t, ok)
	require.NotNil(t, outcome)
	raw, err := json.Marshal(outcome)
	require.NoError(t, err)
	assertNoCanary(t, "replayed accepted outcome", raw)
}

func TestResponseReplay_ExhaustedOutcomeIdenticalAcrossReconnect(t *testing.T) {
	failure := events.ExhaustedResponseOutcome(3, 3, "root", "malformed JSON")
	payload, err := failure.MarshalPayload()
	require.NoError(t, err)
	assertNoCanary(t, "failure payload", payload)
	assert.True(t, strings.Contains(string(payload), events.ResponseValidationExhaustedCode))

	eventType := events.EventTypeResponseOutcome
	first := replayOutcomeEvent(t, eventType, payload)
	require.Nil(t, first.AcceptedJSON)
	require.NotNil(t, first.Failure)
	assert.Equal(t, events.ResponseValidationExhaustedCode, first.Failure.Code)
	assert.Equal(t, int32(3), first.Failure.AttemptsUsed)
	assert.Equal(t, int32(3), first.Failure.AttemptLimit)
	assert.Equal(t, "root", first.Failure.Path)
	assert.Equal(t, "malformed JSON", first.Failure.Reason)

	for round := 0; round < 5; round++ {
		copied := json.RawMessage(append([]byte(nil), payload...))
		replayed := replayOutcomeEvent(t, eventType, copied)
		require.NotNil(t, replayed.Failure)
		require.Nil(t, replayed.AcceptedJSON)
		assert.Equal(t, *first.Failure, *replayed.Failure)
		raw, err := json.Marshal(replayed)
		require.NoError(t, err)
		assertNoCanary(t, "replayed failure outcome", raw)
	}
}

func TestResponseReplay_ProgressEventsSafeIdempotentAndAttemptBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name    string
		attempt int32
		limit   int32
		valid   bool
	}{
		{"lower_bound", 1, 1, true},
		{"upper_bound", 10, 10, true},
		{"limit_zero", 1, 0, false},
		{"limit_eleven", 1, 11, false},
		{"attempt_zero", 0, 3, false},
		{"attempt_exceeds_limit", 4, 3, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			progress := events.ResponseProgress{Attempt: tc.attempt, AttemptLimit: tc.limit}
			payload, err := progress.MarshalPayload()
			if !tc.valid {
				assert.Error(t, err)
				return
			}
			require.NoError(t, err)
			typeName := events.ResponseProgressEventType(tc.attempt)
			parsedAttempt, ok := events.ParseResponseProgressEventType(typeName)
			require.True(t, ok)
			assert.Equal(t, tc.attempt, parsedAttempt)
			progressPayload, outcome, ok := events.ResponseEventPayload(typeName, payload)
			require.True(t, ok)
			require.NotNil(t, progressPayload)
			assert.Nil(t, outcome)
			assert.Equal(t, tc.attempt, progressPayload.Attempt)
			assert.Equal(t, tc.limit, progressPayload.AttemptLimit)
			assertNoCanary(t, "progress payload", payload)
		})
	}
}

func TestResponseReplay_CanaryAbsentFromHistoryStreamAndLogSurfaces(t *testing.T) {
	fixture := loadResponseFixture(t)
	require.NotEmpty(t, fixture.Canary)
	schemas := fixtureSchemas()

	// Drive every invalid fixture candidate that contains the real canary
	// through validation and every replay/stream payload surface.
	canaryCases := 0
	for _, tc := range fixture.CandidateCases {
		if tc.Valid || !strings.Contains(tc.Input, fixture.Canary) {
			continue
		}
		canaryCases++
		schema, ok := schemas[tc.Schema]
		require.True(t, ok, "unknown schema %q", tc.Schema)
		_, violation := responsecontract.ValidateCandidate(schema, tc.Input)
		require.NotNil(t, violation, "case %s should be rejected", tc.Name)
		assert.NotContains(t, violation.Error(), fixture.Canary)

		failure := events.ExhaustedResponseOutcome(3, 3, violation.Path, violation.Reason)
		failurePayload, err := failure.MarshalPayload()
		require.NoError(t, err)
		assertNoCanary(t, "failure event payload", failurePayload)

		// History: stored event bytes and ResponseEventPayload parse.
		_, parsedOutcome, ok := events.ResponseEventPayload(events.EventTypeResponseOutcome, failurePayload)
		require.True(t, ok)
		require.NotNil(t, parsedOutcome)
		rawOutcome, err := json.Marshal(parsedOutcome)
		require.NoError(t, err)
		assertNoCanary(t, "history outcome JSON", rawOutcome)

		// Stream: the same event must serialize identically when read live
		// and when reconnected.
		for round := 0; round < 2; round++ {
			_, again, ok := events.ResponseEventPayload(events.EventTypeResponseOutcome, append([]byte(nil), failurePayload...))
			require.True(t, ok)
			assert.Equal(t, *parsedOutcome, *again)
			streamJSON, err := json.Marshal(again)
			require.NoError(t, err)
			assertNoCanary(t, "stream outcome JSON", streamJSON)
		}

		// Logs/diagnostic error strings are built only from violation path /
		// reason and outcome fields, never from the rejected input.
		for _, diagnostic := range []string{
			violation.Path, violation.Reason, failure.Failure.Path, failure.Failure.Reason,
		} {
			assert.NotContains(t, diagnostic, fixture.Canary)
		}
	}
	require.Greater(t, canaryCases, 0, "fixture had no rejected candidate containing canary %q", fixture.Canary)

	// Accepted payload never contains any rejected candidate content either.
	valid := `{"ok":true}`
	message, err := json.Marshal(map[string]any{"role": "assistant", "content": valid})
	require.NoError(t, err)
	payload, err := events.AttachResponseOutcome(message, events.AcceptedResponseOutcome(valid))
	require.NoError(t, err)
	assertNoCanary(t, "accepted history payload", payload)
}

func TestResponseReplay_FailureDiagnosticsDoNotEchoRejectedValues(t *testing.T) {
	schemas := fixtureSchemas()
	schema := schemas["string_enum"]
	candidate := `"` + replayCanary + `"`
	_, violation := responsecontract.ValidateCandidate(schema, candidate)
	require.NotNil(t, violation)
	assert.NotContains(t, violation.Error(), replayCanary)
	assert.NotContains(t, violation.Reason, replayCanary)
	assert.NotContains(t, violation.Path, replayCanary)

	// A structured failure built from the diagnostic is safe in committed
	// history and on every replay surface.
	failure := events.ExhaustedResponseOutcome(3, 3, violation.Path, violation.Reason)
	payload, err := failure.MarshalPayload()
	require.NoError(t, err)
	assertNoCanary(t, "structured exhaustion failure", payload)

	// Accepted outcomes built from malformed values never carry raw candidate
	// content either; accepted_json is only the validated JSON value.
	accepted := `{"known":"ok"}`
	message, err := json.Marshal(map[string]any{"role": "assistant", "content": accepted})
	require.NoError(t, err)
	embedded, err := events.AttachResponseOutcome(message, events.AcceptedResponseOutcome(accepted))
	require.NoError(t, err)
	assertNoCanary(t, "accepted embedded outcome", embedded)
}
