package conformance

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"

	"github.com/whale-net/everything/whagent_net/mcp/tools"
	pb "github.com/whale-net/everything/whagent_net/protos"
	"github.com/whale-net/everything/whagent_net/responsecontract"
)

// recordingCallerClient is a real gRPC client boundary for the MCP tools:
// it records the exact request the real tool produced and returns only the
// async acceptance envelope the real service returns (never a canned
// ResponseOutcome). Service/caller outcome parity is proven against the real
// SessionServer in whagent_net/api/handlers/response_conformance_test.go.
type recordingCallerClient struct {
	pb.SessionServiceClient
	startReq    *pb.StartSessionRequest
	sendReq     *pb.SendTurnRequest
	startCalls  int
	sendCalls   int
	readCalls   int
	readResp    *pb.ReadTranscriptResponse
	unexpected  []string
}

func (f *recordingCallerClient) StartSession(_ context.Context, in *pb.StartSessionRequest, _ ...grpc.CallOption) (*pb.StartSessionResponse, error) {
	f.startCalls++
	f.startReq = in
	return &pb.StartSessionResponse{
		Session: &pb.Session{SessionId: "sess-child", State: pb.SessionState_SESSION_STATE_RUNNING},
	}, nil
}

func (f *recordingCallerClient) SendTurn(_ context.Context, in *pb.SendTurnRequest, _ ...grpc.CallOption) (*pb.SendTurnResponse, error) {
	f.sendCalls++
	f.sendReq = in
	return &pb.SendTurnResponse{
		Session: &pb.Session{SessionId: in.GetSessionId(), State: pb.SessionState_SESSION_STATE_AWAITING_INPUT},
		Turn:    1,
	}, nil
}

func (f *recordingCallerClient) ReadTranscript(_ context.Context, in *pb.ReadTranscriptRequest, _ ...grpc.CallOption) (*pb.ReadTranscriptResponse, error) {
	f.readCalls++
	if f.readResp != nil {
		return f.readResp, nil
	}
	return &pb.ReadTranscriptResponse{NextFromSeq: in.GetFromSeq()}, nil
}

type rejectingCallerClient struct {
	pb.SessionServiceClient
	calls []string
}

func (f *rejectingCallerClient) StartSession(context.Context, *pb.StartSessionRequest, ...grpc.CallOption) (*pb.StartSessionResponse, error) {
	f.calls = append(f.calls, "StartSession")
	return nil, assert.AnError
}

func (f *rejectingCallerClient) SendTurn(context.Context, *pb.SendTurnRequest, ...grpc.CallOption) (*pb.SendTurnResponse, error) {
	f.calls = append(f.calls, "SendTurn")
	return nil, assert.AnError
}

func callTool(t *testing.T, client pb.SessionServiceClient, name string, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	ctx := context.Background()
	srv := mcp.NewServer(&mcp.Implementation{Name: "conformance", Version: "0.0.1"}, nil)
	tools.RegisterStartSession(srv, client, nil, nil)
	tools.RegisterSendTurn(srv, client, nil, nil)
	tools.RegisterReadTranscript(srv, client, nil, nil)
	clientTransport, serverTransport := mcp.NewInMemoryTransports()
	_, err := srv.Connect(ctx, serverTransport, nil)
	require.NoError(t, err)
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "conformance-client", Version: "0.0.1"}, nil).Connect(ctx, clientTransport, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = cs.Close() })
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	require.NoError(t, err)
	return res
}

func parseJSONArg(t *testing.T, raw string) any {
	t.Helper()
	var v any
	require.NoError(t, json.Unmarshal([]byte(raw), &v))
	return v
}

func structuredMap(t *testing.T, res *mcp.CallToolResult) map[string]any {
	t.Helper()
	require.False(t, res.IsError, "tool error: %v", res.Content)
	raw, err := json.Marshal(res.StructuredContent)
	require.NoError(t, err)
	var out map[string]any
	require.NoError(t, json.Unmarshal(raw, &out))
	return out
}

func toolResultText(res *mcp.CallToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

// TestResponseCallers_RealMCPToolsExposeContract drives the real MCP tool
// argument parser/validator with every valid fixture override through both
// consumer (send_turn) and parent (start_session + first_turn) callers, and
// asserts the exact override proto each forwards matches the shared resolver.
func TestResponseCallers_RealMCPToolsExposeContract(t *testing.T) {
	fixture := loadResponseFixture(t)
	schemas := fixtureSchemas()
	for _, tc := range fixture.OverrideCases {
		if !tc.Valid {
			continue
		}
		t.Run(tc.Name, func(t *testing.T) {
			var pinned *pb.ResponseSettings
			if tc.PinnedSchema != "" {
				pinned = &pb.ResponseSettings{Schema: schemas[tc.PinnedSchema]}
				if tc.PinnedLimit > 0 {
					pinned.AttemptLimit = i32p(tc.PinnedLimit)
				}
			}
			args := map[string]any{}
			rawOverride := buildOverrideJSON(t, tc)
			if rawOverride != "" {
				args["response_override"] = parseJSONArg(t, rawOverride)
			}

			consumer := &recordingCallerClient{}
			consumerArgs := map[string]any{"session_id": "sess-1", "input": "answer"}
			for k, v := range args {
				consumerArgs[k] = v
			}
			_ = structuredMap(t, callTool(t, consumer, "send_turn", consumerArgs))
			require.Equal(t, 1, consumer.sendCalls)
			assert.Equal(t, "answer", consumer.sendReq.GetInput())

			parent := &recordingCallerClient{}
			parentArgs := map[string]any{"agent_id": "agent-1", "first_turn": "answer"}
			for k, v := range args {
				parentArgs[k] = v
			}
			_ = structuredMap(t, callTool(t, parent, "start_session", parentArgs))
			require.Equal(t, 1, parent.startCalls)
			require.Equal(t, 1, parent.sendCalls)
			assert.True(t, proto.Equal(consumer.sendReq.GetResponseOverride(), parent.sendReq.GetResponseOverride()),
				"consumer=%v parent=%v", consumer.sendReq.GetResponseOverride(), parent.sendReq.GetResponseOverride())

			resolved, err := responsecontract.Resolve(pinned, consumer.sendReq.GetResponseOverride())
			require.NoError(t, err)
			if (resolved.Schema != nil) != tc.Enforced {
				t.Fatalf("enforced = %v, want %v", resolved.Schema != nil, tc.Enforced)
			}
			if resolved.AttemptLimit != tc.Limit {
				t.Fatalf("limit = %d, want %d", resolved.AttemptLimit, tc.Limit)
			}
		})
	}
}

func buildOverrideJSON(t *testing.T, tc overrideCase) string {
	t.Helper()
	if tc.Name == "inherit_omitted" || tc.Name == "no_pinned_no_override" {
		return ""
	}
	payload := map[string]any{}
	if tc.Mode != "" && tc.Mode != "unspecified" {
		payload["mode"] = tc.Mode
	}
	if tc.ReplacementSchema != "" {
		payload["schema"] = map[string]any{"root": map[string]any{"type": schemaTypeName(tc.ReplacementSchema)}}
	}
	if tc.OverrideLimitSet || tc.OverrideLimit != 0 {
		payload["attempt_limit"] = tc.OverrideLimit
	}
	raw, err := json.Marshal(payload)
	require.NoError(t, err)
	return string(raw)
}

func schemaTypeName(name string) string {
	switch name {
	case "boolean":
		return "boolean"
	case "string_enum", "string_length":
		return "string"
	case "nested", "object_optional", "object_allow", "object_reject":
		return "object"
	default:
		return "string"
	}
}

// TestResponseCallers_InvalidOverridesRejectedBeforeAnyRPC proves the real
// MCP surface rejects invalid overrides and invalid agent settings before
// any outbound RPC is attempted.
func TestResponseCallers_InvalidOverridesRejectedBeforeAnyRPC(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		path string
	}{
		{"unknown_key", `{"bogus":1}`, "bogus"},
		{"duplicate_alias", `{"mode":"inherit","attemptLimit":4,"attempt_limit":4}`, "attemptLimit"},
		{"limit_zero", `{"attempt_limit":0}`, "responseOverride.attemptLimit"},
		{"limit_eleven", `{"attempt_limit":11}`, "responseOverride.attemptLimit"},
		{"replace_missing_schema", `{"mode":"replace"}`, "responseOverride.schema"},
		{"disable_with_schema", `{"mode":"disable","schema":{"root":{"type":"boolean"}}}`, "responseOverride.schema"},
		{"inherit_with_schema", `{"mode":"inherit","schema":{"root":{"type":"boolean"}}}`, "responseOverride.schema"},
		{"duplicate_schema_field", `{"mode":"replace","schema":{"root":{"type":"object","fields":[{"name":"a","type":"string"},{"name":"a","type":"boolean"}]}}}`, "root.a"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			consumer := &rejectingCallerClient{}
			res := callTool(t, consumer, "send_turn", map[string]any{
				"session_id": "sess-1", "input": "hi", "response_override": parseJSONArg(t, tc.raw),
			})
			require.True(t, res.IsError)
			assert.Contains(t, toolResultText(res), tc.path)
			assert.Empty(t, consumer.calls)

			parent := &rejectingCallerClient{}
			res = callTool(t, parent, "start_session", map[string]any{
				"agent_id": "agent-1", "first_turn": "hi", "response_override": parseJSONArg(t, tc.raw),
			})
			require.True(t, res.IsError)
			assert.Contains(t, toolResultText(res), tc.path)
			assert.Empty(t, parent.calls)
		})
	}

	// response_override on start_session requires first_turn and never starts.
	client := &rejectingCallerClient{}
	res := callTool(t, client, "start_session", map[string]any{
		"agent_id": "agent-1", "response_override": parseJSONArg(t, `{"mode":"disable"}`),
	})
	require.True(t, res.IsError)
	assert.Contains(t, toolResultText(res), "first_turn")
	assert.Empty(t, client.calls)
}
