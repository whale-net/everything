package main

import (
	"context"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/whale-net/everything/whagent_net/events"
	whagentpb "github.com/whale-net/everything/whagent_net/protos"
	"github.com/whale-net/everything/whagent_net/responsecontract"
	"github.com/whale-net/everything/whagent_net/ui/components"
)

// turnResponseFakeServer serves both the session-detail read path and the
// composer send path for this file's preview/send/display tests.
type turnResponseFakeServer struct {
	whagentpb.UnimplementedSessionServiceServer

	mu sync.Mutex

	session *whagentpb.Session
	events  []*whagentpb.TranscriptEvent

	latestAgent   *whagentpb.AgentDefinition
	getAgentCalls int

	sendTurnCalls int
	sendTurnReq   *whagentpb.SendTurnRequest
	sendTurnErr   error
}

func (f *turnResponseFakeServer) GetSession(context.Context, *whagentpb.GetSessionRequest) (*whagentpb.GetSessionResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return &whagentpb.GetSessionResponse{Session: f.session}, nil
}

func (f *turnResponseFakeServer) ReadTranscript(_ context.Context, req *whagentpb.ReadTranscriptRequest) (*whagentpb.ReadTranscriptResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*whagentpb.TranscriptEvent
	next := req.GetFromSeq()
	for _, ev := range f.events {
		if ev.GetSeq() < req.GetFromSeq() {
			continue
		}
		out = append(out, ev)
		if ev.GetSeq()+1 > next {
			next = ev.GetSeq() + 1
		}
	}
	return &whagentpb.ReadTranscriptResponse{Events: out, NextFromSeq: next}, nil
}

func (f *turnResponseFakeServer) GetSessionUsage(context.Context, *whagentpb.GetSessionUsageRequest) (*whagentpb.GetSessionUsageResponse, error) {
	return &whagentpb.GetSessionUsageResponse{Usage: &whagentpb.SessionUsage{TurnCap: 100, CostCapUsd: 1}}, nil
}

func (f *turnResponseFakeServer) SendTurn(_ context.Context, req *whagentpb.SendTurnRequest) (*whagentpb.SendTurnResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sendTurnCalls++
	f.sendTurnReq = req
	if f.sendTurnErr != nil {
		return nil, f.sendTurnErr
	}
	return &whagentpb.SendTurnResponse{Session: f.session}, nil
}

func (f *turnResponseFakeServer) GetAgent(context.Context, *whagentpb.GetAgentRequest) (*whagentpb.GetAgentResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.getAgentCalls++
	if f.latestAgent != nil {
		return &whagentpb.GetAgentResponse{Current: f.latestAgent}, nil
	}
	return nil, status.Error(codes.NotFound, "no agent")
}

func (f *turnResponseFakeServer) appendEvent(ev *whagentpb.TranscriptEvent) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, ev)
}

func (f *turnResponseFakeServer) lastSendTurn() *whagentpb.SendTurnRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sendTurnReq
}

func (f *turnResponseFakeServer) sendCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sendTurnCalls
}

func (f *turnResponseFakeServer) agentCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.getAgentCalls
}

func turnResponseInt32(n int32) *int32 { return &n }

func turnResponseStringSchema() *whagentpb.ResponseSchema {
	return &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
		Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING,
	}}
}

func turnResponseBoolSchema() *whagentpb.ResponseSchema {
	return &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
		Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_BOOLEAN,
	}}
}

func turnResponseSession(sessionID uuid.UUID, settings *whagentpb.ResponseSettings, onBehalfOf *whagentpb.Subject) *whagentpb.Session {
	now := timestamppb.New(time.Now())
	return &whagentpb.Session{
		SessionId:        sessionID.String(),
		State:            whagentpb.SessionState_SESSION_STATE_RUNNING,
		AgentId:          "code-review",
		Subject:          onBehalfOf,
		OnBehalfOf:       onBehalfOf,
		CreatedAt:        now,
		UpdatedAt:        now,
		ResponseSettings: settings,
	}
}

func turnResponseApp(t *testing.T, srv *turnResponseFakeServer) *App {
	t.Helper()
	return &App{
		auth:    devModeAuthenticator(t),
		session: newBufconnUISessionClient(t, srv),
	}
}

func turnResponsePinnedView() components.SessionView {
	return sessionToView(turnResponseSession(uuid.New(), &whagentpb.ResponseSettings{
		Schema:       turnResponseStringSchema(),
		AttemptLimit: turnResponseInt32(5),
	}, ownerSubject()))
}

func turnResponseUnpinnedView() components.SessionView {
	return sessionToView(turnResponseSession(uuid.New(), nil, ownerSubject()))
}

func responseFormErrorText(data components.TurnResponseControlsData) string {
	return firstResponseFormError(data)
}

func requireTurnResponseBodyContains(t *testing.T, body, want string) {
	t.Helper()
	if !strings.Contains(body, want) {
		t.Fatalf("expected rendered body to contain %q", want)
	}
}

func requireTurnResponseBodyNotContains(t *testing.T, body, want string) {
	t.Helper()
	if strings.Contains(body, want) {
		t.Fatalf("expected rendered body not to contain %q", want)
	}
}

// This file's Testing-lane coverage exercises preview and retained composer
// settings; the initial implementation smoke test guards pinned resolution.
func TestBuildTurnResponseControls_InheritPinnedDefaults(t *testing.T) {
	limit := int32(5)
	schema := &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
		Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING,
	}}
	sess := &whagentpb.Session{
		AgentId: "code-review",
		ResponseSettings: &whagentpb.ResponseSettings{
			Schema:       schema,
			AttemptLimit: &limit,
		},
	}
	view := sessionToView(sess)
	data, override := buildTurnResponseControls("sess-1", view, "inherit", "", "")
	require.Nil(t, override)
	require.True(t, data.PreviewEnforced)
	require.Equal(t, int32(5), data.PreviewLimit)
	require.Equal(t, "code-review", data.AgentID)
}

func TestTurnResponseDetail_PinnedRevisionWinsOverLatestAgent(t *testing.T) {
	sessionID := uuid.New()
	srv := &turnResponseFakeServer{
		session: turnResponseSession(sessionID, &whagentpb.ResponseSettings{
			Schema:       turnResponseStringSchema(),
			AttemptLimit: turnResponseInt32(5),
		}, ownerSubject()),
		latestAgent: &whagentpb.AgentDefinition{
			AgentId: "code-review",
			ResponseSettings: &whagentpb.ResponseSettings{
				Schema:       turnResponseBoolSchema(),
				AttemptLimit: turnResponseInt32(2),
			},
		},
	}
	app := turnResponseApp(t, srv)

	w := renderSessionDetail(t, app, sessionID)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	raw := w.Body.String()
	plain := html.UnescapeString(raw)
	for _, want := range []string{
		"Pinned agent revision:",
		"code-review",
		"response schema pinned",
		"attempt limit 5",
		"Effective: enforced (inherit)",
		`id="turn-response-controls"`,
		`name="response_mode"`,
		`name="response_schema"`,
		`name="response_attempt_limit"`,
	} {
		require.Contains(t, plain, want)
	}
	require.Regexp(t, `<option value="inherit"[^>]*selected`, raw)
	require.NotContains(t, plain, "no schema pinned")
	require.NotContains(t, plain, "attempt limit 2")
	require.Zero(t, srv.agentCalls(), "composer must use pinned GetSession data, never latest agent defaults")

	// Mid-session revision change: preview still resolves from the pinned
	// session revision, not the newer agent definition.
	w = postForm(t, app, app.handleTurnResponsePreview, "/sessions/"+sessionID.String()+"/turns/preview", sessionID.String(), url.Values{
		"response_mode": {"inherit"},
		"input":         {"DRAFT_PROMPT_STAYS_CLIENT_SIDE"},
	})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	plain = html.UnescapeString(w.Body.String())
	require.Contains(t, plain, "Effective: enforced (inherit)")
	require.Contains(t, plain, "attempt limit 5")
	require.Contains(t, plain, `id="turn-response-controls"`)
	require.NotContains(t, plain, "DRAFT_PROMPT_STAYS_CLIENT_SIDE", "preview swaps controls only and must not render a draft prompt/answer")
	require.NotContains(t, plain, `name="input"`)
	require.NotContains(t, plain, "chat-start")
	require.Zero(t, srv.agentCalls())
}

// The one-turn response settings must be collapsed behind the gear popover
// above the input pill, and a preview swap must replace only the controls
// inside it so the popover never closes on change.
func TestTurnResponseDetail_SettingsLiveInClosedGearPopover(t *testing.T) {
	sessionID := uuid.New()
	srv := &turnResponseFakeServer{
		session: turnResponseSession(sessionID, &whagentpb.ResponseSettings{
			Schema:       turnResponseStringSchema(),
			AttemptLimit: turnResponseInt32(5),
		}, ownerSubject()),
	}
	app := turnResponseApp(t, srv)

	w := renderSessionDetail(t, app, sessionID)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	raw := w.Body.String()
	require.Regexp(t, `<details id="turn-response-menu" class="[^"]*dropdown[^"]*">`, raw)
	require.NotRegexp(t, `<details id="turn-response-menu"[^>]*\bopen\b`, raw)
	require.Contains(t, raw, `aria-label="Session settings"`)

	menu := strings.Index(raw, `id="turn-response-menu"`)
	controls := strings.Index(raw, `id="turn-response-controls"`)
	pill := strings.Index(raw, `placeholder="Send a message..."`)
	require.True(t, menu >= 0 && controls > menu && pill > controls,
		"controls must sit inside the popover above the input pill (menu=%d controls=%d pill=%d)", menu, controls, pill)

	w = postForm(t, app, app.handleTurnResponsePreview, "/sessions/"+sessionID.String()+"/turns/preview", sessionID.String(), url.Values{
		"response_mode": {"inherit"},
	})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `id="turn-response-controls"`)
	require.NotContains(t, w.Body.String(), `id="turn-response-menu"`, "preview swap must leave the popover wrapper in place")
}

func TestTurnResponseDetail_NoPinnedSchemaShowsDisabledDefaultPreview(t *testing.T) {
	sessionID := uuid.New()
	srv := &turnResponseFakeServer{
		session: turnResponseSession(sessionID, nil, ownerSubject()),
		latestAgent: &whagentpb.AgentDefinition{
			AgentId: "code-review",
			ResponseSettings: &whagentpb.ResponseSettings{
				Schema:       turnResponseBoolSchema(),
				AttemptLimit: turnResponseInt32(2),
			},
		},
	}
	app := turnResponseApp(t, srv)

	w := renderSessionDetail(t, app, sessionID)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	plain := html.UnescapeString(w.Body.String())
	require.Contains(t, plain, "no schema pinned")
	require.Contains(t, plain, "attempt limit 3 (default)")
	require.Contains(t, plain, "Effective: disabled (inherit)")
	require.Contains(t, plain, "attempt limit 3")
	require.NotContains(t, plain, "response schema pinned")
	require.NotContains(t, plain, "attempt limit 2")
	require.Zero(t, srv.agentCalls())
}

func TestTurnResponsePreview_HttpIdentifiesInvalidInputAndRetainsEdits(t *testing.T) {
	sessionID := uuid.New()
	srv := &turnResponseFakeServer{
		session: turnResponseSession(sessionID, &whagentpb.ResponseSettings{
			Schema:       turnResponseStringSchema(),
			AttemptLimit: turnResponseInt32(5),
		}, ownerSubject()),
	}
	app := turnResponseApp(t, srv)

	t.Run("valid replacement preview", func(t *testing.T) {
		w := postForm(t, app, app.handleTurnResponsePreview, "/sessions/"+sessionID.String()+"/turns/preview", sessionID.String(), url.Values{
			"response_mode":          {"replace"},
			"response_schema":        {`{"type":"boolean"}`},
			"response_attempt_limit": {"8"},
			"input":                  {"DRAFT_PROMPT"},
		})
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		raw := w.Body.String()
		plain := html.UnescapeString(raw)
		for _, want := range []string{
			`id="turn-response-controls"`,
			"Effective: enforced (replace)",
			"attempt limit 8",
			"Pinned agent revision:",
			"attempt limit 5",
			`{"type":"boolean"}`,
			`value="8"`,
		} {
			require.Contains(t, plain, want)
		}
		require.Regexp(t, `<option value="replace"[^>]*selected`, raw)
		require.NotContains(t, plain, "DRAFT_PROMPT")
		require.NotContains(t, plain, `name="input"`)
		require.NotContains(t, plain, `data-response-status`)
	})

	t.Run("invalid schema retains schema and limit inline", func(t *testing.T) {
		schema := `{"type":"string","min_length":5,"max_length":2,"enum_values":["OFFENDING_SECRET"]}`
		w := postForm(t, app, app.handleTurnResponsePreview, "/sessions/"+sessionID.String()+"/turns/preview", sessionID.String(), url.Values{
			"response_mode":          {"replace"},
			"response_schema":        {schema},
			"response_attempt_limit": {"4"},
			"input":                  {"DRAFT_PROMPT"},
		})
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		raw := w.Body.String()
		plain := html.UnescapeString(raw)
		require.Contains(t, plain, `id="turn-response-controls"`)
		require.Contains(t, plain, `id="turn-response-schema-error"`)
		require.Contains(t, plain, `role="alert"`)
		require.Contains(t, plain, schema)
		require.Regexp(t, `<option value="replace"[^>]*selected`, raw)
		require.Contains(t, raw, `value="4"`)
		require.NotContains(t, plain, "DRAFT_PROMPT")
		require.Equal(t, 1, strings.Count(plain, "OFFENDING_SECRET"), "inline error must not echo the offending value")
	})

	t.Run("out of range limit retains replacement schema and limit", func(t *testing.T) {
		w := postForm(t, app, app.handleTurnResponsePreview, "/sessions/"+sessionID.String()+"/turns/preview", sessionID.String(), url.Values{
			"response_mode":          {"replace"},
			"response_schema":        {`{"type":"boolean"}`},
			"response_attempt_limit": {"99"},
		})
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		plain := html.UnescapeString(w.Body.String())
		require.Contains(t, plain, `id="turn-response-preview-error"`)
		require.Contains(t, plain, "responseOverride.attemptLimit")
		require.Contains(t, plain, "between 1 and 10")
		require.Contains(t, plain, `{"type":"boolean"}`)
		require.Contains(t, html.UnescapeString(w.Body.String()), `value="99"`)
	})

	t.Run("non numeric limit retains input", func(t *testing.T) {
		w := postForm(t, app, app.handleTurnResponsePreview, "/sessions/"+sessionID.String()+"/turns/preview", sessionID.String(), url.Values{
			"response_mode":          {"disable"},
			"response_attempt_limit": {"abc"},
		})
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		plain := html.UnescapeString(w.Body.String())
		require.Contains(t, plain, `id="turn-response-limit-error"`)
		require.Contains(t, plain, "attemptLimit: must be a whole number")
		require.Regexp(t, `<option value="disable"[^>]*selected`, w.Body.String())
		require.Contains(t, plain, `value="abc"`)
	})
}

func TestBuildTurnResponseControls_ModeMatrix(t *testing.T) {
	pinned := turnResponsePinnedView()
	unpinned := turnResponseUnpinnedView()
	limitSeven := turnResponseInt32(7)
	limitTwo := turnResponseInt32(2)
	limitEight := turnResponseInt32(8)
	limitOne := turnResponseInt32(1)

	tests := []struct {
		name               string
		view               components.SessionView
		mode               string
		schema             string
		limit              string
		wantNilOverride    bool
		wantMode           whagentpb.TurnResponseMode
		wantOverrideSchema bool
		wantOverrideLimit  *int32
		wantPreviewMode    string
		wantEnforced       bool
		wantPreviewLimit   int32
		wantErrContains    string
	}{
		{
			name:             "inherit unpinned has no override and default preview",
			view:             unpinned,
			mode:             "inherit",
			wantNilOverride:  true,
			wantPreviewMode:  "inherit",
			wantEnforced:     false,
			wantPreviewLimit: responsecontract.DefaultAttemptLimit,
		},
		{
			name:             "inherit pinned schema and limit",
			view:             pinned,
			mode:             "inherit",
			wantNilOverride:  true,
			wantPreviewMode:  "inherit",
			wantEnforced:     true,
			wantPreviewLimit: 5,
		},
		{
			name:             "blank mode defaults to inherit",
			view:             pinned,
			mode:             "   ",
			wantNilOverride:  true,
			wantPreviewMode:  "inherit",
			wantEnforced:     true,
			wantPreviewLimit: 5,
		},
		{
			name:              "inherit with explicit limit",
			view:              pinned,
			mode:              "inherit",
			limit:             "7",
			wantMode:          whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_INHERIT,
			wantOverrideLimit: limitSeven,
			wantPreviewMode:   "inherit",
			wantEnforced:      true,
			wantPreviewLimit:  7,
		},
		{
			name:              "inherit with explicit limit on unpinned schema stays disabled",
			view:              unpinned,
			mode:              "inherit",
			limit:             "1",
			wantMode:          whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_INHERIT,
			wantOverrideLimit: limitOne,
			wantPreviewMode:   "inherit",
			wantEnforced:      false,
			wantPreviewLimit:  1,
		},
		{
			name:             "disable pinned",
			view:             pinned,
			mode:             "disable",
			wantMode:         whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_DISABLE,
			wantPreviewMode:  "disable",
			wantEnforced:     false,
			wantPreviewLimit: 5,
		},
		{
			name:              "disable with explicit limit",
			view:              pinned,
			mode:              "disable",
			limit:             "2",
			wantMode:          whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_DISABLE,
			wantOverrideLimit: limitTwo,
			wantPreviewMode:   "disable",
			wantEnforced:      false,
			wantPreviewLimit:  2,
		},
		{
			name:               "replace pinned with replacement schema and limit",
			view:               pinned,
			mode:               "replace",
			schema:             `{"type":"boolean"}`,
			limit:              "8",
			wantMode:           whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_REPLACE,
			wantOverrideSchema: true,
			wantOverrideLimit:  limitEight,
			wantPreviewMode:    "replace",
			wantEnforced:       true,
			wantPreviewLimit:   8,
		},
		{
			name:               "replace unpinned uses default limit",
			view:               unpinned,
			mode:               "replace",
			schema:             `{"type":"boolean"}`,
			wantMode:           whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_REPLACE,
			wantOverrideSchema: true,
			wantPreviewMode:    "replace",
			wantEnforced:       true,
			wantPreviewLimit:   responsecontract.DefaultAttemptLimit,
		},
		{
			name:            "unsupported mode rejected",
			view:            pinned,
			mode:            "bogus",
			wantErrContains: "responseOverride.mode: unsupported mode",
		},
		{
			name:            "replace without schema rejected",
			view:            pinned,
			mode:            "replace",
			wantErrContains: "responseOverride.schema: replacement schema is required",
		},
		{
			name:            "replace with invalid schema rejected with path",
			view:            pinned,
			mode:            "replace",
			schema:          `{"type":"unsupported"}`,
			wantErrContains: "root.type",
		},
		{
			name:            "non numeric limit rejected",
			view:            pinned,
			mode:            "inherit",
			limit:           "abc",
			wantErrContains: "attemptLimit: must be a whole number",
		},
		{
			name:            "out of range limit rejected",
			view:            pinned,
			mode:            "disable",
			limit:           "11",
			wantErrContains: "attempt limit must be between 1 and 10",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			data, override := buildTurnResponseControls("sess-1", tc.view, tc.mode, tc.schema, tc.limit)
			require.Equal(t, tc.schema, data.SchemaJSON, "unsaved schema input must be retained")
			require.Equal(t, strings.TrimSpace(tc.limit), data.AttemptLimit, "unsaved limit input must be retained")

			if tc.wantErrContains != "" {
				require.Nil(t, override)
				require.Contains(t, responseFormErrorText(data), tc.wantErrContains)
				return
			}

			require.Empty(t, responseFormErrorText(data))
			require.Equal(t, tc.wantPreviewMode, data.PreviewMode)
			require.Equal(t, tc.wantEnforced, data.PreviewEnforced)
			require.Equal(t, tc.wantPreviewLimit, data.PreviewLimit)

			if tc.wantNilOverride {
				require.Nil(t, override)
				return
			}
			require.NotNil(t, override)
			require.Equal(t, tc.wantMode, override.GetMode())
			if tc.wantOverrideSchema {
				require.NotNil(t, override.GetSchema())
			} else {
				require.Nil(t, override.GetSchema())
			}
			if tc.wantOverrideLimit != nil {
				require.NotNil(t, override.AttemptLimit)
				require.Equal(t, *tc.wantOverrideLimit, override.GetAttemptLimit())
			} else {
				require.Nil(t, override.AttemptLimit)
			}
		})
	}
}

func TestBuildTurnResponseControls_LimitBoundaries(t *testing.T) {
	pinned := turnResponsePinnedView()
	modes := []struct {
		mode     string
		schema   string
		wantMode whagentpb.TurnResponseMode
	}{
		{"inherit", "", whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_INHERIT},
		{"replace", `{"type":"boolean"}`, whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_REPLACE},
		{"disable", "", whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_DISABLE},
	}
	limits := []struct {
		value string
		valid bool
		want  int32
	}{
		{"0", false, 0},
		{"1", true, 1},
		{"10", true, 10},
		{"11", false, 0},
		{"-1", false, 0},
		{"abc", false, 0},
	}

	for _, m := range modes {
		for _, l := range limits {
			t.Run(m.mode+"/"+l.value, func(t *testing.T) {
				data, override := buildTurnResponseControls("sess-1", pinned, m.mode, m.schema, l.value)
				require.Equal(t, l.value, data.AttemptLimit)
				if l.valid {
					require.Empty(t, responseFormErrorText(data))
					require.NotNil(t, override)
					require.Equal(t, m.wantMode, override.GetMode())
					require.NotNil(t, override.AttemptLimit)
					require.Equal(t, l.want, override.GetAttemptLimit())
					require.Equal(t, l.want, data.PreviewLimit)
					return
				}
				require.Nil(t, override)
				errText := responseFormErrorText(data)
				require.NotEmpty(t, errText)
				if l.value == "abc" {
					require.Contains(t, errText, "whole number")
				} else {
					require.Contains(t, errText, "between 1 and 10")
				}
			})
		}
	}
}

func TestHandleSendTurn_ForwardsOneTurnOverrideAndResetsToInheritOnSuccess(t *testing.T) {
	limitOne := turnResponseInt32(1)
	limitTen := turnResponseInt32(10)
	limitFour := turnResponseInt32(4)
	tests := []struct {
		name            string
		mode            string
		schema          string
		limit           string
		wantNilOverride bool
		wantMode        whagentpb.TurnResponseMode
		wantSchema      bool
		wantLimit       *int32
	}{
		{"omitted inherits", "", "", "", true, 0, false, nil},
		{"inherit lower bound", "inherit", "", "1", false, whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_INHERIT, false, limitOne},
		{"inherit upper bound", "inherit", "", "10", false, whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_INHERIT, false, limitTen},
		{"disable", "disable", "", "", false, whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_DISABLE, false, nil},
		{"replace", "replace", `{"type":"boolean"}`, "4", false, whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_REPLACE, true, limitFour},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sessionID := uuid.New()
			srv := &turnResponseFakeServer{
				session: turnResponseSession(sessionID, &whagentpb.ResponseSettings{
					Schema:       turnResponseStringSchema(),
					AttemptLimit: turnResponseInt32(5),
				}, ownerSubject()),
			}
			app := turnResponseApp(t, srv)

			w := postForm(t, app, app.handleSendTurn, "/sessions/"+sessionID.String()+"/turns", sessionID.String(), url.Values{
				"input":                  {"answer this"},
				"response_mode":          {tc.mode},
				"response_schema":        {tc.schema},
				"response_attempt_limit": {tc.limit},
			})
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			req := srv.lastSendTurn()
			require.NotNil(t, req)
			require.Equal(t, sessionID.String(), req.GetSessionId())
			require.Equal(t, "answer this", req.GetInput())

			override := req.GetResponseOverride()
			if tc.wantNilOverride {
				require.Nil(t, override)
			} else {
				require.NotNil(t, override)
				require.Equal(t, tc.wantMode, override.GetMode())
				if tc.wantSchema {
					require.NotNil(t, override.GetSchema())
					require.Equal(t, whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_BOOLEAN, override.GetSchema().GetRoot().GetType())
				} else {
					require.Nil(t, override.GetSchema())
				}
				if tc.wantLimit != nil {
					require.NotNil(t, override.AttemptLimit)
					require.Equal(t, *tc.wantLimit, override.GetAttemptLimit())
				} else {
					require.Nil(t, override.AttemptLimit)
				}
			}

			raw := w.Body.String()
			plain := html.UnescapeString(raw)
			require.Regexp(t, `<option value="inherit"[^>]*selected`, raw, "next turn must default to inheritance after a successful send")
			require.NotRegexp(t, `<option value="replace"[^>]*selected`, raw)
			require.NotRegexp(t, `<option value="disable"[^>]*selected`, raw)
			require.Contains(t, plain, `id="turn-composer"`)
			require.Contains(t, plain, "attempt limit 5", "pinned values still shown after reset")
			require.NotContains(t, plain, "answer this", "successful send clears the prompt")
		})
	}
}

func TestHandleSendTurn_FailedSendRetainsPromptAndSettings(t *testing.T) {
	sessionID := uuid.New()
	srv := &turnResponseFakeServer{
		session: turnResponseSession(sessionID, &whagentpb.ResponseSettings{
			Schema:       turnResponseStringSchema(),
			AttemptLimit: turnResponseInt32(5),
		}, ownerSubject()),
		sendTurnErr: status.Error(codes.FailedPrecondition, "session is busy"),
	}
	app := turnResponseApp(t, srv)

	w := postForm(t, app, app.handleSendTurn, "/sessions/"+sessionID.String()+"/turns", sessionID.String(), url.Values{
		"input":                  {"keep this draft prompt"},
		"response_mode":          {"replace"},
		"response_schema":        {`{"type":"boolean"}`},
		"response_attempt_limit": {"4"},
	})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, 1, srv.sendCalls())
	raw := w.Body.String()
	plain := html.UnescapeString(raw)
	require.Contains(t, plain, "keep this draft prompt")
	require.Contains(t, plain, "session is busy")
	require.Regexp(t, `<option value="replace"[^>]*selected`, raw)
	require.NotRegexp(t, `<option value="inherit"[^>]*selected`, raw)
	require.Contains(t, plain, `{"type":"boolean"}`)
	require.Contains(t, plain, `value="4"`)
	require.Contains(t, plain, "Effective: enforced (replace)")
	require.Contains(t, plain, "attempt limit 4")
	require.Contains(t, plain, "attempt limit 5", "pinned revision summary remains intact")
	require.NotContains(t, plain, "rpc error")
}

func TestHandleSendTurn_InvalidResponseFormNeverSendsAndRetainsPrompt(t *testing.T) {
	tests := []struct {
		name       string
		mode       string
		schema     string
		limit      string
		wantErr    string
		wantSchema string
	}{
		{
			name:    "missing replacement schema",
			mode:    "replace",
			limit:   "4",
			wantErr: "replacement schema is required",
		},
		{
			name:    "out of range turn limit",
			mode:    "inherit",
			limit:   "99",
			wantErr: "between 1 and 10",
		},
		{
			name:    "non numeric turn limit",
			mode:    "disable",
			limit:   "abc",
			wantErr: "whole number",
		},
		{
			name:       "invalid schema",
			mode:       "replace",
			schema:     `{"type":"unsupported"}`,
			limit:      "4",
			wantErr:    "root.type",
			wantSchema: `{"type":"unsupported"}`,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sessionID := uuid.New()
			srv := &turnResponseFakeServer{
				session: turnResponseSession(sessionID, &whagentpb.ResponseSettings{
					Schema:       turnResponseStringSchema(),
					AttemptLimit: turnResponseInt32(5),
				}, ownerSubject()),
			}
			app := turnResponseApp(t, srv)

			w := postForm(t, app, app.handleSendTurn, "/sessions/"+sessionID.String()+"/turns", sessionID.String(), url.Values{
				"input":                  {"unsent prompt stays"},
				"response_mode":          {tc.mode},
				"response_schema":        {tc.schema},
				"response_attempt_limit": {tc.limit},
			})
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			require.Zero(t, srv.sendCalls(), "invalid response settings must be rejected before model execution")
			raw := w.Body.String()
			plain := html.UnescapeString(raw)
			require.Contains(t, plain, "unsent prompt stays")
			require.Contains(t, plain, tc.wantErr)
			require.Regexp(t, `<option value="`+tc.mode+`"[^>]*selected`, raw)
			require.Contains(t, plain, `value="`+tc.limit+`"`)
			if tc.wantSchema != "" {
				require.Contains(t, plain, tc.wantSchema)
			}
			require.NotContains(t, plain, "rpc error")
		})
	}
}

func TestTurnResponseControls_NonOwnerCannotPreviewDetailOrSend(t *testing.T) {
	sessionID := uuid.New()
	srv := &turnResponseFakeServer{
		session: turnResponseSession(sessionID, &whagentpb.ResponseSettings{
			Schema:       turnResponseStringSchema(),
			AttemptLimit: turnResponseInt32(5),
		}, nonOwnerSubject()),
	}
	app := turnResponseApp(t, srv)

	w := renderSessionDetail(t, app, sessionID)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	plain := html.UnescapeString(w.Body.String())
	require.NotContains(t, plain, `id="composer-slot"`)
	require.NotContains(t, plain, `id="turn-response-controls"`)
	require.NotContains(t, plain, `name="response_mode"`)

	w = postForm(t, app, app.handleTurnResponsePreview, "/sessions/"+sessionID.String()+"/turns/preview", sessionID.String(), url.Values{
		"response_mode":   {"replace"},
		"response_schema": {`{"type":"boolean"}`},
	})
	require.Equal(t, http.StatusForbidden, w.Code)
	require.NotContains(t, w.Body.String(), `id="turn-response-controls"`)
	require.NotContains(t, w.Body.String(), "Effective:")

	w = postForm(t, app, app.handleSendTurn, "/sessions/"+sessionID.String()+"/turns", sessionID.String(), url.Values{
		"input":                  {"unauthorized"},
		"response_mode":          {"replace"},
		"response_schema":        {`{"type":"boolean"}`},
		"response_attempt_limit": {"2"},
	})
	require.Equal(t, http.StatusForbidden, w.Code)
	require.Zero(t, srv.sendCalls(), "non-owner send with response settings must never call SendTurn")
}

func TestTurnResponseReload_ProgressSeparateFromToolsAndAcceptedAnswerOnce(t *testing.T) {
	sessionID := uuid.New()
	srv := &turnResponseFakeServer{
		session: turnResponseSession(sessionID, &whagentpb.ResponseSettings{
			Schema:       turnResponseStringSchema(),
			AttemptLimit: turnResponseInt32(4),
		}, ownerSubject()),
		events: []*whagentpb.TranscriptEvent{
			{
				EventId: "e1", Seq: 1, Turn: 1, Type: events.EventTypeUserMessage,
				Payload: []byte(`{"role":"user","content":"give me json"}`),
			},
			{
				EventId: "e2", Seq: 2, Turn: 1, Type: events.EventTypeToolCall + ":0",
				Payload: []byte(`{"name":"lookup","arguments":"{}"}`),
			},
			{
				EventId: "e3", Seq: 3, Turn: 1, Type: events.EventTypeToolResult + ":0",
				Payload: []byte(`{"name":"lookup","content":"tool-out","is_error":false}`),
			},
			{
				EventId: "e4", Seq: 4, Turn: 1, Type: events.ResponseProgressEventType(2),
				Payload:          []byte(`{"attempt":2,"attempt_limit":4,"candidate":"DRAFT_SECRET_1"}`),
				ResponseProgress: &whagentpb.ResponseProgress{Attempt: 2, AttemptLimit: 4},
			},
			{
				EventId: "e5", Seq: 5, Turn: 1, Type: events.EventTypeAssistantMessage,
				Payload: []byte(`{"role":"assistant","content":"{\"answer\":\"ACCEPTED_TOKEN\"}","response_outcome":{"accepted_json":"{\"answer\":\"ACCEPTED_TOKEN\"}"}}`),
				ResponseOutcome: &whagentpb.ResponseOutcome{
					Outcome: &whagentpb.ResponseOutcome_AcceptedJson{AcceptedJson: `{"answer":"ACCEPTED_TOKEN"}`},
				},
			},
		},
	}
	app := turnResponseApp(t, srv)

	w := renderSessionDetail(t, app, sessionID)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	plain := html.UnescapeString(w.Body.String())
	require.Contains(t, plain, `data-response-status="progress"`)
	require.Contains(t, plain, "Validating response: attempt 2 of 4")
	require.Contains(t, plain, "lookup")
	require.Contains(t, plain, "tool-out")
	require.Contains(t, plain, `data-event-id="e2"`)
	require.Contains(t, plain, `data-event-id="e4"`)
	require.Equal(t, 1, strings.Count(plain, `data-response-status="progress"`))
	require.Equal(t, 1, strings.Count(plain, "ACCEPTED_TOKEN"), "accepted JSON is published once as the final answer")
	require.Equal(t, 1, strings.Count(plain, "chat-start"), "one accepted assistant bubble only")
	require.NotContains(t, plain, "DRAFT_SECRET_1", "rejected candidate content never reaches committed history")
	require.NotContains(t, plain, `data-response-status="failure"`)
	require.NotContains(t, plain, "Unrecognized event type")
	require.Zero(t, srv.sendCalls(), "reload must not rerun the turn")
}

func TestTurnResponseReload_FailureIsStructuredSafeAndHasNoAssistantAnswer(t *testing.T) {
	sessionID := uuid.New()
	srv := &turnResponseFakeServer{
		session: turnResponseSession(sessionID, &whagentpb.ResponseSettings{
			Schema:       turnResponseStringSchema(),
			AttemptLimit: turnResponseInt32(3),
		}, ownerSubject()),
		events: []*whagentpb.TranscriptEvent{
			{
				EventId: "e1", Seq: 1, Turn: 1, Type: events.ResponseProgressEventType(1),
				Payload:          []byte(`{"attempt":1,"attempt_limit":3}`),
				ResponseProgress: &whagentpb.ResponseProgress{Attempt: 1, AttemptLimit: 3},
			},
			{
				EventId: "e2", Seq: 2, Turn: 1, Type: events.EventTypeResponseOutcome,
				Payload: []byte(`{"code":"response_validation_exhausted","attempts_used":3,"attempt_limit":3,"path":"root.answer","reason":"must be a string","candidate":"REJECTED_SECRET"}`),
				ResponseOutcome: &whagentpb.ResponseOutcome{
					Outcome: &whagentpb.ResponseOutcome_Failure{Failure: &whagentpb.ResponseFailure{
						Code:         events.ResponseValidationExhaustedCode,
						AttemptsUsed: 3,
						AttemptLimit: 3,
						Path:         "root.answer",
						Reason:       "must be a string",
					}},
				},
			},
		},
	}
	app := turnResponseApp(t, srv)

	w := renderSessionDetail(t, app, sessionID)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	plain := html.UnescapeString(w.Body.String())
	for _, want := range []string{
		`data-response-status="failure"`,
		"Response contract failed:",
		events.ResponseValidationExhaustedCode,
		"Attempts used: 3 of 3",
		"root.answer",
		"must be a string",
	} {
		require.Contains(t, plain, want)
	}
	require.NotContains(t, plain, "REJECTED_SECRET", "failure diagnostics must not reveal rejected content or values")
	require.NotContains(t, plain, "chat-start", "failure publishes no assistant answer")
	require.NotContains(t, plain, "chat-bubble")
	require.NotContains(t, plain, "Unrecognized event type")
	require.Zero(t, srv.sendCalls(), "reconnect/reload must not rerun the turn")
}

func TestSessionEventTopics_IncludesResponseProgressAndOutcome(t *testing.T) {
	sessionID := uuid.New()
	topics := sessionEventTopics(sessionID, nil)
	for attempt := int32(1); attempt <= 10; attempt++ {
		key := events.RoutingKey(sessionID, events.ResponseProgressEventType(attempt))
		require.Contains(t, topics, key, "live viewers need correction progress attempt %d", attempt)
	}
	outcomeKey := events.RoutingKey(sessionID, events.EventTypeResponseOutcome)
	require.Contains(t, topics, outcomeKey, "live viewers need the terminal failure outcome")
}

func TestTurnResponseLive_DeliversProgressAndFailureWithoutDrafts(t *testing.T) {
	sessionID := uuid.New()
	srv := &turnResponseFakeServer{
		session: turnResponseSession(sessionID, &whagentpb.ResponseSettings{
			Schema:       turnResponseStringSchema(),
			AttemptLimit: turnResponseInt32(4),
		}, ownerSubject()),
	}
	app := turnResponseApp(t, srv)
	transport := &fakeLiveTransport{}
	app.sseHub = newLiveTestHub(transport)
	defer app.sseHub.Close()

	req := httptest.NewRequest(http.MethodGet, "/sessions/"+sessionID.String()+"/events", nil)
	req.SetPathValue("id", sessionID.String())
	ctx, cancel := context.WithCancel(req.Context())
	req = req.WithContext(ctx)
	w := httptest.NewRecorder()

	done := make(chan struct{})
	go func() {
		app.handleSessionEvents(w, req)
		close(done)
	}()

	waitForLiveHandlerRegistered(t, transport, time.Second)
	time.Sleep(30 * time.Millisecond)

	srv.appendEvent(&whagentpb.TranscriptEvent{
		EventId: "e1", Seq: 1, Turn: 1, Type: events.ResponseProgressEventType(2),
		Payload:          []byte(`{"attempt":2,"attempt_limit":4,"candidate":"DRAFT_SECRET_2"}`),
		ResponseProgress: &whagentpb.ResponseProgress{Attempt: 2, AttemptLimit: 4},
	})
	transport.deliver(events.RoutingKey(sessionID, events.ResponseProgressEventType(2)))
	time.Sleep(50 * time.Millisecond)

	srv.appendEvent(&whagentpb.TranscriptEvent{
		EventId: "e2", Seq: 2, Turn: 1, Type: events.EventTypeResponseOutcome,
		Payload: []byte(`{"code":"response_validation_exhausted","attempts_used":3,"attempt_limit":4,"path":"root","reason":"malformed JSON","candidate":"REJECTED_SECRET_2"}`),
		ResponseOutcome: &whagentpb.ResponseOutcome{
			Outcome: &whagentpb.ResponseOutcome_Failure{Failure: &whagentpb.ResponseFailure{
				Code:         events.ResponseValidationExhaustedCode,
				AttemptsUsed: 3,
				AttemptLimit: 4,
				Path:         "root",
				Reason:       "malformed JSON",
			}},
		},
	})
	transport.deliver(events.RoutingKey(sessionID, events.EventTypeResponseOutcome))
	time.Sleep(50 * time.Millisecond)

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("live handler did not stop after cancel")
	}

	plain := html.UnescapeString(w.Body.String())
	requireTurnResponseBodyContains(t, plain, "Validating response: attempt 2 of 4")
	requireTurnResponseBodyContains(t, plain, "Response contract failed:")
	requireTurnResponseBodyContains(t, plain, events.ResponseValidationExhaustedCode)
	requireTurnResponseBodyContains(t, plain, "Attempts used: 3 of 4")
	requireTurnResponseBodyContains(t, plain, "root")
	requireTurnResponseBodyContains(t, plain, "malformed JSON")
	requireTurnResponseBodyNotContains(t, plain, "DRAFT_SECRET_2")
	requireTurnResponseBodyNotContains(t, plain, "REJECTED_SECRET_2")
	requireTurnResponseBodyNotContains(t, plain, "Unrecognized event type")
}

func TestTurnResponseLive_AcceptedAnswerAppearsOnceAndOrdinaryStreamingWorks(t *testing.T) {
	sessionID := uuid.New()
	srv := &turnResponseFakeServer{
		session: turnResponseSession(sessionID, &whagentpb.ResponseSettings{
			Schema:       turnResponseStringSchema(),
			AttemptLimit: turnResponseInt32(3),
		}, ownerSubject()),
	}
	app := turnResponseApp(t, srv)
	transport := &fakeLiveTransport{}
	app.sseHub = newLiveTestHub(transport)
	defer app.sseHub.Close()

	req := httptest.NewRequest(http.MethodGet, "/sessions/"+sessionID.String()+"/events", nil)
	req.SetPathValue("id", sessionID.String())
	ctx, cancel := context.WithCancel(req.Context())
	req = req.WithContext(ctx)
	w := httptest.NewRecorder()

	done := make(chan struct{})
	go func() {
		app.handleSessionEvents(w, req)
		close(done)
	}()

	waitForLiveHandlerRegistered(t, transport, time.Second)
	time.Sleep(30 * time.Millisecond)

	topic := events.RoutingKey(sessionID, events.EventTypeAssistantMessage)
	srv.appendEvent(&whagentpb.TranscriptEvent{
		EventId: "e1", Seq: 1, Turn: 1, Type: events.EventTypeAssistantMessage,
		Payload: []byte(`{"role":"assistant","content":"{\"answer\":\"LIVE_ACCEPTED_TOKEN\"}","response_outcome":{"accepted_json":"{\"answer\":\"LIVE_ACCEPTED_TOKEN\"}"}}`),
		ResponseOutcome: &whagentpb.ResponseOutcome{
			Outcome: &whagentpb.ResponseOutcome_AcceptedJson{AcceptedJson: `{"answer":"LIVE_ACCEPTED_TOKEN"}`},
		},
	})
	transport.deliver(topic)
	time.Sleep(50 * time.Millisecond)

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("live handler did not stop after cancel")
	}

	plain := html.UnescapeString(w.Body.String())
	requireTurnResponseBodyContains(t, plain, "LIVE_ACCEPTED_TOKEN")
	if got := strings.Count(plain, "LIVE_ACCEPTED_TOKEN"); got != 1 {
		t.Fatalf("accepted JSON appears %d times, want once as the final answer", got)
	}
	requireTurnResponseBodyNotContains(t, plain, `data-response-status`)
	requireTurnResponseBodyNotContains(t, plain, "Unrecognized event type")
	if got := strings.Count(plain, "chat-start"); got != 1 {
		t.Fatalf("accepted assistant bubbles = %d, want 1", got)
	}
	require.Zero(t, srv.sendCalls())
}

func TestTurnResponse_NoSchemaLeavesOrdinaryTextAndStreamingIntact(t *testing.T) {
	sessionID := uuid.New()
	srv := &turnResponseFakeServer{
		session: turnResponseSession(sessionID, nil, ownerSubject()),
	}
	app := turnResponseApp(t, srv)

	w := renderSessionDetail(t, app, sessionID)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	plain := html.UnescapeString(w.Body.String())
	require.Contains(t, plain, "no schema pinned")
	require.Contains(t, plain, "attempt limit 3 (default)")
	require.Contains(t, plain, "Effective: disabled (inherit)")
	require.Contains(t, plain, `id="turn-composer"`)
	require.Contains(t, plain, `name="input"`)
	require.NotContains(t, plain, `data-response-status`)

	topics := sessionEventTopics(sessionID, nil)
	for _, want := range []string{
		events.RoutingKey(sessionID, events.EventTypeUserMessage),
		events.RoutingKey(sessionID, events.EventTypeAssistantMessage),
		events.RoutingKey(sessionID, events.EventTypeToolCall+":0"),
		events.RoutingKey(sessionID, events.EventTypeToolResult+":0"),
	} {
		require.Contains(t, topics, want)
	}

	var buf strings.Builder
	err := components.TranscriptList([]components.TranscriptEventView{
		{EventID: "e1", Seq: 1, Type: events.EventTypeUserMessage, Payload: []byte(`{"role":"user","content":"plain question"}`)},
		{EventID: "e2", Seq: 2, Type: events.EventTypeAssistantMessage, Payload: []byte(`{"role":"assistant","content":"plain answer"}`)},
	}).Render(context.Background(), &buf)
	require.NoError(t, err)
	body := buf.String()
	require.Contains(t, body, "plain question")
	require.Contains(t, body, "plain answer")
	require.NotContains(t, body, `data-response-status`)
	require.NotContains(t, body, "Unrecognized event type")
}
