package tools

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/whale-net/everything/libs/go/grpcauth"
	pb "github.com/whale-net/everything/whagent_net/protos"
)

// agentToolArgs sets every argument create_agent/update_agent accept.
func agentToolArgs() map[string]any {
	return map[string]any{
		"agent_id": "agent-a", "model": "vendor/model", "model_definition_id": "md-1",
		"tool_set": `[{"server_url":"http://tools"}]`, "max_turns": 7, "max_cost_usd": 1.5,
		"max_tool_iterations": 3, "tool_loading_mode": "bulk", "required_role": "role-a",
		"scope": "scope_a", "system_prompt": "be brief", "idle_timeout": "24h",
		"web_search": true, "web_search_max_searches": 4,
		"code_execution": false, "tool_result_offload_mode": "off",
		"private_sessions": true,
		"response_settings": map[string]any{
			"attempt_limit": 4,
			"schema": map[string]any{"root": map[string]any{
				"type": "object", "extra_field_policy": "reject",
				"fields": []any{
					map[string]any{"name": "answer", "type": "string", "required": true, "enum_values": []any{"ok", "yes"}, "min_length": 0, "max_length": 8},
					map[string]any{"name": "tags", "type": "array", "min_items": 0, "max_items": 2, "items": map[string]any{"type": "string"}},
				},
			}},
		},
	}
}

// requireEveryFieldSet fails when a proto field is unpopulated, so a field
// added to the RPC without a tool mapping is caught.
func requireEveryFieldSet(t *testing.T, m proto.Message, except ...protoreflect.Name) {
	t.Helper()
	r := m.ProtoReflect()
	fields := r.Descriptor().Fields()
outer:
	for i := 0; i < fields.Len(); i++ {
		for _, name := range except {
			if fields.Get(i).Name() == name {
				continue outer
			}
		}
		assert.True(t, r.Has(fields.Get(i)), "field %s is not populated", fields.Get(i).Name())
	}
}

// callAgentTool drives a tool through a real MCP client, schemas included.
func callAgentTool(t *testing.T, client pb.SessionServiceClient, name string, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	ctx := context.Background()
	srv := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "0.0.1"}, nil)
	registerAll(srv, client)
	clientTransport, serverTransport := mcp.NewInMemoryTransports()
	_, err := srv.Connect(ctx, serverTransport, nil)
	require.NoError(t, err)
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0.0.1"}, nil).Connect(ctx, clientTransport, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = cs.Close() })
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	require.NoError(t, err)
	return res
}

func structuredAgentResult[T any](t *testing.T, res *mcp.CallToolResult) T {
	t.Helper()
	require.False(t, res.IsError, "%+v", res.Content)
	raw, err := json.Marshal(res.StructuredContent)
	require.NoError(t, err)
	var out T
	require.NoError(t, json.Unmarshal(raw, &out))
	return out
}

func fullAgentDefinition() *pb.AgentDefinition {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	return &pb.AgentDefinition{
		Id: "def-1", AgentId: "agent-a", Scope: "scope_a", Model: "vendor/model",
		ModelDefinitionId: proto.String("md-1"), ToolSet: "[]", MaxTurns: 7, MaxCostUsd: 1.5,
		MaxToolIterations: 3, ToolLoadingMode: "bulk", RequiredRole: proto.String("role-a"),
		SystemPrompt: "be brief", ValidFrom: timestamppb.New(at), ValidTo: timestamppb.New(at.Add(time.Hour)),
		IdleTimeout: proto.String("24h"), WebSearch: true, WebSearchMaxSearches: 4, Retired: true,
		CodeExecution: true, ToolResultOffloadMode: "always", PrivateSessions: true,
		ResponseSettings: &pb.ResponseSettings{
			AttemptLimit: proto.Int32(4),
			Schema: &pb.ResponseSchema{Root: &pb.ResponseField{
				Type:             pb.ResponseFieldType_RESPONSE_FIELD_TYPE_OBJECT,
				ExtraFieldPolicy: pb.ResponseExtraFieldPolicy_RESPONSE_EXTRA_FIELD_POLICY_REJECT,
				Fields: []*pb.ResponseField{
					{
						Name: "answer", Type: pb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING,
						Required: true, EnumValues: []string{"ok", "yes"},
						MinLength: proto.Int32(0), MaxLength: proto.Int32(8),
					},
					{
						Name: "tags", Type: pb.ResponseFieldType_RESPONSE_FIELD_TYPE_ARRAY,
						MinItems: proto.Int32(0), MaxItems: proto.Int32(2),
						Items: &pb.ResponseField{Type: pb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING},
					},
				},
			}},
		},
	}
}

func fullAgentOutput() AgentDefinitionOutput {
	return AgentDefinitionOutput{
		ID: "def-1", AgentID: "agent-a", Scope: "scope_a", Model: "vendor/model",
		ModelDefinitionID: proto.String("md-1"), ToolSet: "[]", MaxTurns: 7, MaxCostUSD: 1.5,
		MaxToolIterations: 3, ToolLoadingMode: "bulk", RequiredRole: proto.String("role-a"),
		SystemPrompt: "be brief", ValidFrom: "2026-01-02T03:04:05Z", ValidTo: "2026-01-02T04:04:05Z",
		IdleTimeout: proto.String("24h"), WebSearch: true, WebSearchMaxSearches: 4, Retired: true,
		CodeExecution: true, ToolResultOffloadMode: "always", PrivateSessions: true,
		ResponseSettings: &agentResponseSettings{
			AttemptLimit: proto.Int32(4),
			Schema: &agentResponseSchema{Root: map[string]any{
				"type": "object", "required": false, "nullable": false, "extra_field_policy": "reject",
				"fields": []any{
					map[string]any{
						"name": "answer", "type": "string", "required": true, "nullable": false,
						"enum_values": []any{"ok", "yes"}, "min_length": float64(0), "max_length": float64(8),
					},
					map[string]any{
						"name": "tags", "type": "array", "required": false, "nullable": false,
						"min_items": float64(0), "max_items": float64(2),
						"items": map[string]any{"type": "string", "required": false, "nullable": false},
					},
				},
			}},
		},
	}
}

func TestCreateAndUpdateAgent_PassEveryFieldThrough(t *testing.T) {
	var created *pb.CreateAgentRequest
	var updated *pb.UpdateAgentRequest
	client := &fakeSessionServiceClient{
		createAgentFunc: func(_ context.Context, in *pb.CreateAgentRequest) (*pb.CreateAgentResponse, error) {
			created = in
			return &pb.CreateAgentResponse{Current: fullAgentDefinition()}, nil
		},
		updateAgentFunc: func(_ context.Context, in *pb.UpdateAgentRequest) (*pb.UpdateAgentResponse, error) {
			updated = in
			return &pb.UpdateAgentResponse{Current: fullAgentDefinition()}, nil
		},
	}

	create := structuredAgentResult[CreateAgentOutput](t, callAgentTool(t, client, "create_agent", agentToolArgs()))
	update := structuredAgentResult[UpdateAgentOutput](t, callAgentTool(t, client, "update_agent", agentToolArgs()))

	want := &pb.CreateAgentRequest{
		AgentId: "agent-a", Model: "vendor/model", ModelDefinitionId: proto.String("md-1"),
		ToolSet: `[{"server_url":"http://tools"}]`, MaxTurns: 7, MaxCostUsd: 1.5, MaxToolIterations: 3,
		ToolLoadingMode: "bulk", RequiredRole: proto.String("role-a"), Scope: "scope_a",
		SystemPrompt: "be brief", IdleTimeout: proto.String("24h"), WebSearch: true,
		WebSearchMaxSearches: proto.Int32(4),
		CodeExecution:        proto.Bool(false), ToolResultOffloadMode: proto.String("off"),
		PrivateSessions:  proto.Bool(true),
		ResponseSettings: fullAgentDefinition().ResponseSettings,
	}
	requireEveryFieldSet(t, created)
	requireEveryFieldSet(t, updated)
	assert.True(t, proto.Equal(want, created), "create request: %v", created)
	assert.Equal(t, created.String(), updated.String())
	assert.Equal(t, fullAgentOutput(), create.Current)
	assert.Equal(t, fullAgentOutput(), update.Current)
}

func TestCreateAgent_OmittedOptionalsStayUnset(t *testing.T) {
	var got *pb.CreateAgentRequest
	client := &fakeSessionServiceClient{
		createAgentFunc: func(_ context.Context, in *pb.CreateAgentRequest) (*pb.CreateAgentResponse, error) {
			got = in
			return &pb.CreateAgentResponse{Current: &pb.AgentDefinition{AgentId: "agent-a"}}, nil
		},
	}

	res := callAgentTool(t, client, "create_agent", map[string]any{"agent_id": "agent-a"})

	require.False(t, res.IsError, "%+v", res.Content)
	assert.True(t, proto.Equal(&pb.CreateAgentRequest{AgentId: "agent-a"}, got), "request: %v", got)
}

func TestAgentReadAndRetireTools_PassThrough(t *testing.T) {
	var listed *pb.ListAgentsRequest
	var read *pb.GetAgentRequest
	var retired *pb.RetireAgentRequest
	client := &fakeSessionServiceClient{
		listAgentsFunc: func(_ context.Context, in *pb.ListAgentsRequest) (*pb.ListAgentsResponse, error) {
			listed = in
			return &pb.ListAgentsResponse{Agents: []*pb.AgentDefinition{fullAgentDefinition()}}, nil
		},
		getAgentFunc: func(_ context.Context, in *pb.GetAgentRequest) (*pb.GetAgentResponse, error) {
			read = in
			return &pb.GetAgentResponse{Current: fullAgentDefinition(), History: []*pb.AgentDefinition{fullAgentDefinition()}}, nil
		},
		retireAgentFunc: func(_ context.Context, in *pb.RetireAgentRequest) (*pb.RetireAgentResponse, error) {
			retired = in
			return &pb.RetireAgentResponse{Definition: fullAgentDefinition()}, nil
		},
	}

	list := structuredAgentResult[ListAgentsOutput](t, callAgentTool(t, client, "list_agents", map[string]any{"include_retired": true}))
	get := structuredAgentResult[GetAgentOutput](t, callAgentTool(t, client, "get_agent", map[string]any{"agent_id": "agent-a", "include_history": true}))
	retire := structuredAgentResult[RetireAgentOutput](t, callAgentTool(t, client, "retire_agent", map[string]any{"agent_id": "agent-a"}))

	assert.True(t, listed.GetIncludeRetired())
	assert.Equal(t, "agent-a", read.GetAgentId())
	assert.True(t, read.GetIncludeHistory())
	assert.Equal(t, "agent-a", retired.GetAgentId())
	assert.Equal(t, []AgentDefinitionOutput{fullAgentOutput()}, list.Agents)
	assert.Equal(t, fullAgentOutput(), get.Current)
	assert.Equal(t, []AgentDefinitionOutput{fullAgentOutput()}, get.History)
	assert.Equal(t, fullAgentOutput(), retire.Definition)
}

func TestListAgents_Empty(t *testing.T) {
	client := &fakeSessionServiceClient{
		listAgentsFunc: func(context.Context, *pb.ListAgentsRequest) (*pb.ListAgentsResponse, error) {
			return &pb.ListAgentsResponse{}, nil
		},
	}

	list := structuredAgentResult[ListAgentsOutput](t, callAgentTool(t, client, "list_agents", map[string]any{}))

	assert.Empty(t, list.Agents)
}

// agentToolCalls invokes each agent tool's handler on a caller-supplied ctx.
func agentToolCalls(client pb.SessionServiceClient, grant GrantSource) map[string]func(context.Context) error {
	in := AgentDefinitionInput{AgentID: "agent-a"}
	return map[string]func(context.Context) error{
		"list_agents": func(ctx context.Context) error {
			_, _, err := (&listAgentsTool{client: client, grant: grant}).call(ctx, nil, ListAgentsInput{})
			return err
		},
		"get_agent": func(ctx context.Context) error {
			_, _, err := (&getAgentTool{client: client, grant: grant}).call(ctx, nil, GetAgentInput{AgentID: "agent-a"})
			return err
		},
		"create_agent": func(ctx context.Context) error {
			_, _, err := (&createAgentTool{client: client, grant: grant}).call(ctx, nil, in)
			return err
		},
		"update_agent": func(ctx context.Context) error {
			_, _, err := (&updateAgentTool{client: client, grant: grant}).call(ctx, nil, in)
			return err
		},
		"retire_agent": func(ctx context.Context) error {
			_, _, err := (&retireAgentTool{client: client, grant: grant}).call(ctx, nil, RetireAgentInput{AgentID: "agent-a"})
			return err
		},
	}
}

// tokenCheckingAgentClient answers every agent RPC, asserting the forwarded token.
func tokenCheckingAgentClient(t *testing.T, token string) *fakeSessionServiceClient {
	return &fakeSessionServiceClient{
		listAgentsFunc: func(ctx context.Context, _ *pb.ListAgentsRequest) (*pb.ListAgentsResponse, error) {
			assertForwardsToken(t, ctx, token)
			return &pb.ListAgentsResponse{}, nil
		},
		getAgentFunc: func(ctx context.Context, _ *pb.GetAgentRequest) (*pb.GetAgentResponse, error) {
			assertForwardsToken(t, ctx, token)
			return &pb.GetAgentResponse{Current: &pb.AgentDefinition{}}, nil
		},
		createAgentFunc: func(ctx context.Context, _ *pb.CreateAgentRequest) (*pb.CreateAgentResponse, error) {
			assertForwardsToken(t, ctx, token)
			return &pb.CreateAgentResponse{Current: &pb.AgentDefinition{}}, nil
		},
		updateAgentFunc: func(ctx context.Context, _ *pb.UpdateAgentRequest) (*pb.UpdateAgentResponse, error) {
			assertForwardsToken(t, ctx, token)
			return &pb.UpdateAgentResponse{Current: &pb.AgentDefinition{}}, nil
		},
		retireAgentFunc: func(ctx context.Context, _ *pb.RetireAgentRequest) (*pb.RetireAgentResponse, error) {
			assertForwardsToken(t, ctx, token)
			return &pb.RetireAgentResponse{Definition: &pb.AgentDefinition{}}, nil
		},
	}
}

func TestAgentTools_ManualTokenPath_ForwardsCallersToken(t *testing.T) {
	grant := &fakeGrantSource{}
	client := tokenCheckingAgentClient(t, "callers-own-token")
	ctx := grpcauth.WithUserToken(context.Background(), "callers-own-token")

	for name, call := range agentToolCalls(client, grant) {
		require.NoError(t, call(ctx), name)
	}

	assert.Len(t, client.calls, 5)
	assert.Empty(t, grant.calls)
}

// The browser path never depends on the target agent: an unscoped or
// not-yet-existing agent works through the framework-scope grant.
func TestAgentTools_BrowserSignIn_UsesFrameworkScopeGrant(t *testing.T) {
	grant := &fakeGrantSource{
		tokenFunc: func(context.Context, string, string) (*oauth2.Token, error) {
			return &oauth2.Token{AccessToken: "framework-tok"}, nil
		},
	}
	client := tokenCheckingAgentClient(t, "framework-tok")

	for name, call := range agentToolCalls(client, grant) {
		require.NoError(t, call(frameworkIdentityContext()), name)
	}

	assert.Len(t, client.calls, 5)
	require.Len(t, grant.calls, 5)
	for _, c := range grant.calls {
		assert.Equal(t, fakeTokenSourceCall{subject: "framework-operator", grant: "whagent_net"}, c)
	}
}

func TestAgentTools_MissingConsent_NamesItAndCallsNothing(t *testing.T) {
	grant := &fakeGrantSource{
		tokenFunc: func(context.Context, string, string) (*oauth2.Token, error) {
			return nil, grpcauth.ErrGrantNotFound
		},
	}
	client := &fakeSessionServiceClient{}

	for name, call := range agentToolCalls(client, grant) {
		err := call(frameworkIdentityContext())
		require.ErrorIs(t, err, grpcauth.ErrGrantNotFound, name)
		assert.Contains(t, err.Error(), "/mcp/consent?scope=whagent_net", name)
	}

	assert.Empty(t, client.calls)
}

func TestAgentTools_PermissionDeniedSurfaces(t *testing.T) {
	denied := status.Error(codes.PermissionDenied, "requires the agent admin role")
	client := &fakeSessionServiceClient{
		listAgentsFunc: func(context.Context, *pb.ListAgentsRequest) (*pb.ListAgentsResponse, error) { return nil, denied },
		getAgentFunc:   func(context.Context, *pb.GetAgentRequest) (*pb.GetAgentResponse, error) { return nil, denied },
		createAgentFunc: func(context.Context, *pb.CreateAgentRequest) (*pb.CreateAgentResponse, error) {
			return nil, denied
		},
		updateAgentFunc: func(context.Context, *pb.UpdateAgentRequest) (*pb.UpdateAgentResponse, error) {
			return nil, denied
		},
		retireAgentFunc: func(context.Context, *pb.RetireAgentRequest) (*pb.RetireAgentResponse, error) {
			return nil, denied
		},
	}

	for name, call := range agentToolCalls(client, &fakeGrantSource{}) {
		err := call(context.Background())
		require.Error(t, err, name)
		assert.Contains(t, err.Error(), "PermissionDenied: requires the agent admin role", name)
	}
}

func TestUpdateAgent_OmittedSettingsStayUnset(t *testing.T) {
	var got *pb.UpdateAgentRequest
	client := &fakeSessionServiceClient{
		updateAgentFunc: func(_ context.Context, in *pb.UpdateAgentRequest) (*pb.UpdateAgentResponse, error) {
			got = in
			return &pb.UpdateAgentResponse{Current: &pb.AgentDefinition{AgentId: "agent-a"}}, nil
		},
	}

	res := callAgentTool(t, client, "update_agent", map[string]any{"agent_id": "agent-a"})

	require.False(t, res.IsError, "%+v", res.Content)
	assert.Nil(t, got.CodeExecution)
	assert.Nil(t, got.ToolResultOffloadMode)
	// Both are reported even at their zero values.
	raw, err := json.Marshal(res.StructuredContent)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"code_execution":false`)
	assert.Contains(t, string(raw), `"tool_result_offload_mode":""`)
}
