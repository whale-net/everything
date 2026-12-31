package tools

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	pb "github.com/whale-net/everything/whagent_net/protos"
)

func trStringSchemaProto() *pb.ResponseSchema {
	return &pb.ResponseSchema{Root: &pb.ResponseField{
		Type:      pb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING,
		MinLength: proto.Int32(1),
		MaxLength: proto.Int32(4),
	}}
}

func TestTurnResponseOverride_JSONConversionMatchesSharedPrecedence(t *testing.T) {
	t.Run("absent and empty inherit the pinned contract", func(t *testing.T) {
		for _, raw := range []string{``, `null`, `{}`} {
			if raw == "" {
				continue
			}
			var in turnResponseOverride
			require.NoError(t, json.Unmarshal([]byte(raw), &in))
			got, err := in.validatedProto()
			require.NoError(t, err)
			assert.Nil(t, got, raw)
		}
		var nilOverride *turnResponseOverride
		got, err := nilOverride.validatedProto()
		require.NoError(t, err)
		assert.Nil(t, got)
	})

	t.Run("replace schema and independent limit", func(t *testing.T) {
		var in turnResponseOverride
		raw := `{"mode":"replace","schema":{"root":{"type":"string","min_length":1,"max_length":5}},"attempt_limit":7}`
		require.NoError(t, json.Unmarshal([]byte(raw), &in))
		got, err := in.validatedProto()
		require.NoError(t, err)
		want := &pb.TurnResponseOverride{
			Mode: pb.TurnResponseMode_TURN_RESPONSE_MODE_REPLACE,
			Schema: &pb.ResponseSchema{Root: &pb.ResponseField{
				Type:      pb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING,
				MinLength: proto.Int32(1),
				MaxLength: proto.Int32(5),
			}},
			AttemptLimit: proto.Int32(7),
		}
		assert.True(t, proto.Equal(want, got), "got %v", got)
	})

	t.Run("inherit and disable modes", func(t *testing.T) {
		var inherit turnResponseOverride
		require.NoError(t, json.Unmarshal([]byte(`{"mode":"inherit","attempt_limit":2}`), &inherit))
		got, err := inherit.validatedProto()
		require.NoError(t, err)
		assert.True(t, proto.Equal(&pb.TurnResponseOverride{
			Mode:         pb.TurnResponseMode_TURN_RESPONSE_MODE_INHERIT,
			AttemptLimit: proto.Int32(2),
		}, got))

		var disable turnResponseOverride
		require.NoError(t, json.Unmarshal([]byte(`{"mode":"disable"}`), &disable))
		got, err = disable.validatedProto()
		require.NoError(t, err)
		assert.True(t, proto.Equal(&pb.TurnResponseOverride{
			Mode: pb.TurnResponseMode_TURN_RESPONSE_MODE_DISABLE,
		}, got))
	})

	t.Run("independent limit with omitted mode inherits", func(t *testing.T) {
		var in turnResponseOverride
		require.NoError(t, json.Unmarshal([]byte(`{"attemptLimit":4}`), &in))
		got, err := in.validatedProto()
		require.NoError(t, err)
		assert.True(t, proto.Equal(&pb.TurnResponseOverride{
			Mode:         pb.TurnResponseMode_TURN_RESPONSE_MODE_UNSPECIFIED,
			AttemptLimit: proto.Int32(4),
		}, got))
	})

	t.Run("camelCase aliases accepted", func(t *testing.T) {
		var in turnResponseOverride
		raw := `{"mode":"replace","schema":{"root":{"type":"string","minLength":1,"maxLength":4}},"attemptLimit":6}`
		require.NoError(t, json.Unmarshal([]byte(raw), &in))
		got, err := in.validatedProto()
		require.NoError(t, err)
		assert.True(t, proto.Equal(&pb.TurnResponseOverride{
			Mode:         pb.TurnResponseMode_TURN_RESPONSE_MODE_REPLACE,
			Schema:       trStringSchemaProto(),
			AttemptLimit: proto.Int32(6),
		}, got))
	})

	t.Run("boundaries accepted", func(t *testing.T) {
		for _, raw := range []string{
			`{"attempt_limit":1}`,
			`{"attempt_limit":10}`,
			`{"mode":"replace","schema":{"root":` + trChainRootJSON(16) + `}}`,
		} {
			var in turnResponseOverride
			require.NoError(t, json.Unmarshal([]byte(raw), &in), raw)
			_, err := in.validatedProto()
			assert.NoError(t, err, raw)
		}
	})
}

func trChainRootJSON(depth int) string {
	leaf := map[string]any{"name": "leaf", "type": "string"}
	for i := 1; i < depth; i++ {
		leaf = map[string]any{"name": "next", "type": "object", "fields": []any{leaf}}
	}
	delete(leaf, "name")
	raw, err := json.Marshal(leaf)
	if err != nil {
		panic(err)
	}
	return string(raw)
}

func TestTurnResponseOverride_RejectionsBeforeRPC(t *testing.T) {
	cases := []struct {
		name     string
		raw      string
		wantText string
	}{
		{"unknown_top_key", `{"bogus":1}`, "bogus"},
		{"duplicate_normalized_key", `{"attemptLimit":1,"attempt_limit":2}`, "attemptLimit"},
		{"unknown_schema_wrapper_key", `{"mode":"replace","schema":{"root":{"type":"string"},"bogus":true}}`, "bogus"},
		{"unknown_root_field_key", `{"mode":"replace","schema":{"root":{"type":"string","bogus":true}}}`, "root.bogus"},
		{"mode_fraction", `{"mode":1.5}`, "mode"},
		{"mode_unknown", `{"mode":"bogus"}`, "responseOverride.mode"},
		{"replace_missing_schema", `{"mode":"replace"}`, "responseOverride.schema"},
		{"inherit_with_schema", `{"mode":"inherit","schema":{"root":{"type":"string"}}}`, "responseOverride.schema"},
		{"disable_with_schema", `{"mode":"disable","schema":{"root":{"type":"string"}}}`, "responseOverride.schema"},
		{"limit_zero", `{"attempt_limit":0}`, "responseOverride.attemptLimit"},
		{"limit_eleven", `{"attempt_limit":11}`, "responseOverride.attemptLimit"},
		{"limit_negative", `{"attempt_limit":-1}`, "responseOverride.attemptLimit"},
		{"limit_fraction", `{"attempt_limit":1.5}`, "attempt_limit"},
		{"limit_string", `{"attempt_limit":"3"}`, "attempt_limit"},
		{"missing_root", `{"mode":"replace","schema":{}}`, "root"},
		{"duplicate_fields", `{"mode":"replace","schema":{"root":{"type":"object","fields":[{"name":"dup","type":"string"},{"name":"dup","type":"string"}]}}}`, "root.dup"},
		{"inapplicable_constraint", `{"mode":"replace","schema":{"root":{"type":"boolean","extra_field_policy":"reject"}}}`, "root.extraFieldPolicy"},
		{"min_exceeds_max", `{"mode":"replace","schema":{"root":{"type":"string","min_length":5,"max_length":2}}}`, "root.maxLength"},
		{"depth_seventeen", `{"mode":"replace","schema":{"root":` + trChainRootJSON(17) + `}}`, "exceeds 16 levels"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client := &fakeSessionServiceClient{
				sendTurnFunc: func(context.Context, *pb.SendTurnRequest) (*pb.SendTurnResponse, error) {
					t.Errorf("SendTurn must not be called for invalid override")
					return &pb.SendTurnResponse{}, nil
				},
				startSessionFunc: func(context.Context, *pb.StartSessionRequest) (*pb.StartSessionResponse, error) {
					t.Errorf("StartSession must not be called for invalid override")
					return &pb.StartSessionResponse{}, nil
				},
			}

			sendRes := callAgentTool(t, client, "send_turn", map[string]any{
				"session_id": "sess-1", "input": "hi",
				"response_override": rawJSONArg(t, tc.raw),
			})
			require.True(t, sendRes.IsError, "send_turn: %+v", sendRes.Content)
			assert.Contains(t, toolResultText(t, sendRes), tc.wantText)

			startRes := callAgentTool(t, client, "start_session", map[string]any{
				"agent_id": "agent-1", "first_turn": "hi",
				"response_override": rawJSONArg(t, tc.raw),
			})
			require.True(t, startRes.IsError, "start_session: %+v", startRes.Content)
			assert.Contains(t, toolResultText(t, startRes), tc.wantText)

			assert.Empty(t, client.calls)
		})
	}

	t.Run("duplicate_json_key", func(t *testing.T) {
		var in turnResponseOverride
		err := json.Unmarshal([]byte(`{"mode":"inherit","mode":"disable"}`), &in)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "duplicate")

		var alias turnResponseOverride
		err = json.Unmarshal([]byte(`{"attemptLimit":1,"attempt_limit":2}`), &alias)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "duplicate")
	})
}

// rawJSONArg turns a JSON literal into a generic value the real MCP client can
// send as a tool argument.
func rawJSONArg(t *testing.T, raw string) any {
	t.Helper()
	var v any
	require.NoError(t, json.Unmarshal([]byte(raw), &v))
	return v
}

func TestSendTurn_ForwardsResponseOverrideAndTypedResult(t *testing.T) {
	var got *pb.SendTurnRequest
	client := &fakeSessionServiceClient{
		sendTurnFunc: func(_ context.Context, in *pb.SendTurnRequest) (*pb.SendTurnResponse, error) {
			got = in
			return &pb.SendTurnResponse{
				Session: &pb.Session{SessionId: "sess-1", State: pb.SessionState_SESSION_STATE_AWAITING_INPUT},
				Turn:    4,
				ResponseOutcome: &pb.ResponseOutcome{
					Outcome: &pb.ResponseOutcome_AcceptedJson{AcceptedJson: `{"ok":true}`},
				},
			}, nil
		},
	}

	res := callAgentTool(t, client, "send_turn", map[string]any{
		"session_id": "sess-1",
		"input":      "answer",
		"response_override": map[string]any{
			"mode":          "replace",
			"schema":        map[string]any{"root": map[string]any{"type": "string", "min_length": 1, "max_length": 4}},
			"attempt_limit": 2,
		},
	})
	require.False(t, res.IsError, "%+v", res.Content)
	require.NotNil(t, got)
	assert.True(t, proto.Equal(&pb.TurnResponseOverride{
		Mode:         pb.TurnResponseMode_TURN_RESPONSE_MODE_REPLACE,
		Schema:       trStringSchemaProto(),
		AttemptLimit: proto.Int32(2),
	}, got.GetResponseOverride()), "got %v", got.GetResponseOverride())

	out := structuredAgentResult[SendTurnOutput](t, res)
	assert.Equal(t, int32(4), out.Turn)
	require.NotNil(t, out.ResponseOutcome)
	require.NotNil(t, out.ResponseOutcome.AcceptedJSON)
	assert.Equal(t, `{"ok":true}`, *out.ResponseOutcome.AcceptedJSON)
	assert.Nil(t, out.ResponseOutcome.Failure)

	// Omission stays omission: nil override on the wire.
	got = nil
	fc := &fakeSessionServiceClient{
		sendTurnFunc: func(_ context.Context, in *pb.SendTurnRequest) (*pb.SendTurnResponse, error) {
			got = in
			return &pb.SendTurnResponse{Session: &pb.Session{SessionId: "sess-1"}}, nil
		},
	}
	res = callAgentTool(t, fc, "send_turn", map[string]any{"session_id": "sess-1", "input": "hi"})
	require.False(t, res.IsError, "%+v", res.Content)
	require.NotNil(t, got)
	assert.Nil(t, got.GetResponseOverride())
}

func TestStartSession_ResponseOverrideValidatedBeforeStartAndAppliedToFirstTurnOnly(t *testing.T) {
	t.Run("valid override forwarded on first SendTurn only", func(t *testing.T) {
		var startReq *pb.StartSessionRequest
		var turnReq *pb.SendTurnRequest
		client := &fakeSessionServiceClient{
			startSessionFunc: func(_ context.Context, in *pb.StartSessionRequest) (*pb.StartSessionResponse, error) {
				startReq = in
				return &pb.StartSessionResponse{Session: &pb.Session{SessionId: "sess-child", State: pb.SessionState_SESSION_STATE_RUNNING}}, nil
			},
			sendTurnFunc: func(_ context.Context, in *pb.SendTurnRequest) (*pb.SendTurnResponse, error) {
				turnReq = in
				return &pb.SendTurnResponse{
					Session: &pb.Session{SessionId: "sess-child", State: pb.SessionState_SESSION_STATE_AWAITING_INPUT},
					Turn:    1,
				}, nil
			},
		}

		res := callAgentTool(t, client, "start_session", map[string]any{
			"agent_id":   "agent-1",
			"first_turn": "answer",
			"response_override": map[string]any{
				"mode":          "replace",
				"schema":        map[string]any{"root": map[string]any{"type": "string"}},
				"attempt_limit": 9,
			},
		})
		require.False(t, res.IsError, "%+v", res.Content)
		require.NotNil(t, startReq)
		assert.Nil(t, startReq.ModelOverride, "override must not leak into StartSessionRequest")
		require.NotNil(t, turnReq)
		assert.True(t, proto.Equal(&pb.TurnResponseOverride{
			Mode: pb.TurnResponseMode_TURN_RESPONSE_MODE_REPLACE,
			Schema: &pb.ResponseSchema{Root: &pb.ResponseField{
				Type: pb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING,
			}},
			AttemptLimit: proto.Int32(9),
		}, turnReq.GetResponseOverride()), "got %v", turnReq.GetResponseOverride())
		require.Len(t, client.calls, 2)
		assert.Equal(t, "StartSession", client.calls[0].rpc)
		assert.Equal(t, "SendTurn", client.calls[1].rpc)

		out := structuredAgentResult[StartSessionOutput](t, res)
		assert.Equal(t, int32(1), out.Turn)
	})

	t.Run("override without first_turn rejected before start", func(t *testing.T) {
		client := &fakeSessionServiceClient{
			startSessionFunc: func(context.Context, *pb.StartSessionRequest) (*pb.StartSessionResponse, error) {
				t.Errorf("StartSession must not be called")
				return &pb.StartSessionResponse{}, nil
			},
		}
		res := callAgentTool(t, client, "start_session", map[string]any{
			"agent_id":          "agent-1",
			"response_override": map[string]any{"mode": "disable"},
		})
		require.True(t, res.IsError, "%+v", res.Content)
		assert.Contains(t, toolResultText(t, res), "requires first_turn")
		assert.Empty(t, client.calls)
	})

	t.Run("omitted override stays nil on first SendTurn", func(t *testing.T) {
		var turnReq *pb.SendTurnRequest
		client := &fakeSessionServiceClient{
			startSessionFunc: func(context.Context, *pb.StartSessionRequest) (*pb.StartSessionResponse, error) {
				return &pb.StartSessionResponse{Session: &pb.Session{SessionId: "sess-child"}}, nil
			},
			sendTurnFunc: func(_ context.Context, in *pb.SendTurnRequest) (*pb.SendTurnResponse, error) {
				turnReq = in
				return &pb.SendTurnResponse{Session: &pb.Session{SessionId: "sess-child"}}, nil
			},
		}
		res := callAgentTool(t, client, "start_session", map[string]any{
			"agent_id":   "agent-1",
			"first_turn": "hi",
		})
		require.False(t, res.IsError, "%+v", res.Content)
		require.NotNil(t, turnReq)
		assert.Nil(t, turnReq.GetResponseOverride())
	})
}

func TestReadTranscript_SurfacesTypedResponseProgressAndOutcome(t *testing.T) {
	client := &fakeSessionServiceClient{
		readTranscriptFunc: func(context.Context, *pb.ReadTranscriptRequest) (*pb.ReadTranscriptResponse, error) {
			return &pb.ReadTranscriptResponse{
				Events: []*pb.TranscriptEvent{
					{
						EventId: "ev-1", Seq: 1, Turn: 2, Type: "assistant_message",
						Payload: []byte(`{"role":"assistant","content":"hello"}`),
					},
					{
						EventId: "ev-2", Seq: 2, Turn: 3, Type: "response_progress:2",
						Payload:          []byte(`{"attempt":2,"attempt_limit":3}`),
						ResponseProgress: &pb.ResponseProgress{Attempt: 2, AttemptLimit: 3},
					},
					{
						EventId: "ev-3", Seq: 3, Turn: 4, Type: "assistant_message",
						Payload:         []byte(`{"role":"assistant","content":"{\"ok\":true}","response_outcome":{"accepted_json":"{\"ok\":true}"}}`),
						ResponseOutcome: &pb.ResponseOutcome{Outcome: &pb.ResponseOutcome_AcceptedJson{AcceptedJson: `{"ok":true}`}},
					},
					{
						EventId: "ev-4", Seq: 4, Turn: 5, Type: "response_outcome",
						Payload: []byte(`{"failure":{"code":"response_validation_exhausted","attempts_used":3,"attempt_limit":3,"path":"root","reason":"malformed json"}}`),
						ResponseOutcome: &pb.ResponseOutcome{Outcome: &pb.ResponseOutcome_Failure{Failure: &pb.ResponseFailure{
							Code: "response_validation_exhausted", AttemptsUsed: 3, AttemptLimit: 3, Path: "root", Reason: "malformed json",
						}}},
					},
				},
				NextFromSeq: 5,
			}, nil
		},
	}

	_, out, err := (&readTranscriptTool{client: client}).call(context.Background(), nil, ReadTranscriptInput{SessionID: "sess-1"})
	require.NoError(t, err)
	require.Len(t, out.Events, 4)

	assert.Nil(t, out.Events[0].ResponseProgress)
	assert.Nil(t, out.Events[0].ResponseOutcome)

	require.NotNil(t, out.Events[1].ResponseProgress)
	assert.Equal(t, int32(2), out.Events[1].ResponseProgress.Attempt)
	assert.Equal(t, int32(3), out.Events[1].ResponseProgress.AttemptLimit)

	require.NotNil(t, out.Events[2].ResponseOutcome)
	require.NotNil(t, out.Events[2].ResponseOutcome.AcceptedJSON)
	assert.Equal(t, `{"ok":true}`, *out.Events[2].ResponseOutcome.AcceptedJSON)
	assert.Nil(t, out.Events[2].ResponseOutcome.Failure)

	require.NotNil(t, out.Events[3].ResponseOutcome)
	assert.Nil(t, out.Events[3].ResponseOutcome.AcceptedJSON)
	require.NotNil(t, out.Events[3].ResponseOutcome.Failure)
	assert.Equal(t, &turnResponseFailureOutput{
		Code: "response_validation_exhausted", AttemptsUsed: 3, AttemptLimit: 3, Path: "root", Reason: "malformed json",
	}, out.Events[3].ResponseOutcome.Failure)

	// The structured result JSON uses the documented snake_case field names.
	raw, err := json.Marshal(out)
	require.NoError(t, err)
	var decoded map[string]any
	require.NoError(t, json.Unmarshal(raw, &decoded))
	eventsAny := decoded["events"].([]any)
	ev1 := eventsAny[1].(map[string]any)
	progress := ev1["response_progress"].(map[string]any)
	assert.Equal(t, float64(2), progress["attempt"])
	assert.Equal(t, float64(3), progress["attempt_limit"])
}

func TestTurnResponse_ChildOverrideExhaustedThenInheritedSuccess(t *testing.T) {
	exhausted := &pb.ResponseOutcome{Outcome: &pb.ResponseOutcome_Failure{Failure: &pb.ResponseFailure{
		Code: "response_validation_exhausted", AttemptsUsed: 1, AttemptLimit: 1, Path: "root", Reason: "malformed json",
	}}}
	accepted := &pb.ResponseOutcome{Outcome: &pb.ResponseOutcome_AcceptedJson{AcceptedJson: `{"answer":"ok"}`}}

	var sendReqs []*pb.SendTurnRequest
	sendCall := 0
	client := &fakeSessionServiceClient{
		startSessionFunc: func(context.Context, *pb.StartSessionRequest) (*pb.StartSessionResponse, error) {
			return &pb.StartSessionResponse{Session: &pb.Session{SessionId: "sess-child", State: pb.SessionState_SESSION_STATE_RUNNING}}, nil
		},
		sendTurnFunc: func(_ context.Context, in *pb.SendTurnRequest) (*pb.SendTurnResponse, error) {
			sendReqs = append(sendReqs, in)
			sendCall++
			if sendCall == 1 {
				return &pb.SendTurnResponse{
					Session:         &pb.Session{SessionId: in.GetSessionId(), State: pb.SessionState_SESSION_STATE_AWAITING_INPUT},
					Turn:            1,
					ResponseOutcome: exhausted,
				}, nil
			}
			return &pb.SendTurnResponse{
				Session:         &pb.Session{SessionId: in.GetSessionId(), State: pb.SessionState_SESSION_STATE_AWAITING_INPUT},
				Turn:            2,
				ResponseOutcome: accepted,
			}, nil
		},
	}

	startRes := callAgentTool(t, client, "start_session", map[string]any{
		"agent_id":   "agent-child",
		"first_turn": "answer",
		"response_override": map[string]any{
			"mode":          "replace",
			"schema":        map[string]any{"root": map[string]any{"type": "string"}},
			"attempt_limit": 1,
		},
	})
	startOut := structuredAgentResult[StartSessionOutput](t, startRes)
	require.NotNil(t, startOut.ResponseOutcome)
	require.NotNil(t, startOut.ResponseOutcome.Failure)
	assert.Equal(t, "response_validation_exhausted", startOut.ResponseOutcome.Failure.Code)
	assert.Equal(t, int32(1), startOut.ResponseOutcome.Failure.AttemptsUsed)
	assert.Equal(t, int32(1), startOut.ResponseOutcome.Failure.AttemptLimit)
	assert.Equal(t, "root", startOut.ResponseOutcome.Failure.Path)
	assert.Equal(t, "malformed json", startOut.ResponseOutcome.Failure.Reason)
	assert.Nil(t, startOut.ResponseOutcome.AcceptedJSON)

	nextRes := callAgentTool(t, client, "send_turn", map[string]any{
		"session_id": startOut.SessionID,
		"input":      "second",
	})
	nextOut := structuredAgentResult[SendTurnOutput](t, nextRes)
	require.Len(t, sendReqs, 2)
	require.NotNil(t, sendReqs[0].GetResponseOverride())
	assert.Equal(t, pb.TurnResponseMode_TURN_RESPONSE_MODE_REPLACE, sendReqs[0].GetResponseOverride().GetMode())
	assert.Equal(t, int32(1), sendReqs[0].GetResponseOverride().GetAttemptLimit())
	assert.Equal(t, "sess-child", sendReqs[1].GetSessionId())
	assert.Equal(t, "second", sendReqs[1].GetInput())
	assert.Nil(t, sendReqs[1].GetResponseOverride(), "next turn must inherit the pinned contract by omission")
	assert.Equal(t, int32(2), nextOut.Turn)
	require.NotNil(t, nextOut.ResponseOutcome)
	require.NotNil(t, nextOut.ResponseOutcome.AcceptedJSON)
	assert.Equal(t, `{"answer":"ok"}`, *nextOut.ResponseOutcome.AcceptedJSON)
	assert.Nil(t, nextOut.ResponseOutcome.Failure)
}

func TestTurnResponse_ConsumerAndParentCallerParity(t *testing.T) {
	rawOverride := `{"mode":"replace","schema":{"root":{"type":"object","fields":[{"name":"answer","type":"string","required":true}]}},"attempt_limit":5}`
	var parsed turnResponseOverride
	require.NoError(t, json.Unmarshal([]byte(rawOverride), &parsed))
	expected, err := parsed.validatedProto()
	require.NoError(t, err)
	argsOverride := rawJSONArg(t, rawOverride)

	scriptedOutcome := &pb.ResponseOutcome{Outcome: &pb.ResponseOutcome_Failure{Failure: &pb.ResponseFailure{
		Code: "response_validation_exhausted", AttemptsUsed: 1, AttemptLimit: 5, Path: "root", Reason: "malformed json",
	}}}

	var consumerReq *pb.SendTurnRequest
	consumerClient := &fakeSessionServiceClient{
		sendTurnFunc: func(_ context.Context, in *pb.SendTurnRequest) (*pb.SendTurnResponse, error) {
			consumerReq = in
			return &pb.SendTurnResponse{
				Session:         &pb.Session{SessionId: in.GetSessionId(), State: pb.SessionState_SESSION_STATE_AWAITING_INPUT},
				Turn:            3,
				ResponseOutcome: scriptedOutcome,
			}, nil
		},
	}
	consumerRes := callAgentTool(t, consumerClient, "send_turn", map[string]any{
		"session_id":        "sess-1",
		"input":             "answer",
		"response_override": argsOverride,
	})
	consumerOut := structuredAgentResult[SendTurnOutput](t, consumerRes)

	var parentReq *pb.SendTurnRequest
	parentClient := &fakeSessionServiceClient{
		startSessionFunc: func(context.Context, *pb.StartSessionRequest) (*pb.StartSessionResponse, error) {
			return &pb.StartSessionResponse{Session: &pb.Session{SessionId: "sess-child", State: pb.SessionState_SESSION_STATE_RUNNING}}, nil
		},
		sendTurnFunc: func(_ context.Context, in *pb.SendTurnRequest) (*pb.SendTurnResponse, error) {
			parentReq = in
			return &pb.SendTurnResponse{
				Session:         &pb.Session{SessionId: in.GetSessionId(), State: pb.SessionState_SESSION_STATE_AWAITING_INPUT},
				Turn:            3,
				ResponseOutcome: scriptedOutcome,
			}, nil
		},
	}
	parentRes := callAgentTool(t, parentClient, "start_session", map[string]any{
		"agent_id":          "agent-1",
		"first_turn":        "answer",
		"response_override": argsOverride,
	})
	parentOut := structuredAgentResult[StartSessionOutput](t, parentRes)

	require.NotNil(t, consumerReq)
	require.NotNil(t, parentReq)
	assert.True(t, proto.Equal(expected, consumerReq.GetResponseOverride()), "consumer got %v", consumerReq.GetResponseOverride())
	assert.True(t, proto.Equal(expected, parentReq.GetResponseOverride()), "parent got %v", parentReq.GetResponseOverride())
	assert.True(t, proto.Equal(consumerReq.GetResponseOverride(), parentReq.GetResponseOverride()), "identical inputs must forward identical overrides")
	assert.Equal(t, consumerReq.GetInput(), parentReq.GetInput())
	assert.Equal(t, int32(3), consumerOut.Turn)
	assert.Equal(t, consumerOut.Turn, parentOut.Turn)
	assert.Equal(t, consumerOut.ResponseOutcome, parentOut.ResponseOutcome)
	require.NotNil(t, consumerOut.ResponseOutcome)
	require.NotNil(t, consumerOut.ResponseOutcome.Failure)
	assert.Equal(t, &turnResponseFailureOutput{
		Code: "response_validation_exhausted", AttemptsUsed: 1, AttemptLimit: 5, Path: "root", Reason: "malformed json",
	}, consumerOut.ResponseOutcome.Failure)
}

func TestStartSession_ResponseOverrideDoesNotPersistIntoLaterTurn(t *testing.T) {
	var sendReqs []*pb.SendTurnRequest
	client := &fakeSessionServiceClient{
		startSessionFunc: func(context.Context, *pb.StartSessionRequest) (*pb.StartSessionResponse, error) {
			return &pb.StartSessionResponse{Session: &pb.Session{SessionId: "sess-child", State: pb.SessionState_SESSION_STATE_RUNNING}}, nil
		},
		sendTurnFunc: func(_ context.Context, in *pb.SendTurnRequest) (*pb.SendTurnResponse, error) {
			sendReqs = append(sendReqs, in)
			return &pb.SendTurnResponse{
				Session: &pb.Session{SessionId: in.GetSessionId(), State: pb.SessionState_SESSION_STATE_AWAITING_INPUT},
				Turn:    int32(len(sendReqs)),
			}, nil
		},
	}

	startRes := callAgentTool(t, client, "start_session", map[string]any{
		"agent_id":   "agent-1",
		"first_turn": "first",
		"response_override": map[string]any{
			"mode":          "replace",
			"schema":        map[string]any{"root": map[string]any{"type": "string"}},
			"attempt_limit": 9,
		},
	})
	startOut := structuredAgentResult[StartSessionOutput](t, startRes)
	require.Len(t, sendReqs, 1)
	require.NotNil(t, sendReqs[0].GetResponseOverride())
	assert.Equal(t, pb.TurnResponseMode_TURN_RESPONSE_MODE_REPLACE, sendReqs[0].GetResponseOverride().GetMode())
	assert.Equal(t, int32(9), sendReqs[0].GetResponseOverride().GetAttemptLimit())

	laterRes := callAgentTool(t, client, "send_turn", map[string]any{
		"session_id": startOut.SessionID,
		"input":      "second",
	})
	laterOut := structuredAgentResult[SendTurnOutput](t, laterRes)
	require.Len(t, sendReqs, 2)
	assert.Nil(t, sendReqs[1].GetResponseOverride(), "a later turn must not inherit the start_session override")
	assert.Equal(t, int32(2), laterOut.Turn)
	assert.Nil(t, laterOut.ResponseOutcome)

	inheritRes := callAgentTool(t, client, "send_turn", map[string]any{
		"session_id":        startOut.SessionID,
		"input":             "third",
		"response_override": map[string]any{"mode": "inherit"},
	})
	_ = structuredAgentResult[SendTurnOutput](t, inheritRes)
	require.Len(t, sendReqs, 3)
	require.NotNil(t, sendReqs[2].GetResponseOverride())
	assert.Equal(t, pb.TurnResponseMode_TURN_RESPONSE_MODE_INHERIT, sendReqs[2].GetResponseOverride().GetMode())
	assert.Nil(t, sendReqs[2].GetResponseOverride().GetSchema())
	assert.Nil(t, sendReqs[2].GetResponseOverride().AttemptLimit)
}
