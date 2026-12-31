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
