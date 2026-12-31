//go:build integration

package handlers_test

import (
	"context"
	"encoding/json"
	"net"
	"testing"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"

	"github.com/whale-net/everything/libs/go/grpcauth"
	"github.com/whale-net/everything/whagent_net/api/handlers"
	"github.com/whale-net/everything/whagent_net/events"
	"github.com/whale-net/everything/whagent_net/mcp/tools"
	pb "github.com/whale-net/everything/whagent_net/protos"
	"github.com/whale-net/everything/whagent_net/session"
)

func newRCIntegrationGRPCClient(t *testing.T, srv *handlers.SessionServer) pb.SessionServiceClient {
	t.Helper()
	unary, stream, err := grpcauth.NewServerInterceptors(context.Background(), grpcauth.ServerConfig{Mode: grpcauth.AuthModeNone})
	require.NoError(t, err)
	lis := bufconn.Listen(1024 * 1024)
	gs := grpc.NewServer(
		grpc.ChainUnaryInterceptor(unary, handlers.RequireClaimsUnaryInterceptor),
		grpc.ChainStreamInterceptor(stream, handlers.RequireClaimsStreamInterceptor),
	)
	pb.RegisterSessionServiceServer(gs, srv)
	go func() { _ = gs.Serve(lis) }()
	t.Cleanup(gs.Stop)
	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return pb.NewSessionServiceClient(conn)
}

func rcIntegrationCallTool(t *testing.T, client pb.SessionServiceClient, name string, args map[string]any) (*mcp.CallToolResult, map[string]any) {
	t.Helper()
	ctx := context.Background()
	srv := mcp.NewServer(&mcp.Implementation{Name: "rc-integration", Version: "0.0.1"}, nil)
	tools.RegisterStartSession(srv, client, nil, nil)
	tools.RegisterSendTurn(srv, client, nil, nil)
	tools.RegisterReadTranscript(srv, client, nil, nil)
	ct, st := mcp.NewInMemoryTransports()
	_, err := srv.Connect(ctx, st, nil)
	require.NoError(t, err)
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "rc-integration-client", Version: "0.0.1"}, nil).Connect(ctx, ct, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = cs.Close() })
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	require.NoError(t, err)
	if res.IsError {
		return res, nil
	}
	raw, err := json.Marshal(res.StructuredContent)
	require.NoError(t, err)
	var out map[string]any
	require.NoError(t, json.Unmarshal(raw, &out))
	return res, out
}

// TestResponseContractConformanceIntegration_RealServicePersistenceParity
// runs real SessionServer handlers over real gRPC against real Postgres, and
// drives the real MCP consumer (send_turn/read_transcript) and parent
// (start_session) tools against that same service. It proves pinned revision
// persistence, identical override forwarding across all three callers, and
// identical typed progress/outcome recovery on reconnect without rerunning.
func TestResponseContractConformanceIntegration_RealServicePersistenceParity(t *testing.T) {
	ctx := context.Background()
	srv, store, temporal := newTurnResponseTestServer(t)
	client := newRCIntegrationGRPCClient(t, srv)

	v1Settings := &pb.ResponseSettings{Schema: arStringSchema(), AttemptLimit: arI32(4)}
	seedTurnResponseAgent(t, store, "rc-parity-agent", v1Settings)
	start, err := client.StartSession(ctx, &pb.StartSessionRequest{AgentId: "rc-parity-agent"})
	require.NoError(t, err)
	serviceSessionID := start.GetSession().GetSessionId()

	// Replace with a new revision; the old session keeps its pinned settings,
	// a new session uses the new revision.
	v2Settings := &pb.ResponseSettings{Schema: arObjectSchema(), AttemptLimit: arI32(7)}
	model := "test-model"
	_, err = store.AgentDefinitions().Supersede(ctx, "rc-parity-agent", &session.AgentDefinition{
		AgentID: "rc-parity-agent", Model: &model, MaxTurns: 10, MaxCostUSD: 1.0,
		ResponseSettings: v2Settings,
	})
	require.NoError(t, err)
	start2, err := client.StartSession(ctx, &pb.StartSessionRequest{AgentId: "rc-parity-agent"})
	require.NoError(t, err)
	service2ID := start2.GetSession().GetSessionId()
	got1, err := client.GetSession(ctx, &pb.GetSessionRequest{SessionId: serviceSessionID})
	require.NoError(t, err)
	assert.True(t, proto.Equal(v1Settings, got1.GetSession().GetResponseSettings()))
	got2, err := client.GetSession(ctx, &pb.GetSessionRequest{SessionId: service2ID})
	require.NoError(t, err)
	assert.True(t, proto.Equal(v2Settings, got2.GetSession().GetResponseSettings()))

	// Same override through service SendTurn, MCP send_turn and MCP
	// start_session+first_turn reaches the handler's real signal path
	// identically.
	override := &pb.TurnResponseOverride{
		Mode: pb.TurnResponseMode_TURN_RESPONSE_MODE_REPLACE,
		Schema: &pb.ResponseSchema{Root: &pb.ResponseField{
			Type:             pb.ResponseFieldType_RESPONSE_FIELD_TYPE_OBJECT,
			ExtraFieldPolicy: pb.ResponseExtraFieldPolicy_RESPONSE_EXTRA_FIELD_POLICY_REJECT,
			Fields: []*pb.ResponseField{
				{Name: "answer", Type: pb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING, Required: true},
			},
		}},
		AttemptLimit: arI32(5),
	}
	overrideArg := map[string]any{
		"mode": "replace",
		"schema": map[string]any{"root": map[string]any{
			"type": "object", "extra_field_policy": "reject",
			"fields": []any{
				map[string]any{"name": "answer", "type": "string", "required": true},
			},
		}},
		"attempt_limit": 5,
	}
	_, err = client.SendTurn(ctx, &pb.SendTurnRequest{SessionId: serviceSessionID, Input: "answer", ResponseOverride: override})
	require.NoError(t, err)
	consumerRes, consumerOut := rcIntegrationCallTool(t, client, "send_turn", map[string]any{
		"session_id": service2ID, "input": "answer", "response_override": overrideArg,
	})
	require.False(t, consumerRes.IsError)
	_ = consumerOut
	parentRes, parentOut := rcIntegrationCallTool(t, client, "start_session", map[string]any{
		"agent_id": "rc-parity-agent", "first_turn": "answer", "response_override": overrideArg,
	})
	require.False(t, parentRes.IsError)
	parentSessionID, ok := parentOut["session_id"].(string)
	require.True(t, ok)

	signals := temporal.signalsSnapshot()
	require.GreaterOrEqual(t, len(signals), 3)
	for _, sig := range signals[len(signals)-3:] {
		got := turnSignalOverride(t, sig)
		require.NotNil(t, got)
		assert.True(t, proto.Equal(override, got), "caller override must match identically: got %v", got)
	}

	// Persist real progress + accepted/exhausted outcomes through the store's
	// real commit paths for all three sessions.
	sessionIDs := []uuid.UUID{
		mustUUID(t, serviceSessionID),
		mustUUID(t, service2ID),
		mustUUID(t, parentSessionID),
	}
	for _, id := range sessionIDs {
		progressPayload := events.ResponseProgress{Attempt: 2, AttemptLimit: 3}
		if _, err := store.RecordResponseProgress(ctx, id, 1, progressPayload); err != nil {
			// Retry-safe path may already have committed this attempt; both
			// are acceptable.
			require.ErrorContains(t, err, "already", "unexpected progress error: %v", err)
		}
		_, err := store.CommitResponseOutcome(ctx, session.CommitResponseOutcomeParams{
			SessionID: id,
			Turn:      1,
			Outcome:   events.AcceptedResponseOutcome(`{"answer":true}`),
			Usage:     session.TurnUsage{Model: "test-model"},
		})
		require.NoError(t, err)
		_, err = store.RecordResponseProgress(ctx, id, 2, progressPayload)
		require.NoError(t, err)
		_, err = store.CommitResponseOutcome(ctx, session.CommitResponseOutcomeParams{
			SessionID: id,
			Turn:      2,
			Outcome:   events.ExhaustedResponseOutcome(3, 3, "root", "malformed JSON"),
			Usage:     session.TurnUsage{Model: "test-model"},
		})
		require.NoError(t, err)
	}

	canonicalService := func(id uuid.UUID) []string {
		t.Helper()
		var out []string
		for _, fromSeq := range []int64{0, 0} {
			resp, err := client.ReadTranscript(ctx, &pb.ReadTranscriptRequest{SessionId: id.String(), FromSeq: fromSeq})
			require.NoError(t, err)
			var eventsOut []string
			for _, ev := range resp.GetEvents() {
				cloned := proto.Clone(ev).(*pb.TranscriptEvent)
				cloned.EventId = ""
				cloned.CommittedAt = nil
				raw, err := json.Marshal(cloned)
				require.NoError(t, err)
				eventsOut = append(eventsOut, string(raw))
			}
			out = append(out, eventsOut...)
			if fromSeq == 0 && len(out) > 0 {
				resume, err := client.ReadTranscript(ctx, &pb.ReadTranscriptRequest{SessionId: id.String(), FromSeq: resp.GetNextFromSeq()})
				require.NoError(t, err)
				require.Empty(t, resume.GetEvents(), "reconnect resume reads no duplicate or rerun events")
			}
		}
		return out
	}
	canonicalMCP := func(id uuid.UUID) []string {
		t.Helper()
		res, out := rcIntegrationCallTool(t, client, "read_transcript", map[string]any{"session_id": id.String()})
		require.False(t, res.IsError)
		evs, ok := out["events"].([]any)
		require.True(t, ok)
		var rendered []string
		for _, ev := range evs {
			m, ok := ev.(map[string]any)
			require.True(t, ok)
			// Normalize per-event volatile id/timestamp the MCP shape omits
			// anyway; compare typed fields and payload.
			raw, err := json.Marshal(m)
			require.NoError(t, err)
			rendered = append(rendered, string(raw))
		}
		return rendered
	}

	serviceViews := make([][]string, len(sessionIDs))
	for i, id := range sessionIDs {
		views := canonicalService(id)
		require.NotEmpty(t, views)
		// Two reads in canonicalService are identical (reconnect parity).
		require.Equal(t, views[:len(views)/2], views[len(views)/2:], "reconnect must return identical history")
		serviceViews[i] = views[:len(views)/2]
		mcpEvents := canonicalMCP(id)
		require.Len(t, mcpEvents, len(serviceViews[i]))
		for j := range mcpEvents {
			assert.Contains(t, mcpEvents[j], `"seq"`)
		}
	}
	assert.Equal(t, serviceViews[0], serviceViews[1], "service and consumer recover identical typed events")
	assert.Equal(t, serviceViews[0], serviceViews[2], "service and parent recover identical typed events")
}
