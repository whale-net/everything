package embed

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/whale-net/everything/whagent_net/conversation"
	"github.com/whale-net/everything/whagent_net/events"
)

// actionsTestOrigin is the page origin the mux serves.
const actionsTestOrigin = "http://example.com"

// actionsTestRecorder records what a server action was given.
type actionsTestRecorder struct {
	calls []string
	users []conversation.User
}

// handler returns an ActionHandler that records its text and returns err.
func (rec *actionsTestRecorder) handler(err error) ActionHandler {
	return func(_ context.Context, user conversation.User, text string) error {
		rec.calls = append(rec.calls, text)
		rec.users = append(rec.users, user)
		return err
	}
}

// actionsTestMux mounts the orb with acts over fake whagent for one user.
func actionsTestMux(t *testing.T, fake *conversation.FakeWhagent, signedIn bool, acts []Action) *http.ServeMux {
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
		Actions: acts,
	})
	if err != nil {
		t.Fatalf("Mount: %v", err)
	}
	return mux
}

// actionsTestPost posts form to the action route from origin, with the site
// relation a browser would send for it.
func actionsTestPost(mux http.Handler, form url.Values, origin string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/assistant/conversation/action", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", origin)
	if origin == actionsTestOrigin {
		req.Header.Set("Sec-Fetch-Site", "same-origin")
	} else {
		req.Header.Set("Sec-Fetch-Site", "cross-site")
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

// actionsTestReply sends one message and commits the user turn and reply, so
// the reply is message 1 of the transcript.
func actionsTestReply(t *testing.T, fake *conversation.FakeWhagent, mux http.Handler, reply string) {
	t.Helper()
	if rec := convPanelSend(mux, "help me"); rec.Code != http.StatusOK {
		t.Fatalf("send = %d; want 200", rec.Code)
	}
	sid := fake.Sessions()[0]
	convPanelCommit(fake, sid, 1, events.EventTypeUserMessage, "help me")
	convPanelCommit(fake, sid, 1, events.EventTypeAssistantMessage, reply)
}

// TestActionsServerGetsExactText checks a server action receives the block's
// exact text, including unicode, trailing newlines and HTML characters, and
// that the panel shows the text escaped.
func TestActionsServerGetsExactText(t *testing.T) {
	const want = "café 😀 <b>\"q\" & 'x'</b>\n\n\n"
	fake := conversation.NewFakeWhagent()
	var rec actionsTestRecorder
	acts := []Action{{Info: "help", Label: "Run help", Handler: rec.handler(nil)}}
	mux := actionsTestMux(t, fake, true, acts)
	actionsTestReply(t, fake, mux, "Intro\n\n```help\n"+want+"```\n")

	body := convPanelGet(mux).Body.String()
	if !strings.Contains(body, "Run help") || !strings.Contains(body, `hx-post="/assistant/conversation/action"`) {
		t.Fatalf("panel missing the action button in %q", body)
	}
	if strings.Contains(body, "<b>") {
		t.Errorf("block text was not escaped in %q", body)
	}
	if len(rec.calls) != 0 {
		t.Fatalf("action ran on render: %d calls", len(rec.calls))
	}

	got := actionsTestPost(mux, url.Values{"message": {"1"}, "block": {"0"}}, actionsTestOrigin)
	if got.Code != http.StatusOK || got.Body.String() != actionDone {
		t.Fatalf("action = %d %q; want 200 %q", got.Code, got.Body.String(), actionDone)
	}
	if len(rec.calls) != 1 || rec.calls[0] != want {
		t.Errorf("handler text = %q; want %q", rec.calls, want)
	}
	if rec.users[0].ID != "user-1" {
		t.Errorf("handler user = %+v; want user-1", rec.users[0])
	}
}

// TestActionsBrowserCopyCarriesExactText checks the copy action's data carries
// the block's exact bytes and makes no request.
func TestActionsBrowserCopyCarriesExactText(t *testing.T) {
	const want = "naïve 😀 <&>\"'\n\n"
	fake := conversation.NewFakeWhagent()
	acts := []Action{{Info: "copy", Label: "Copy help", Browser: BrowserCopy}}
	mux := actionsTestMux(t, fake, true, acts)
	actionsTestReply(t, fake, mux, "Here:\n\n```copy\n"+want+"```\n")

	body := convPanelGet(mux).Body.String()
	m := regexp.MustCompile(`data-wa-copy="([^"]*)"`).FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("panel has no copy data in %q", body)
	}
	raw, err := base64.StdEncoding.DecodeString(m[1])
	if err != nil || string(raw) != want {
		t.Errorf("copy data = %q (err %v); want %q", raw, err, want)
	}
	if !strings.Contains(body, "Copy help") {
		t.Errorf("panel missing the copy label")
	}
	// Browser actions have no server route.
	if got := actionsTestPost(mux, url.Values{"message": {"1"}, "block": {"0"}}, actionsTestOrigin); got.Code != http.StatusNotFound {
		t.Errorf("browser action via server = %d; want 404", got.Code)
	}
}

// TestActionsCrossOriginRefused checks a sibling subdomain and a foreign
// origin reach no handler.
func TestActionsCrossOriginRefused(t *testing.T) {
	fake := conversation.NewFakeWhagent()
	var rec actionsTestRecorder
	mux := actionsTestMux(t, fake, true, []Action{{Info: "help", Label: "Run", Handler: rec.handler(nil)}})
	actionsTestReply(t, fake, mux, "```help\nx\n```\n")

	for _, origin := range []string{"http://sub.example.com", "https://evil.example"} {
		if got := actionsTestPost(mux, url.Values{"message": {"1"}, "block": {"0"}}, origin); got.Code != http.StatusForbidden {
			t.Errorf("origin %s = %d; want 403", origin, got.Code)
		}
	}
	if len(rec.calls) != 0 {
		t.Errorf("handler ran for a cross-origin request: %q", rec.calls)
	}
}

// TestActionsSignedOutRefused checks a signed-out visitor reaches no handler.
func TestActionsSignedOutRefused(t *testing.T) {
	fake := conversation.NewFakeWhagent()
	var rec actionsTestRecorder
	mux := actionsTestMux(t, fake, false, []Action{{Info: "help", Label: "Run", Handler: rec.handler(nil)}})

	got := actionsTestPost(mux, url.Values{"message": {"1"}, "block": {"0"}}, actionsTestOrigin)
	if got.Code != http.StatusNotFound {
		t.Errorf("signed out = %d; want 404", got.Code)
	}
	if len(rec.calls) != 0 {
		t.Errorf("handler ran while signed out")
	}
}

// TestActionsExcludedPageRefused checks a request the host excludes reaches no
// server action, even for a signed-in user.
func TestActionsExcludedPageRefused(t *testing.T) {
	fake := conversation.NewFakeWhagent()
	var rec actionsTestRecorder
	conv := conversation.NewClientWithRPC(fake, conversation.Config{AgentID: "agent-1", Store: conversation.NewMemoryStore(), Hook: convPanelHook{}})
	excluded := false
	mux := http.NewServeMux()
	_, err := Mount(mux, Options{
		PathPrefix:   "/assistant",
		Conversation: conv,
		CurrentUser: func(*http.Request) (conversation.User, bool) {
			return conversation.User{ID: "user-1", Issuer: "https://issuer.example", Subject: "subject-1"}, true
		},
		Include: func(*http.Request) bool { return !excluded },
		Actions: []Action{{Info: "help", Label: "Run", Handler: rec.handler(nil)}},
	})
	if err != nil {
		t.Fatalf("Mount: %v", err)
	}
	actionsTestReply(t, fake, mux, "```help\nx\n```\n")

	excluded = true
	if got := actionsTestPost(mux, url.Values{"message": {"1"}, "block": {"0"}}, actionsTestOrigin); got.Code != http.StatusNotFound {
		t.Errorf("excluded = %d; want 404", got.Code)
	}
	if len(rec.calls) != 0 {
		t.Errorf("handler ran on an excluded page: %q", rec.calls)
	}
}

// TestActionsUnregisteredInfoIsCode checks an unregistered info string stays
// ordinary code with no action.
func TestActionsUnregisteredInfoIsCode(t *testing.T) {
	fake := conversation.NewFakeWhagent()
	var rec actionsTestRecorder
	mux := actionsTestMux(t, fake, true, []Action{{Info: "help", Label: "Run", Handler: rec.handler(nil)}})
	actionsTestReply(t, fake, mux, "```other\nls -l\n```\n")

	body := convPanelGet(mux).Body.String()
	if !strings.Contains(body, `<pre><code class="language-other">ls -l`) {
		t.Errorf("unregistered fence not shown as code in %q", body)
	}
	if strings.Contains(body, "wa-orb-action") {
		t.Errorf("unregistered fence got an action in %q", body)
	}
	if got := actionsTestPost(mux, url.Values{"message": {"1"}, "block": {"0"}}, actionsTestOrigin); got.Code != http.StatusNotFound {
		t.Errorf("action for unregistered block = %d; want 404", got.Code)
	}
}

// TestActionsRejectsBadBlockPositions checks out-of-range and user-message
// positions reach no handler.
func TestActionsRejectsBadBlockPositions(t *testing.T) {
	fake := conversation.NewFakeWhagent()
	var rec actionsTestRecorder
	mux := actionsTestMux(t, fake, true, []Action{{Info: "help", Label: "Run", Handler: rec.handler(nil)}})
	actionsTestReply(t, fake, mux, "```help\nx\n```\n")

	cases := []url.Values{
		{"message": {"1"}, "block": {"1"}},
		{"message": {"9"}, "block": {"0"}},
		{"message": {"0"}, "block": {"0"}}, // the user's message
	}
	for _, form := range cases {
		if got := actionsTestPost(mux, form, actionsTestOrigin); got.Code != http.StatusNotFound {
			t.Errorf("form %v = %d; want 404", form, got.Code)
		}
	}
	if got := actionsTestPost(mux, url.Values{"message": {"x"}, "block": {"0"}}, actionsTestOrigin); got.Code != http.StatusBadRequest {
		t.Errorf("non-numeric message = %d; want 400", got.Code)
	}
	if len(rec.calls) != 0 {
		t.Errorf("handler ran for a bad position: %q", rec.calls)
	}
}

// TestActionsFailureLineHidesError checks a failed handler shows the plain
// line, never its error.
func TestActionsFailureLineHidesError(t *testing.T) {
	fake := conversation.NewFakeWhagent()
	var rec actionsTestRecorder
	mux := actionsTestMux(t, fake, true, []Action{{Info: "help", Label: "Run", Handler: rec.handler(errors.New("secret upstream detail"))}})
	actionsTestReply(t, fake, mux, "```help\nx\n```\n")

	got := actionsTestPost(mux, url.Values{"message": {"1"}, "block": {"0"}}, actionsTestOrigin)
	if got.Code != http.StatusOK || got.Body.String() != actionNotRun {
		t.Errorf("failed action = %d %q; want 200 %q", got.Code, got.Body.String(), actionNotRun)
	}
	if strings.Contains(got.Body.String(), "secret") {
		t.Errorf("failure line leaked the error")
	}
}

// TestActionsMountValidation checks Mount refuses an Action that could never
// run or that two offers would both claim.
func TestActionsMountValidation(t *testing.T) {
	h := func(context.Context, conversation.User, string) error { return nil }
	cases := map[string][]Action{
		"empty info":      {{Info: "", Label: "Run", Handler: h}},
		"padded info":     {{Info: " help", Label: "Run", Handler: h}},
		"no label":        {{Info: "help", Handler: h}},
		"no behavior":     {{Info: "help", Label: "Run"}},
		"both behaviors":  {{Info: "help", Label: "Run", Handler: h, Browser: BrowserCopy}},
		"unknown browser": {{Info: "help", Label: "Run", Browser: "open"}},
		"duplicate info": {
			{Info: "help", Label: "Run", Handler: h},
			{Info: "help", Label: "Again", Browser: BrowserCopy},
		},
	}
	for name, acts := range cases {
		fake := conversation.NewFakeWhagent()
		conv := conversation.NewClientWithRPC(fake, conversation.Config{AgentID: "agent-1", Store: conversation.NewMemoryStore(), Hook: convPanelHook{}})
		_, err := Mount(http.NewServeMux(), Options{
			PathPrefix:   "/assistant",
			Conversation: conv,
			CurrentUser: func(*http.Request) (conversation.User, bool) {
				return conversation.User{}, false
			},
			Actions: acts,
		})
		if err == nil {
			t.Errorf("%s: Mount accepted %+v", name, acts)
		}
	}
}

// TestActionsCopyScriptInOrb checks the host page carries the copy listener,
// which the orb renders once with its button.
func TestActionsCopyScriptInOrb(t *testing.T) {
	a := &Assistant{opts: Options{
		PathPrefix: "/assistant",
		CurrentUser: func(*http.Request) (conversation.User, bool) {
			return conversation.User{ID: "user-1"}, true
		},
	}}
	var buf bytes.Buffer
	if err := a.Orb(httptest.NewRequest(http.MethodGet, "/", nil)).Render(context.Background(), &buf); err != nil {
		t.Fatalf("Orb render: %v", err)
	}
	if !strings.Contains(buf.String(), "<script>") || !strings.Contains(buf.String(), "data-wa-copy") {
		t.Errorf("orb has no copy listener in %q", buf.String())
	}
}

// TestActionsReplyStaysInertInPanel checks hostile reply markup stays inert
// in the panel now that assistant replies render through the render package.
func TestActionsReplyStaysInertInPanel(t *testing.T) {
	fake := conversation.NewFakeWhagent()
	mux := actionsTestMux(t, fake, true, nil)
	actionsTestReply(t, fake, mux, `<script>alert(1)</script>

<img src="https://x.test/a.png">

<iframe src="https://x.test"></iframe>

[bad](javascript:alert(3)) [ok](https://x.test/)
`)
	body := convPanelGet(mux).Body.String()
	for _, live := range []string{"<script", "<img", "<iframe", `href="javascript:`, "hx-"} {
		if strings.Contains(body, live) {
			t.Errorf("reply markup %q is live in %q", live, body)
		}
	}
	if !strings.Contains(body, `<a href="https://x.test/"`) {
		t.Errorf("followable link missing in %q", body)
	}
}
