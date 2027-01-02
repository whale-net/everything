package components

import (
	"strings"
	"testing"

	"github.com/whale-net/everything/whagent_net/events"
)

func TestReplyPlayerReadAloudToggleForEveryViewer(t *testing.T) {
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
		{name: "owner on running session", isOwner: true, state: "running"},
		{name: "non-owner reader", isOwner: false, state: "running"},
		{name: "owner on ended session", isOwner: true, state: "done"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := renderReplyPlayerSessionDetail(t, tc.isOwner, tc.state, evs)
			for _, want := range []string{
				`data-reply-read-aloud`,
				`type="checkbox"`,
				`aria-label="Read replies aloud"`,
				`>Read replies aloud<`,
				`/static/voice/read_aloud.js`,
				`createReadAloud`,
			} {
				if !strings.Contains(body, want) {
					t.Errorf("SessionDetail missing %q", want)
				}
			}

			toggleAt := strings.Index(body, `data-reply-read-aloud`)
			toggleEnd := strings.Index(body[toggleAt:], ">")
			if toggleEnd < 0 {
				t.Fatalf("read-aloud toggle input is not closed")
			}
			inputTag := body[toggleAt : toggleAt+toggleEnd+1]
			if strings.Contains(inputTag, "checked") {
				t.Errorf("read-aloud toggle must be off by default, input tag = %q", inputTag)
			}

			if balance := replyPlayerDivBalanceBetween(t, body, `id="transcript"`, `data-reply-read-aloud`); balance != 0 {
				t.Errorf("read-aloud toggle must render outside #transcript, div balance = %d", balance)
			}
			if strings.Contains(body, `id="composer-slot"`) {
				composerAt := strings.Index(body, `id="composer-slot"`)
				if toggleAt > composerAt {
					t.Errorf("read-aloud toggle must render outside #composer-slot")
				}
				if balance := replyPlayerDivBalanceBetween(t, body, `id="reply-player"`, `id="composer-slot"`); balance != 0 {
					t.Errorf("reply-player must render outside #composer-slot, div balance = %d", balance)
				}
			}
		})
	}
}
