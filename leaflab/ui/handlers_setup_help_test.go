package main

import (
	"context"
	"encoding/json"
	"errors"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/ui/setuphelp"
	"github.com/whale-net/everything/libs/go/htmxauth"
)

const (
	setupHelpTestSessionSecret = "setup-help-test-session-secret-0123456789"
	setupHelpTestSessionName   = "leaflab-ui-setup-help-test"
)

type setupHelpFakeState struct {
	availability    setuphelp.Availability
	hasAvailability bool
	messages        []setuphelp.Message
	turnState       setuphelp.TurnState
}

type setupHelpFakeSend struct {
	sub  string
	text string
}

type setupHelpFakeBackend struct {
	mu                  sync.Mutex
	defaultAvailability setuphelp.Availability
	states              map[string]*setupHelpFakeState
	sends               []setupHelpFakeSend
	availabilityErr     error
	conversationErr     error
	sendErr             error
	sendOutcome         setuphelp.SendOutcome
	sendRetryAt         time.Time
}

func newSetupHelpFake() *setupHelpFakeBackend {
	return &setupHelpFakeBackend{
		defaultAvailability: setuphelp.Availability{State: setuphelp.AvailabilityOn},
		states:              map[string]*setupHelpFakeState{},
	}
}

func (f *setupHelpFakeBackend) stateForLocked(sub string) *setupHelpFakeState {
	st := f.states[sub]
	if st == nil {
		st = &setupHelpFakeState{turnState: setuphelp.TurnStateComplete}
		f.states[sub] = st
	}
	return st
}

func (f *setupHelpFakeBackend) setAvailability(sub string, availability setuphelp.Availability) {
	f.mu.Lock()
	defer f.mu.Unlock()
	st := f.stateForLocked(sub)
	st.availability = availability
	st.hasAvailability = true
}

func (f *setupHelpFakeBackend) seedConversation(sub, question, answer string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	st := f.stateForLocked(sub)
	st.messages = []setuphelp.Message{
		{Turn: 1, Role: "user", Text: question},
		{Turn: 2, Role: "assistant", Text: answer},
	}
	st.turnState = setuphelp.TurnStateComplete
}

func (f *setupHelpFakeBackend) setConversation(sub string, messages []setuphelp.Message, turnState setuphelp.TurnState) {
	f.mu.Lock()
	defer f.mu.Unlock()
	st := f.stateForLocked(sub)
	st.messages = append([]setuphelp.Message(nil), messages...)
	st.turnState = turnState
}

func (f *setupHelpFakeBackend) completeTurn(sub, reply string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	st := f.stateForLocked(sub)
	st.messages = append(st.messages, setuphelp.Message{
		Turn: int32(len(st.messages) + 1),
		Role: "assistant",
		Text: reply,
	})
	st.turnState = setuphelp.TurnStateComplete
}

func (f *setupHelpFakeBackend) sent() []setupHelpFakeSend {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]setupHelpFakeSend(nil), f.sends...)
}

func (f *setupHelpFakeBackend) Availability(_ context.Context, user setuphelp.User) (setuphelp.Availability, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.availabilityErr != nil {
		return setuphelp.Availability{}, f.availabilityErr
	}
	if st := f.states[user.OIDCSub]; st != nil && st.hasAvailability {
		return st.availability, nil
	}
	return f.defaultAvailability, nil
}

func (f *setupHelpFakeBackend) Conversation(_ context.Context, user setuphelp.User) (setuphelp.Conversation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.conversationErr != nil {
		return setuphelp.Conversation{}, f.conversationErr
	}
	st := f.states[user.OIDCSub]
	if st == nil {
		return setuphelp.Conversation{TurnState: setuphelp.TurnStateComplete}, nil
	}
	turnState := st.turnState
	if turnState == "" {
		turnState = setuphelp.TurnStateComplete
	}
	return setuphelp.Conversation{
		Messages:  append([]setuphelp.Message(nil), st.messages...),
		TurnState: turnState,
	}, nil
}

func (f *setupHelpFakeBackend) Send(_ context.Context, user setuphelp.User, text string) (setuphelp.SendResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sends = append(f.sends, setupHelpFakeSend{sub: user.OIDCSub, text: text})
	if f.sendErr != nil {
		return setuphelp.SendResult{}, f.sendErr
	}
	if f.sendOutcome != "" && f.sendOutcome != setuphelp.SendAccepted {
		return setuphelp.SendResult{Outcome: f.sendOutcome, RetryAt: f.sendRetryAt}, nil
	}
	st := f.stateForLocked(user.OIDCSub)
	st.messages = append(st.messages, setuphelp.Message{
		Turn: int32(len(st.messages) + 1),
		Role: "user",
		Text: text,
	})
	st.turnState = setuphelp.TurnStatePending
	return setuphelp.SendResult{Outcome: setuphelp.SendAccepted}, nil
}

func newSetupHelpTestMux(t *testing.T, cfg setuphelp.Config, backend setupHelpBackend) (*App, *http.ServeMux) {
	t.Helper()
	var issuer *httptest.Server
	issuer = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                 issuer.URL,
			"authorization_endpoint": issuer.URL + "/authorize",
			"token_endpoint":         issuer.URL + "/token",
			"jwks_uri":               issuer.URL + "/jwks",
		})
	}))
	t.Cleanup(issuer.Close)

	authn, err := htmxauth.NewAuthenticator(context.Background(), htmxauth.Config{
		Mode:             htmxauth.AuthModeOIDC,
		SessionSecret:    setupHelpTestSessionSecret,
		SessionName:      setupHelpTestSessionName,
		OIDCIssuer:       issuer.URL,
		OIDCClientID:     "ui",
		OIDCClientSecret: "secret",
		OIDCRedirectURL:  "http://ui.test/auth/callback",
	})
	if err != nil {
		t.Fatalf("NewAuthenticator: %v", err)
	}
	app := &App{
		config: &Config{
			AuthMode:   "oidc",
			OIDCIssuer: issuer.URL,
			SetupHelp:  cfg,
		},
		auth:      authn,
		setupHelp: backend,
	}
	mux := http.NewServeMux()
	app.setupRoutes(mux)
	return app, mux
}

func newSetupHelpProtectedTestMux(t *testing.T, backend setupHelpBackend) (*App, *http.ServeMux) {
	t.Helper()
	return newSetupHelpTestMux(t, setuphelp.Config{Enabled: true}, backend)
}

func setupHelpSessionCookie(t *testing.T, sub, username string) *http.Cookie {
	t.Helper()
	sm := htmxauth.NewSessionManager(setupHelpTestSessionSecret, setupHelpTestSessionName)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	session, err := sm.GetSession(req)
	if err != nil {
		t.Fatalf("failed to create session: %v", err)
	}
	session.Values["authenticated"] = true
	session.Values["sub"] = sub
	session.Values["preferred_username"] = username
	session.Values["access_token"] = "test-access-token-" + sub
	if err := session.Save(req, rec); err != nil {
		t.Fatalf("failed to save session: %v", err)
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("expected a session cookie to be set")
	}
	return cookies[0]
}

func setupHelpDo(t *testing.T, mux *http.ServeMux, method, target string, cookie *http.Cookie, form url.Values, htmx bool) *httptest.ResponseRecorder {
	t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req := httptest.NewRequest(method, target, body)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	if htmx {
		req.Header.Set("HX-Request", "true")
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func TestSetupHelpEnabled_ReachedFromMenuAndFlashPage(t *testing.T) {
	fake := newSetupHelpFake()
	_, mux := newSetupHelpProtectedTestMux(t, fake)
	cookie := setupHelpSessionCookie(t, "setup-help-menu-user", "alice")

	for _, path := range []string{"/", "/flash"} {
		rec := setupHelpDo(t, mux, http.MethodGet, path, cookie, nil, false)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200; body: %s", path, rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), `href="/help/setup"`) {
			t.Errorf("GET %s has no link to /help/setup: %s", path, rec.Body.String())
		}
	}

	page := setupHelpDo(t, mux, http.MethodGet, "/help/setup", cookie, nil, false)
	if page.Code != http.StatusOK {
		t.Fatalf("GET /help/setup status = %d, want 200; body: %s", page.Code, page.Body.String())
	}
	if !strings.Contains(page.Body.String(), "Setup help") {
		t.Errorf("GET /help/setup does not render setup help: %s", page.Body.String())
	}
}

func TestBoardDetailSetupHelpControl_OfflineAndHelpOnOnly(t *testing.T) {
	cases := []struct {
		name            string
		enabled         bool
		online          bool
		availability    setuphelp.Availability
		availabilityErr error
		want            bool
	}{
		{
			name:         "offline board with help on",
			enabled:      true,
			availability: setuphelp.Availability{State: setuphelp.AvailabilityOn},
			want:         true,
		},
		{
			name:         "online board with help on",
			enabled:      true,
			online:       true,
			availability: setuphelp.Availability{State: setuphelp.AvailabilityOn},
			want:         false,
		},
		{
			name:         "offline board with help off",
			enabled:      false,
			availability: setuphelp.Availability{State: setuphelp.AvailabilityOn},
			want:         false,
		},
		{
			name:         "offline board over the daily limit",
			enabled:      true,
			availability: setuphelp.Availability{State: setuphelp.AvailabilityOverLimit},
			want:         false,
		},
		{
			name:            "offline board while availability lookup fails",
			enabled:         true,
			availabilityErr: errors.New("help service unavailable"),
			want:            false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			backend := newSetupHelpFake()
			backend.defaultAvailability = tc.availability
			backend.availabilityErr = tc.availabilityErr
			apiFake := &fakeLeafLabAPIClient{boardDetailResp: &leaflabapipb.GetBoardDetailResponse{
				BoardId:  7,
				DeviceId: "leaflab-offline",
				Online:   tc.online,
			}}
			app := &App{
				api:       &LeafLabClient{api: apiFake},
				config:    &Config{SetupHelp: setuphelp.Config{Enabled: tc.enabled}},
				setupHelp: backend,
			}
			rec := httptest.NewRecorder()
			app.handleBoardDetail(rec, newBoardDetailRequest("7"))
			if rec.Code != http.StatusOK {
				t.Fatalf("GET /boards/7 status = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body.String())
			}
			body := rec.Body.String()
			hasLink := strings.Contains(body, `id="board-setup-help-link"`)
			if hasLink != tc.want {
				t.Errorf("setup help link present = %v, want %v; body: %s", hasLink, tc.want, body)
			}
			if tc.want {
				for _, want := range []string{`href="/help/setup"`, "Get setup help"} {
					if !strings.Contains(body, want) {
						t.Errorf("setup help link missing %q: %s", want, body)
					}
				}
			}
		})
	}
}

func TestSetupHelpDefaultOff_NotOfferedAndUnconfiguredStaysServing(t *testing.T) {
	for _, name := range []string{
		setuphelp.EnvEnabled,
		setuphelp.EnvWhagentAddress,
		setuphelp.EnvAgentID,
		setuphelp.EnvClientID,
		setuphelp.EnvClientSecret,
		setuphelp.EnvTokenURL,
		setuphelp.EnvDailyMessageLimit,
		"AUTH_MODE",
	} {
		t.Setenv(name, "")
	}
	cfg := LoadConfig()
	if cfg.SetupHelp.Enabled {
		t.Fatal("SetupHelp.Enabled = true by default, want false")
	}

	authn, err := htmxauth.NewAuthenticator(context.Background(), htmxauth.Config{
		Mode:          htmxauth.AuthModeNone,
		SessionSecret: setupHelpTestSessionSecret,
		SessionName:   setupHelpTestSessionName,
	})
	if err != nil {
		t.Fatalf("NewAuthenticator: %v", err)
	}
	app := &App{config: cfg, auth: authn}
	mux := http.NewServeMux()
	app.setupRoutes(mux)

	for _, path := range []string{"/", "/flash"} {
		rec := setupHelpDo(t, mux, http.MethodGet, path, nil, nil, false)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200; body: %s", path, rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), `href="/help/setup"`) {
			t.Errorf("GET %s offers /help/setup while setup help is off: %s", path, rec.Body.String())
		}
	}

	page := setupHelpDo(t, mux, http.MethodGet, "/help/setup", nil, nil, false)
	if page.Code != http.StatusOK {
		t.Fatalf("GET /help/setup status = %d, want 200; body: %s", page.Code, page.Body.String())
	}
	if !strings.Contains(page.Body.String(), setupHelpOffNotice) {
		t.Errorf("GET /help/setup does not state help is switched off: %s", page.Body.String())
	}
	if strings.Contains(page.Body.String(), `id="setup-help-form"`) {
		t.Errorf("GET /help/setup offers a send form while help is off: %s", page.Body.String())
	}

	send := setupHelpDo(t, mux, http.MethodPost, "/help/setup/messages", nil, url.Values{"message": {"hello"}}, true)
	if send.Code != http.StatusOK {
		t.Fatalf("POST /help/setup/messages status = %d, want 200; body: %s", send.Code, send.Body.String())
	}
	if !strings.Contains(send.Body.String(), setupHelpOffNotice) {
		t.Errorf("POST /help/setup/messages does not state help is off: %s", send.Body.String())
	}
}

func TestSetupHelpSend_WorkingThenReplyFollowUpAndReload(t *testing.T) {
	fake := newSetupHelpFake()
	_, mux := newSetupHelpProtectedTestMux(t, fake)
	cookie := setupHelpSessionCookie(t, "setup-help-flow-user", "flow-user")

	first := setupHelpDo(t, mux, http.MethodPost, "/help/setup/messages", cookie, url.Values{"message": {"How do I flash a board?"}}, true)
	if first.Code != http.StatusOK {
		t.Fatalf("first send status = %d, want 200; body: %s", first.Code, first.Body.String())
	}
	firstBody := first.Body.String()
	for _, want := range []string{
		"How do I flash a board?",
		`id="setup-help-working"`,
		`hx-get="/help/setup/turn"`,
		`hx-trigger="every 1s"`,
		"loading loading-spinner",
	} {
		if !strings.Contains(firstBody, want) {
			t.Errorf("send response missing %q: %s", want, firstBody)
		}
	}
	sends := fake.sent()
	if len(sends) != 1 || sends[0].sub != "setup-help-flow-user" || sends[0].text != "How do I flash a board?" {
		t.Fatalf("Send calls = %+v, want one call for setup-help-flow-user", sends)
	}

	pending := setupHelpDo(t, mux, http.MethodGet, "/help/setup/turn", cookie, nil, true)
	if pending.Code != http.StatusOK {
		t.Fatalf("pending poll status = %d, want 200; body: %s", pending.Code, pending.Body.String())
	}
	if !strings.Contains(pending.Body.String(), `id="setup-help-working"`) {
		t.Errorf("pending poll has no working indicator: %s", pending.Body.String())
	}

	fake.completeTurn("setup-help-flow-user", "Connect the board over USB.")
	done := setupHelpDo(t, mux, http.MethodGet, "/help/setup/turn", cookie, nil, true)
	doneBody := done.Body.String()
	for _, want := range []string{"How do I flash a board?", "Connect the board over USB."} {
		if !strings.Contains(doneBody, want) {
			t.Errorf("finished poll missing %q: %s", want, doneBody)
		}
	}
	for _, gone := range []string{`id="setup-help-working"`, `hx-trigger="every 1s"`} {
		if strings.Contains(doneBody, gone) {
			t.Errorf("finished poll still has %q: %s", gone, doneBody)
		}
	}

	followUp := setupHelpDo(t, mux, http.MethodPost, "/help/setup/messages", cookie, url.Values{"message": {"It is not listed."}}, true)
	if followUp.Code != http.StatusOK {
		t.Fatalf("follow-up status = %d, want 200; body: %s", followUp.Code, followUp.Body.String())
	}
	fake.completeTurn("setup-help-flow-user", "Try another USB cable.")
	afterFollowUp := setupHelpDo(t, mux, http.MethodGet, "/help/setup/turn", cookie, nil, true).Body.String()
	for _, want := range []string{
		"How do I flash a board?",
		"Connect the board over USB.",
		"It is not listed.",
		"Try another USB cable.",
	} {
		if !strings.Contains(afterFollowUp, want) {
			t.Errorf("follow-up response missing earlier or new message %q: %s", want, afterFollowUp)
		}
	}
	if len(fake.sent()) != 2 {
		t.Fatalf("Send calls = %d, want 2", len(fake.sent()))
	}

	reloaded := setupHelpDo(t, mux, http.MethodGet, "/help/setup", cookie, nil, false)
	if reloaded.Code != http.StatusOK {
		t.Fatalf("reloaded page status = %d, want 200; body: %s", reloaded.Code, reloaded.Body.String())
	}
	reloadedBody := reloaded.Body.String()
	for _, want := range []string{
		"How do I flash a board?",
		"Connect the board over USB.",
		"It is not listed.",
		"Try another USB cable.",
	} {
		if !strings.Contains(reloadedBody, want) {
			t.Errorf("reloaded page missing persisted message %q: %s", want, reloadedBody)
		}
	}
	if strings.Contains(reloadedBody, `id="setup-help-working"`) {
		t.Errorf("reloaded page shows a working indicator after the turn ended: %s", reloadedBody)
	}
}

func TestSetupHelp_OffAndOverLimitStatePlainlyAndStartNoTurn(t *testing.T) {
	retryAt := time.Date(2027, time.January, 2, 15, 4, 0, 0, time.UTC)
	cases := []struct {
		name       string
		avail      setuphelp.Availability
		wantNotice string
		wantRetry  string
	}{
		{
			name:       "off",
			avail:      setuphelp.Availability{State: setuphelp.AvailabilityOff},
			wantNotice: setupHelpOffNotice,
		},
		{
			name:       "over daily limit",
			avail:      setuphelp.Availability{State: setuphelp.AvailabilityOverLimit, RetryAt: retryAt},
			wantNotice: setupHelpLimitNotice(retryAt),
			wantRetry:  "15:04 UTC on 2 Jan 2027",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := newSetupHelpFake()
			fake.setAvailability("setup-help-limited-user", tc.avail)
			_, mux := newSetupHelpProtectedTestMux(t, fake)
			cookie := setupHelpSessionCookie(t, "setup-help-limited-user", "limited")

			page := setupHelpDo(t, mux, http.MethodGet, "/help/setup", cookie, nil, false)
			if page.Code != http.StatusOK {
				t.Fatalf("page status = %d, want 200; body: %s", page.Code, page.Body.String())
			}
			body := page.Body.String()
			bodyText := html.UnescapeString(body)
			if !strings.Contains(bodyText, tc.wantNotice) {
				t.Errorf("page missing notice %q: %s", tc.wantNotice, body)
			}
			if tc.wantRetry != "" && !strings.Contains(bodyText, tc.wantRetry) {
				t.Errorf("page missing retry time %q: %s", tc.wantRetry, body)
			}
			if strings.Contains(body, `id="setup-help-form"`) {
				t.Errorf("page offers a send form while no turn is allowed: %s", body)
			}

			send := setupHelpDo(t, mux, http.MethodPost, "/help/setup/messages", cookie, url.Values{"message": {"still here?"}}, true)
			if send.Code != http.StatusOK {
				t.Fatalf("send status = %d, want 200; body: %s", send.Code, send.Body.String())
			}
			if !strings.Contains(html.UnescapeString(send.Body.String()), tc.wantNotice) {
				t.Errorf("send response missing notice %q: %s", tc.wantNotice, send.Body.String())
			}
			if got := len(fake.sent()); got != 0 {
				t.Fatalf("Send called %d times, want 0 when %s", got, tc.name)
			}
		})
	}
}

func TestSetupHelpSend_OffAndOverLimitOutcomesStatePlainly(t *testing.T) {
	retryAt := time.Date(2027, time.January, 3, 9, 30, 0, 0, time.UTC)
	cases := []struct {
		name     string
		outcome  setuphelp.SendOutcome
		wantText string
	}{
		{name: "off", outcome: setuphelp.SendOff, wantText: setupHelpOffNotice},
		{name: "over limit", outcome: setuphelp.SendOverLimit, wantText: setupHelpLimitNotice(retryAt)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := newSetupHelpFake()
			fake.sendOutcome = tc.outcome
			fake.sendRetryAt = retryAt
			_, mux := newSetupHelpProtectedTestMux(t, fake)
			cookie := setupHelpSessionCookie(t, "setup-help-outcome-user", "outcome")

			rec := setupHelpDo(t, mux, http.MethodPost, "/help/setup/messages", cookie, url.Values{"message": {"hello"}}, true)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200; body: %s", rec.Code, rec.Body.String())
			}
			body := rec.Body.String()
			if !strings.Contains(html.UnescapeString(body), tc.wantText) {
				t.Errorf("response missing %q: %s", tc.wantText, body)
			}
			if strings.Contains(body, `id="setup-help-form"`) {
				t.Errorf("response still offers a form after %s outcome: %s", tc.name, body)
			}
		})
	}
}

func TestSetupHelp_FailuresStatePlainWordsAndOfferRetry(t *testing.T) {
	t.Run("unavailable availability", func(t *testing.T) {
		fake := newSetupHelpFake()
		fake.setAvailability("setup-help-fail-user", setuphelp.Availability{State: setuphelp.AvailabilityUnavailable})
		_, mux := newSetupHelpProtectedTestMux(t, fake)
		cookie := setupHelpSessionCookie(t, "setup-help-fail-user", "fail")

		page := setupHelpDo(t, mux, http.MethodGet, "/help/setup", cookie, nil, false)
		if page.Code != http.StatusOK {
			t.Fatalf("page status = %d, want 200; body: %s", page.Code, page.Body.String())
		}
		body := page.Body.String()
		for _, want := range []string{setupHelpUnavailableNotice, "setup-help-retry", `href="/help/setup"`} {
			if !strings.Contains(body, want) {
				t.Errorf("page missing %q: %s", want, body)
			}
		}
		if strings.Contains(body, `id="setup-help-form"`) {
			t.Errorf("page offers a form while unavailable: %s", body)
		}

		send := setupHelpDo(t, mux, http.MethodPost, "/help/setup/messages", cookie, url.Values{"message": {"hello"}}, true)
		if send.Code != http.StatusOK || !strings.Contains(send.Body.String(), setupHelpUnavailableNotice) {
			t.Errorf("send while unavailable: status %d body %s", send.Code, send.Body.String())
		}
		if len(fake.sent()) != 0 {
			t.Fatalf("Send called %d times while unavailable, want 0", len(fake.sent()))
		}
	})

	t.Run("availability error", func(t *testing.T) {
		fake := newSetupHelpFake()
		fake.availabilityErr = errors.New("whagent-net dial failed")
		_, mux := newSetupHelpProtectedTestMux(t, fake)
		cookie := setupHelpSessionCookie(t, "setup-help-availerr-user", "availerr")

		page := setupHelpDo(t, mux, http.MethodGet, "/help/setup", cookie, nil, false)
		if page.Code != http.StatusOK {
			t.Fatalf("page status = %d, want 200; body: %s", page.Code, page.Body.String())
		}
		body := page.Body.String()
		for _, want := range []string{setupHelpUnavailableNotice, "setup-help-retry"} {
			if !strings.Contains(body, want) {
				t.Errorf("page missing %q: %s", want, body)
			}
		}
	})

	t.Run("conversation error", func(t *testing.T) {
		fake := newSetupHelpFake()
		fake.conversationErr = errors.New("transcript read failed")
		_, mux := newSetupHelpProtectedTestMux(t, fake)
		cookie := setupHelpSessionCookie(t, "setup-help-converr-user", "converr")

		page := setupHelpDo(t, mux, http.MethodGet, "/help/setup", cookie, nil, false)
		if page.Code != http.StatusOK {
			t.Fatalf("page status = %d, want 200; body: %s", page.Code, page.Body.String())
		}
		body := page.Body.String()
		for _, want := range []string{setupHelpUnavailableNotice, "setup-help-retry"} {
			if !strings.Contains(body, want) {
				t.Errorf("page missing %q: %s", want, body)
			}
		}

		poll := setupHelpDo(t, mux, http.MethodGet, "/help/setup/turn", cookie, nil, true)
		if poll.Code != http.StatusOK {
			t.Fatalf("poll status = %d, want 200; body: %s", poll.Code, poll.Body.String())
		}
		if !strings.Contains(poll.Body.String(), setupHelpUnavailableNotice) {
			t.Errorf("poll missing unavailable notice: %s", poll.Body.String())
		}
	})

	t.Run("failed turn offers retry that resends last message", func(t *testing.T) {
		fake := newSetupHelpFake()
		fake.setConversation("setup-help-retry-user", []setuphelp.Message{
			{Turn: 1, Role: "user", Text: "My board is not joining Wi-Fi"},
		}, setuphelp.TurnStateFailed)
		_, mux := newSetupHelpProtectedTestMux(t, fake)
		cookie := setupHelpSessionCookie(t, "setup-help-retry-user", "retry")

		page := setupHelpDo(t, mux, http.MethodGet, "/help/setup", cookie, nil, false)
		if page.Code != http.StatusOK {
			t.Fatalf("page status = %d, want 200; body: %s", page.Code, page.Body.String())
		}
		body := page.Body.String()
		for _, want := range []string{setupHelpFailedNotice, "setup-help-retry", "My board is not joining Wi-Fi"} {
			if !strings.Contains(body, want) {
				t.Errorf("page missing %q: %s", want, body)
			}
		}

		retry := setupHelpDo(t, mux, http.MethodPost, "/help/setup/messages", cookie, url.Values{"retry": {"1"}}, true)
		if retry.Code != http.StatusOK {
			t.Fatalf("retry status = %d, want 200; body: %s", retry.Code, retry.Body.String())
		}
		if !strings.Contains(retry.Body.String(), `id="setup-help-working"`) {
			t.Errorf("retry response has no working indicator: %s", retry.Body.String())
		}
		sends := fake.sent()
		if len(sends) != 1 || sends[0].text != "My board is not joining Wi-Fi" {
			t.Fatalf("retry Send calls = %+v, want one retry of the last user message", sends)
		}
	})

	t.Run("failed send outcome offers retry and keeps text", func(t *testing.T) {
		fake := newSetupHelpFake()
		fake.sendOutcome = setuphelp.SendTurnFailed
		_, mux := newSetupHelpProtectedTestMux(t, fake)
		cookie := setupHelpSessionCookie(t, "setup-help-sendfail-user", "sendfail")

		rec := setupHelpDo(t, mux, http.MethodPost, "/help/setup/messages", cookie, url.Values{"message": {"hello agent"}}, true)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body: %s", rec.Code, rec.Body.String())
		}
		body := rec.Body.String()
		for _, want := range []string{setupHelpSendFailedNotice, "setup-help-retry", "hello agent"} {
			if !strings.Contains(body, want) {
				t.Errorf("response missing %q: %s", want, body)
			}
		}
	})

	t.Run("send error offers retry", func(t *testing.T) {
		fake := newSetupHelpFake()
		fake.sendErr = errors.New("whagent-net unavailable")
		_, mux := newSetupHelpProtectedTestMux(t, fake)
		cookie := setupHelpSessionCookie(t, "setup-help-senderr-user", "senderr")

		rec := setupHelpDo(t, mux, http.MethodPost, "/help/setup/messages", cookie, url.Values{"message": {"hello agent"}}, true)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body: %s", rec.Code, rec.Body.String())
		}
		body := rec.Body.String()
		for _, want := range []string{setupHelpUnavailableNotice, "setup-help-retry"} {
			if !strings.Contains(body, want) {
				t.Errorf("response missing %q: %s", want, body)
			}
		}
	})
}

func TestSetupHelpWhagentDown_OtherPagesStillWork(t *testing.T) {
	fake := newSetupHelpFake()
	fake.availabilityErr = errors.New("whagent-net unreachable")
	_, mux := newSetupHelpProtectedTestMux(t, fake)
	cookie := setupHelpSessionCookie(t, "setup-help-down-user", "down")

	for _, path := range []string{"/", "/flash"} {
		rec := setupHelpDo(t, mux, http.MethodGet, path, cookie, nil, false)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200; body: %s", path, rec.Code, rec.Body.String())
		}
	}

	page := setupHelpDo(t, mux, http.MethodGet, "/help/setup", cookie, nil, false)
	if page.Code != http.StatusOK {
		t.Fatalf("GET /help/setup status = %d, want 200; body: %s", page.Code, page.Body.String())
	}
	if !strings.Contains(page.Body.String(), setupHelpUnavailableNotice) {
		t.Errorf("GET /help/setup missing unavailable notice: %s", page.Body.String())
	}
	if !strings.Contains(page.Body.String(), "setup-help-retry") {
		t.Errorf("GET /help/setup missing retry control: %s", page.Body.String())
	}
}

func TestSetupHelpPage_WarnsStoredAndNeverAsksForSecrets(t *testing.T) {
	fake := newSetupHelpFake()
	_, mux := newSetupHelpProtectedTestMux(t, fake)
	cookie := setupHelpSessionCookie(t, "setup-help-warning-user", "warning")

	page := setupHelpDo(t, mux, http.MethodGet, "/help/setup", cookie, nil, false)
	if page.Code != http.StatusOK {
		t.Fatalf("page status = %d, want 200; body: %s", page.Code, page.Body.String())
	}
	body := page.Body.String()
	for _, want := range []string{
		"Anything you type here is stored.",
		"Never type passwords, Wi-Fi keys, device secrets or enrolment codes.",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page missing warning %q: %s", want, body)
		}
	}
	if strings.Contains(body, `type="password"`) {
		t.Errorf("page asks for a password: %s", body)
	}
	start := strings.Index(body, `id="setup-help-form"`)
	if start < 0 {
		t.Fatalf("page has no send form: %s", body)
	}
	end := strings.Index(body[start:], "</form>")
	if end < 0 {
		t.Fatalf("send form is not closed: %s", body)
	}
	form := body[start : start+end]
	if strings.Count(form, "<textarea") != 1 {
		t.Errorf("send form has %d textareas, want 1: %s", strings.Count(form, "<textarea"), form)
	}
	if strings.Contains(form, `name="password"`) || strings.Contains(form, `name="wifi`) || strings.Contains(form, `name="enrol`) {
		t.Errorf("send form asks for secret fields: %s", form)
	}
}
