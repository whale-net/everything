//go:build integration

// Integration coverage for the one-turn response contract selection and typed
// result surfaces wired by the API and MCP callers: validation before signal
// or mutation, override precedence forwarding without persistence, turn
// correlation, and identical live/recovered typed outcomes.
package handlers_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/whale-net/everything/libs/go/dbtest"
	"github.com/whale-net/everything/libs/go/migrate"
	"github.com/whale-net/everything/whagent_net/api/handlers"
	"github.com/whale-net/everything/whagent_net/events"
	"github.com/whale-net/everything/whagent_net/mcp/tools"
	"github.com/whale-net/everything/whagent_net/migrate/schema"
	pb "github.com/whale-net/everything/whagent_net/protos"
	"github.com/whale-net/everything/whagent_net/session"
)

func newTurnResponseTestServer(t *testing.T) (*handlers.SessionServer, *session.Store, *fakeTemporalClient) {
	t.Helper()
	ctx := context.Background()
	db := dbtest.NewPostgres(ctx, t, dbtest.Options{})

	sqlDB, err := sql.Open("pgx", db.ConnString)
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })

	runner := migrate.NewRunner(sqlDB, schema.Migrations, schema.Dir)
	require.NoError(t, runner.Up())

	store := session.New(db.Pool, nil)
	temporal := &fakeTemporalClient{}
	srv := handlers.NewSessionServer(ctx, store, testIssuer, temporal, "test-task-queue", nil, nil, nil)
	return srv, store, temporal
}

func seedTurnResponseAgent(t *testing.T, store *session.Store, agentID string, settings *pb.ResponseSettings) {
	t.Helper()
	model := "test-model"
	require.NoError(t, store.AgentDefinitions().Upsert(context.Background(), &session.AgentDefinition{
		AgentID:          agentID,
		Model:            &model,
		ToolSet:          []session.ToolServerRef{},
		MaxTurns:         10,
		MaxCostUSD:       1.0,
		ResponseSettings: settings,
	}))
}

func turnSignalOverride(t *testing.T, sig signalCall) *pb.TurnResponseOverride {
	t.Helper()
	v := reflect.ValueOf(sig.Arg)
	require.Equal(t, reflect.Struct, v.Kind())
	field := v.FieldByName("ResponseOverride")
	require.True(t, field.IsValid(), "signal payload must carry ResponseOverride")
	if field.IsNil() {
		return nil
	}
	out, ok := field.Interface().(*pb.TurnResponseOverride)
	require.True(t, ok)
	return out
}

func appendAcceptedOutcomeEvent(t *testing.T, store *session.Store, sessionID uuid.UUID, turn int, accepted string) {
	t.Helper()
	message, err := json.Marshal(map[string]any{"role": "assistant", "content": accepted})
	require.NoError(t, err)
	payload, err := events.AttachResponseOutcome(message, events.AcceptedResponseOutcome(accepted))
	require.NoError(t, err)
	_, err = store.Transcript().Append(context.Background(), sessionID, turn, events.EventTypeAssistantMessage, payload)
	require.NoError(t, err)
}

func TestSendTurn_ResponseOverride_ForwardsModesAndNeverPersists(t *testing.T) {
	srv, store, temporal := newTurnResponseTestServer(t)
	ctx := context.Background()
	caller := ctxAs(humanClaims("alice"))

	pinnedSchema := arStringSchema()
	pinned := arSettings(pinnedSchema, arI32(4))
	seedTurnResponseAgent(t, store, "agent-turn", pinned)

	start, err := srv.StartSession(caller, &pb.StartSessionRequest{AgentId: "agent-turn"})
	require.NoError(t, err)
	sessionID := start.GetSession().GetSessionId()
	parsedID := mustUUID(t, sessionID)

	// Omission inherits pinned settings and carries no override on the signal.
	resp, err := srv.SendTurn(caller, &pb.SendTurnRequest{SessionId: sessionID, Input: "first"})
	require.NoError(t, err)
	assert.Equal(t, int32(1), resp.GetTurn())
	signals := temporal.signalsSnapshot()
	require.Len(t, signals, 1)
	assert.Nil(t, turnSignalOverride(t, signals[0]))

	// Commit turn 1 so the next accepted turn correlates to turn 2.
	_, err = store.CommitTurn(ctx, session.CommitTurnParams{
		SessionID: parsedID,
		Turn:      1,
		EventType: events.EventTypeAssistantMessage,
		Payload:   json.RawMessage(`{"role":"assistant","content":"ok"}`),
		Usage:     session.TurnUsage{Model: "test-model"},
	})
	require.NoError(t, err)

	replacement := &pb.ResponseSchema{Root: &pb.ResponseField{
		Type: pb.ResponseFieldType_RESPONSE_FIELD_TYPE_OBJECT,
		Fields: []*pb.ResponseField{
			{Name: "answer", Type: pb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING, Required: true},
		},
	}}
	override := &pb.TurnResponseOverride{
		Mode:         pb.TurnResponseMode_TURN_RESPONSE_MODE_REPLACE,
		Schema:       replacement,
		AttemptLimit: arI32(9),
	}
	resp, err = srv.SendTurn(caller, &pb.SendTurnRequest{
		SessionId:        sessionID,
		Input:            "second",
		ResponseOverride: override,
	})
	require.NoError(t, err)
	assert.Equal(t, int32(2), resp.GetTurn())
	signals = temporal.signalsSnapshot()
	require.Len(t, signals, 2)
	assert.True(t, proto.Equal(override, turnSignalOverride(t, signals[1])))

	// No override persists: the pinned revision keeps its settings and a later
	// turn omits the override and inherits again.
	storedDef, err := store.AgentDefinitions().GetCurrent(ctx, "agent-turn")
	require.NoError(t, err)
	require.NotNil(t, storedDef.ResponseSettings)
	assert.True(t, proto.Equal(pinned, storedDef.ResponseSettings))

	resp, err = srv.SendTurn(caller, &pb.SendTurnRequest{SessionId: sessionID, Input: "third"})
	require.NoError(t, err)
	assert.Equal(t, int32(2), resp.GetTurn(), "no additional turn was committed, so correlation stays at the next committed ordinal")
	signals = temporal.signalsSnapshot()
	require.Len(t, signals, 3)
	assert.Nil(t, turnSignalOverride(t, signals[2]))

	// Disable mode forwards exactly and still does not mutate pinned settings.
	disable := &pb.TurnResponseOverride{Mode: pb.TurnResponseMode_TURN_RESPONSE_MODE_DISABLE}
	_, err = srv.SendTurn(caller, &pb.SendTurnRequest{SessionId: sessionID, Input: "fourth", ResponseOverride: disable})
	require.NoError(t, err)
	signals = temporal.signalsSnapshot()
	require.Len(t, signals, 4)
	assert.True(t, proto.Equal(disable, turnSignalOverride(t, signals[3])))
	storedDef, err = store.AgentDefinitions().GetCurrent(ctx, "agent-turn")
	require.NoError(t, err)
	assert.True(t, proto.Equal(pinned, storedDef.ResponseSettings))
}

func TestSendTurn_InvalidResponseOverride_RejectedBeforeSignalOrWrite(t *testing.T) {
	srv, store, temporal := newTurnResponseTestServer(t)
	ctx := context.Background()
	caller := ctxAs(humanClaims("alice"))

	pinned := arSettings(arStringSchema(), arI32(4))
	seedTurnResponseAgent(t, store, "agent-invalid", pinned)
	start, err := srv.StartSession(caller, &pb.StartSessionRequest{AgentId: "agent-invalid"})
	require.NoError(t, err)
	sessionID := start.GetSession().GetSessionId()
	parsedID := mustUUID(t, sessionID)

	validRoot := &pb.ResponseSchema{Root: &pb.ResponseField{Type: pb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING}}
	cases := []struct {
		name     string
		override *pb.TurnResponseOverride
		wantText string
	}{
		{"unsupported_mode", &pb.TurnResponseOverride{Mode: pb.TurnResponseMode(99)}, "responseOverride.mode"},
		{"replace_missing_schema", &pb.TurnResponseOverride{Mode: pb.TurnResponseMode_TURN_RESPONSE_MODE_REPLACE}, "responseOverride.schema"},
		{"inherit_with_schema", &pb.TurnResponseOverride{Mode: pb.TurnResponseMode_TURN_RESPONSE_MODE_INHERIT, Schema: validRoot}, "responseOverride.schema"},
		{"disable_with_schema", &pb.TurnResponseOverride{Mode: pb.TurnResponseMode_TURN_RESPONSE_MODE_DISABLE, Schema: validRoot}, "responseOverride.schema"},
		{"limit_zero", &pb.TurnResponseOverride{AttemptLimit: arI32(0)}, "responseOverride.attemptLimit"},
		{"limit_eleven", &pb.TurnResponseOverride{AttemptLimit: arI32(11)}, "responseOverride.attemptLimit"},
		{"missing_root", &pb.TurnResponseOverride{Mode: pb.TurnResponseMode_TURN_RESPONSE_MODE_REPLACE, Schema: &pb.ResponseSchema{}}, "root"},
		{"depth_seventeen", &pb.TurnResponseOverride{Mode: pb.TurnResponseMode_TURN_RESPONSE_MODE_REPLACE, Schema: arChain(17)}, "exceeds 16 levels"},
		{"nodes_257", &pb.TurnResponseOverride{Mode: pb.TurnResponseMode_TURN_RESPONSE_MODE_REPLACE, Schema: arWide(256)}, "root.f255"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			beforeSignals := len(temporal.signalsSnapshot())
			beforeEvents, err := store.Transcript().Read(ctx, parsedID, 0, 100)
			require.NoError(t, err)

			_, err = srv.SendTurn(caller, &pb.SendTurnRequest{
				SessionId:        sessionID,
				Input:            "bad",
				ResponseOverride: tc.override,
			})
			require.Error(t, err)
			assert.Equal(t, codes.InvalidArgument, status.Code(err))
			assert.Contains(t, err.Error(), tc.wantText)

			assert.Equal(t, beforeSignals, len(temporal.signalsSnapshot()), "invalid override must not signal")
			afterEvents, err := store.Transcript().Read(ctx, parsedID, 0, 100)
			require.NoError(t, err)
			assert.Len(t, afterEvents, len(beforeEvents), "invalid override must not write transcript events")
			storedDef, err := store.AgentDefinitions().GetCurrent(ctx, "agent-invalid")
			require.NoError(t, err)
			assert.True(t, proto.Equal(pinned, storedDef.ResponseSettings))
		})
	}

	// Boundaries at and inside each bound are accepted and signalled.
	for _, override := range []*pb.TurnResponseOverride{
		{AttemptLimit: arI32(1)},
		{AttemptLimit: arI32(10)},
		{Mode: pb.TurnResponseMode_TURN_RESPONSE_MODE_REPLACE, Schema: arChain(16)},
		{Mode: pb.TurnResponseMode_TURN_RESPONSE_MODE_REPLACE, Schema: arWide(255)},
	} {
		beforeSignals := len(temporal.signalsSnapshot())
		_, err := srv.SendTurn(caller, &pb.SendTurnRequest{
			SessionId:        sessionID,
			Input:            "boundary",
			ResponseOverride: override,
		})
		require.NoError(t, err, "override %v", override)
		assert.Equal(t, beforeSignals+1, len(temporal.signalsSnapshot()))
	}
}

func TestTurnResponseTypedOutcomes_AuthorizedRecoveryIdenticalWithoutRerun(t *testing.T) {
	client, store := newTestServer(t)
	ctx := context.Background()
	sess := createSession(t, ctx, store, devSubject, session.StatusAwaitingInput)
	id := sess.SessionID

	progressPayload, err := (events.ResponseProgress{Attempt: 2, AttemptLimit: 3}).MarshalPayload()
	require.NoError(t, err)
	_, err = store.Transcript().Append(ctx, id, 1, events.ResponseProgressEventType(2), progressPayload)
	require.NoError(t, err)
	accepted := `{"answer":true}`
	appendAcceptedOutcomeEvent(t, store, id, 1, accepted)

	_, err = store.Transcript().Append(ctx, id, 2, events.ResponseProgressEventType(2), progressPayload)
	require.NoError(t, err)
	failurePayload, err := events.ExhaustedResponseOutcome(3, 3, "root", "malformed json").MarshalPayload()
	require.NoError(t, err)
	_, err = store.Transcript().Append(ctx, id, 2, events.EventTypeResponseOutcome, failurePayload)
	require.NoError(t, err)

	read := func(fromSeq int64) *pb.ReadTranscriptResponse {
		t.Helper()
		resp, err := client.ReadTranscript(ctx, &pb.ReadTranscriptRequest{SessionId: id.String(), FromSeq: fromSeq})
		require.NoError(t, err)
		return resp
	}

	first := read(0)
	require.Len(t, first.GetEvents(), 4)
	for _, ev := range first.GetEvents() {
		switch ev.GetTurn() {
		case 1:
			if ev.GetType() == events.ResponseProgressEventType(2) {
				require.NotNil(t, ev.GetResponseProgress())
				assert.Equal(t, int32(2), ev.GetResponseProgress().GetAttempt())
				assert.Equal(t, int32(3), ev.GetResponseProgress().GetAttemptLimit())
			} else {
				require.NotNil(t, ev.GetResponseOutcome())
				assert.Equal(t, accepted, ev.GetResponseOutcome().GetAcceptedJson())
			}
		case 2:
			if ev.GetType() == events.EventTypeResponseOutcome {
				require.NotNil(t, ev.GetResponseOutcome())
				f := ev.GetResponseOutcome().GetFailure()
				require.NotNil(t, f)
				assert.Equal(t, events.ResponseValidationExhaustedCode, f.GetCode())
				assert.Equal(t, int32(3), f.GetAttemptsUsed())
				assert.Equal(t, int32(3), f.GetAttemptLimit())
				assert.Equal(t, "root", f.GetPath())
				assert.Equal(t, "malformed json", f.GetReason())
			}
		}
	}

	// Reconnecting and reading the completed session again yields identical
	// typed outcomes without adding events or rerunning anything.
	second := read(0)
	require.Len(t, second.GetEvents(), len(first.GetEvents()))
	for i := range first.GetEvents() {
		a, b := first.GetEvents()[i], second.GetEvents()[i]
		assert.Equal(t, a.GetSeq(), b.GetSeq())
		assert.Equal(t, a.GetType(), b.GetType())
		assert.Equal(t, a.GetTurn(), b.GetTurn())
		assert.Equal(t, string(a.GetPayload()), string(b.GetPayload()))
		assert.True(t, proto.Equal(a.GetResponseProgress(), b.GetResponseProgress()))
		assert.True(t, proto.Equal(a.GetResponseOutcome(), b.GetResponseOutcome()))
	}
	resume := read(first.GetNextFromSeq())
	assert.Empty(t, resume.GetEvents())
	assert.Equal(t, first.GetNextFromSeq(), resume.GetNextFromSeq())
}

func TestTurnResponseTypedOutcomes_LiveAndRecoveredMatchAndUnstructuredUnchanged(t *testing.T) {
	client, store, _ := newStreamTestServer(t)
	ctx := context.Background()
	sess := createSession(t, ctx, store, devSubject, session.StatusRunning)

	// Ordinary unstructured model text stays an ordinary event with no typed
	// response metadata.
	_, err := store.Transcript().Append(ctx, sess.SessionID, 1, events.EventTypeAssistantMessage,
		json.RawMessage(`{"role":"assistant","content":"plain text"}`))
	require.NoError(t, err)

	follower := &streamTestClient{client: client}
	streamCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	type result struct {
		events []*pb.TranscriptEvent
		err    error
	}
	done := make(chan result, 1)
	go func() {
		evs, err := follower.follow(streamCtx, sess.SessionID.String(), 0)
		done <- result{evs, err}
	}()

	time.Sleep(500 * time.Millisecond)
	progressPayload, err := (events.ResponseProgress{Attempt: 2, AttemptLimit: 3}).MarshalPayload()
	require.NoError(t, err)
	_, err = store.Transcript().Append(ctx, sess.SessionID, 2, events.ResponseProgressEventType(2), progressPayload)
	require.NoError(t, err)
	appendAcceptedOutcomeEvent(t, store, sess.SessionID, 2, `{"ok":true}`)
	require.NoError(t, store.Sessions().UpdateStatus(ctx, sess.SessionID, session.StatusDone, nil))

	live := <-done
	require.NoError(t, live.err)

	recovered, err := client.ReadTranscript(ctx, &pb.ReadTranscriptRequest{SessionId: sess.SessionID.String(), FromSeq: 0})
	require.NoError(t, err)
	require.Equal(t, len(recovered.GetEvents()), len(live.events))
	for i, liveEv := range live.events {
		recEv := recovered.GetEvents()[i]
		assert.Equal(t, liveEv.GetType(), recEv.GetType())
		assert.True(t, proto.Equal(liveEv.GetResponseProgress(), recEv.GetResponseProgress()))
		assert.True(t, proto.Equal(liveEv.GetResponseOutcome(), recEv.GetResponseOutcome()))
	}
	require.Len(t, live.events, 3)
	assert.Nil(t, live.events[0].GetResponseProgress())
	assert.Nil(t, live.events[0].GetResponseOutcome())
	require.NotNil(t, live.events[1].GetResponseProgress())
	assert.Nil(t, live.events[1].GetResponseOutcome())
	require.NotNil(t, live.events[2].GetResponseOutcome())
	assert.Nil(t, live.events[2].GetResponseProgress())
	assert.Equal(t, `{"ok":true}`, live.events[2].GetResponseOutcome().GetAcceptedJson())
}

// turnResponseParityClient is a minimal pb.SessionServiceClient for the MCP
// caller parity test: only the two RPCs the MCP tools invoke are implemented,
// embedding the interface so every other method fails loudly if reached.
type turnResponseParityClient struct {
	pb.SessionServiceClient
	startSession func(context.Context, *pb.StartSessionRequest) (*pb.StartSessionResponse, error)
	sendTurn     func(context.Context, *pb.SendTurnRequest) (*pb.SendTurnResponse, error)
}

func (c *turnResponseParityClient) StartSession(ctx context.Context, in *pb.StartSessionRequest, _ ...grpc.CallOption) (*pb.StartSessionResponse, error) {
	return c.startSession(ctx, in)
}

func (c *turnResponseParityClient) SendTurn(ctx context.Context, in *pb.SendTurnRequest, _ ...grpc.CallOption) (*pb.SendTurnResponse, error) {
	return c.sendTurn(ctx, in)
}

func callTurnResponseMCPTool(t *testing.T, client pb.SessionServiceClient, name string, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	ctx := context.Background()
	srv := mcp.NewServer(&mcp.Implementation{Name: "turn-response-parity", Version: "0.0.1"}, nil)
	tools.RegisterStartSession(srv, client, nil, nil)
	tools.RegisterSendTurn(srv, client, nil, nil)
	clientTransport, serverTransport := mcp.NewInMemoryTransports()
	_, err := srv.Connect(ctx, serverTransport, nil)
	require.NoError(t, err)
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "turn-response-parity-client", Version: "0.0.1"}, nil).Connect(ctx, clientTransport, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = cs.Close() })
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	require.NoError(t, err)
	return res
}

func turnResponseToolMap(t *testing.T, res *mcp.CallToolResult) map[string]any {
	t.Helper()
	require.False(t, res.IsError, "%+v", res.Content)
	raw, err := json.Marshal(res.StructuredContent)
	require.NoError(t, err)
	var out map[string]any
	require.NoError(t, json.Unmarshal(raw, &out))
	return out
}

type trParityOutcomeView struct {
	AcceptedJSON *string              `json:"accepted_json,omitempty"`
	Failure      *trParityFailureView `json:"failure,omitempty"`
}

type trParityFailureView struct {
	Code         string `json:"code"`
	AttemptsUsed int32  `json:"attempts_used"`
	AttemptLimit int32  `json:"attempt_limit"`
	Path         string `json:"path"`
	Reason       string `json:"reason"`
}

func trParityOutcomeViewFromProto(o *pb.ResponseOutcome) trParityOutcomeView {
	switch outcome := o.GetOutcome().(type) {
	case *pb.ResponseOutcome_AcceptedJson:
		accepted := outcome.AcceptedJson
		return trParityOutcomeView{AcceptedJSON: &accepted}
	case *pb.ResponseOutcome_Failure:
		f := outcome.Failure
		return trParityOutcomeView{Failure: &trParityFailureView{
			Code: f.GetCode(), AttemptsUsed: f.GetAttemptsUsed(), AttemptLimit: f.GetAttemptLimit(),
			Path: f.GetPath(), Reason: f.GetReason(),
		}}
	default:
		return trParityOutcomeView{}
	}
}

func TestTurnResponseCallerParity_ServiceConsumerAndParent(t *testing.T) {
	srv, store, temporal := newTurnResponseTestServer(t)
	ctx := context.Background()
	caller := ctxAs(humanClaims("alice"))
	seedTurnResponseAgent(t, store, "agent-parity", arSettings(arStringSchema(), arI32(4)))

	overrideArgs := map[string]any{
		"mode": "replace",
		"schema": map[string]any{"root": map[string]any{
			"type": "object",
			"fields": []any{
				map[string]any{"name": "answer", "type": "string", "required": true},
			},
		}},
		"attempt_limit": 5,
	}
	overrideProto := &pb.TurnResponseOverride{
		Mode: pb.TurnResponseMode_TURN_RESPONSE_MODE_REPLACE,
		Schema: &pb.ResponseSchema{Root: &pb.ResponseField{
			Type: pb.ResponseFieldType_RESPONSE_FIELD_TYPE_OBJECT,
			Fields: []*pb.ResponseField{
				{Name: "answer", Type: pb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING, Required: true},
			},
		}},
		AttemptLimit: arI32(5),
	}

	cases := []struct {
		name         string
		outcome      *pb.ResponseOutcome
		appendEvents func(t *testing.T, id uuid.UUID)
		want         trParityOutcomeView
	}{
		{
			name:    "accepted",
			outcome: &pb.ResponseOutcome{Outcome: &pb.ResponseOutcome_AcceptedJson{AcceptedJson: `{"answer":"ok"}`}},
			appendEvents: func(t *testing.T, id uuid.UUID) {
				appendAcceptedOutcomeEvent(t, store, id, 1, `{"answer":"ok"}`)
			},
			want: trParityOutcomeView{AcceptedJSON: strPtr2(`{"answer":"ok"}`)},
		},
		{
			name: "exhausted",
			outcome: &pb.ResponseOutcome{Outcome: &pb.ResponseOutcome_Failure{Failure: &pb.ResponseFailure{
				Code: events.ResponseValidationExhaustedCode, AttemptsUsed: 1, AttemptLimit: 5,
				Path: "root", Reason: "malformed json",
			}}},
			appendEvents: func(t *testing.T, id uuid.UUID) {
				payload, err := events.ExhaustedResponseOutcome(1, 5, "root", "malformed json").MarshalPayload()
				require.NoError(t, err)
				_, err = store.Transcript().Append(ctx, id, 1, events.EventTypeResponseOutcome, payload)
				require.NoError(t, err)
			},
			want: trParityOutcomeView{Failure: &trParityFailureView{
				Code: events.ResponseValidationExhaustedCode, AttemptsUsed: 1, AttemptLimit: 5,
				Path: "root", Reason: "malformed json",
			}},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Service caller: real SendTurn handler plus ReadTranscript for the typed outcome.
			beforeSignals := len(temporal.signalsSnapshot())
			start, err := srv.StartSession(caller, &pb.StartSessionRequest{AgentId: "agent-parity"})
			require.NoError(t, err)
			serviceSessionID := start.GetSession().GetSessionId()
			serviceResp, err := srv.SendTurn(caller, &pb.SendTurnRequest{
				SessionId: serviceSessionID, Input: "answer", ResponseOverride: overrideProto,
			})
			require.NoError(t, err)
			assert.Equal(t, int32(1), serviceResp.GetTurn())
			signals := temporal.signalsSnapshot()
			require.Len(t, signals, beforeSignals+1)
			serviceOverride := turnSignalOverride(t, signals[len(signals)-1])
			require.True(t, proto.Equal(overrideProto, serviceOverride), "service got %v", serviceOverride)

			tc.appendEvents(t, mustUUID(t, serviceSessionID))
			readResp, err := srv.ReadTranscript(caller, &pb.ReadTranscriptRequest{SessionId: serviceSessionID})
			require.NoError(t, err)
			var serviceOutcome *pb.ResponseOutcome
			for _, ev := range readResp.GetEvents() {
				if ev.GetResponseOutcome() != nil {
					serviceOutcome = ev.GetResponseOutcome()
				}
			}
			require.NotNil(t, serviceOutcome)
			serviceView := trParityOutcomeViewFromProto(serviceOutcome)
			assert.Equal(t, tc.want, serviceView)

			// Consumer caller: MCP send_turn with the same input and scripted response.
			var consumerReq *pb.SendTurnRequest
			consumerClient := &turnResponseParityClient{
				sendTurn: func(_ context.Context, in *pb.SendTurnRequest) (*pb.SendTurnResponse, error) {
					consumerReq = in
					return &pb.SendTurnResponse{
						Session:         &pb.Session{SessionId: in.GetSessionId(), State: pb.SessionState_SESSION_STATE_AWAITING_INPUT},
						Turn:            serviceResp.GetTurn(),
						ResponseOutcome: tc.outcome,
					}, nil
				},
			}
			consumerRes := callTurnResponseMCPTool(t, consumerClient, "send_turn", map[string]any{
				"session_id": "parity-session", "input": "answer", "response_override": overrideArgs,
			})
			consumerOut := turnResponseToolMap(t, consumerRes)
			require.NotNil(t, consumerReq)
			assert.True(t, proto.Equal(serviceOverride, consumerReq.GetResponseOverride()), "consumer got %v", consumerReq.GetResponseOverride())
			assert.Equal(t, "answer", consumerReq.GetInput())
			assert.Equal(t, float64(1), consumerOut["turn"])
			rawConsumer, err := json.Marshal(consumerOut["response_outcome"])
			require.NoError(t, err)
			var consumerView trParityOutcomeView
			require.NoError(t, json.Unmarshal(rawConsumer, &consumerView))
			assert.Equal(t, tc.want, consumerView)

			// Parent caller: MCP start_session with first_turn + the same override.
			var parentReq *pb.SendTurnRequest
			parentClient := &turnResponseParityClient{
				startSession: func(_ context.Context, in *pb.StartSessionRequest) (*pb.StartSessionResponse, error) {
					assert.Equal(t, "agent-parity", in.GetAgentId())
					return &pb.StartSessionResponse{Session: &pb.Session{SessionId: "parity-child", State: pb.SessionState_SESSION_STATE_RUNNING}}, nil
				},
				sendTurn: func(_ context.Context, in *pb.SendTurnRequest) (*pb.SendTurnResponse, error) {
					parentReq = in
					return &pb.SendTurnResponse{
						Session:         &pb.Session{SessionId: in.GetSessionId(), State: pb.SessionState_SESSION_STATE_AWAITING_INPUT},
						Turn:            serviceResp.GetTurn(),
						ResponseOutcome: tc.outcome,
					}, nil
				},
			}
			parentRes := callTurnResponseMCPTool(t, parentClient, "start_session", map[string]any{
				"agent_id": "agent-parity", "first_turn": "answer", "response_override": overrideArgs,
			})
			parentOut := turnResponseToolMap(t, parentRes)
			require.NotNil(t, parentReq)
			assert.True(t, proto.Equal(serviceOverride, parentReq.GetResponseOverride()), "parent got %v", parentReq.GetResponseOverride())
			assert.True(t, proto.Equal(consumerReq.GetResponseOverride(), parentReq.GetResponseOverride()))
			assert.Equal(t, consumerReq.GetInput(), parentReq.GetInput())
			assert.Equal(t, float64(1), parentOut["turn"])
			rawParent, err := json.Marshal(parentOut["response_outcome"])
			require.NoError(t, err)
			var parentView trParityOutcomeView
			require.NoError(t, json.Unmarshal(rawParent, &parentView))
			assert.Equal(t, tc.want, parentView)
			assert.Equal(t, consumerView, parentView)
		})
	}
}

// TestSendTurn_TurnNumberWithRecordedResponseIsTheNextOrdinal proves SendTurn's
// returned turn number: for a session awaiting input it is the next ordinal,
// and while turn 1 runs and has had a model response (its cost recorded on
// arrival, before any commit) it is the next ordinal too, which is the one the
// queued turn runs under.
func TestSendTurn_TurnNumberWithRecordedResponseIsTheNextOrdinal(t *testing.T) {
	srv, store, temporal := newTurnResponseTestServer(t)
	ctx := context.Background()
	caller := ctxAs(humanClaims("alice"))
	seedTurnResponseAgent(t, store, "agent-turn-number", nil)

	start, err := srv.StartSession(caller, &pb.StartSessionRequest{AgentId: "agent-turn-number"})
	require.NoError(t, err)
	sessionID := start.GetSession().GetSessionId()
	parsedID := mustUUID(t, sessionID)
	require.NoError(t, store.Sessions().UpdateStatus(ctx, parsedID, session.StatusAwaitingInput, nil))

	first, err := srv.SendTurn(caller, &pb.SendTurnRequest{SessionId: sessionID, Input: "first"})
	require.NoError(t, err)
	assert.Equal(t, int32(1), first.GetTurn(), "turn 1 is the first ordinal")
	assert.Equal(t, pb.SessionState_SESSION_STATE_AWAITING_INPUT, first.GetSession().GetState())

	// Turn 1 has received a response but has not committed.
	require.NoError(t, store.Sessions().UpdateStatus(ctx, parsedID, session.StatusRunning, nil))
	require.NoError(t, store.Usage().RecordModelCall(ctx, session.ModelCallUsage{
		CallID: uuid.New(), SessionID: parsedID, Turn: 1, Model: "test-model", CostUSD: 0.01,
	}))
	second, err := srv.SendTurn(caller, &pb.SendTurnRequest{SessionId: sessionID, Input: "second"})
	require.NoError(t, err)
	assert.Equal(t, int32(2), second.GetTurn(), "a running turn with a recorded response returns the next ordinal")
	assert.Equal(t, pb.SessionState_SESSION_STATE_RUNNING, second.GetSession().GetState())
	assert.Len(t, temporal.signalsSnapshot(), 2)
}
