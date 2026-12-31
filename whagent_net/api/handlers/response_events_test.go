package handlers

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/whagent_net/events"
	pb "github.com/whale-net/everything/whagent_net/protos"
)

func TestTranscriptEventToProto_ResponseProgress(t *testing.T) {
	payload, err := (events.ResponseProgress{Attempt: 2, AttemptLimit: 3}).MarshalPayload()
	require.NoError(t, err)

	got := transcriptEventToProto(events.Event{
		EventID: uuid.New(),
		Type:    events.ResponseProgressEventType(2),
		Payload: payload,
	})
	require.NotNil(t, got.GetResponseProgress())
	assert.Equal(t, int32(2), got.GetResponseProgress().GetAttempt())
	assert.Equal(t, int32(3), got.GetResponseProgress().GetAttemptLimit())
	assert.Nil(t, got.GetResponseOutcome())
}

func TestTranscriptEventToProto_ResponseOutcomeFailure(t *testing.T) {
	payload, err := events.ExhaustedResponseOutcome(3, 3, "root", "malformed json").MarshalPayload()
	require.NoError(t, err)

	got := transcriptEventToProto(events.Event{
		EventID: uuid.New(),
		Type:    events.EventTypeResponseOutcome,
		Payload: payload,
	})
	assert.Nil(t, got.GetResponseProgress())
	outcome := got.GetResponseOutcome()
	require.NotNil(t, outcome)
	failure := outcome.GetFailure()
	require.NotNil(t, failure)
	assert.Equal(t, events.ResponseValidationExhaustedCode, failure.GetCode())
	assert.Equal(t, int32(3), failure.GetAttemptsUsed())
	assert.Equal(t, int32(3), failure.GetAttemptLimit())
	assert.Equal(t, "root", failure.GetPath())
	assert.Equal(t, "malformed json", failure.GetReason())
}

func TestTranscriptEventToProto_AcceptedOutcomeOnSingleAssistantAnswer(t *testing.T) {
	message := json.RawMessage(`{"role":"assistant","content":"{\"ok\":true}"}`)
	payload, err := events.AttachResponseOutcome(message, events.AcceptedResponseOutcome(`{"ok":true}`))
	require.NoError(t, err)

	got := transcriptEventToProto(events.Event{
		EventID: uuid.New(),
		Type:    events.EventTypeAssistantMessage,
		Payload: payload,
	})
	outcome := got.GetResponseOutcome()
	require.NotNil(t, outcome)
	assert.Equal(t, `{"ok":true}`, outcome.GetAcceptedJson())
}

func TestTranscriptEventToProto_OrdinaryAssistantMessageUnchanged(t *testing.T) {
	got := transcriptEventToProto(events.Event{
		EventID: uuid.New(),
		Type:    events.EventTypeAssistantMessage,
		Payload: json.RawMessage(`{"role":"assistant","content":"hello"}`),
	})
	assert.Nil(t, got.GetResponseOutcome())
	assert.Nil(t, got.GetResponseProgress())
}

func TestTranscriptEventToProto_MalformedResponsePayloadIsWithheld(t *testing.T) {
	got := transcriptEventToProto(events.Event{
		EventID: uuid.New(),
		Type:    events.EventTypeResponseOutcome,
		Payload: json.RawMessage(`{"failure":{"code":"x"}}`),
	})
	assert.Nil(t, got.GetResponseProgress())
	assert.Nil(t, got.GetResponseOutcome(), "malformed outcome is withheld, never surfaced")
	assert.NotNil(t, got)
}

func TestTranscriptEventToProto_AttemptLimitBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name    string
		attempt int32
		limit   int32
		valid   bool
	}{
		{name: "lower bound", attempt: 1, limit: 1, valid: true},
		{name: "upper bound", attempt: 10, limit: 10, valid: true},
		{name: "limit zero", attempt: 1, limit: 0, valid: false},
		{name: "limit eleven", attempt: 1, limit: 11, valid: false},
		{name: "attempt exceeds limit", attempt: 4, limit: 3, valid: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload, err := (events.ResponseProgress{Attempt: tc.attempt, AttemptLimit: tc.limit}).MarshalPayload()
			if !tc.valid {
				require.Error(t, err)
				got := transcriptEventToProto(events.Event{
					EventID: uuid.New(),
					Type:    events.ResponseProgressEventType(tc.attempt),
					Payload: json.RawMessage(`{"attempt":99,"attempt_limit":99}`),
				})
				assert.Nil(t, got.GetResponseProgress())
				assert.Nil(t, got.GetResponseOutcome())
				return
			}
			require.NoError(t, err)
			got := transcriptEventToProto(events.Event{
				EventID: uuid.New(),
				Type:    events.ResponseProgressEventType(tc.attempt),
				Payload: payload,
			})
			require.NotNil(t, got.GetResponseProgress())
			assert.Equal(t, tc.attempt, got.GetResponseProgress().GetAttempt())
			assert.Equal(t, tc.limit, got.GetResponseProgress().GetAttemptLimit())
		})
	}
}

func TestTranscriptEventToProto_RejectedValueCanaryNeverSurfaced(t *testing.T) {
	canary := "rejected-candidate-canary-value"
	for _, tc := range []struct {
		name    string
		typ     string
		payload string
	}{
		{
			name:    "malformed outcome carrying canary",
			typ:     events.EventTypeResponseOutcome,
			payload: `{"failure":{"code":"x","attempts_used":1,"attempt_limit":1,"path":"root","reason":"` + canary + `"},"accepted_json":"` + canary + `"}`,
		},
		{
			name:    "malformed progress carrying canary",
			typ:     events.ResponseProgressEventType(1),
			payload: `{"attempt":1,"attempt_limit":3,"candidate":"` + canary + `"}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := transcriptEventToProto(events.Event{
				EventID: uuid.New(),
				Type:    tc.typ,
				Payload: json.RawMessage(tc.payload),
			})
			assert.Nil(t, got.GetResponseOutcome(), "malformed failure must be withheld")
			assert.NotContains(t, got.GetResponseOutcome().String(), canary)
		})
	}
}

func TestTranscriptEventToProto_LiveAndReplayAreIdentical(t *testing.T) {
	for _, outcome := range []events.ResponseOutcome{
		events.AcceptedResponseOutcome(`{"ok":true}`),
		events.ExhaustedResponseOutcome(2, 3, "root", "malformed json"),
	} {
		payload, err := outcome.MarshalPayload()
		require.NoError(t, err)
		ev := events.Event{EventID: uuid.New(), Seq: 7, Turn: 1, Type: events.EventTypeResponseOutcome, Payload: payload}
		if outcome.IsAccepted() {
			ev.Type = events.EventTypeAssistantMessage
			ev.Payload, err = json.Marshal(map[string]any{
				"role":             "assistant",
				"content":          *outcome.AcceptedJSON,
				"response_outcome": outcome,
			})
			require.NoError(t, err)
		}
		live := transcriptEventToProto(ev)
		replay := transcriptEventToProto(ev)
		assert.Equal(t, live.GetResponseOutcome(), replay.GetResponseOutcome())
		assert.Equal(t, live.GetResponseProgress(), replay.GetResponseProgress())
		assert.Equal(t, live.GetType(), replay.GetType())
		assert.Equal(t, live.GetSeq(), replay.GetSeq())
	}
}

func TestTranscriptEventToProto_DuplicateResponseEventIdentityDeduped(t *testing.T) {
	payload, err := events.ExhaustedResponseOutcome(1, 1, "root", "malformed json").MarshalPayload()
	require.NoError(t, err)
	ev := events.Event{
		EventID: uuid.New(),
		Seq:     4,
		Turn:    1,
		Type:    events.EventTypeResponseOutcome,
		Payload: payload,
	}

	seq := newEventSequencer(1)
	for _, s := range []int64{1, 2, 3} {
		out := seq.Feed(events.Event{EventID: uuid.New(), Seq: s})
		require.Len(t, out, 1)
	}
	first := seq.Feed(ev)
	require.Len(t, first, 1)
	second := seq.Feed(ev)
	assert.Empty(t, second, "a repeated response event never publishes twice")

	pbEvents := make([]*pb.TranscriptEvent, len(first))
	for i, e := range first {
		pbEvents[i] = transcriptEventToProto(e)
	}
	require.Len(t, pbEvents, 1)
	assert.Equal(t, events.ResponseValidationExhaustedCode, pbEvents[0].GetResponseOutcome().GetFailure().GetCode())
}
