package main

import (
	"encoding/json"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/bazelbuild/rules_go/go/runfiles"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/whale-net/everything/whagent_net/events"
	whagentpb "github.com/whale-net/everything/whagent_net/protos"
)

func loadRCUICanary(t *testing.T) string {
	t.Helper()
	path, err := runfiles.Rlocation("_main/whagent_net/conformance/testdata/response_cases.json")
	require.NoError(t, err)
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	var fixture struct {
		Canary string `json:"canary"`
	}
	require.NoError(t, json.Unmarshal(raw, &fixture))
	require.NotEmpty(t, fixture.Canary)
	return fixture.Canary
}

func TestResponseUIConformance_EditorFlowWithoutLostWork(t *testing.T) {
	canary := loadRCUICanary(t)
	srv := &responseFakeServer{}
	app := newResponseTestApp(t, srv)

	// Add schema + limit through the real update handler.
	add := validForm()
	add.Set("system_prompt", "keep me")
	add.Set("response_schema", `{"type":"object","extra_field_policy":"reject","fields":[{"name":"answer","type":"string","required":true,"enum_values":["ok","retry"]}]}`)
	add.Set("response_attempt_limit", "4")
	add.Set("response_sample", `{"answer":"ok"}`)
	w := httptest.NewRecorder()
	app.handleAgentUpdate(w, agentReq(http.MethodPost, "/agents/code-review", "code-review", add))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "Saved.")
	require.Len(t, srv.updateCalls(), 1)

	// Readback prefills the saved contract.
	read := httptest.NewRecorder()
	app.handleAgentEdit(read, agentReq(http.MethodGet, "/agents/code-review/edit", "code-review", nil))
	require.Equal(t, http.StatusOK, read.Code, read.Body.String())
	plainRead := html.UnescapeString(read.Body.String())
	for _, want := range []string{`id="response-editor"`, `name="response_schema"`, `name="response_attempt_limit"`, `value="4"`, `extra_field_policy`, `"answer"`} {
		require.Contains(t, plainRead, want)
	}

	// Format valid JSON: formats, reports notice, saves nothing.
	rawSchema := `{ "type":"object", "extra_field_policy":"reject", "fields":[{"name":"answer","type":"string","required":true,"enum_values":["ok","retry"]}] }`
	format := validForm()
	format.Set("response_schema", rawSchema)
	format.Set("response_attempt_limit", "6")
	format.Set("response_sample", `{"answer":"ok"}`)
	w = httptest.NewRecorder()
	app.handleAgentResponseFormat(w, responseEditReq(http.MethodPost, "/agents/code-review/response/format", "code-review", format))
	require.Equal(t, http.StatusOK, w.Code)
	body := html.UnescapeString(w.Body.String())
	require.Contains(t, body, `id="response-schema-notice"`)
	require.Contains(t, body, "\n  \"type\": \"object\"")
	require.Contains(t, body, `value="6"`, "format retains unsaved limit")
	require.Contains(t, body, `{"answer":"ok"}`, "format retains unsaved sample")
	require.Len(t, srv.updateCalls(), 1, "format never saves")

	// Failed format retains every unsaved edit and reports a syntax location.
	badFormat := validForm()
	badFormat.Set("system_prompt", "keep me")
	badFormat.Set("response_schema", "{\n  \"type\": }\n"+canary)
	badFormat.Set("response_attempt_limit", "6")
	badFormat.Set("response_sample", `{"answer":"unsaved"}`)
	w = httptest.NewRecorder()
	app.handleAgentResponseFormat(w, responseEditReq(http.MethodPost, "/agents/code-review/response/format", "code-review", badFormat))
	require.Equal(t, http.StatusOK, w.Code)
	body = html.UnescapeString(w.Body.String())
	require.Contains(t, body, `id="response-schema-error"`)
	require.Contains(t, body, "line 2, column")
	require.Contains(t, body, "\"type\": }")
	require.Contains(t, body, `value="6"`)
	require.Contains(t, body, `{"answer":"unsaved"}`)
	require.Contains(t, body, "keep me")
	require.Len(t, srv.updateCalls(), 1, "failed format never saves")

	// Check sample against unsaved schema without saving or calling a model.
	check := validForm()
	check.Set("response_schema", `{"type":"object","fields":[{"name":"answer","type":"string","required":true}]}`)
	check.Set("response_sample", `{"answer":"ok"}`)
	check.Set("response_attempt_limit", "8")
	w = httptest.NewRecorder()
	app.handleAgentResponseCheck(w, responseEditReq(http.MethodPost, "/agents/code-review/response/check", "code-review", check))
	require.Equal(t, http.StatusOK, w.Code)
	body = html.UnescapeString(w.Body.String())
	require.Contains(t, body, `id="response-sample-notice"`)
	require.Contains(t, body, `value="8"`)
	require.Len(t, srv.updateCalls(), 1)

	// Constraint path inline on a sample mismatch, retaining every edit.
	check.Set("response_sample", `{"answer":42}`)
	w = httptest.NewRecorder()
	app.handleAgentResponseCheck(w, responseEditReq(http.MethodPost, "/agents/code-review/response/check", "code-review", check))
	body = html.UnescapeString(w.Body.String())
	require.Contains(t, body, `id="response-sample-error"`)
	require.Contains(t, body, "root.answer: expected string")
	require.Contains(t, body, `value="8"`)
	require.Contains(t, body, `{"answer":42}`)
	require.Len(t, srv.updateCalls(), 1)

	// Invalid unsaved schema reports its constraint path inline, no save.
	check.Set("response_schema", `{"type":"object","fields":[{"name":"x","type":"string","min_length":5,"max_length":2}]}`)
	w = httptest.NewRecorder()
	app.handleAgentResponseCheck(w, responseEditReq(http.MethodPost, "/agents/code-review/response/check", "code-review", check))
	body = html.UnescapeString(w.Body.String())
	require.Contains(t, body, `id="response-schema-error"`)
	require.Contains(t, body, "root.x.maxLength")
	require.Len(t, srv.updateCalls(), 1)

	// Failed save (invalid schema / invalid limit / API error) retains edits.
	badSave := validForm()
	badSave.Set("system_prompt", "keep me")
	badSave.Set("response_schema", `{"type":"object","fields":[{"name":"dup","type":"string"},{"name":"dup","type":"string"}]}`)
	badSave.Set("response_attempt_limit", "3")
	badSave.Set("response_sample", `{"answer":"kept"}`)
	w = httptest.NewRecorder()
	app.handleAgentUpdate(w, agentReq(http.MethodPost, "/agents/code-review", "code-review", badSave))
	body = html.UnescapeString(w.Body.String())
	require.Contains(t, body, `id="response-schema-error"`)
	require.Contains(t, body, "root.dup: duplicate field name")
	require.Contains(t, body, "keep me")
	require.Contains(t, body, `value="3"`)
	require.Contains(t, body, `{"answer":"kept"}`)
	require.Len(t, srv.updateCalls(), 1)

	badLimit := validForm()
	badLimit.Set("system_prompt", "keep me")
	badLimit.Set("response_attempt_limit", "11")
	badLimit.Set("response_sample", `{"answer":"kept-limit"}`)
	w = httptest.NewRecorder()
	app.handleAgentUpdate(w, agentReq(http.MethodPost, "/agents/code-review", "code-review", badLimit))
	body = html.UnescapeString(w.Body.String())
	require.Contains(t, body, `id="response-limit-error"`)
	require.Contains(t, body, "between 1 and 10")
	require.Contains(t, body, `{"answer":"kept-limit"}`)
	require.Len(t, srv.updateCalls(), 1)

	srv.updateErr = status.Error(codes.InvalidArgument, "boom")
	w = httptest.NewRecorder()
	app.handleAgentUpdate(w, agentReq(http.MethodPost, "/agents/code-review", "code-review", add))
	body = html.UnescapeString(w.Body.String())
	require.Contains(t, body, "boom")
	require.Contains(t, body, "keep me")
	require.Contains(t, body, `{"answer":"ok"}`)
	require.Len(t, srv.updateCalls(), 2)

	// Clearing both settings via valid save sends no response settings.
	srv.updateErr = nil
	clear := validForm()
	clear.Set("response_sample", "")
	w = httptest.NewRecorder()
	app.handleAgentUpdate(w, agentReq(http.MethodPost, "/agents/code-review", "code-review", clear))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	calls := srv.updateCalls()
	require.Len(t, calls, 3)
	require.Nil(t, calls[2].GetResponseSettings())
}

func TestResponseUIConformance_ComposerPreviewAndSendReset(t *testing.T) {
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

	// Composer preview shows pinned revision, inherited settings and
	// effective mode/limit; latest agent defaults are never consulted.
	w := renderSessionDetail(t, app, sessionID)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	plain := html.UnescapeString(w.Body.String())
	for _, want := range []string{
		"Pinned agent revision:", "code-review", "response schema pinned",
		"attempt limit 5", "Effective: enforced (inherit)", `id="turn-response-controls"`,
	} {
		require.Contains(t, plain, want)
	}
	require.Zero(t, srv.agentCalls())

	// Invalid preview keeps unsaved mode/schema/limit inline, never renders
	// the draft prompt and never sends a turn.
	schema := `{"type":"string","min_length":5,"max_length":2,"enum_values":["OFFENDING_SECRET"]}`
	w = postForm(t, app, app.handleTurnResponsePreview, "/sessions/"+sessionID.String()+"/turns/preview", sessionID.String(), url.Values{
		"response_mode":          {"replace"},
		"response_schema":        {schema},
		"response_attempt_limit": {"4"},
		"input":                  {"DRAFT_PROMPT_STAYS_CLIENT_SIDE"},
	})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	plain = html.UnescapeString(w.Body.String())
	require.Contains(t, plain, `id="turn-response-schema-error"`)
	require.Contains(t, plain, schema)
	require.Contains(t, html.UnescapeString(w.Body.String()), `value="4"`)
	require.NotContains(t, plain, "DRAFT_PROMPT_STAYS_CLIENT_SIDE")
	require.NotContains(t, plain, `name="input"`)
	require.Zero(t, srv.sendCalls())

	// Valid preview for replace shows effective replace + new limit.
	w = postForm(t, app, app.handleTurnResponsePreview, "/sessions/"+sessionID.String()+"/turns/preview", sessionID.String(), url.Values{
		"response_mode":          {"replace"},
		"response_schema":        {`{"type":"boolean"}`},
		"response_attempt_limit": {"8"},
	})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	plain = html.UnescapeString(w.Body.String())
	require.Contains(t, plain, "Effective: enforced (replace)")
	require.Contains(t, plain, "attempt limit 8")

	// Send each mode through the real composer handler and assert exact
	// override forwarding, then reset to inheritance on success.
	cases := []struct {
		name string
		mode string
		sch  string
		lim  string
	}{
		{"inherit", "inherit", "", "1"},
		{"replace", "replace", `{"type":"boolean"}`, "4"},
		{"disable", "disable", "", "10"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			id := uuid.New()
			local := &turnResponseFakeServer{
				session: turnResponseSession(id, &whagentpb.ResponseSettings{
					Schema: turnResponseStringSchema(), AttemptLimit: turnResponseInt32(5),
				}, ownerSubject()),
			}
			app := turnResponseApp(t, local)
			w := postForm(t, app, app.handleSendTurn, "/sessions/"+id.String()+"/turns", id.String(), url.Values{
				"input":                  {"answer this"},
				"response_mode":          {tc.mode},
				"response_schema":        {tc.sch},
				"response_attempt_limit": {tc.lim},
			})
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			req := local.lastSendTurn()
			require.NotNil(t, req)
			require.Equal(t, "answer this", req.GetInput())
			require.NotNil(t, req.GetResponseOverride())
			switch tc.mode {
			case "inherit":
				require.Equal(t, whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_INHERIT, req.GetResponseOverride().GetMode())
			case "replace":
				require.Equal(t, whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_REPLACE, req.GetResponseOverride().GetMode())
				require.NotNil(t, req.GetResponseOverride().GetSchema())
			case "disable":
				require.Equal(t, whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_DISABLE, req.GetResponseOverride().GetMode())
			}
			require.NotNil(t, req.GetResponseOverride().AttemptLimit)
			require.Equal(t, tc.lim, strconv.Itoa(int(req.GetResponseOverride().GetAttemptLimit())))
			raw := w.Body.String()
			require.Regexp(t, `<option value="inherit"[^>]*selected`, raw, "successful send resets next turn to inheritance")
			require.NotRegexp(t, `<option value="replace"[^>]*selected`, raw)
			require.NotRegexp(t, `<option value="disable"[^>]*selected`, raw)
			require.NotContains(t, html.UnescapeString(raw), "answer this")
		})
	}

	// Failed send and invalid form both retain draft prompt and settings.
	failID := uuid.New()
	failSrv := &turnResponseFakeServer{
		session: turnResponseSession(failID, &whagentpb.ResponseSettings{
			Schema: turnResponseStringSchema(), AttemptLimit: turnResponseInt32(5),
		}, ownerSubject()),
	}
	failApp := turnResponseApp(t, failSrv)
	failSrv.mu.Lock()
	failSrv.sendTurnErr = status.Error(codes.FailedPrecondition, "session is busy")
	failSrv.mu.Unlock()
	w = postForm(t, failApp, failApp.handleSendTurn, "/sessions/"+failID.String()+"/turns", failID.String(), url.Values{
		"input":                  {"keep this draft prompt"},
		"response_mode":          {"replace"},
		"response_schema":        {`{"type":"boolean"}`},
		"response_attempt_limit": {"4"},
	})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	plain = html.UnescapeString(w.Body.String())
	require.Contains(t, plain, "keep this draft prompt")
	require.Contains(t, plain, `{"type":"boolean"}`)
	require.Contains(t, html.UnescapeString(w.Body.String()), `value="4"`)
	require.Regexp(t, `<option value="replace"[^>]*selected`, w.Body.String())
	require.Equal(t, 1, failSrv.sendCalls())

	invalidSrv := &turnResponseFakeServer{
		session: turnResponseSession(uuid.New(), &whagentpb.ResponseSettings{
			Schema: turnResponseStringSchema(), AttemptLimit: turnResponseInt32(5),
		}, ownerSubject()),
	}
	invalidApp := turnResponseApp(t, invalidSrv)
	invalidID := uuid.MustParse(invalidSrv.session.GetSessionId())
	w = postForm(t, invalidApp, invalidApp.handleSendTurn, "/sessions/"+invalidID.String()+"/turns", invalidID.String(), url.Values{
		"input":                  {"never send invalid"},
		"response_mode":          {"replace"},
		"response_schema":        {`{"type":"unsupported"}`},
		"response_attempt_limit": {"4"},
	})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	plain = html.UnescapeString(w.Body.String())
	require.Contains(t, plain, "root.type")
	require.Contains(t, plain, "never send invalid")
	require.Contains(t, plain, `{"type":"unsupported"}`)
	require.Zero(t, invalidSrv.sendCalls())
}

func TestResponseUIConformance_PinnedRevisionAndProgressRendering(t *testing.T) {
	canary := loadRCUICanary(t)
	sessionID := uuid.New()
	srv := &turnResponseFakeServer{
		session: turnResponseSession(sessionID, &whagentpb.ResponseSettings{
			Schema: turnResponseStringSchema(), AttemptLimit: turnResponseInt32(4),
		}, ownerSubject()),
		latestAgent: &whagentpb.AgentDefinition{
			AgentId: "code-review",
			ResponseSettings: &whagentpb.ResponseSettings{
				Schema: turnResponseBoolSchema(), AttemptLimit: turnResponseInt32(2),
			},
		},
		events: []*whagentpb.TranscriptEvent{
			{EventId: "e1", Seq: 1, Turn: 1, Type: events.EventTypeUserMessage, Payload: []byte(`{"role":"user","content":"give me json"}`)},
			{EventId: "e2", Seq: 2, Turn: 1, Type: events.EventTypeToolCall + ":0", Payload: []byte(`{"name":"lookup","arguments":"{}"}`)},
			{EventId: "e3", Seq: 3, Turn: 1, Type: events.EventTypeToolResult + ":0", Payload: []byte(`{"name":"lookup","content":"tool-out","is_error":false}`)},
			{
				EventId: "e4", Seq: 4, Turn: 1, Type: events.ResponseProgressEventType(2),
				Payload:          []byte(`{"attempt":2,"attempt_limit":4,"candidate":"` + canary + `"}`),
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
	for _, want := range []string{
		"Pinned agent revision:", "code-review", "response schema pinned", "attempt limit 4",
		`data-response-status="progress"`, "Validating response: attempt 2 of 4",
		"lookup", "tool-out", `data-event-id="e4"`,
	} {
		require.Contains(t, plain, want)
	}
	require.Equal(t, 1, strings.Count(plain, `data-response-status="progress"`))
	require.Equal(t, 1, strings.Count(plain, "ACCEPTED_TOKEN"), "accepted JSON published once as final answer")
	require.NotContains(t, plain, canary, "rejected candidate content never reaches rendered history")
	require.NotContains(t, plain, `data-response-status="failure"`)
	require.Zero(t, srv.agentCalls(), "pinned revision wins over latest agent defaults")
	require.Zero(t, srv.sendCalls(), "reload never reruns the turn")

	// Exhausted turn renders structured failure with no assistant answer and
	// never exposes candidate content embedded in the event payload.
	failID := uuid.New()
	failSrv := &turnResponseFakeServer{
		session: turnResponseSession(failID, &whagentpb.ResponseSettings{
			Schema: turnResponseStringSchema(), AttemptLimit: turnResponseInt32(3),
		}, ownerSubject()),
		events: []*whagentpb.TranscriptEvent{
			{
				EventId: "f1", Seq: 1, Turn: 1, Type: events.ResponseProgressEventType(1),
				Payload:          []byte(`{"attempt":1,"attempt_limit":3}`),
				ResponseProgress: &whagentpb.ResponseProgress{Attempt: 1, AttemptLimit: 3},
			},
			{
				EventId: "f2", Seq: 2, Turn: 1, Type: events.EventTypeResponseOutcome,
				Payload: []byte(`{"failure":{"code":"response_validation_exhausted","attempts_used":3,"attempt_limit":3,"path":"root.answer","reason":"must be a string"},"candidate":"` + canary + `"}`),
				ResponseOutcome: &whagentpb.ResponseOutcome{
					Outcome: &whagentpb.ResponseOutcome_Failure{Failure: &whagentpb.ResponseFailure{
						Code: events.ResponseValidationExhaustedCode, AttemptsUsed: 3, AttemptLimit: 3,
						Path: "root.answer", Reason: "must be a string",
					}},
				},
			},
		},
	}
	failApp := turnResponseApp(t, failSrv)
	w = renderSessionDetail(t, failApp, failID)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	plain = html.UnescapeString(w.Body.String())
	for _, want := range []string{
		`data-response-status="failure"`, "Response contract failed:",
		events.ResponseValidationExhaustedCode, "Attempts used: 3 of 3", "root.answer", "must be a string",
	} {
		require.Contains(t, plain, want)
	}
	require.NotContains(t, plain, canary, "failure diagnostics never reveal rejected content")
	require.NotContains(t, plain, "chat-start")
	require.NotContains(t, plain, "chat-bubble")
	require.Zero(t, failSrv.sendCalls())
}
