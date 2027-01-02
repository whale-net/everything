package components

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/whale-net/everything/whagent_net/events"
)

func renderReplyPlayerTranscript(t *testing.T, evs []TranscriptEventView) string {
	t.Helper()
	var buf bytes.Buffer
	if err := TranscriptList(evs).Render(context.Background(), &buf); err != nil {
		t.Fatalf("TranscriptList render failed: %v", err)
	}
	return buf.String()
}

func renderReplyPlayerSessionDetail(t *testing.T, isOwner bool, state string, evs []TranscriptEventView) string {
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
		Events:  evs,
		IsOwner: isOwner,
	}
	if err := SessionDetail(data).Render(context.Background(), &buf); err != nil {
		t.Fatalf("SessionDetail render failed: %v", err)
	}
	return buf.String()
}

func TestReplyPlayControlPresentOnSpeakableReplies(t *testing.T) {
	cases := []struct {
		name    string
		eventID string
		ev      TranscriptEventView
	}{
		{
			name:    "text reply",
			eventID: "e-text",
			ev: TranscriptEventView{
				EventID: "e-text",
				Seq:     1,
				Type:    events.EventTypeAssistantMessage,
				Payload: []byte(`{"role":"assistant","content":"Hello there."}`),
			},
		},
		{
			name:    "tool-loop message with text",
			eventID: "e-loop",
			ev: TranscriptEventView{
				EventID: "e-loop",
				Seq:     2,
				Type:    events.EventTypeAssistantMessage + ":1",
				Payload: []byte(`{"role":"assistant","content":"Checking the files."}`),
			},
		},
		{
			name:    "accepted typed JSON result",
			eventID: "e-json",
			ev: TranscriptEventView{
				EventID: "e-json",
				Seq:     3,
				Type:    events.EventTypeAssistantMessage,
				Payload: []byte(`{"role":"assistant","content":"","response_outcome":{"accepted_json":"{\"ok\":true}"}}`),
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := renderReplyPlayerTranscript(t, []TranscriptEventView{tc.ev})
			for _, want := range []string{
				`data-reply-play`,
				`data-reply-event-id="` + tc.eventID + `"`,
				`type="button"`,
				`aria-label="Read this reply aloud"`,
				`title="Read this reply aloud"`,
				`min-h-11`,
				`data-reply-label`,
				`Read aloud`,
			} {
				if !strings.Contains(body, want) {
					t.Errorf("reply play control missing %q: %s", want, body)
				}
			}
		})
	}
}

func TestReplyPlayControlAbsentOnUnspeakableRows(t *testing.T) {
	cases := []struct {
		name string
		ev   TranscriptEventView
	}{
		{
			name: "tool-loop message with only tool calls",
			ev: TranscriptEventView{
				EventID: "e-loop-tools",
				Seq:     1,
				Type:    events.EventTypeAssistantMessage + ":0",
				Payload: []byte(`{"role":"assistant","tool_calls":[{"name":"search","arguments":"{}"}]}`),
			},
		},
		{
			name: "bare assistant message with only tool calls",
			ev: TranscriptEventView{
				EventID: "e-assistant-tools",
				Seq:     2,
				Type:    events.EventTypeAssistantMessage,
				Payload: []byte(`{"role":"assistant","tool_calls":[{"name":"search","arguments":"{}"}]}`),
			},
		},
		{
			name: "user message",
			ev: TranscriptEventView{
				EventID: "e-user",
				Seq:     3,
				Type:    events.EventTypeUserMessage,
				Payload: []byte(`{"role":"user","content":"Please look this up."}`),
			},
		},
		{
			name: "tool result row",
			ev: TranscriptEventView{
				EventID: "e-tool-result",
				Seq:     4,
				Type:    "tool_result:0",
				Payload: []byte(`{"name":"search","content":"found it"}`),
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := renderReplyPlayerTranscript(t, []TranscriptEventView{tc.ev})
			if strings.Contains(body, `data-reply-play`) {
				t.Errorf("unspeakable row must not render a play control: %s", body)
			}
		})
	}
}

func TestReplyPlayerBlockedSoundTap(t *testing.T) {
	body := renderReplyPlayerSessionDetail(t, true, "running", []TranscriptEventView{{
		EventID: "e-text",
		Seq:     1,
		Type:    events.EventTypeAssistantMessage,
		Payload: []byte(`{"role":"assistant","content":"Hello there."}`),
	}})

	for _, want := range []string{
		`data-reply-blocked`,
		`Your browser blocked sound`,
		`role="alert"`,
		`data-reply-blocked-play`,
		`type="button"`,
		`Play waiting replies`,
		`btn btn-primary`,
		`min-h-11`,
		`min-w-11`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("blocked-sound tap region missing %q", want)
		}
	}

	blockedAt := strings.Index(body, `data-reply-blocked`)
	if blockedAt < 0 {
		t.Fatalf("blocked-sound region missing")
	}
	tagEnd := strings.Index(body[blockedAt:], ">")
	if tagEnd < 0 {
		t.Fatalf("blocked-sound region tag is not closed")
	}
	if !strings.Contains(body[blockedAt:blockedAt+tagEnd], "hidden") {
		t.Errorf("blocked-sound region must start hidden: %q", body[blockedAt:blockedAt+tagEnd])
	}

	statusAt := strings.Index(body, `id="reply-player-status"`)
	templateAt := strings.Index(body, `data-reply-failure-template`)
	if statusAt < 0 || statusAt >= blockedAt {
		t.Errorf("blocked-sound region must render inside #reply-player-status: status=%d blocked=%d", statusAt, blockedAt)
	}
	if templateAt >= 0 && templateAt <= blockedAt {
		t.Errorf("blocked-sound region must render before the failure template: blocked=%d template=%d", blockedAt, templateAt)
	}
	transcriptAt := strings.Index(body, `id="transcript"`)
	replyPlayerAt := strings.Index(body, `id="reply-player"`)
	if transcriptAt >= 0 && replyPlayerAt >= 0 && !(transcriptAt < replyPlayerAt && replyPlayerAt < blockedAt) {
		t.Errorf("blocked-sound region must render outside #transcript: transcript=%d player=%d blocked=%d", transcriptAt, replyPlayerAt, blockedAt)
	}
}

func replyPlayerDivBalanceBetween(t *testing.T, body, startMarker, endMarker string) int {
	t.Helper()
	start := strings.Index(body, startMarker)
	if start < 0 {
		t.Fatalf("start marker %q missing", startMarker)
	}
	end := strings.Index(body[start:], endMarker)
	if end < 0 {
		t.Fatalf("end marker %q missing after %q", endMarker, startMarker)
	}
	segment := body[start : start+end]
	return strings.Count(segment, "<div") - strings.Count(segment, "</div>")
}

func TestReplyPlayerMountedOutsideTranscriptForEveryViewerAndEndedSession(t *testing.T) {
	evs := []TranscriptEventView{{
		EventID: "e-text",
		Seq:     1,
		Type:    events.EventTypeAssistantMessage,
		Payload: []byte(`{"role":"assistant","content":"Hello there."}`),
	}}

	cases := []struct {
		name    string
		isOwner bool
		state   string
	}{
		{name: "non-owner reader", isOwner: false, state: "running"},
		{name: "owner on ended session", isOwner: true, state: "done"},
		{name: "non-owner on ended session", isOwner: false, state: "stopped"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := renderReplyPlayerSessionDetail(t, tc.isOwner, tc.state, evs)
			for _, want := range []string{
				`id="reply-player"`,
				`data-reply-player`,
				`data-voice-session="sess-1"`,
				`id="reply-audio"`,
				`data-reply-audio`,
				`role="status"`,
				`aria-live="polite"`,
				`data-reply-player-message`,
				`/static/voice/player.js`,
				`createPlayer`,
				`data-reply-play`,
				`data-reply-event-id="e-text"`,
			} {
				if !strings.Contains(body, want) {
					t.Errorf("SessionDetail missing %q: %s", want, body)
				}
			}

			hasComposerSlot := strings.Contains(body, `id="composer-slot"`)
			if tc.isOwner && !hasComposerSlot {
				t.Errorf("owner session expected composer-slot")
			}
			if !tc.isOwner && hasComposerSlot {
				t.Errorf("expected no composer-slot for %s", tc.name)
			}

			if balance := replyPlayerDivBalanceBetween(t, body, `id="transcript"`, `id="reply-player"`); balance != 0 {
				t.Errorf("reply-player must render outside #transcript, div balance = %d", balance)
			}
			if strings.Contains(body, `id="composer-slot"`) {
				if balance := replyPlayerDivBalanceBetween(t, body, `id="reply-player"`, `id="composer-slot"`); balance != 0 {
					t.Errorf("reply-player must render outside #composer-slot, div balance = %d", balance)
				}
			}
		})
	}
}

func TestReplyPlayerFailureTemplate(t *testing.T) {
	body := renderReplyPlayerSessionDetail(t, true, "running", []TranscriptEventView{{
		EventID: "e-text",
		Seq:     1,
		Type:    events.EventTypeAssistantMessage,
		Payload: []byte(`{"role":"assistant","content":"Hello there."}`),
	}})

	for _, want := range []string{
		`<template id="reply-player-failure-template" data-reply-failure-template>`,
		`data-reply-failure`,
		`role="alert"`,
		`data-reply-failure-message`,
		`Could not be read aloud`,
		`data-reply-failure-detail`,
		`hidden`,
		`data-reply-retry`,
		`type="button"`,
		`Retry`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("reply failure template missing %q", want)
		}
	}

	templateAt := strings.Index(body, `data-reply-failure-template`)
	playerAt := strings.Index(body, `id="reply-player"`)
	scriptAt := strings.Index(body, `/static/voice/player.js`)
	if playerAt < 0 || templateAt < 0 || scriptAt < 0 {
		t.Fatalf("expected reply player, failure template and module script in body")
	}
	if !(playerAt < templateAt && templateAt < scriptAt) {
		t.Errorf("failure template must render inside #reply-player before the player script: player=%d template=%d script=%d", playerAt, templateAt, scriptAt)
	}
	if transcriptAt := strings.Index(body, `id="transcript"`); transcriptAt >= 0 && templateAt < transcriptAt {
		t.Errorf("failure template must sit outside #transcript: transcript=%d template=%d", transcriptAt, templateAt)
	}
}
