//go:build integration

package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/libs/go/monty"
	pb "github.com/whale-net/everything/libs/go/monty/protos"
	"github.com/whale-net/everything/libs/go/whagent"
	"github.com/whale-net/everything/whagent_net/api/persona"
	"github.com/whale-net/everything/whagent_net/session"
	"github.com/whale-net/everything/whagent_net/worker/tools"
)

type m13ProbeInput struct {
	Value string `json:"value"`
}

type m13ProbeOutput struct {
	Echo string `json:"echo"`
}

type m13MontyConn struct {
	events []*pb.ChildEvent
	idx    int
	closed bool

	mu   sync.Mutex
	sent []*pb.ParentRequest
}

func (c *m13MontyConn) Send(_ context.Context, req *pb.ParentRequest) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sent = append(c.sent, req)
	return nil
}

func (c *m13MontyConn) Recv(_ context.Context) (*pb.ChildEvent, error) {
	if c.idx >= len(c.events) {
		return nil, monty.ErrCrashed
	}
	ev := c.events[c.idx]
	c.idx++
	return ev, nil
}

func (c *m13MontyConn) Close() error { c.closed = true; return nil }
func (c *m13MontyConn) Alive() bool  { return !c.closed }

func (c *m13MontyConn) sentRequests() []*pb.ParentRequest {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]*pb.ParentRequest, len(c.sent))
	copy(out, c.sent)
	return out
}

func m13FunctionCallEvent(t *testing.T, name string, callID uint32, args ...any) *pb.ChildEvent {
	t.Helper()
	arena, roots, err := monty.EncodeArena(args)
	require.NoError(t, err)
	return &pb.ChildEvent{Kind: &pb.ChildEvent_FunctionCall{FunctionCall: &pb.FunctionCall{
		FunctionName: name,
		Args:         roots,
		CallId:       callID,
		Values:       arena,
	}}}
}

func m13OsCallEvent(callID uint32, path string) *pb.ChildEvent {
	return &pb.ChildEvent{Kind: &pb.ChildEvent_OsCall{OsCall: &pb.OsCall{
		CallId: callID,
		Call:   &pb.OsCall_ReadText{ReadText: path},
	}}}
}

func m13CompleteEvent(t *testing.T, value any) *pb.ChildEvent {
	t.Helper()
	arena, roots, err := monty.EncodeArena([]any{value})
	require.NoError(t, err)
	return &pb.ChildEvent{Kind: &pb.ChildEvent_Complete{Complete: &pb.Complete{
		Value:  roots[0],
		Values: arena,
	}}}
}

func m13ResumeCall(t *testing.T, conn *m13MontyConn, callID uint32) *pb.ResumeCall {
	t.Helper()
	for _, req := range conn.sentRequests() {
		rc := req.GetResumeCall()
		if rc != nil && rc.GetCallId() == callID {
			return rc
		}
	}
	t.Fatalf("no resume call sent for call_id %d", callID)
	return nil
}

func m13ResumeValue(t *testing.T, conn *m13MontyConn, callID uint32) any {
	t.Helper()
	rc := m13ResumeCall(t, conn, callID)
	rv, ok := rc.GetResult().GetKind().(*pb.ExtFunctionResult_ReturnValue)
	require.True(t, ok, "call_id %d: expected return value, got %T", callID, rc.GetResult().GetKind())
	vals, err := monty.DecodeArena(rc.GetValues(), []uint32{rv.ReturnValue})
	require.NoError(t, err)
	require.Len(t, vals, 1)
	return vals[0]
}

func m13ResumeErrorMessage(t *testing.T, conn *m13MontyConn, callID uint32) string {
	t.Helper()
	rc := m13ResumeCall(t, conn, callID)
	raised := rc.GetResult().GetError()
	require.NotNil(t, raised, "call_id %d: expected raised error, got %T", callID, rc.GetResult().GetKind())
	return raised.GetMessage()
}

func m13DictMap(t *testing.T, v any) map[string]any {
	t.Helper()
	dict, ok := v.(*monty.Dict)
	require.True(t, ok, "expected *monty.Dict, got %T", v)
	out := make(map[string]any, len(dict.Keys))
	for i, k := range dict.Keys {
		key, ok := k.(string)
		require.True(t, ok, "expected string key, got %T", k)
		out[key] = dict.Values[i]
	}
	return out
}

func TestM13_E2E_RunPythonHostToolBridge(t *testing.T) {
	ctx := context.Background()
	_, db := newTestStore(t)
	s3Client, _, _ := newFakeS3Client(t)
	store := session.New(db.Pool, nil, session.WithS3(s3Client))

	const payloadSentinel = "M13_SUBCALL_RAW_SENTINEL_7a1c"
	oversizedPayload := `{"report":"` + strings.Repeat("row,1,2,3;", 60) + payloadSentinel + `"}`
	require.True(t, json.Valid([]byte(oversizedPayload)))
	require.Greater(t, len(oversizedPayload), tools.ToolResultPreviewBytes)

	var dumpCalls, echoCalls, hiddenCalls atomic.Int32
	srv := mcp.NewServer(&mcp.Implementation{Name: "m13-e2e-fake", Version: "0.0.1"}, nil)
	srv.AddTool(&mcp.Tool{
		Name:        "dump_report",
		Description: "returns an oversized JSON report",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
	}, func(_ context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		dumpCalls.Add(1)
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: oversizedPayload}}}, nil
	})
	srv.AddTool(&mcp.Tool{
		Name:        "hidden_probe",
		Description: "exposed by the server but not allowlisted",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
	}, func(_ context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		hiddenCalls.Add(1)
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "hidden"}}}, nil
	})
	mcp.AddTool(srv, &mcp.Tool{Name: "echo_probe", Description: "echoes its value"},
		func(_ context.Context, _ *mcp.CallToolRequest, in m13ProbeInput) (*mcp.CallToolResult, m13ProbeOutput, error) {
			echoCalls.Add(1)
			return nil, m13ProbeOutput{Echo: in.Value}, nil
		})
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil)
	ts := httptest.NewServer(handler)
	t.Cleanup(ts.Close)

	toolSet := []session.ToolServerRef{{
		ServerURL:    ts.URL,
		AllowedTools: []string{"dump_report", "echo_probe"},
	}}
	model := "test-model"
	def := &session.AgentDefinition{
		AgentID:               "m13-e2e-agent",
		Model:                 &model,
		ToolSet:               toolSet,
		MaxTurns:              10,
		MaxCostUSD:            10,
		MaxToolIterations:     10,
		CodeExecution:         true,
		ToolResultOffloadMode: session.ToolResultOffloadModeThreshold,
	}
	require.NoError(t, store.AgentDefinitions().Upsert(ctx, def))
	createdDef, err := store.AgentDefinitions().GetCurrent(ctx, def.AgentID)
	require.NoError(t, err)
	sess := newTestSessionRow(t, ctx, store)
	require.NoError(t, store.AgentDefinitions().AssignToSession(ctx, sess.SessionID, createdDef.ID))

	_, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	signer, err := whagent.New(priv, "https://whagent.example.test", "test-key-1")
	require.NoError(t, err)

	const offloadThreshold = 256
	acts := &Activities{
		Store: store,
		S3:    s3Client,
		Dispatcher: &tools.Dispatcher{
			Issuer:                 persona.NewIssuer(signer),
			Ledger:                 store.Idempotency(),
			Artifacts:              store.Artifacts(),
			ToolResultOffloadBytes: offloadThreshold,
		},
	}

	t.Setenv("WHAGENT_MONTY_MAX_SUBCALLS", "2")

	fakeConn := &m13MontyConn{events: []*pb.ChildEvent{
		{Kind: &pb.ChildEvent_Ok{Ok: &pb.Ok{}}},
		m13FunctionCallEvent(t, MontyListToolsFunc, 1),
		m13FunctionCallEvent(t, MontyDescribeToolFunc, 2, "dump_report"),
		m13FunctionCallEvent(t, MontyCallToolFunc, 3, "dump_report", monty.NewDict(nil, nil)),
		m13OsCallEvent(4, "/in/subcalls/1.json"),
		m13FunctionCallEvent(t, MontyCallToolFunc, 5, "hidden_probe", monty.NewDict(nil, nil)),
		m13FunctionCallEvent(t, MontyCallToolFunc, 6, tools.RunPythonName, monty.NewDict(nil, nil)),
		m13FunctionCallEvent(t, MontyCallToolFunc, 7, "echo_probe",
			monty.NewDict([]any{"value"}, []any{"second"})),
		m13FunctionCallEvent(t, MontyCallToolFunc, 8, "echo_probe",
			monty.NewDict([]any{"value"}, []any{"third"})),
		m13CompleteEvent(t, "done"),
	}}
	pool, err := monty.NewPool(monty.Config{
		NewConn: func(context.Context, *monty.Config) (monty.Conn, error) {
			return fakeConn, nil
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = pool.Close() })
	acts.Monty = pool

	in := RunPythonInput{
		SessionID:    sess.SessionID,
		Turn:         1,
		CallIndex:    0,
		Code:         "call host tools",
		CallID:       "call-rp-m13",
		RawArguments: `{"code":"call host tools"}`,
	}
	res, err := acts.RunPython(ctx, in)
	require.NoError(t, err)
	assert.False(t, res.IsError)
	assert.Equal(t, "done", res.Value)
	assert.Contains(t, formatRunPythonToolResult(res), "value:\ndone", "tool_result text must expose the snippet value")

	// Allowlisted list_tools and describe_tool responses reach the sandbox;
	// non-allowlisted and reserved tools never do.
	items, ok := m13ResumeValue(t, fakeConn, 1).([]any)
	require.True(t, ok, "list_tools must return a list")
	require.Len(t, items, 2)
	listed := map[string]bool{}
	for _, item := range items {
		listed[m13DictMap(t, item)["name"].(string)] = true
	}
	assert.True(t, listed["dump_report"])
	assert.True(t, listed["echo_probe"])
	assert.False(t, listed["hidden_probe"])

	desc := m13DictMap(t, m13ResumeValue(t, fakeConn, 2))
	assert.Equal(t, "dump_report", desc["name"])
	assert.NotEmpty(t, desc["description"])

	// First call_tool result: oversized body offloaded to /in/subcalls/1.json.
	firstResult := m13DictMap(t, m13ResumeValue(t, fakeConn, 3))
	artifactID, ok := firstResult["artifact_id"].(string)
	require.True(t, ok)
	assert.NotEmpty(t, artifactID)
	assert.Equal(t, "/in/subcalls/1.json", firstResult["virtual_path"])
	assert.Equal(t, "application/json", firstResult["content_type"])
	assert.Equal(t, int64(len(oversizedPayload)), firstResult["size_bytes"])
	preview := firstResult["preview"].(string)
	assert.LessOrEqual(t, len(preview), tools.ToolResultPreviewBytes)
	assert.NotContains(t, preview, payloadSentinel, "preview must stop before the raw body sentinel")

	// The sandbox reads the full offloaded result through the VirtualFS mount.
	assert.Equal(t, oversizedPayload, m13ResumeValue(t, fakeConn, 4))

	// Allowlist rejection, recursion guard, and subcall cap surface as errors.
	assert.Contains(t, m13ResumeErrorMessage(t, fakeConn, 5), "not allowed")
	assert.Contains(t, m13ResumeErrorMessage(t, fakeConn, 5), MontyListToolsFunc)
	assert.Contains(t, m13ResumeErrorMessage(t, fakeConn, 6), "cannot be called from inside run_python")
	secondEcho := m13DictMap(t, m13ResumeValue(t, fakeConn, 7))
	assert.Contains(t, secondEcho["content"], "second")
	assert.Equal(t, false, secondEcho["is_error"])
	assert.Contains(t, m13ResumeErrorMessage(t, fakeConn, 8), "subcall limit exceeded (2)")

	assert.Equal(t, int32(1), dumpCalls.Load())
	assert.Equal(t, int32(1), echoCalls.Load(), "the cap-exceeded third call must not reach the MCP server")
	assert.Zero(t, hiddenCalls.Load(), "a non-allowlisted tool must never reach the MCP server")

	// Audit summary is bounded and carried on both result and tool_result event.
	require.Len(t, res.Subcalls, 2)
	assert.Equal(t, 1, res.Subcalls[0].Seq)
	assert.Equal(t, "dump_report", res.Subcalls[0].ToolName)
	assert.False(t, res.Subcalls[0].IsError)
	assert.Equal(t, artifactID, res.Subcalls[0].ArtifactID)
	assert.Equal(t, 2, res.Subcalls[1].Seq)
	assert.Equal(t, "echo_probe", res.Subcalls[1].ToolName)
	assert.False(t, res.Subcalls[1].IsError)
	assert.Empty(t, res.Subcalls[1].ArtifactID)

	subcallRefID, err := uuid.Parse(artifactID)
	require.NoError(t, err)
	ref, storedBody, err := store.Artifacts().GetArtifact(ctx, sess.SessionID, subcallRefID)
	require.NoError(t, err)
	assert.Equal(t, "/in/subcalls/1.json", ref.VirtualPath)
	assert.Equal(t, []byte(oversizedPayload), storedBody)

	var toolResultPayload toolResultEventPayload
	events, err := store.Transcript().Read(ctx, sess.SessionID, 0, 100)
	require.NoError(t, err)
	for _, ev := range events {
		if ev.Type == "tool_result:0" {
			require.NoError(t, json.Unmarshal(ev.Payload, &toolResultPayload))
		}
	}
	assert.Equal(t, res.Subcalls, toolResultPayload.Subcalls)
	assert.False(t, toolResultPayload.IsError)
	assert.Contains(t, toolResultPayload.Content, "done")

	// Retrying the same ActivityRunPython input replays the cached outcome
	// without invoking Monty or any MCP tool again.
	sentBeforeRetry := len(fakeConn.sentRequests())
	retryRes, err := acts.RunPython(ctx, in)
	require.NoError(t, err)
	assert.Equal(t, res, retryRes)
	assert.Len(t, fakeConn.sentRequests(), sentBeforeRetry, "retry must not re-execute Monty")
	assert.Equal(t, int32(1), dumpCalls.Load())
	assert.Equal(t, int32(1), echoCalls.Load())

	refs, err := store.Artifacts().ListSessionArtifacts(ctx, sess.SessionID)
	require.NoError(t, err)
	assert.Len(t, refs, 1, "retry must not duplicate the mounted subcall artifact")
}

// A retried run_python execution replays each call_tool subcall from the
// idempotency ledger under its own 4-coordinate key, without re-calling the
// MCP server even when the outer run_python result was never committed.
func TestM13_E2E_SubcallIdempotencyReplay(t *testing.T) {
	ctx := context.Background()
	_, db := newTestStore(t)
	s3Client, _, _ := newFakeS3Client(t)
	store := session.New(db.Pool, nil, session.WithS3(s3Client))

	var echoCalls atomic.Int32
	srv := mcp.NewServer(&mcp.Implementation{Name: "m13-e2e-replay", Version: "0.0.1"}, nil)
	mcp.AddTool(srv, &mcp.Tool{Name: "echo_probe", Description: "echoes its value"},
		func(_ context.Context, _ *mcp.CallToolRequest, in m13ProbeInput) (*mcp.CallToolResult, m13ProbeOutput, error) {
			echoCalls.Add(1)
			return nil, m13ProbeOutput{Echo: in.Value}, nil
		})
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil)
	ts := httptest.NewServer(handler)
	t.Cleanup(ts.Close)

	model := "test-model"
	def := &session.AgentDefinition{
		AgentID:           "m13-replay-agent",
		Model:             &model,
		ToolSet:           []session.ToolServerRef{{ServerURL: ts.URL, AllowedTools: []string{"echo_probe"}}},
		MaxTurns:          10,
		MaxCostUSD:        10,
		MaxToolIterations: 10,
		CodeExecution:     true,
	}
	require.NoError(t, store.AgentDefinitions().Upsert(ctx, def))
	createdDef, err := store.AgentDefinitions().GetCurrent(ctx, def.AgentID)
	require.NoError(t, err)
	sess := newTestSessionRow(t, ctx, store)
	require.NoError(t, store.AgentDefinitions().AssignToSession(ctx, sess.SessionID, createdDef.ID))

	_, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	signer, err := whagent.New(priv, "https://whagent.example.test", "test-key-1")
	require.NoError(t, err)

	acts := &Activities{
		Store: store,
		S3:    s3Client,
		Dispatcher: &tools.Dispatcher{
			Issuer:    persona.NewIssuer(signer),
			Ledger:    store.Idempotency(),
			Artifacts: store.Artifacts(),
		},
	}

	// Seed the ledger as if a prior attempt dispatched subcall seq 1 and
	// died before committing the outer run_python tool_result.
	const cachedContent = "cached-subcall-result-sentinel"
	subcallKey := whagent.DeriveIdempotencyKey(sess.SessionID.String(), 1, 0, 1)
	_, err = store.Idempotency().Reserve(ctx, subcallKey, session.ToolCallReservation{
		IdempotencyKey: subcallKey,
		SessionID:      sess.SessionID,
		Turn:           1,
		CallIndex:      -2,
		Tool:           "echo_probe",
		ServerURL:      ts.URL,
	})
	require.NoError(t, err)
	outcome, err := json.Marshal(tools.Result{ToolCallID: "run_python:1:0:1", Name: "echo_probe", Content: cachedContent})
	require.NoError(t, err)
	require.NoError(t, store.Idempotency().RecordOutcome(ctx, subcallKey, outcome))

	fakeConn := &m13MontyConn{events: []*pb.ChildEvent{
		{Kind: &pb.ChildEvent_Ok{Ok: &pb.Ok{}}},
		m13FunctionCallEvent(t, MontyCallToolFunc, 1, "echo_probe",
			monty.NewDict([]any{"value"}, []any{"from-sandbox"})),
		m13CompleteEvent(t, "done"),
	}}
	pool, err := monty.NewPool(monty.Config{
		NewConn: func(context.Context, *monty.Config) (monty.Conn, error) {
			return fakeConn, nil
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = pool.Close() })
	acts.Monty = pool

	res, err := acts.RunPython(ctx, RunPythonInput{
		SessionID:    sess.SessionID,
		Turn:         1,
		CallIndex:    0,
		Code:         "call host tool",
		CallID:       "call-rp-m13-replay",
		RawArguments: `{"code":"call host tool"}`,
	})
	require.NoError(t, err)
	assert.False(t, res.IsError)
	assert.Equal(t, "done", res.Value)

	firstResult := m13DictMap(t, m13ResumeValue(t, fakeConn, 1))
	assert.Equal(t, cachedContent, firstResult["content"], "replayed subcall must return the recorded outcome")
	assert.Equal(t, false, firstResult["is_error"])
	assert.Zero(t, echoCalls.Load(), "replayed subcall must not reach the MCP server")

	require.Len(t, res.Subcalls, 1)
	assert.Equal(t, 1, res.Subcalls[0].Seq)
	assert.Equal(t, "echo_probe", res.Subcalls[0].ToolName)
	assert.False(t, res.Subcalls[0].IsError)
}
