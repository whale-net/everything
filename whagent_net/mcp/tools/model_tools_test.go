package tools

import (
	"context"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/whale-net/everything/libs/go/grpcauth"
	pb "github.com/whale-net/everything/whagent_net/protos"
)

func fullModelDefinition() *pb.ModelDefinition {
	return &pb.ModelDefinition{Id: "md-1", Name: "fast", Model: "vendor/model", Provider: `{"order":["a"]}`, Retired: true}
}

func fullModelOutput() ModelDefinitionOutput {
	return ModelDefinitionOutput{ID: "md-1", Name: "fast", Model: "vendor/model", Provider: `{"order":["a"]}`, Retired: true}
}

// modelToolClient answers every model RPC through reply, which sees the request.
func modelToolClient(reply func(context.Context, proto.Message) error) *fakeSessionServiceClient {
	def := fullModelDefinition()
	return &fakeSessionServiceClient{
		listModelDefinitionsFunc: func(ctx context.Context, in *pb.ListModelDefinitionsRequest) (*pb.ListModelDefinitionsResponse, error) {
			return &pb.ListModelDefinitionsResponse{ModelDefinitions: []*pb.ModelDefinition{def}}, reply(ctx, in)
		},
		getModelDefinitionFunc: func(ctx context.Context, in *pb.GetModelDefinitionRequest) (*pb.GetModelDefinitionResponse, error) {
			return &pb.GetModelDefinitionResponse{ModelDefinition: def}, reply(ctx, in)
		},
		createModelDefinitionFunc: func(ctx context.Context, in *pb.CreateModelDefinitionRequest) (*pb.CreateModelDefinitionResponse, error) {
			return &pb.CreateModelDefinitionResponse{ModelDefinition: def}, reply(ctx, in)
		},
		updateModelDefinitionFunc: func(ctx context.Context, in *pb.UpdateModelDefinitionRequest) (*pb.UpdateModelDefinitionResponse, error) {
			return &pb.UpdateModelDefinitionResponse{ModelDefinition: def}, reply(ctx, in)
		},
		retireModelDefinitionFunc: func(ctx context.Context, in *pb.RetireModelDefinitionRequest) (*pb.RetireModelDefinitionResponse, error) {
			return &pb.RetireModelDefinitionResponse{ModelDefinition: def}, reply(ctx, in)
		},
	}
}

func TestModelTools_PassThrough(t *testing.T) {
	var got []proto.Message
	client := modelToolClient(func(_ context.Context, in proto.Message) error {
		got = append(got, in)
		return nil
	})

	list := structuredAgentResult[ListModelDefinitionsOutput](t, callAgentTool(t, client, "list_model_definitions", map[string]any{"include_retired": true}))
	get := structuredAgentResult[GetModelDefinitionOutput](t, callAgentTool(t, client, "get_model_definition", map[string]any{"id": "md-1"}))
	create := structuredAgentResult[CreateModelDefinitionOutput](t, callAgentTool(t, client, "create_model_definition",
		map[string]any{"name": "fast", "model": "vendor/model", "provider": `{"order":["a"]}`}))
	update := structuredAgentResult[UpdateModelDefinitionOutput](t, callAgentTool(t, client, "update_model_definition",
		map[string]any{"id": "md-1", "model": "vendor/other", "provider": `{"order":["b"]}`}))
	retire := structuredAgentResult[RetireModelDefinitionOutput](t, callAgentTool(t, client, "retire_model_definition", map[string]any{"id": "md-1"}))

	want := []proto.Message{
		&pb.ListModelDefinitionsRequest{IncludeRetired: true},
		&pb.GetModelDefinitionRequest{Id: "md-1"},
		&pb.CreateModelDefinitionRequest{Name: "fast", Model: "vendor/model", Provider: `{"order":["a"]}`},
		&pb.UpdateModelDefinitionRequest{Id: "md-1", Model: "vendor/other", Provider: `{"order":["b"]}`},
		&pb.RetireModelDefinitionRequest{Id: "md-1"},
	}
	require.Len(t, got, len(want))
	for i := range want {
		assert.True(t, proto.Equal(want[i], got[i]), "request %d: %v", i, got[i])
	}
	assert.Equal(t, []ModelDefinitionOutput{fullModelOutput()}, list.ModelDefinitions)
	for _, out := range []ModelDefinitionOutput{get.ModelDefinition, create.ModelDefinition, update.ModelDefinition, retire.ModelDefinition} {
		assert.Equal(t, fullModelOutput(), out)
	}
}

// api's rejections reach the operator verbatim.
func TestModelTools_WriteErrorsSurface(t *testing.T) {
	cases := []struct {
		tool string
		args map[string]any
		err  error
		want string
	}{
		{"create_model_definition", map[string]any{"name": "fast", "model": "m"},
			status.Error(codes.AlreadyExists, `model definition name "fast" is already used`), `AlreadyExists: model definition name "fast" is already used`},
		{"update_model_definition", map[string]any{"id": "md-1", "model": "m"},
			status.Error(codes.FailedPrecondition, "referenced by an agent definition"), "FailedPrecondition: referenced by an agent definition"},
		{"retire_model_definition", map[string]any{"id": "md-1"},
			status.Error(codes.FailedPrecondition, "in use by agent-a"), "FailedPrecondition: in use by agent-a"},
		{"create_model_definition", map[string]any{"name": "fast", "model": "m"},
			status.Error(codes.PermissionDenied, "requires the agent admin role"), "PermissionDenied: requires the agent admin role"},
	}
	for _, tc := range cases {
		client := modelToolClient(func(context.Context, proto.Message) error { return tc.err })

		res := callAgentTool(t, client, tc.tool, tc.args)

		require.True(t, res.IsError, tc.tool)
		assert.Contains(t, toolResultText(t, res), tc.want, tc.tool)
	}
}

// modelToolCalls invokes each model tool's handler on a caller-supplied ctx.
func modelToolCalls(client pb.SessionServiceClient, grant GrantSource) map[string]func(context.Context) error {
	return map[string]func(context.Context) error{
		"list_model_definitions": func(ctx context.Context) error {
			_, _, err := (&listModelDefinitionsTool{client: client, grant: grant}).call(ctx, nil, ListModelDefinitionsInput{})
			return err
		},
		"get_model_definition": func(ctx context.Context) error {
			_, _, err := (&getModelDefinitionTool{client: client, grant: grant}).call(ctx, nil, GetModelDefinitionInput{ID: "md-1"})
			return err
		},
		"create_model_definition": func(ctx context.Context) error {
			_, _, err := (&createModelDefinitionTool{client: client, grant: grant}).call(ctx, nil, CreateModelDefinitionInput{Name: "fast", Model: "m"})
			return err
		},
		"update_model_definition": func(ctx context.Context) error {
			_, _, err := (&updateModelDefinitionTool{client: client, grant: grant}).call(ctx, nil, UpdateModelDefinitionInput{ID: "md-1", Model: "m"})
			return err
		},
		"retire_model_definition": func(ctx context.Context) error {
			_, _, err := (&retireModelDefinitionTool{client: client, grant: grant}).call(ctx, nil, RetireModelDefinitionInput{ID: "md-1"})
			return err
		},
	}
}

func assertModelToolsForward(t *testing.T, ctx context.Context, grant GrantSource, token string) {
	t.Helper()
	client := modelToolClient(func(ctx context.Context, _ proto.Message) error {
		assertForwardsToken(t, ctx, token)
		return nil
	})
	for name, call := range modelToolCalls(client, grant) {
		require.NoError(t, call(ctx), name)
	}
	assert.Len(t, client.calls, 5)
}

func TestModelTools_ManualTokenPath_ForwardsCallersToken(t *testing.T) {
	grant := &fakeGrantSource{}

	assertModelToolsForward(t, grpcauth.WithUserToken(context.Background(), "callers-own-token"), grant, "callers-own-token")

	assert.Empty(t, grant.calls)
}

// Model definitions have no scope of their own: browser sign-in always uses
// the framework-scope grant.
func TestModelTools_BrowserSignIn_UsesFrameworkScopeGrant(t *testing.T) {
	grant := &fakeGrantSource{
		tokenFunc: func(context.Context, string, string) (*oauth2.Token, error) {
			return &oauth2.Token{AccessToken: "framework-tok"}, nil
		},
	}

	assertModelToolsForward(t, frameworkIdentityContext(), grant, "framework-tok")

	require.Len(t, grant.calls, 5)
	for _, c := range grant.calls {
		assert.Equal(t, fakeTokenSourceCall{subject: "framework-operator", grant: "whagent_net"}, c)
	}
}

func TestModelTools_MissingConsent_NamesItAndCallsNothing(t *testing.T) {
	grant := &fakeGrantSource{
		tokenFunc: func(context.Context, string, string) (*oauth2.Token, error) {
			return nil, grpcauth.ErrGrantNotFound
		},
	}
	client := &fakeSessionServiceClient{}

	for name, call := range modelToolCalls(client, grant) {
		err := call(frameworkIdentityContext())
		require.ErrorIs(t, err, grpcauth.ErrGrantNotFound, name)
		assert.Contains(t, err.Error(), "/mcp/consent?scope=whagent_net", name)
	}

	assert.Empty(t, client.calls)
}

func toolResultText(t *testing.T, res *mcp.CallToolResult) string {
	t.Helper()
	require.NotEmpty(t, res.Content)
	tc, ok := res.Content[0].(*mcp.TextContent)
	require.True(t, ok)
	return tc.Text
}
