package handlers

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/whale-net/everything/whagent_net/events"
)

// ReadTranscript and StreamEvents both map events through
// transcriptEventToProto, which must pass a response's sources on.
func TestTranscriptEventToProto_PayloadKeepsSources(t *testing.T) {
	payload := `{"role":"assistant","sources":[{"url":"https://a.example","title":"A"}]}`

	got := transcriptEventToProto(events.Event{Type: "assistant_message:0", Payload: json.RawMessage(payload)})

	assert.Equal(t, payload, string(got.GetPayload()))
}
