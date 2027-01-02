package components

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func renderVoiceMic(t *testing.T) string {
	t.Helper()
	var buf bytes.Buffer
	if err := VoiceMic().Render(context.Background(), &buf); err != nil {
		t.Fatalf("VoiceMic render: %v", err)
	}
	return buf.String()
}

func renderVoiceStatus(t *testing.T, sessionID string) string {
	t.Helper()
	var buf bytes.Buffer
	if err := VoiceStatus(sessionID).Render(context.Background(), &buf); err != nil {
		t.Fatalf("VoiceStatus render: %v", err)
	}
	return buf.String()
}

func renderOwnerVoiceControls(t *testing.T, state string) string {
	t.Helper()
	var buf bytes.Buffer
	err := OwnerControlsWithResponse("sess-1", state, "", TurnResponseControlsData{
		SessionID:      "sess-1",
		AgentID:        "",
		Mode:           "inherit",
		PreviewMode:    "inherit",
		PinnedDefault:  3,
		PreviewLimit:   3,
	}).Render(context.Background(), &buf)
	if err != nil {
		t.Fatalf("OwnerControlsWithResponse render: %v", err)
	}
	return buf.String()
}

func renderSessionDetailVoice(t *testing.T, isOwner bool, state string) string {
	t.Helper()
	var buf bytes.Buffer
	data := SessionDetailData{
		Layout: LayoutData{Title: "session"},
		Session: SessionView{
			SessionID: "sess-1",
			State:     state,
			OnBehalfOf: SubjectView{
				Iss:  "https://issuer.example",
				Sub:  "alice",
				Kind: "human",
			},
		},
		IsOwner: isOwner,
	}
	if err := SessionDetail(data).Render(context.Background(), &buf); err != nil {
		t.Fatalf("SessionDetail render: %v", err)
	}
	return buf.String()
}

func TestVoiceMicAndStatusAccessibilityMarkup(t *testing.T) {
	mic := renderVoiceMic(t)
	for _, want := range []string{
		`id="voice-mic-button"`,
		`data-voice-mic`,
		`type="button"`,
		`aria-label="Record a message"`,
		`title="Record a message"`,
		`min-h-11`,
		`min-w-11`,
	} {
		if !strings.Contains(mic, want) {
			t.Errorf("VoiceMic missing %q: %s", want, mic)
		}
	}

	status := renderVoiceStatus(t, "sess-1")
	for _, want := range []string{
		`id="voice-status"`,
		`data-voice-session="sess-1"`,
		`role="status"`,
		`aria-live="polite"`,
		`aria-atomic="true"`,
		`data-voice-message`,
		`data-voice-elapsed`,
		`data-voice-stop`,
		`aria-label="Stop recording"`,
		`data-voice-cancel`,
		`aria-label="Cancel recording"`,
		`min-h-11`,
		`/static/voice/recorder.js`,
		`createRecorder`,
		`/static/voice/level_source.js`,
		`createLevelSource`,
		`unlockAudioContext`,
		`new audioContextCtor()`,
		`context: audioContext`,
		`window.__whagentRecorder`,
		`Waiting for microphone permission...`,
		`Recording...`,
		`Transcribing...`,
		`addEventListener("click"`,
		`target.closest("[data-voice-mic]")`,
		`target.closest("[data-voice-stop]")`,
		`target.closest("[data-voice-cancel]")`,
		`htmx:afterSwap`,
		`pagehide`,
		`beforeunload`,
	} {
		if !strings.Contains(status, want) {
			t.Errorf("VoiceStatus missing %q", want)
		}
	}
	if strings.Count(status, `min-h-11`) < 2 {
		t.Errorf("VoiceStatus stop/cancel buttons need 44px touch targets: %s", status)
	}
}

func TestVoiceStatusRetryAndDiscardControls(t *testing.T) {
	status := renderVoiceStatus(t, "sess-1")
	for _, want := range []string{
		`data-voice-retry`,
		`aria-label="Retry transcription"`,
		`data-voice-discard`,
		`aria-label="Discard recording"`,
		`/static/voice/audio_store.js`,
		`openAudioStore`,
		`audioStore: audioStore`,
		`state.canRetry`,
		`target.closest("[data-voice-retry]")`,
		`target.closest("[data-voice-discard]")`,
		`recorder.retry()`,
		`recorder.discard()`,
	} {
		if !strings.Contains(status, want) {
			t.Errorf("VoiceStatus missing %q", want)
		}
	}
}

func TestVoiceStatusAutoSendToggle(t *testing.T) {
	status := renderVoiceStatus(t, "sess-1")
	for _, want := range []string{
		`data-voice-auto-send`,
		`type="checkbox"`,
		`class="toggle"`,
		`aria-label="Auto-send transcriptions"`,
		`Auto-send`,
		`/static/voice/voice_prefs.js`,
		`getPref("auto-send")`,
		`setPref("auto-send"`,
		`addEventListener("change"`,
	} {
		if !strings.Contains(status, want) {
			t.Errorf("VoiceStatus missing auto-send markup/wiring %q", want)
		}
	}

	body := renderOwnerVoiceControls(t, "running")
	formIndex := strings.Index(body, `id="turn-composer"`)
	formEndRel := strings.Index(body[formIndex:], `</form>`)
	autoSendIndex := strings.Index(body, `data-voice-auto-send`)
	if formIndex < 0 || formEndRel < 0 || autoSendIndex < 0 {
		t.Fatalf("missing composer form or auto-send toggle: %s", body)
	}
	if autoSendIndex < formIndex+formEndRel {
		t.Errorf("auto-send toggle must sit outside #turn-composer so a send does not reset it")
	}
}

func TestOwnerControlsPlaceVoiceStatusOutsideComposerForm(t *testing.T) {
	body := renderOwnerVoiceControls(t, "running")

	micIndex := strings.Index(body, `data-voice-mic`)
	formIndex := strings.Index(body, `id="turn-composer"`)
	statusIndex := strings.Index(body, `id="voice-status"`)
	if formIndex < 0 || statusIndex < 0 || micIndex < 0 {
		t.Fatalf("missing composer, mic, or status markup: %s", body)
	}
	formEndRel := strings.Index(body[formIndex:], `</form>`)
	if formEndRel < 0 {
		t.Fatalf("composer form is not closed: %s", body)
	}
	formEnd := formIndex + formEndRel
	if !(formIndex < micIndex && micIndex < formEnd) {
		t.Errorf("VoiceMic should sit inside the composer form")
	}
	if statusIndex < formEnd {
		t.Errorf("VoiceStatus must render outside #turn-composer so the form swap does not remove it")
	}
	if !strings.Contains(body, `name="input"`) || !strings.Contains(body, `aria-label="Send message"`) {
		t.Errorf("composer typing and send controls must stay present alongside voice controls")
	}
	if !strings.Contains(body, `Recording...`) || !strings.Contains(body, `Transcribing...`) {
		t.Errorf("recording and transcribing status text must be present")
	}
}

func TestOwnerControlsVoiceControlsOnlyForActiveSessions(t *testing.T) {
	for _, state := range []string{"running", "awaiting_input"} {
		t.Run(state, func(t *testing.T) {
			body := renderOwnerVoiceControls(t, state)
			if !strings.Contains(body, `data-voice-mic`) {
				t.Errorf("expected VoiceMic for %s", state)
			}
			if !strings.Contains(body, `id="voice-status"`) {
				t.Errorf("expected VoiceStatus for %s", state)
			}
		})
	}
	for _, state := range []string{"done", "stopped", "failed", "capped", "expired"} {
		t.Run(state, func(t *testing.T) {
			body := renderOwnerVoiceControls(t, state)
			if strings.Contains(body, `data-voice-mic`) || strings.Contains(body, `id="voice-mic-button"`) {
				t.Errorf("expected no VoiceMic for ended state %s", state)
			}
			if strings.Contains(body, `id="voice-status"`) {
				t.Errorf("expected no VoiceStatus for ended state %s", state)
			}
		})
	}
}

func TestSessionDetailVoiceControlsRespectOwnerAndEndedState(t *testing.T) {
	nonOwner := renderSessionDetailVoice(t, false, "running")
	if strings.Contains(nonOwner, `data-voice-mic`) || strings.Contains(nonOwner, `id="voice-mic-button"`) {
		t.Errorf("non-owner session page must not include the microphone button")
	}
	if strings.Contains(nonOwner, `id="voice-status"`) {
		t.Errorf("non-owner session page must not include the voice status region")
	}

	ownerRunning := renderSessionDetailVoice(t, true, "running")
	if !strings.Contains(ownerRunning, `data-voice-mic`) {
		t.Errorf("owner of an active session should see the microphone button")
	}
	if !strings.Contains(ownerRunning, `id="voice-status"`) {
		t.Errorf("owner of an active session should see the voice status region")
	}

	for _, state := range []string{"done", "stopped", "failed", "capped", "expired"} {
		ownerEnded := renderSessionDetailVoice(t, true, state)
		if strings.Contains(ownerEnded, `data-voice-mic`) || strings.Contains(ownerEnded, `id="voice-status"`) {
			t.Errorf("ended session %s must not show voice controls", state)
		}
	}
}
