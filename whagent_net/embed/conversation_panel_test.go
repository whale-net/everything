package embed

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/whale-net/everything/whagent_net/conversation"
	"github.com/whale-net/everything/whagent_net/events"
	whagentpb "github.com/whale-net/everything/whagent_net/protos"
)

// convPanelHook allows every send.
type convPanelHook struct{}

func (convPanelHook) Reserve(context.Context, conversation.User) (conversation.Reservation, error) {
	return conversation.Reservation{Allowed: true}, nil
}

func (convPanelHook) Release(context.Context, conversation.User) {}

// convPanelMux mounts the orb over fake whagent for one user, signed in or not.
func convPanelMux(t *testing.T, fake *conversation.FakeWhagent, signedIn bool) *http.ServeMux {
	t.Helper()
	mux := http.NewServeMux()
	conv := conversation.NewClientWithRPC(fake, conversation.Config{
		AgentID: "agent-1",
		Store:   conversation.NewMemoryStore(),
		Hook:    convPanelHook{},
	})
	_, err := Mount(mux, Options{
		PathPrefix:   "/assistant",
		Conversation: conv,
		CurrentUser: func(*http.Request) (conversation.User, bool) {
			return conversation.User{ID: "user-1", Issuer: "https://issuer.example", Subject: "subject-1"}, signedIn
		},
	})
	if err != nil {
		t.Fatalf("Mount: %v", err)
	}
	return mux
}

// convPanelGet reads the conversation body.
func convPanelGet(mux http.Handler) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/assistant/conversation", nil))
	return rec
}

// convPanelPost posts form values to the send route from this page's origin.
func convPanelPost(mux http.Handler, form url.Values) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/assistant/conversation/send", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "http://example.com")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

// convPanelSend posts one message from the panel.
func convPanelSend(mux http.Handler, text string) *httptest.ResponseRecorder {
	return convPanelPost(mux, url.Values{"text": {text}})
}

// convPanelCommit adds one committed transcript event with text as its content.
func convPanelCommit(fake *conversation.FakeWhagent, sessionID string, turn int32, eventType, text string) {
	payload, _ := json.Marshal(map[string]string{"content": text})
	fake.CommitTranscript(sessionID, &whagentpb.TranscriptEvent{Type: eventType, Turn: turn, Payload: payload})
}

// TestConvPanelReloadMidTurn checks a reload with a turn in flight shows the
// turn as pending, and the reply once it is in the transcript.
func TestConvPanelReloadMidTurn(t *testing.T) {
	fake := conversation.NewFakeWhagent()
	mux := convPanelMux(t, fake, true)

	rec := convPanelSend(mux, "hello")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Waiting for a reply.") {
		t.Fatalf("send = %d %q; want pending line", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `hx-swap-oob="true"`) {
		t.Errorf("accepted send did not clear the message box")
	}
	sid := fake.Sessions()[0]
	convPanelCommit(fake, sid, 1, events.EventTypeUserMessage, "hello")

	got := convPanelGet(mux)
	body := got.Body.String()
	for _, want := range []string{`data-role="user"`, "hello", "Waiting for a reply."} {
		if !strings.Contains(body, want) {
			t.Errorf("reload mid-turn missing %q in %q", want, body)
		}
	}
	if got := fake.Calls("SendTurn"); got != 1 {
		t.Errorf("SendTurn calls = %d; want 1 (reads must not send)", got)
	}

	convPanelCommit(fake, sid, 1, events.EventTypeAssistantMessage, "hi there")
	body = convPanelGet(mux).Body.String()
	if !strings.Contains(body, "hi there") {
		t.Errorf("reload after reply missing the reply in %q", body)
	}
	if strings.Contains(body, "Waiting for a reply.") {
		t.Errorf("reload after reply still shows pending")
	}
}

// TestConvPanelReplacedAnnounced checks the panel says so when the
// conversation was replaced, and stops saying so after the next accepted turn.
func TestConvPanelReplacedAnnounced(t *testing.T) {
	const replacedLine = "Your earlier conversation ended, so this one starts fresh."
	fake := conversation.NewFakeWhagent()
	mux := convPanelMux(t, fake, true)

	if rec := convPanelSend(mux, "first"); rec.Code != http.StatusOK {
		t.Fatalf("first send = %d", rec.Code)
	}
	fake.EndSession(fake.Sessions()[0], whagentpb.SessionState_SESSION_STATE_DONE)
	fake.FailRPC("SendTurn", status.Error(codes.Unavailable, "down"))

	rec := convPanelSend(mux, "second")
	if !strings.Contains(rec.Body.String(), conversationSendFailed) {
		t.Errorf("refused send missing error line in %q", rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), `hx-swap-oob`) {
		t.Errorf("refused send cleared the message box; unsent text must stay")
	}
	if body := convPanelGet(mux).Body.String(); !strings.Contains(body, replacedLine) {
		t.Errorf("reload after replacement missing %q in %q", replacedLine, body)
	}

	fake.FailRPC("SendTurn", nil)
	if rec := convPanelSend(mux, "third"); !strings.Contains(rec.Body.String(), `hx-swap-oob`) {
		t.Fatalf("accepted send did not clear the message box: %q", rec.Body.String())
	}
	if body := convPanelGet(mux).Body.String(); strings.Contains(body, replacedLine) {
		t.Errorf("replaced line still shown after an accepted turn")
	}
}

// TestConvPanelLoadFailure checks a read that fails shows the load line, not an empty conversation.
func TestConvPanelLoadFailure(t *testing.T) {
	fake := conversation.NewFakeWhagent()
	mux := convPanelMux(t, fake, true)
	convPanelSend(mux, "hello")
	fake.FailRPC("ReadTranscript", status.Error(codes.Unavailable, "down"))

	body := convPanelGet(mux).Body.String()
	if !strings.Contains(body, conversationLoadFailed) {
		t.Errorf("failed read missing load line in %q", body)
	}
}

// TestConvPanelSendRefusedWithoutTurn checks a cross-origin send reaches no
// whagent call, including from a sibling subdomain.
func TestConvPanelSendRefusedWithoutTurn(t *testing.T) {
	cases := []struct {
		name   string
		origin string
		fetch  string
	}{
		{name: "sibling subdomain", origin: "http://sibling.example.com", fetch: "same-site"},
		{name: "other site", origin: "https://evil.example", fetch: "cross-site"},
		{name: "no origin", fetch: "same-origin"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := conversation.NewFakeWhagent()
			mux := convPanelMux(t, fake, true)
			req := httptest.NewRequest(http.MethodPost, "/assistant/conversation/send",
				strings.NewReader(url.Values{"text": {"hello"}}.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.Header.Set("Sec-Fetch-Site", tc.fetch)
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden {
				t.Errorf("status = %d; want 403", rec.Code)
			}
			orbMountNoWhagentCalls(t, fake)
		})
	}
}

// TestConvPanelSignedOut checks a signed-out visitor gets no conversation and no whagent call.
func TestConvPanelSignedOut(t *testing.T) {
	fake := conversation.NewFakeWhagent()
	mux := convPanelMux(t, fake, false)
	if rec := convPanelGet(mux); rec.Code != http.StatusNotFound {
		t.Errorf("GET status = %d; want 404", rec.Code)
	}
	if rec := convPanelSend(mux, "hello"); rec.Code != http.StatusNotFound {
		t.Errorf("POST status = %d; want 404", rec.Code)
	}
	orbMountNoWhagentCalls(t, fake)
}

// TestConvPanelSendEdges covers a send that is empty, refused, or carries a browser-supplied session id.
func TestConvPanelSendEdges(t *testing.T) {
	t.Run("empty text sends nothing", func(t *testing.T) {
		fake := conversation.NewFakeWhagent()
		mux := convPanelMux(t, fake, true)
		rec := convPanelSend(mux, "   ")
		if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), `hx-swap-oob`) {
			t.Errorf("empty send = %d %q; want 200 with no reset", rec.Code, rec.Body.String())
		}
		orbMountNoWhagentCalls(t, fake)
	})

	t.Run("refused send keeps text and shows the line", func(t *testing.T) {
		fake := conversation.NewFakeWhagent()
		mux := convPanelMux(t, fake, true)
		fake.FailRPC("SendTurn", status.Error(codes.Unavailable, "down"))
		rec := convPanelSend(mux, "hello")
		if !strings.Contains(rec.Body.String(), conversationSendFailed) || strings.Contains(rec.Body.String(), `data-role="user"`) {
			t.Errorf("refused send body = %q; want error line and no user message", rec.Body.String())
		}
	})

	t.Run("browser session id is ignored", func(t *testing.T) {
		fake := conversation.NewFakeWhagent()
		mux := convPanelMux(t, fake, true)
		if rec := convPanelPost(mux, url.Values{"text": {"hello"}, "session_id": {"fake-session-99"}}); rec.Code != http.StatusOK {
			t.Fatalf("send = %d", rec.Code)
		}
		sid := fake.Sessions()[0]
		if n := len(fake.SentTurns(sid)); n != 1 {
			t.Errorf("turns on the user's session = %d; want 1", n)
		}
		if n := len(fake.SentTurns("fake-session-99")); n != 0 {
			t.Errorf("turns on the browser session = %d; want 0", n)
		}
	})

	t.Run("message text is escaped", func(t *testing.T) {
		fake := conversation.NewFakeWhagent()
		mux := convPanelMux(t, fake, true)
		convPanelSend(mux, `<img src=x onerror=alert(1)>`)
		convPanelCommit(fake, fake.Sessions()[0], 1, events.EventTypeUserMessage, `<img src=x onerror=alert(1)>`)
		body := convPanelGet(mux).Body.String()
		if strings.Contains(body, `<img src=x`) || !strings.Contains(body, `&lt;img src=x`) {
			t.Errorf("message not escaped in %q", body)
		}
	})
}
