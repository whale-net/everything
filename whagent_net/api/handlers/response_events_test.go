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
