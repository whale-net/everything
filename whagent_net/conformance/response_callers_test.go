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

// callerParityClient embeds the generated client interface so only the RPCs
// exercised by the caller paths need implementations; reaching an unexpected
// RPC fails loudly instead of returning a zero response.
type callerParityClient struct {
	pb.SessionServiceClient
	startReq       *pb.StartSessionRequest
	sendReq        *pb.SendTurnRequest
	readResp       *pb.ReadTranscriptResponse
	sendOutcome    *pb.ResponseOutcome
	startCalls     int
	sendCalls      int
	readTranscript int
}

func (f *callerParityClient) StartSession(_ context.Context, in *pb.StartSessionRequest, _ ...grpc.CallOption) (*pb.StartSessionResponse, error) {
	f.startCalls++
	f.startReq = in
	return &pb.StartSessionResponse{
		Session: &pb.Session{SessionId: "sess-child", State: pb.SessionState_SESSION_STATE_RUNNING},
	}, nil
}

func (f *callerParityClient) SendTurn(_ context.Context, in *pb.SendTurnRequest, _ ...grpc.CallOption) (*pb.SendTurnResponse, error) {
	f.sendCalls++
	f.sendReq = in
	out := f.sendOutcome
	if out == nil {
		out = &pb.ResponseOutcome{Outcome: &pb.ResponseOutcome_AcceptedJson{AcceptedJson: `{"answer":"ok"}`}}
	}
	return &pb.SendTurnResponse{
		Session:         &pb.Session{SessionId: in.GetSessionId(), State: pb.SessionState_SESSION_STATE_AWAITING_INPUT},
		Turn:            3,
		ResponseOutcome: out,
	}, nil
}

func (f *callerParityClient) ReadTranscript(_ context.Context, in *pb.ReadTranscriptRequest, _ ...grpc.CallOption) (*pb.ReadTranscriptResponse, error) {
	f.readTranscript++
	if f.readResp != nil {
		return f.readResp, nil
	}
	return &pb.ReadTranscriptResponse{NextFromSeq: in.GetFromSeq()}, nil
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

func TestResponseCallers_OverrideParityAcrossServiceConsumerParent(t *testing.T) {
	validOverrides := []struct {
		name string
		raw  string
	}{
		{"replace", `{"mode":"replace","schema":{"root":{"type":"boolean"}},"attempt_limit":5}`},
		{"inherit_limit", `{"mode":"inherit","attempt_limit":7}`},
		{"disable", `{"mode":"disable"}`},
		{"omitted", ""},
	}
	outcomes := []struct {
		name    string
		outcome *pb.ResponseOutcome
	}{
		{"accepted", &pb.ResponseOutcome{Outcome: &pb.ResponseOutcome_AcceptedJson{AcceptedJson: `{"answer":"ok"}`}}},
		{"exhausted", &pb.ResponseOutcome{Outcome: &pb.ResponseOutcome_Failure{Failure: &pb.ResponseFailure{
			Code: "response_validation_exhausted", AttemptsUsed: 3, AttemptLimit: 5, Path: "root", Reason: "malformed JSON",
		}}}},
	}
	for _, ov := range validOverrides {
		for _, outcome := range outcomes {
			t.Run(ov.name+"/"+outcome.name, func(t *testing.T) {
				consumer := &callerParityClient{sendOutcome: outcome.outcome}
				consumerArgs := map[string]any{"session_id": "sess-1", "input": "answer"}
				if ov.raw != "" {
					consumerArgs["response_override"] = parseJSONArg(t, ov.raw)
				}
				consumerOut := structuredMap(t, callTool(t, consumer, "send_turn", consumerArgs))

				parent := &callerParityClient{sendOutcome: outcome.outcome}
				parentArgs := map[string]any{"agent_id": "agent-1", "first_turn": "answer"}
				if ov.raw != "" {
					parentArgs["response_override"] = parseJSONArg(t, ov.raw)
				}
				parentOut := structuredMap(t, callTool(t, parent, "start_session", parentArgs))

				require.Equal(t, 1, consumer.sendCalls)
				require.Equal(t, 1, parent.sendCalls)
				require.Equal(t, 1, parent.startCalls)
				assert.Equal(t, "answer", consumer.sendReq.GetInput())
				assert.Equal(t, consumer.sendReq.GetInput(), parent.sendReq.GetInput())
				assert.True(t, proto.Equal(consumer.sendReq.GetResponseOverride(), parent.sendReq.GetResponseOverride()),
					"consumer=%v parent=%v", consumer.sendReq.GetResponseOverride(), parent.sendReq.GetResponseOverride())
				assert.Equal(t, consumerOut["turn"], parentOut["turn"])
				assert.Equal(t, consumerOut["response_outcome"], parentOut["response_outcome"])

				// Service path uses the same shared resolver on the same override.
				resolved, err := responsecontract.Resolve(nil, consumer.sendReq.GetResponseOverride())
				require.NoError(t, err)
				if ov.name == "replace" {
					assert.NotNil(t, resolved.Schema)
				} else {
					assert.Nil(t, resolved.Schema)
				}
				if ov.name == "replace" {
					assert.Equal(t, int32(5), resolved.AttemptLimit)
				}
				if ov.name == "inherit_limit" {
					assert.Equal(t, int32(7), resolved.AttemptLimit)
				}
			})
		}
	}
}

func TestResponseCallers_InvalidOverridesRejectedBeforeAnyRPC(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		path string
	}{
		{"unknown_key", `{"bogus":1}`, "bogus"},
		{"limit_zero", `{"attempt_limit":0}`, "responseOverride.attemptLimit"},
		{"limit_eleven", `{"attempt_limit":11}`, "responseOverride.attemptLimit"},
		{"replace_missing_schema", `{"mode":"replace"}`, "responseOverride.schema"},
		{"disable_with_schema", `{"mode":"disable","schema":{"root":{"type":"boolean"}}}`, "responseOverride.schema"},
		{"duplicate_schema_field", `{"mode":"replace","schema":{"root":{"type":"object","fields":[{"name":"a","type":"string"},{"name":"a","type":"boolean"}]}}}`, "root.a"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			consumer := &callerParityClient{}
			res := callTool(t, consumer, "send_turn", map[string]any{
				"session_id": "sess-1", "input": "hi", "response_override": parseJSONArg(t, tc.raw),
			})
			require.True(t, res.IsError)
			text := toolResultText(res)
			assert.Contains(t, text, tc.path)
			assert.Zero(t, consumer.sendCalls)
			assert.Zero(t, consumer.startCalls)

			parent := &callerParityClient{}
			res = callTool(t, parent, "start_session", map[string]any{
				"agent_id": "agent-1", "first_turn": "hi", "response_override": parseJSONArg(t, tc.raw),
			})
			require.True(t, res.IsError)
			assert.Contains(t, toolResultText(res), tc.path)
			assert.Zero(t, parent.sendCalls)
			assert.Zero(t, parent.startCalls)
		})
	}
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

func TestResponseCallers_ReadTranscriptTypedOutcomeParity(t *testing.T) {
	for _, check := range []struct {
		name   string
		event  *pb.TranscriptEvent
		verify func(t *testing.T, ev map[string]any)
	}{
		{
			name: "accepted",
			event: &pb.TranscriptEvent{
				Seq: 1, Turn: 1, Type: "assistant_message",
				Payload: []byte(`{"role":"assistant","content":"{\"answer\":\"ok\"}"}`),
				ResponseOutcome: &pb.ResponseOutcome{Outcome: &pb.ResponseOutcome_AcceptedJson{
					AcceptedJson: `{"answer":"ok"}`,
				}},
			},
			verify: func(t *testing.T, ev map[string]any) {
				outcome, ok := ev["response_outcome"].(map[string]any)
				require.True(t, ok)
				assert.Equal(t, `{"answer":"ok"}`, outcome["accepted_json"])
				assert.NotContains(t, ev["payload"], "candidate-secret")
			},
		},
		{
			name: "exhausted",
			event: &pb.TranscriptEvent{
				Seq: 2, Turn: 1, Type: "response_outcome",
				Payload: []byte(`{"failure":{"code":"response_validation_exhausted","attempts_used":3,"attempt_limit":3,"path":"root","reason":"malformed JSON"}}`),
				ResponseOutcome: &pb.ResponseOutcome{Outcome: &pb.ResponseOutcome_Failure{Failure: &pb.ResponseFailure{
					Code: "response_validation_exhausted", AttemptsUsed: 3, AttemptLimit: 3, Path: "root", Reason: "malformed JSON",
				}}},
			},
			verify: func(t *testing.T, ev map[string]any) {
				outcome, ok := ev["response_outcome"].(map[string]any)
				require.True(t, ok)
				failure, ok := outcome["failure"].(map[string]any)
				require.True(t, ok)
				assert.Equal(t, "response_validation_exhausted", failure["code"])
				assert.Equal(t, "root", failure["path"])
				assert.Nil(t, outcome["accepted_json"])
			},
		},
	} {
		t.Run(check.name, func(t *testing.T) {
			client := &callerParityClient{readResp: &pb.ReadTranscriptResponse{
				Events: []*pb.TranscriptEvent{check.event}, NextFromSeq: check.event.GetSeq() + 1,
			}}
			out := structuredMap(t, callTool(t, client, "read_transcript", map[string]any{"session_id": "sess-1"}))
			events, ok := out["events"].([]any)
			require.True(t, ok)
			require.Len(t, events, 1)
			check.verify(t, events[0].(map[string]any))
			assert.Equal(t, 1, client.readTranscript)
		})
	}
}
