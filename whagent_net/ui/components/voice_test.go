package components

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

// Scaffold rendering checks for the voice controls.
func TestVoiceComponentsRender(t *testing.T) {
	var mic bytes.Buffer
	if err := VoiceMic().Render(context.Background(), &mic); err != nil {
		t.Fatalf("VoiceMic render: %v", err)
	}
	if !strings.Contains(mic.String(), `id="voice-mic-button"`) {
		t.Fatalf("VoiceMic missing button id: %s", mic.String())
	}

	var status bytes.Buffer
	if err := VoiceStatus("sess-1").Render(context.Background(), &status); err != nil {
		t.Fatalf("VoiceStatus render: %v", err)
	}
	if !strings.Contains(status.String(), `id="voice-status"`) {
		t.Fatalf("VoiceStatus missing status region: %s", status.String())
	}
}
