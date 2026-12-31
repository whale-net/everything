package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	pb "github.com/whale-net/everything/whagent_net/protos"
)

func agentRespFullRoot() map[string]any {
	return map[string]any{
		"type": "object", "required": true, "nullable": false, "extra_field_policy": "reject",
		"fields": []any{
			map[string]any{
				"name": "answer", "type": "string", "required": true, "nullable": false,
				"enum_values": []any{"ok", "retry"}, "min_length": 2, "max_length": 5,
			},
			map[string]any{
				"name": "count", "type": "integer", "nullable": true,
				"min_value": 1, "max_value": 10,
			},
			map[string]any{
				"name": "ratio", "type": "number", "nullable": true,
				"min_value": "0.5", "max_value": 1.5,
			},
			map[string]any{"name": "ok", "type": "boolean"},
			map[string]any{
				"name": "tags", "type": "array", "min_items": 1, "max_items": 3,
				"items": map[string]any{"type": "string", "min_length": 1},
			},
			map[string]any{
				"name": "child", "type": "object", "extra_field_policy": "allow",
				"fields": []any{map[string]any{"name": "x", "type": "string"}},
			},
		},
	}
}

func agentRespFullArgs() map[string]any {
	return map[string]any{"attempt_limit": 4, "schema": map[string]any{"root": agentRespFullRoot()}}
}

func agentRespFullProto() *pb.ResponseSettings {
	return &pb.ResponseSettings{
		AttemptLimit: proto.Int32(4),
		Schema: &pb.ResponseSchema{Root: &pb.ResponseField{
			Type: pb.ResponseFieldType_RESPONSE_FIELD_TYPE_OBJECT, Required: true,
			ExtraFieldPolicy: pb.ResponseExtraFieldPolicy_RESPONSE_EXTRA_FIELD_POLICY_REJECT,
			Fields: []*pb.ResponseField{
				{
					Name: "answer", Type: pb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING, Required: true,
					EnumValues: []string{"ok", "retry"}, MinLength: proto.Int32(2), MaxLength: proto.Int32(5),
				},
				{
					Name: "count", Type: pb.ResponseFieldType_RESPONSE_FIELD_TYPE_INTEGER, Nullable: true,
					MinValue: proto.String("1"), MaxValue: proto.String("10"),
				},
				{
					Name: "ratio", Type: pb.ResponseFieldType_RESPONSE_FIELD_TYPE_NUMBER, Nullable: true,
					MinValue: proto.String("0.5"), MaxValue: proto.String("1.5"),
				},
				{Name: "ok", Type: pb.ResponseFieldType_RESPONSE_FIELD_TYPE_BOOLEAN},
				{
					Name: "tags", Type: pb.ResponseFieldType_RESPONSE_FIELD_TYPE_ARRAY,
					MinItems: proto.Int32(1), MaxItems: proto.Int32(3),
					Items: &pb.ResponseField{
						Type: pb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING, MinLength: proto.Int32(1),
					},
				},
				{
					Name: "child", Type: pb.ResponseFieldType_RESPONSE_FIELD_TYPE_OBJECT,
					ExtraFieldPolicy: pb.ResponseExtraFieldPolicy_RESPONSE_EXTRA_FIELD_POLICY_ALLOW,
					Fields: []*pb.ResponseField{
						{Name: "x", Type: pb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING},
					},
				},
			},
		}},
	}
}

func agentRespWideMap(children int) map[string]any {
	fields := make([]any, children)
	for i := range fields {
		fields[i] = map[string]any{"name": fmt.Sprintf("f%d", i), "type": "string"}
	}
	return map[string]any{"type": "object", "fields": fields}
}

// agentRespChain returns a nested schema whose leaf sits at depth counting
// the root as one, with each intermediate node an object carrying "next".
func agentRespChain(depth int) map[string]any {
	leaf := map[string]any{"name": "leaf", "type": "string"}
	for i := 1; i < depth; i++ {
		leaf = map[string]any{
			"name": "next", "type": "object",
			"fields": []any{leaf},
		}
	}
	delete(leaf, "name")
	return leaf
}

func TestAgentResponseSettings_MCPRoundTripAndReadSurfaces(t *testing.T) {
	var created *pb.CreateAgentRequest
	var updated *pb.UpdateAgentRequest
	client := &fakeSessionServiceClient{
		createAgentFunc: func(_ context.Context, in *pb.CreateAgentRequest) (*pb.CreateAgentResponse, error) {
			created = in
			return &pb.CreateAgentResponse{Current: &pb.AgentDefinition{
				AgentId: "agent-a", ResponseSettings: agentRespFullProto(),
			}}, nil
		},
		updateAgentFunc: func(_ context.Context, in *pb.UpdateAgentRequest) (*pb.UpdateAgentResponse, error) {
			updated = in
			return &pb.UpdateAgentResponse{Current: &pb.AgentDefinition{
				AgentId: "agent-a", ResponseSettings: agentRespFullProto(),
			}}, nil
		},
		getAgentFunc: func(context.Context, *pb.GetAgentRequest) (*pb.GetAgentResponse, error) {
			return &pb.GetAgentResponse{Current: &pb.AgentDefinition{
				AgentId: "agent-a", ResponseSettings: agentRespFullProto(),
			}}, nil
		},
		listAgentsFunc: func(context.Context, *pb.ListAgentsRequest) (*pb.ListAgentsResponse, error) {
			return &pb.ListAgentsResponse{Agents: []*pb.AgentDefinition{{
				AgentId: "agent-a", ResponseSettings: agentRespFullProto(),
			}}}, nil
		},
	}
	args := map[string]any{"agent_id": "agent-a", "model": "m", "response_settings": agentRespFullArgs()}

	createdOut := structuredAgentResult[CreateAgentOutput](t, callAgentTool(t, client, "create_agent", args))
	updatedOut := structuredAgentResult[UpdateAgentOutput](t, callAgentTool(t, client, "update_agent", args))

	require.NotNil(t, created)
	require.NotNil(t, updated)
	assert.True(t, proto.Equal(agentRespFullProto(), created.GetResponseSettings()), "created: %v", created.GetResponseSettings())
	assert.True(t, proto.Equal(agentRespFullProto(), updated.GetResponseSettings()), "updated: %v", updated.GetResponseSettings())
	assert.Equal(t, agentResponseSettingsOutput(agentRespFullProto()), createdOut.Current.ResponseSettings)
	assert.Equal(t, agentResponseSettingsOutput(agentRespFullProto()), updatedOut.Current.ResponseSettings)

	// Output shape is accepted back as input, preserving both settings.
	raw, err := json.Marshal(createdOut.Current.ResponseSettings)
	require.NoError(t, err)
	var back agentResponseSettings
	require.NoError(t, json.Unmarshal(raw, &back))
	roundTrip, err := back.validatedProto()
	require.NoError(t, err)
	assert.True(t, proto.Equal(agentRespFullProto(), roundTrip))

	// get_agent and list_agents read the settings back with the same shape.
	get := structuredAgentResult[GetAgentOutput](t, callAgentTool(t, client, "get_agent", map[string]any{"agent_id": "agent-a"}))
	list := structuredAgentResult[ListAgentsOutput](t, callAgentTool(t, client, "list_agents", map[string]any{}))
	assert.Equal(t, agentResponseSettingsOutput(agentRespFullProto()), get.Current.ResponseSettings)
	require.Len(t, list.Agents, 1)
	assert.Equal(t, agentResponseSettingsOutput(agentRespFullProto()), list.Agents[0].ResponseSettings)
}

func TestAgentResponseSettings_MCPCamelCaseAndIndependentReplaceClear(t *testing.T) {
	// The custom unmarshaler accepts proto camelCase spellings too.
	camel := &agentResponseSettings{}
	require.NoError(t, json.Unmarshal([]byte(`{"attemptLimit":6,"schema":{"root":{"type":"string","minLength":1,"maxLength":4}}}`), camel))
	camelProto, err := camel.validatedProto()
	require.NoError(t, err)
	assert.True(t, proto.Equal(&pb.ResponseSettings{
		AttemptLimit: proto.Int32(6),
		Schema: &pb.ResponseSchema{Root: &pb.ResponseField{
			Type:      pb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING,
			MinLength: proto.Int32(1), MaxLength: proto.Int32(4),
		}},
	}, camelProto))

	cases := []struct {
		name string
		in   any
		want *pb.ResponseSettings
	}{
		{
			"string_schema_with_bounds",
			map[string]any{"attempt_limit": 6, "schema": map[string]any{"root": map[string]any{
				"type": "string", "min_length": 1, "max_length": 4,
			}}},
			&pb.ResponseSettings{
				AttemptLimit: proto.Int32(6),
				Schema: &pb.ResponseSchema{Root: &pb.ResponseField{
					Type:      pb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING,
					MinLength: proto.Int32(1), MaxLength: proto.Int32(4),
				}},
			},
		},
		{
			"schema_only_replaces_limit",
			map[string]any{"schema": map[string]any{"root": map[string]any{"type": "boolean"}}},
			&pb.ResponseSettings{
				Schema: &pb.ResponseSchema{Root: &pb.ResponseField{
					Type: pb.ResponseFieldType_RESPONSE_FIELD_TYPE_BOOLEAN,
				}},
			},
		},
		{
			"limit_only_replaces_schema",
			map[string]any{"attempt_limit": 7},
			&pb.ResponseSettings{AttemptLimit: proto.Int32(7)},
		},
		{
			"null_schema_keeps_limit",
			map[string]any{"schema": nil, "attempt_limit": 9},
			&pb.ResponseSettings{AttemptLimit: proto.Int32(9)},
		},
		{"explicit_null_clears", nil, nil},
		{"omitted_clears", nil, nil},
		{"empty_object_clears", map[string]any{}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var created *pb.CreateAgentRequest
			client := &fakeSessionServiceClient{
				createAgentFunc: func(_ context.Context, in *pb.CreateAgentRequest) (*pb.CreateAgentResponse, error) {
					created = in
					return &pb.CreateAgentResponse{Current: &pb.AgentDefinition{AgentId: "agent-a"}}, nil
				},
			}
			args := map[string]any{"agent_id": "agent-a", "model": "m"}
			if tc.name != "omitted_clears" {
				args["response_settings"] = tc.in
			}
			res := callAgentTool(t, client, "create_agent", args)
			require.False(t, res.IsError, "%+v", res.Content)
			if tc.want == nil {
				assert.Nil(t, created.GetResponseSettings(), "%v", created.GetResponseSettings())
			} else {
				assert.True(t, proto.Equal(tc.want, created.GetResponseSettings()),
					"got %v want %v", created.GetResponseSettings(), tc.want)
			}
		})
	}

	// update_agent with response_settings omitted clears both.
	var updated *pb.UpdateAgentRequest
	client := &fakeSessionServiceClient{
		updateAgentFunc: func(_ context.Context, in *pb.UpdateAgentRequest) (*pb.UpdateAgentResponse, error) {
			updated = in
			return &pb.UpdateAgentResponse{Current: &pb.AgentDefinition{AgentId: "agent-a"}}, nil
		},
	}
	res := callAgentTool(t, client, "update_agent", map[string]any{"agent_id": "agent-a", "model": "m"})
	require.False(t, res.IsError, "%+v", res.Content)
	assert.Nil(t, updated.GetResponseSettings())
}

func TestAgentResponseSettings_MCPBoundariesAndRejectionBeforeRPC(t *testing.T) {
	accepted := []struct {
		name string
		in   any
	}{
		{"limit_one", map[string]any{"attempt_limit": 1}},
		{"limit_ten", map[string]any{"attempt_limit": 10}},
		{"depth_sixteen", map[string]any{"schema": map[string]any{"root": agentRespChain(16)}}},
		{"nodes_256", map[string]any{"schema": map[string]any{"root": agentRespWideMap(255)}}},
	}
	for _, tc := range accepted {
		t.Run("accept_"+tc.name, func(t *testing.T) {
			var created *pb.CreateAgentRequest
			client := &fakeSessionServiceClient{
				createAgentFunc: func(_ context.Context, in *pb.CreateAgentRequest) (*pb.CreateAgentResponse, error) {
					created = in
					return &pb.CreateAgentResponse{Current: &pb.AgentDefinition{AgentId: "agent-a"}}, nil
				},
			}
			res := callAgentTool(t, client, "create_agent", map[string]any{
				"agent_id": "agent-a", "model": "m", "response_settings": tc.in,
			})
			require.False(t, res.IsError, "%+v", res.Content)
			require.NotNil(t, created.GetResponseSettings(), tc.name)
		})
	}

	rejected := []struct {
		name     string
		in       any
		wantText string
	}{
		{"limit_zero", map[string]any{"attempt_limit": 0}, "attemptLimit"},
		{"limit_eleven", map[string]any{"attempt_limit": 11}, "attemptLimit"},
		{"limit_negative", map[string]any{"attempt_limit": -1}, "attemptLimit"},
		{"limit_fraction", map[string]any{"attempt_limit": 1.5}, "attempt_limit"},
		{"limit_string", map[string]any{"attempt_limit": "3"}, "attempt_limit"},
		{"unknown_settings_key", map[string]any{"bogus": 1}, "bogus"},
		{"unknown_field_key", map[string]any{"schema": map[string]any{"root": map[string]any{
			"type": "string", "bogus": true,
		}}}, "root.bogus"},
		{"missing_type", map[string]any{"schema": map[string]any{"root": map[string]any{
			"name": "x",
		}}}, "root.type"},
		{"unsupported_type", map[string]any{"schema": map[string]any{"root": map[string]any{
			"type": "bogus",
		}}}, "root.type"},
		{"duplicate_fields", map[string]any{"schema": map[string]any{"root": map[string]any{
			"type": "object",
			"fields": []any{
				map[string]any{"name": "dup", "type": "string"},
				map[string]any{"name": "dup", "type": "string"},
			},
		}}}, "root.dup"},
		{"min_exceeds_max_length", map[string]any{"schema": map[string]any{"root": map[string]any{
			"type": "string", "min_length": 5, "max_length": 2,
		}}}, "root.maxLength"},
		{"min_exceeds_max_items", map[string]any{"schema": map[string]any{"root": map[string]any{
			"type": "array", "min_items": 3, "max_items": 2,
			"items": map[string]any{"type": "string"},
		}}}, "root.maxItems"},
		{"min_exceeds_max_value", map[string]any{"schema": map[string]any{"root": map[string]any{
			"type": "integer", "min_value": 2, "max_value": 1,
		}}}, "root.maxValue"},
		{"inapplicable_string_items", map[string]any{"schema": map[string]any{"root": map[string]any{
			"type": "string", "items": map[string]any{"type": "string"},
		}}}, "root.items"},
		{"inapplicable_array_min_length", map[string]any{"schema": map[string]any{"root": map[string]any{
			"type": "array", "min_length": 1, "items": map[string]any{"type": "string"},
		}}}, "root.minLength"},
		{"inapplicable_boolean_policy", map[string]any{"schema": map[string]any{"root": map[string]any{
			"type": "boolean", "extra_field_policy": "reject",
		}}}, "root.extraFieldPolicy"},
		{"missing_items_schema", map[string]any{"schema": map[string]any{"root": map[string]any{
			"type": "array",
		}}}, "root.items"},
		{"missing_root", map[string]any{"schema": map[string]any{}}, "root"},
		{"depth_seventeen", map[string]any{"schema": map[string]any{"root": agentRespChain(17)}}, "exceeds 16 levels"},
		{"nodes_257", map[string]any{"schema": map[string]any{"root": agentRespWideMap(256)}}, "root.f255"},
	}
	for _, tc := range rejected {
		t.Run("reject_"+tc.name, func(t *testing.T) {
			client := &fakeSessionServiceClient{
				createAgentFunc: func(context.Context, *pb.CreateAgentRequest) (*pb.CreateAgentResponse, error) {
					t.Errorf("CreateAgent called for invalid input")
					return &pb.CreateAgentResponse{Current: &pb.AgentDefinition{}}, nil
				},
				updateAgentFunc: func(context.Context, *pb.UpdateAgentRequest) (*pb.UpdateAgentResponse, error) {
					t.Errorf("UpdateAgent called for invalid input")
					return &pb.UpdateAgentResponse{Current: &pb.AgentDefinition{}}, nil
				},
			}
			for _, tool := range []string{"create_agent", "update_agent"} {
				res := callAgentTool(t, client, tool, map[string]any{
					"agent_id": "agent-a", "model": "m", "response_settings": tc.in,
				})
				require.True(t, res.IsError, "%s: %+v", tool, res.Content)
				assert.Contains(t, toolResultText(t, res), tc.wantText, tool)
			}
			assert.Empty(t, client.calls)
		})
	}
}
