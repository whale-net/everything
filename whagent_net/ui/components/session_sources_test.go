package components

import (
	"strings"
	"testing"

	"github.com/whale-net/everything/whagent_net/events"
)

func renderSourcesEvent(t *testing.T, eventType, payload string) string {
	t.Helper()
	return renderTranscriptList(t, []TranscriptEventView{
		{EventID: "src-ev", Seq: 1, Type: eventType, Payload: []byte(payload)},
	})
}

// A response's sources are listed as links with it, titled or else by URL.
func TestTranscriptList_SourcesOnTextResponse(t *testing.T) {
	body := renderSourcesEvent(t, events.EventTypeAssistantMessage,
		`{"role":"assistant","content":"answer","sources":[{"url":"https://a.example/x","title":"Page A"},{"url":"https://b.example/y","title":""}]}`)

	for _, want := range []string{
		"answer",
		`href="https://a.example/x" target="_blank" rel="noopener noreferrer">Page A</a>`,
		`href="https://b.example/y" target="_blank" rel="noopener noreferrer">https://b.example/y</a>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in %q", want, body)
		}
	}
}

// A tool-call-only response still gets a row for its sources, with no
// empty bubble.
func TestTranscriptList_SourcesOnToolOnlyResponse(t *testing.T) {
	body := renderSourcesEvent(t, events.EventTypeAssistantMessage+":0",
		`{"role":"assistant","sources":[{"url":"https://a.example","title":"A"}]}`)

	if !strings.Contains(body, `data-event-id="src-ev"`) || !strings.Contains(body, `href="https://a.example"`) {
		t.Errorf("expected a row linking the source, got %q", body)
	}
	if strings.Contains(body, "chat-bubble") {
		t.Errorf("expected no empty bubble, got %q", body)
	}
}

func TestTranscriptList_NoSources(t *testing.T) {
	body := renderSourcesEvent(t, events.EventTypeAssistantMessage, `{"role":"assistant","content":"answer"}`)

	if strings.Contains(body, "Sources") || strings.Contains(body, "<a ") {
		t.Errorf("expected no source list, got %q", body)
	}
}

// Source URLs and titles are untrusted web content.
func TestTranscriptList_SourcesUntrustedContent(t *testing.T) {
	body := renderSourcesEvent(t, events.EventTypeAssistantMessage,
		`{"role":"assistant","content":"answer","sources":[{"url":"javascript:alert(1)","title":"<img src=x>"},{"url":"https://a.example/\"onmouseover=\"x","title":""}]}`)

	for _, bad := range []string{"javascript:alert", "<img", `"onmouseover="`} {
		if strings.Contains(body, bad) {
			t.Errorf("expected %q to be neutralised, got %q", bad, body)
		}
	}
}
