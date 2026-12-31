package main

import (
	"context"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	whagentpb "github.com/whale-net/everything/whagent_net/protos"
)

// responseFakeServer persists UpdateAgent response settings so readback tests
// exercise the same round trip the api provides.
type responseFakeServer struct {
	whagentpb.UnimplementedSessionServiceServer
	mu        sync.Mutex
	agents    []*whagentpb.AgentDefinition
	modelDefs []*whagentpb.ModelDefinition
	updateErr error
	updates   []*whagentpb.UpdateAgentRequest
	listCalls int
}

func (f *responseFakeServer) UpdateAgent(_ context.Context, req *whagentpb.UpdateAgentRequest) (*whagentpb.UpdateAgentResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.updates = append(f.updates, req)
	if f.updateErr != nil {
		return nil, f.updateErr
	}
	current := &whagentpb.AgentDefinition{
		Id: "def-new", AgentId: req.GetAgentId(), Scope: req.GetScope(), Model: req.GetModel(),
		ModelDefinitionId: req.ModelDefinitionId, ToolSet: req.GetToolSet(), MaxTurns: req.GetMaxTurns(),
		MaxCostUsd: req.GetMaxCostUsd(), MaxToolIterations: req.GetMaxToolIterations(),
		ToolLoadingMode: req.GetToolLoadingMode(), RequiredRole: req.RequiredRole,
		SystemPrompt: req.GetSystemPrompt(), WebSearch: req.GetWebSearch(),
		WebSearchMaxSearches: req.GetWebSearchMaxSearches(),
		ResponseSettings:     req.GetResponseSettings(),
		ValidFrom:            timestamppb.Now(),
	}
	f.agents = []*whagentpb.AgentDefinition{current}
	return &whagentpb.UpdateAgentResponse{Current: current}, nil
}

func (f *responseFakeServer) GetAgent(_ context.Context, req *whagentpb.GetAgentRequest) (*whagentpb.GetAgentResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, a := range f.agents {
		if a.GetAgentId() == req.GetAgentId() {
			return &whagentpb.GetAgentResponse{Current: a}, nil
		}
	}
	return nil, status.Error(codes.NotFound, "no such agent")
}

func (f *responseFakeServer) ListModelDefinitions(context.Context, *whagentpb.ListModelDefinitionsRequest) (*whagentpb.ListModelDefinitionsResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.listCalls++
	return &whagentpb.ListModelDefinitionsResponse{ModelDefinitions: f.modelDefs}, nil
}

func (f *responseFakeServer) updateCalls() []*whagentpb.UpdateAgentRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*whagentpb.UpdateAgentRequest(nil), f.updates...)
}

func newResponseTestApp(t *testing.T, srv *responseFakeServer) *App {
	t.Helper()
	if srv.modelDefs == nil {
		srv.modelDefs = []*whagentpb.ModelDefinition{{Id: "md-1", Name: "Opus"}}
	}
	if srv.agents == nil {
		srv.agents = testAgents()
	}
	return &App{
		auth:           devModeAuthenticator(t),
		session:        newBufconnUISessionClient(t, srv),
		agentAdminRole: agentAdminTestRole,
		agentTokens:    &fakeAccessTokenReader{freshToken: buildFakeAccessToken(t, []string{agentAdminTestRole})},
	}
}

// TestAgentResponseEditor_LocalDevAuthOffAllowsEditorWhenRoleConfigured
// mirrors Tilt's AUTH_MODE=none plus WHAGENT_AGENT_ADMIN_ROLE: the dev-token
// bypass in adminRoleGranted still requires a non-empty configured role.
func TestAgentResponseEditor_LocalDevAuthOffAllowsEditorWhenRoleConfigured(t *testing.T) {
	t.Run("role configured", func(t *testing.T) {
		srv := &responseFakeServer{
			agents:    testAgents(),
			modelDefs: []*whagentpb.ModelDefinition{{Id: "md-1", Name: "Opus"}},
		}
		app := &App{
			auth:           devModeAuthenticator(t),
			session:        newBufconnUISessionClient(t, srv),
			agentAdminRole: "whagent-agents-admin",
		}

		w := httptest.NewRecorder()
		app.handleAgentEdit(w, agentReq(http.MethodGet, "/agents/code-review/edit", "code-review", nil))
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())

		form := responseFormWith(nil)
		form.Set("response_schema", `{"type":"object","fields":[{"name":"answer","type":"string","required":true}]}`)
		form.Set("response_sample", `{"answer":"ok"}`)

		w = httptest.NewRecorder()
		app.handleAgentResponseFormat(w, responseEditReq(http.MethodPost, "/agents/code-review/response/format", "code-review", form))
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		require.Contains(t, w.Body.String(), `id="response-schema-notice"`)

		w = httptest.NewRecorder()
		app.handleAgentResponseCheck(w, responseEditReq(http.MethodPost, "/agents/code-review/response/check", "code-review", form))
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		require.Contains(t, w.Body.String(), `id="response-sample-notice"`)
	})

	t.Run("role unset", func(t *testing.T) {
		app := &App{
			auth:    devModeAuthenticator(t),
			session: newBufconnUISessionClient(t, &responseFakeServer{agents: testAgents()}),
		}
		w := httptest.NewRecorder()
		app.handleAgentEdit(w, agentReq(http.MethodGet, "/agents/code-review/edit", "code-review", nil))
		require.Equal(t, http.StatusForbidden, w.Code)
	})
}

func responseEditReq(method string, path string, agentID string, form url.Values) *http.Request {
	req := agentReq(method, path, agentID, form)
	if strings.Contains(path, "/response/") {
		req.Header.Set("HX-Request", "true")
	}
	return req
}

const responseRootSchemaJSON = `{"type":"object","extra_field_policy":"reject","fields":[
  {"name":"answer","type":"string","required":true,"enum_values":["ok","retry"],"min_length":2,"max_length":5},
  {"name":"tags","type":"array","min_items":1,"max_items":2,"items":{"type":"string"}}
]}`

func responseFormWith(settings *whagentpb.ResponseSettings) url.Values {
	f := validForm()
	f.Set("system_prompt", "keep me")
	if settings != nil {
		if settings.Schema != nil {
			f.Set("response_schema", responseSchemaJSON(settings.Schema))
		}
		if settings.AttemptLimit != nil {
			f.Set("response_attempt_limit", strconv.Itoa(int(*settings.AttemptLimit)))
		}
	}
	f.Set("response_sample", ` {"answer":"ok","tags":["a"]} `)
	return f
}

func TestAgentResponseEditor_RendersControlsAndPrefills(t *testing.T) {
	agents := testAgents()
	agents[0].ResponseSettings = &whagentpb.ResponseSettings{
		Schema: &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
			Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_OBJECT,
			Fields: []*whagentpb.ResponseField{
				{Name: "answer", Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING, Required: true},
			},
		}},
		AttemptLimit: ptrInt32(5),
	}
	app := newResponseTestApp(t, &responseFakeServer{agents: agents})
	w := httptest.NewRecorder()
	app.handleAgentEdit(w, agentReq(http.MethodGet, "/agents/code-review/edit", "code-review", nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	body := w.Body.String()
	for _, want := range []string{
		`id="response-editor"`, `name="response_schema"`, `name="response_attempt_limit"`, `name="response_sample"`,
		`/agents/code-review/response/format`, `/agents/code-review/response/check`,
		`name="response_attempt_limit" min="1" max="10"`, `value="5"`,
	} {
		require.Contains(t, body, want)
	}
	require.Contains(t, html.UnescapeString(body), `"name": "answer"`)
}

func ptrInt32(n int32) *int32 { return &n }

func TestAgentResponseEditor_CreateEditClearRoundTrip(t *testing.T) {
	srv := &responseFakeServer{}
	app := newResponseTestApp(t, srv)
	post := func(f url.Values) string {
		w := httptest.NewRecorder()
		app.handleAgentUpdate(w, agentReq(http.MethodPost, "/agents/code-review", "code-review", f))
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		return w.Body.String()
	}

	// Add schema and limit.
	add := responseFormWith(nil)
	add.Set("response_schema", responseRootSchemaJSON)
	add.Set("response_attempt_limit", "4")
	body := post(add)
	require.Contains(t, body, "Saved.")
	calls := srv.updateCalls()
	require.Len(t, calls, 1)
	require.NotNil(t, calls[0].GetResponseSettings().GetSchema())
	require.Equal(t, int32(4), calls[0].GetResponseSettings().GetAttemptLimit())
	require.Equal(t, "object", responseFieldTypeString(calls[0].GetResponseSettings().GetSchema().GetRoot().GetType()))

	// Persisted readback on the edit page.
	read := httptest.NewRecorder()
	app.handleAgentEdit(read, agentReq(http.MethodGet, "/agents/code-review/edit", "code-review", nil))
	plainRead := html.UnescapeString(read.Body.String())
	require.Contains(t, plainRead, `value="4"`)
	require.Contains(t, plainRead, `"name": "answer"`)
	require.Contains(t, plainRead, `"extra_field_policy": "reject"`)

	// Edit schema and limit.
	edited := responseFormWith(nil)
	edited.Set("response_schema", `{"type":"string","min_length":3,"max_length":9}`)
	edited.Set("response_attempt_limit", "7")
	post(edited)
	calls = srv.updateCalls()
	require.Len(t, calls, 2)
	require.Equal(t, whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING, calls[1].GetResponseSettings().GetSchema().GetRoot().GetType())
	require.Equal(t, int32(7), calls[1].GetResponseSettings().GetAttemptLimit())

	// Schema only clears the limit.
	schemaOnly := validForm()
	schemaOnly.Set("response_schema", `{"type":"boolean"}`)
	post(schemaOnly)
	calls = srv.updateCalls()
	require.Len(t, calls, 3)
	require.NotNil(t, calls[2].GetResponseSettings().GetSchema())
	require.Nil(t, calls[2].GetResponseSettings().AttemptLimit)

	// Limit only clears the schema.
	limitOnly := validForm()
	limitOnly.Set("response_attempt_limit", "10")
	post(limitOnly)
	calls = srv.updateCalls()
	require.Len(t, calls, 4)
	require.Nil(t, calls[3].GetResponseSettings().GetSchema())
	require.Equal(t, int32(10), calls[3].GetResponseSettings().GetAttemptLimit())

	// Clearing both sends no settings.
	post(validForm())
	calls = srv.updateCalls()
	require.Len(t, calls, 5)
	require.Nil(t, calls[4].GetResponseSettings())

	// Detail readback shows the current contract.
	detail := httptest.NewRecorder()
	app.handleAgentDetail(detail, agentReq(http.MethodGet, "/agents/code-review", "code-review", nil))
	require.Equal(t, http.StatusOK, detail.Code)
}

func TestAgentResponseEditor_UnrelatedSavePreservesSettings(t *testing.T) {
	agents := testAgents()
	original := &whagentpb.ResponseSettings{
		Schema: &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
			Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING, MinLength: ptrInt32(2),
		}},
		AttemptLimit: ptrInt32(3),
	}
	agents[0].ResponseSettings = proto.Clone(original).(*whagentpb.ResponseSettings)
	srv := &responseFakeServer{agents: agents}
	app := newResponseTestApp(t, srv)

	// Load form values from the persisted definition, edit only the prompt.
	vals := agentFormValues(agents[0])
	vals.SystemPrompt = "changed prompt"
	req, err := updateRequestFromForm("code-review", vals)
	require.NoError(t, err)
	require.True(t, proto.Equal(original, req.GetResponseSettings()))

	f := responseFormWith(original)
	f.Set("system_prompt", "changed prompt")
	w := httptest.NewRecorder()
	app.handleAgentUpdate(w, agentReq(http.MethodPost, "/agents/code-review", "code-review", f))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	calls := srv.updateCalls()
	require.Len(t, calls, 1)
	require.Equal(t, "changed prompt", calls[0].GetSystemPrompt())
	require.True(t, proto.Equal(original, calls[0].GetResponseSettings()))
}

func TestAgentResponseEditor_FormatSyntaxErrorKeepsWholeForm(t *testing.T) {
	srv := &responseFakeServer{}
	app := newResponseTestApp(t, srv)
	bad := responseFormWith(nil)
	bad.Set("response_schema", "{\n  \"type\": }\n")
	bad.Set("response_attempt_limit", "6")
	bad.Set("response_sample", `{"answer": "ok"}`)
	w := httptest.NewRecorder()
	app.handleAgentResponseFormat(w, responseEditReq(http.MethodPost, "/agents/code-review/response/format", "code-review", bad))
	require.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()
	require.Contains(t, body, `id="response-schema-error"`)
	require.Contains(t, body, "line 2, column")
	require.Contains(t, html.UnescapeString(body), "\"type\": }")
	require.Contains(t, body, "keep me")
	require.Contains(t, body, `value="claude-new"`)
	require.Contains(t, body, `value="6"`)
	require.Contains(t, html.UnescapeString(body), `{"answer": "ok"}`)
	require.Empty(t, srv.updateCalls())

	good := responseFormWith(nil)
	good.Set("response_schema", `{"type":"object","fields":[{"name":"answer","type":"string","required":true}]}`)
	good.Set("response_attempt_limit", "8")
	w = httptest.NewRecorder()
	app.handleAgentResponseFormat(w, responseEditReq(http.MethodPost, "/agents/code-review/response/format", "code-review", good))
	body = w.Body.String()
	require.NotContains(t, body, `id="response-schema-error"`)
	require.Contains(t, body, `id="response-schema-notice"`)
	require.Contains(t, html.UnescapeString(body), "\n  \"type\": \"object\"")
	require.Contains(t, body, "keep me")
	require.Contains(t, body, `value="8"`)
	require.Empty(t, srv.updateCalls())
}

func TestAgentResponseEditor_SampleCheckWithoutSave(t *testing.T) {
	srv := &responseFakeServer{}
	app := newResponseTestApp(t, srv)
	check := func(f url.Values) string {
		w := httptest.NewRecorder()
		app.handleAgentResponseCheck(w, responseEditReq(http.MethodPost, "/agents/code-review/response/check", "code-review", f))
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		return w.Body.String()
	}

	// Unsaved schema validates a matching sample with no save call.
	f := responseFormWith(nil)
	f.Set("response_schema", `{"type":"object","fields":[{"name":"answer","type":"string","required":true}]}`)
	f.Set("response_sample", `{"answer":"ok"}`)
	body := check(f)
	require.Contains(t, body, `id="response-sample-notice"`)
	require.Contains(t, body, "matches the schema")
	require.Contains(t, html.UnescapeString(body), `{"answer":"ok"}`)
	require.Empty(t, srv.updateCalls())

	// Constraint path error is inline and retains all edits.
	f.Set("response_sample", `{"answer":42}`)
	f.Set("response_attempt_limit", "9")
	body = check(f)
	require.Contains(t, body, `id="response-sample-error"`)
	require.Contains(t, body, "root.answer: expected string")
	require.Contains(t, body, `value="9"`)
	require.Contains(t, body, "keep me")
	require.Empty(t, srv.updateCalls())

	// Sample JSON syntax error carries line/column.
	f.Set("response_sample", "{\n  \"answer\": }\n")
	body = check(f)
	require.Contains(t, body, "line 2, column")
	require.Empty(t, srv.updateCalls())

	// Invalid unsaved schema reports its constraint path inline.
	f.Set("response_schema", `{"type":"object","fields":[{"name":"x","type":"string","min_length":5,"max_length":2}]}`)
	body = check(f)
	require.Contains(t, body, `id="response-schema-error"`)
	require.Contains(t, body, "root.x.maxLength")
	require.Empty(t, srv.updateCalls())
}

func TestAgentResponseEditor_FailedSaveRetainsEditsAndReportsInline(t *testing.T) {
	srv := &responseFakeServer{}
	app := newResponseTestApp(t, srv)
	badSchema := responseFormWith(nil)
	badSchema.Set("response_schema", `{"type":"object","fields":[{"name":"dup","type":"string"},{"name":"dup","type":"string"}]}`)
	badSchema.Set("response_attempt_limit", "3")
	w := httptest.NewRecorder()
	app.handleAgentUpdate(w, agentReq(http.MethodPost, "/agents/code-review", "code-review", badSchema))
	body := w.Body.String()
	require.Contains(t, body, `id="response-schema-error"`)
	require.Contains(t, body, "root.dup: duplicate field name")
	require.Contains(t, body, "keep me")
	require.Contains(t, body, `value="3"`)
	require.Empty(t, srv.updateCalls())

	badLimit := responseFormWith(nil)
	badLimit.Set("response_attempt_limit", "11")
	w = httptest.NewRecorder()
	app.handleAgentUpdate(w, agentReq(http.MethodPost, "/agents/code-review", "code-review", badLimit))
	body = w.Body.String()
	require.Contains(t, body, `id="response-limit-error"`)
	require.Contains(t, body, "between 1 and 10")
	require.Empty(t, srv.updateCalls())

	srv.updateErr = status.Error(codes.InvalidArgument, "boom")
	apiFail := responseFormWith(nil)
	w = httptest.NewRecorder()
	app.handleAgentUpdate(w, agentReq(http.MethodPost, "/agents/code-review", "code-review", apiFail))
	body = w.Body.String()
	require.Contains(t, body, "boom")
	require.Contains(t, body, "keep me")
	require.Contains(t, html.UnescapeString(body), `{"answer":"ok","tags":["a"]}`)
	require.Len(t, srv.updateCalls(), 1)
}

func TestAgentResponseEditor_NonAdminForbiddenAndNeverUpdates(t *testing.T) {
	srv := &responseFakeServer{}
	app := newResponseTestApp(t, srv)
	app.agentTokens = &fakeAccessTokenReader{freshToken: buildFakeAccessToken(t, []string{"other"})}
	for name, h := range map[string]func(http.ResponseWriter, *http.Request){
		"format": app.handleAgentResponseFormat,
		"check":  app.handleAgentResponseCheck,
	} {
		w := httptest.NewRecorder()
		h(w, agentReq(http.MethodPost, "/agents/code-review/response/"+name, "code-review", responseFormWith(nil)))
		require.Equal(t, http.StatusForbidden, w.Code, name)
	}
	require.Empty(t, srv.updateCalls())
}

func responseEditorChainSchema(depth int) string {
	if depth <= 1 {
		return `{"type":"string"}`
	}
	child := `{"name":"leaf","type":"string"}`
	for level := depth - 1; level >= 2; level-- {
		child = `{"name":"next","type":"object","fields":[` + child + `]}`
	}
	return `{"type":"object","fields":[` + child + `]}`
}

func responseEditorWideSchema(nodes int) string {
	var b strings.Builder
	b.WriteString(`{"type":"object","fields":[`)
	for i := 0; i < nodes-1; i++ {
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString(`{"name":"f` + strconv.Itoa(i) + `","type":"string"}`)
	}
	b.WriteString(`]}`)
	return b.String()
}

func TestAgentResponseEditor_AttemptLimitBoundaries(t *testing.T) {
	for _, limit := range []string{"1", "10"} {
		t.Run("accept_"+limit, func(t *testing.T) {
			srv := &responseFakeServer{}
			app := newResponseTestApp(t, srv)
			form := responseFormWith(nil)
			form.Set("response_attempt_limit", limit)
			w := httptest.NewRecorder()
			app.handleAgentUpdate(w, agentReq(http.MethodPost, "/agents/code-review", "code-review", form))
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			require.Contains(t, w.Body.String(), "Saved.")
			calls := srv.updateCalls()
			require.Len(t, calls, 1)
			require.Equal(t, limit, strconv.Itoa(int(calls[0].GetResponseSettings().GetAttemptLimit())))
		})
	}

	rejected := []struct {
		limit string
		want  string
	}{
		{"0", "between 1 and 10"},
		{"11", "between 1 and 10"},
		{"-1", "between 1 and 10"},
		{"2147483648", "whole number"},
		{"1.5", "whole number"},
		{"three", "whole number"},
	}
	for _, tc := range rejected {
		t.Run("reject_"+tc.limit, func(t *testing.T) {
			srv := &responseFakeServer{}
			app := newResponseTestApp(t, srv)
			form := responseFormWith(nil)
			form.Set("response_schema", `{"type":"object","fields":[{"name":"answer","type":"string"}]}`)
			form.Set("response_attempt_limit", tc.limit)
			form.Set("response_sample", `{"answer":"kept"}`)
			w := httptest.NewRecorder()
			app.handleAgentUpdate(w, agentReq(http.MethodPost, "/agents/code-review", "code-review", form))
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			body := w.Body.String()
			require.Contains(t, body, `id="response-limit-error"`)
			require.Contains(t, html.UnescapeString(body), tc.want)
			require.Contains(t, html.UnescapeString(body), `{"type":"object","fields":[{"name":"answer","type":"string"}]}`)
			require.Contains(t, html.UnescapeString(body), `{"answer":"kept"}`)
			require.Contains(t, body, "keep me")
			require.Contains(t, body, `value="`+html.EscapeString(tc.limit)+`"`)
			require.Empty(t, srv.updateCalls())
		})
	}
}

func TestAgentResponseEditor_SchemaValidationRejectsInline(t *testing.T) {
	srv := &responseFakeServer{}
	app := newResponseTestApp(t, srv)
	bad := []struct {
		name   string
		schema string
		want   string
	}{
		{"missing_root_type", `{"name":"x"}`, "root.type: missing field type"},
		{"unsupported_type", `{"type":"bogus"}`, "root.type: unsupported field type"},
		{"duplicate_fields", `{"type":"object","fields":[{"name":"dup","type":"string"},{"name":"dup","type":"integer"}]}`, "root.dup: duplicate field name"},
		{"contradictory_length", `{"type":"string","min_length":5,"max_length":2}`, "root.maxLength: minimum length exceeds maximum length"},
		{"namespace_length", `{"type":"string","max_length":-1}`, "root.maxLength: must be non-negative"},
		{"enum_outside_length", `{"type":"string","enum_values":["a"],"min_length":2}`, "root.enumValues: enum values do not satisfy length constraints"},
		{"contradictory_items", `{"type":"array","min_items":3,"max_items":2,"items":{"type":"string"}}`, "root.maxItems: minimum items exceeds maximum items"},
		{"contradictory_value", `{"type":"integer","min_value":2,"max_value":1}`, "root.maxValue: minimum value exceeds maximum value"},
		{"invalid_number", `{"type":"number","min_value":"NaN"}`, "root.minValue: invalid number"},
		{"inapplicable_boolean", `{"type":"boolean","min_length":1}`, "root.minLength: not applicable to boolean"},
		{"inapplicable_string_items", `{"type":"string","items":{"type":"string"}}`, "root.items: not applicable to string"},
		{"inapplicable_array_policy", `{"type":"array","extra_field_policy":"reject","items":{"type":"string"}}`, "root.extraFieldPolicy: not applicable to array"},
		{"missing_items", `{"type":"array"}`, "root.items: missing item schema"},
		{"unknown_field", `{"type":"string","bogus":true}`, "root.bogus: unknown field"},
		{"fields_not_array", `{"type":"object","fields":{"a":1}}`, "root.fields: must be an array of field definitions"},
		{"root_not_object", `[]`, "root: must be a field definition object"},
		{"non_integer_length", `{"type":"string","max_length":1.5}`, "root.maxLength: must be an integer"},
		{"missing_field_name", `{"type":"object","fields":[{"type":"string"}]}`, "root.fields[0]: missing field name"},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			form := responseFormWith(nil)
			form.Set("response_schema", tc.schema)
			form.Set("response_attempt_limit", "3")
			form.Set("response_sample", `{"answer":"kept"}`)
			w := httptest.NewRecorder()
			app.handleAgentUpdate(w, agentReq(http.MethodPost, "/agents/code-review", "code-review", form))
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			body := w.Body.String()
			require.Contains(t, body, `id="response-schema-error"`, tc.name)
			require.Contains(t, html.UnescapeString(body), tc.want, tc.name)
			require.Contains(t, html.UnescapeString(body), tc.schema, tc.name)
			require.Contains(t, body, "keep me", tc.name)
			require.Contains(t, body, `value="3"`, tc.name)
			require.Contains(t, html.UnescapeString(body), `{"answer":"kept"}`, tc.name)
		})
	}
	require.Empty(t, srv.updateCalls())
}

func TestAgentResponseEditor_SchemaDepthAndNodeBoundaries(t *testing.T) {
	accepted := []struct {
		name   string
		schema string
	}{
		{"depth_16", responseEditorChainSchema(16)},
		{"nodes_256", responseEditorWideSchema(256)},
	}
	for _, tc := range accepted {
		t.Run("accept_"+tc.name, func(t *testing.T) {
			srv := &responseFakeServer{}
			app := newResponseTestApp(t, srv)
			form := responseFormWith(nil)
			form.Set("response_schema", tc.schema)
			w := httptest.NewRecorder()
			app.handleAgentUpdate(w, agentReq(http.MethodPost, "/agents/code-review", "code-review", form))
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			require.Contains(t, w.Body.String(), "Saved.", w.Body.String())
			require.NotContains(t, w.Body.String(), `id="response-schema-error"`)
			require.Len(t, srv.updateCalls(), 1)
		})
	}

	rejected := []struct {
		name   string
		schema string
		want   string
	}{
		{"depth_17", responseEditorChainSchema(17), "schema exceeds 16 levels"},
		{"nodes_257", responseEditorWideSchema(257), "schema exceeds 256 nodes"},
	}
	for _, tc := range rejected {
		t.Run("reject_"+tc.name, func(t *testing.T) {
			srv := &responseFakeServer{}
			app := newResponseTestApp(t, srv)
			form := responseFormWith(nil)
			form.Set("response_schema", tc.schema)
			w := httptest.NewRecorder()
			app.handleAgentUpdate(w, agentReq(http.MethodPost, "/agents/code-review", "code-review", form))
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			body := w.Body.String()
			require.Contains(t, body, `id="response-schema-error"`)
			require.Contains(t, html.UnescapeString(body), tc.want)
			require.Contains(t, html.UnescapeString(body), tc.schema)
			require.Empty(t, srv.updateCalls())

			// Sample check against the same unsaved schema reports the same inline failure.
			form.Set("response_sample", `{}`)
			w = httptest.NewRecorder()
			app.handleAgentResponseCheck(w, responseEditReq(http.MethodPost, "/agents/code-review/response/check", "code-review", form))
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			body = w.Body.String()
			require.Contains(t, body, `id="response-schema-error"`)
			require.Contains(t, html.UnescapeString(body), tc.want)
			require.Contains(t, html.UnescapeString(body), tc.schema)
			require.Empty(t, srv.updateCalls())
		})
	}
}

func TestAgentResponseEditor_FormatPreservesSpellingOrderAndForm(t *testing.T) {
	srv := &responseFakeServer{}
	app := newResponseTestApp(t, srv)
	raw := `{ "type":"object", "fields":[{"name":"n","type":"number","min_value":1.50,"max_value":1e2}] }`
	form := responseFormWith(nil)
	form.Set("response_schema", raw)
	form.Set("response_attempt_limit", "6")
	form.Set("response_sample", `{"n":1.50}`)
	w := httptest.NewRecorder()
	app.handleAgentResponseFormat(w, responseEditReq(http.MethodPost, "/agents/code-review/response/format", "code-review", form))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	body := w.Body.String()
	require.Contains(t, body, `id="response-schema-notice"`)
	require.NotContains(t, body, `id="response-schema-error"`)
	require.Contains(t, html.UnescapeString(body), "{\n  \"type\": \"object\",\n  \"fields\": [\n    {\n      \"name\": \"n\",\n      \"type\": \"number\",\n      \"min_value\": 1.50,\n      \"max_value\": 1e2\n    }\n  ]\n}")
	require.Contains(t, body, "keep me")
	require.Contains(t, body, `value="6"`)
	require.Contains(t, html.UnescapeString(body), `{"n":1.50}`)
	require.Empty(t, srv.updateCalls())

	// Empty schema reports inline without discarding the rest of the form.
	empty := responseFormWith(nil)
	empty.Set("response_attempt_limit", "4")
	w = httptest.NewRecorder()
	app.handleAgentResponseFormat(w, responseEditReq(http.MethodPost, "/agents/code-review/response/format", "code-review", empty))
	body = w.Body.String()
	require.Contains(t, body, `id="response-schema-error"`)
	require.Contains(t, body, "schema JSON is empty")
	require.Contains(t, body, "keep me")
	require.Contains(t, body, `value="4"`)
	require.Empty(t, srv.updateCalls())

	// Trailing values fail formatting with a syntax location and keep the input.
	trailing := responseFormWith(nil)
	trailing.Set("response_schema", `{"type":"string"} {"type":"boolean"}`)
	trailing.Set("response_sample", `{"answer":"still here"}`)
	w = httptest.NewRecorder()
	app.handleAgentResponseFormat(w, responseEditReq(http.MethodPost, "/agents/code-review/response/format", "code-review", trailing))
	body = w.Body.String()
	require.Contains(t, body, `id="response-schema-error"`)
	require.Contains(t, body, "trailing content")
	require.Contains(t, body, "line 1, column")
	require.Contains(t, html.UnescapeString(body), `{"type":"string"} {"type":"boolean"}`)
	require.Contains(t, html.UnescapeString(body), `{"answer":"still here"}`)
	require.Empty(t, srv.updateCalls())

	// A malformed multiline schema pinpoints the offending line.
	multiline := responseFormWith(nil)
	multiline.Set("response_schema", "{\n  \"type\": \"string\",\n  \"min_length\": ,\n}\n")
	w = httptest.NewRecorder()
	app.handleAgentResponseFormat(w, responseEditReq(http.MethodPost, "/agents/code-review/response/format", "code-review", multiline))
	body = w.Body.String()
	require.Contains(t, body, `id="response-schema-error"`)
	require.Contains(t, body, "line 3, column")
	require.Contains(t, html.UnescapeString(body), "\"min_length\": ,")
	require.Empty(t, srv.updateCalls())
}

func TestAgentResponseEditor_SampleCheckValidationMatrix(t *testing.T) {
	srv := &responseFakeServer{}
	app := newResponseTestApp(t, srv)
	schema := `{"type":"object","extra_field_policy":"reject","fields":[` +
		`{"name":"answer","type":"string","required":true,"enum_values":["ok","retry"]},` +
		`{"name":"tags","type":"array","min_items":1,"max_items":2,"items":{"type":"string"}},` +
		`{"name":"count","type":"integer","nullable":true,"min_value":1,"max_value":10}` +
		`]}`
	base := func(sample string) url.Values {
		form := responseFormWith(nil)
		form.Set("response_schema", schema)
		form.Set("response_attempt_limit", "7")
		form.Set("response_sample", sample)
		return form
	}
	check := func(form url.Values) string {
		w := httptest.NewRecorder()
		app.handleAgentResponseCheck(w, responseEditReq(http.MethodPost, "/agents/code-review/response/check", "code-review", form))
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		return w.Body.String()
	}

	for _, sample := range []string{
		`{"answer":"ok","tags":["a"]}`,
		`{"answer":"retry","tags":["a","b"],"count":10}`,
		`{"answer":"ok","tags":["a"],"count":null}`,
	} {
		body := check(base(sample))
		require.Contains(t, body, `id="response-sample-notice"`, sample)
		require.NotContains(t, body, `id="response-sample-error"`, sample)
		require.Contains(t, html.UnescapeString(body), sample)
		require.Contains(t, body, `value="7"`)
		require.Empty(t, srv.updateCalls())
	}

	bad := []struct {
		name   string
		sample string
		want   string
	}{
		{"missing_required", `{"tags":["a"]}`, "root.answer: missing required field"},
		{"enum_value", `{"answer":"maybe","tags":["a"]}`, "root.answer: value not in enum"},
		{"null_non_nullable", `{"answer":null,"tags":["a"]}`, "root.answer: null not allowed"},
		{"undeclared_field", `{"answer":"ok","tags":["a"],"extra":1}`, "root: undeclared field"},
		{"duplicate_key", `{"answer":"ok","answer":"retry","tags":["a"]}`, "root.answer: duplicate field"},
		{"array_too_few", `{"answer":"ok","tags":[]}`, "root.tags: too few items"},
		{"array_too_many", `{"answer":"ok","tags":["a","b","c"]}`, "root.tags: too many items"},
		{"array_item_type", `{"answer":"ok","tags":[1]}`, "root.tags[0]: expected string"},
		{"integer_below_min", `{"answer":"ok","tags":["a"],"count":0}`, "root.count: number below minimum"},
		{"integer_above_max", `{"answer":"ok","tags":["a"],"count":11}`, "root.count: number above maximum"},
		{"integer_fraction", `{"answer":"ok","tags":["a"],"count":1.5}`, "root.count: expected integer"},
		{"trailing_value", `{"answer":"ok","tags":["a"]} {"answer":"ok"}`, "trailing content"},
		{"prose", `Here is the answer: {"answer":"ok","tags":["a"]}`, "line 1, column 1"},
		{"fence", "```json\n{\"answer\":\"ok\",\"tags\":[\"a\"]}\n```", "line 1, column 1"},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			body := check(base(tc.sample))
			require.Contains(t, body, `id="response-sample-error"`)
			require.NotContains(t, body, `id="response-sample-notice"`)
			require.Contains(t, html.UnescapeString(body), tc.want)
			require.Contains(t, html.UnescapeString(body), tc.sample)
			require.Contains(t, html.UnescapeString(body), schema)
			require.Contains(t, body, `value="7"`)
			require.Contains(t, body, "keep me")
		})
	}
	require.Empty(t, srv.updateCalls())

	// Missing sample and missing schema each report inline without saving.
	noSample := base("   ")
	body := check(noSample)
	require.Contains(t, body, `id="response-sample-error"`)
	require.Contains(t, body, "sample JSON is required")
	require.Contains(t, html.UnescapeString(body), schema)
	require.Empty(t, srv.updateCalls())

	noSchema := responseFormWith(nil)
	noSchema.Set("response_sample", `{"answer":"ok"}`)
	body = check(noSchema)
	require.Contains(t, body, `id="response-sample-error"`)
	require.Contains(t, body, "add a response schema before checking a sample")
	require.Contains(t, html.UnescapeString(body), `{"answer":"ok"}`)
	require.Empty(t, srv.updateCalls())
}

func TestAgentResponseEditor_FullSchemaRoundTripAndReadback(t *testing.T) {
	original := &whagentpb.ResponseSettings{
		Schema: &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
			Type:             whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_OBJECT,
			Required:         true,
			Nullable:         true,
			ExtraFieldPolicy: whagentpb.ResponseExtraFieldPolicy_RESPONSE_EXTRA_FIELD_POLICY_REJECT,
			Fields: []*whagentpb.ResponseField{
				{
					Name: "answer", Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING,
					Required: true, EnumValues: []string{"ok", "retry"}, MinLength: ptrInt32(2), MaxLength: ptrInt32(5),
				},
				{
					Name: "count", Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_INTEGER,
					Nullable: true, MinValue: proto.String("1"), MaxValue: proto.String("10"),
				},
				{
					Name: "ratio", Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_NUMBER,
					Nullable: true, MinValue: proto.String("0.5"), MaxValue: proto.String("1.5"),
				},
				{Name: "ok", Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_BOOLEAN, Required: true},
				{
					Name: "tags", Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_ARRAY,
					MinItems: ptrInt32(1), MaxItems: ptrInt32(3),
					Items: &whagentpb.ResponseField{
						Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING, MinLength: ptrInt32(1),
					},
				},
				{
					Name: "child", Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_OBJECT,
					ExtraFieldPolicy: whagentpb.ResponseExtraFieldPolicy_RESPONSE_EXTRA_FIELD_POLICY_ALLOW,
					Fields: []*whagentpb.ResponseField{
						{Name: "x", Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING, Nullable: true},
					},
				},
			},
		}},
		AttemptLimit: ptrInt32(4),
	}
	srv := &responseFakeServer{}
	app := newResponseTestApp(t, srv)
	form := responseFormWith(original)
	form.Set("system_prompt", "keep full schema")
	w := httptest.NewRecorder()
	app.handleAgentUpdate(w, agentReq(http.MethodPost, "/agents/code-review", "code-review", form))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "Saved.")
	calls := srv.updateCalls()
	require.Len(t, calls, 1)
	require.True(t, proto.Equal(original, calls[0].GetResponseSettings()), "saved settings drifted: %v", calls[0].GetResponseSettings())

	edit := httptest.NewRecorder()
	app.handleAgentEdit(edit, agentReq(http.MethodGet, "/agents/code-review/edit", "code-review", nil))
	require.Equal(t, http.StatusOK, edit.Code, edit.Body.String())
	editBody := html.UnescapeString(edit.Body.String())
	for _, want := range []string{
		`"enum_values": [`, `"min_value": "1"`, `"max_value": "10"`,
		`"min_value": "0.5"`, `"max_value": "1.5"`, `"min_items": 1`, `"max_items": 3`,
		`"extra_field_policy": "allow"`, `"nullable": true`, `value="4"`,
	} {
		require.Contains(t, editBody, want)
	}

	detail := httptest.NewRecorder()
	app.handleAgentDetail(detail, agentReq(http.MethodGet, "/agents/code-review", "code-review", nil))
	require.Equal(t, http.StatusOK, detail.Code, detail.Body.String())
	require.Contains(t, detail.Body.String(), "Response attempt limit")
	require.Contains(t, detail.Body.String(), `id="agent-response-schema"`)
	require.Contains(t, html.UnescapeString(detail.Body.String()), `"answer"`)

	// Reloading the persisted definition yields an identical settings proto on save.
	require.Len(t, srv.agents, 1)
	loaded := agentFormValues(srv.agents[0])
	req, err := updateRequestFromForm("code-review", loaded)
	require.NoError(t, err)
	require.True(t, proto.Equal(original, req.GetResponseSettings()), "round-trip drifted: %v", req.GetResponseSettings())

	withoutSettings := proto.Clone(srv.agents[0]).(*whagentpb.AgentDefinition)
	withoutSettings.ResponseSettings = nil
	require.Contains(t, changedAgentFields(withoutSettings, srv.agents[0]), "response_settings")
}
