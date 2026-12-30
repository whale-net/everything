//go:build integration

package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"

	"github.com/whale-net/everything/libs/go/monty"
	pb "github.com/whale-net/everything/libs/go/monty/protos"
	"github.com/whale-net/everything/libs/go/whagent"
	"github.com/whale-net/everything/whagent_net/api/persona"
	"github.com/whale-net/everything/whagent_net/llm"
	"github.com/whale-net/everything/whagent_net/session"
	"github.com/whale-net/everything/whagent_net/worker/tools"
)

type m11BoundaryRecorder struct {
	mu      sync.Mutex
	entries []string
}

func (r *m11BoundaryRecorder) record(name, dir string, v any) {
	raw, err := json.Marshal(v)
	if err != nil {
		raw = []byte(fmt.Sprintf("<marshal error: %v>", err))
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.entries = append(r.entries, fmt.Sprintf("%s.%s=%s", name, dir, string(raw)))
}

func (r *m11BoundaryRecorder) all() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.Join(r.entries, "\n")
}

// m11MontyConn reads the staged tool result from /in/..., asserts its contents
// via ResumeOsCall sent back by monty.VirtualFS, writes a derived file under
// /out/..., and completes with a small summary value.
type m11MontyConn struct {
	inPath       string
	outPath      string
	outData      string
	step         int
	closed       bool
	mu           sync.Mutex
	readBackText string
}

func (c *m11MontyConn) Send(_ context.Context, req *pb.ParentRequest) error {
	if req == nil {
		return nil
	}
	if resume := req.GetResumeCall(); resume != nil && resume.GetCallId() == 1 {
		if res := resume.GetResult(); res != nil {
			if rv, ok := res.GetKind().(*pb.ExtFunctionResult_ReturnValue); ok {
				vals, err := monty.DecodeArena(resume.GetValues(), []uint32{rv.ReturnValue})
				if err == nil && len(vals) == 1 {
					if s, ok := vals[0].(string); ok {
						c.mu.Lock()
						c.readBackText = s
						c.mu.Unlock()
					}
				}
			}
		}
	}
	return nil
}

func (c *m11MontyConn) Recv(_ context.Context) (*pb.ChildEvent, error) {
	c.step++
	switch c.step {
	case 1:
		return &pb.ChildEvent{Kind: &pb.ChildEvent_Ok{Ok: &pb.Ok{}}}, nil
	case 2:
		return &pb.ChildEvent{Kind: &pb.ChildEvent_OsCall{OsCall: &pb.OsCall{
			CallId: 1,
			Call:   &pb.OsCall_ReadText{ReadText: c.inPath},
		}}}, nil
	case 3:
		return &pb.ChildEvent{Kind: &pb.ChildEvent_OsCall{OsCall: &pb.OsCall{
			CallId: 2,
			Call:   &pb.OsCall_WriteText{WriteText: &pb.OsCall_TextWrite{Path: c.outPath, Data: c.outData}},
		}}}, nil
	case 4:
		return &pb.ChildEvent{Kind: &pb.ChildEvent_Print{Print: &pb.Print{
			Segments: []*pb.PrintSegment{{Stream: pb.PrintStream_PRINT_STREAM_STDOUT, Text: "derived written\n"}},
		}}}, nil
	case 5:
		valArena, valRoots, err := monty.EncodeArena([]any{"done"})
		if err != nil {
			return nil, err
		}
		return &pb.ChildEvent{Kind: &pb.ChildEvent_Complete{Complete: &pb.Complete{
			Value:  valRoots[0],
			Values: valArena,
		}}}, nil
	default:
		return nil, monty.ErrCrashed
	}
}

func (c *m11MontyConn) Close() error { c.closed = true; return nil }
func (c *m11MontyConn) Alive() bool  { return !c.closed }

func newM11OversizedToolServer(t *testing.T, payload string) string {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "m11-e2e-fake", Version: "0.0.1"}, nil)
	srv.AddTool(&mcp.Tool{
		Name:        "dump_report",
		Description: "Returns a large report body",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
	}, func(_ context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: payload}},
		}, nil
	})
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil)
	ts := httptest.NewServer(handler)
	t.Cleanup(ts.Close)
	return ts.URL
}

func TestM11_E2E_OffloadRunPythonAndReferenceOnlyWorkflowHistory(t *testing.T) {
	ctx := context.Background()
	_, db := newTestStore(t)
	s3Client, _, _ := newFakeS3Client(t)
	store := session.New(db.Pool, nil, session.WithS3(s3Client))

	const inputSentinel = "M11_RAW_INPUT_SENTINEL_9f3c2a"
	const outputSentinel = "M11_RAW_OUTPUT_SENTINEL_4b8e1d"

	// Place the sentinel after ToolResultPreviewBytes and exceed DefaultToolResultOffloadBytes.
	oversizedPayload := strings.Repeat("header-line\n", 100) +
		inputSentinel + "\n" +
		strings.Repeat("payload-row,1,2,3\n", 1300)
	require.Greater(t, len(oversizedPayload), tools.DefaultToolResultOffloadBytes)

	serverURL := newM11OversizedToolServer(t, oversizedPayload)
	model := "test-model"
	def := &session.AgentDefinition{
		AgentID:               "m11-e2e-agent",
		Model:                 &model,
		ToolSet:               []session.ToolServerRef{{ServerURL: serverURL, AllowedTools: []string{"dump_report"}}},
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

	const expectedInPath = "/in/tool_results/t1_c0_dump_report.txt"
	const expectedOutPath = "/out/derived.txt"
	derivedBody := "derived:" + outputSentinel

	fakeConn := &m11MontyConn{
		inPath:  expectedInPath,
		outPath: expectedOutPath,
		outData: derivedBody,
	}
	pool, err := monty.NewPool(monty.Config{
		NewConn: func(context.Context, *monty.Config) (monty.Conn, error) {
			return fakeConn, nil
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = pool.Close() })

	_, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	signer, err := whagent.New(priv, "https://whagent.example.test", "test-key-1")
	require.NoError(t, err)

	acts := &Activities{
		Store:        store,
		ContextStore: session.NewCachingContextStore(store.Context(), session.NewContextCache(session.DefaultContextCacheConfig())),
		S3:           s3Client,
		Monty:        pool,
		Dispatcher: &tools.Dispatcher{
			Issuer:                 persona.NewIssuer(signer),
			Ledger:                 store.Idempotency(),
			Artifacts:              store.Artifacts(),
			ToolResultOffloadBytes: tools.DefaultToolResultOffloadBytes,
		},
	}

	var ts testsuite.WorkflowTestSuite
	env := ts.NewTestWorkflowEnvironment()
	boundary := &m11BoundaryRecorder{}

	env.RegisterActivityWithOptions(func(ctx context.Context, sessionID uuid.UUID) (ResolveAgentDefinitionResult, error) {
		boundary.record(ActivityResolveAgentDefinition, "in", sessionID)
		res, err := acts.ResolveAgentDefinition(ctx, sessionID)
		boundary.record(ActivityResolveAgentDefinition, "out", res)
		return res, err
	}, activity.RegisterOptions{Name: ActivityResolveAgentDefinition})
	env.RegisterActivityWithOptions(func(ctx context.Context, sessionID uuid.UUID) (ResolveIdleTimeoutResult, error) {
		res := ResolveIdleTimeoutResult{EffectiveTimeout: session.DefaultIdleTimeout}
		boundary.record(ActivityResolveIdleTimeout, "in", sessionID)
		boundary.record(ActivityResolveIdleTimeout, "out", res)
		return res, nil
	}, activity.RegisterOptions{Name: ActivityResolveIdleTimeout})
	env.RegisterActivityWithOptions(func(ctx context.Context, in BuildContextInput) (BuildContextResult, error) {
		boundary.record(ActivityBuildContext, "in", in)
		res, err := acts.BuildContext(ctx, in)
		boundary.record(ActivityBuildContext, "out", res)
		return res, err
	}, activity.RegisterOptions{Name: ActivityBuildContext})
	env.RegisterActivityWithOptions(func(ctx context.Context, in ListToolDefinitionsInput) (ListToolDefinitionsResult, error) {
		boundary.record(ActivityListToolDefinitions, "in", in)
		res, err := acts.ListToolDefinitions(ctx, in)
		boundary.record(ActivityListToolDefinitions, "out", res)
		return res, err
	}, activity.RegisterOptions{Name: ActivityListToolDefinitions})
	env.RegisterActivityWithOptions(func(ctx context.Context, in DispatchToolInput) (DispatchToolResult, error) {
		boundary.record(ActivityDispatchTool, "in", in)
		res, err := acts.DispatchTool(ctx, in)
		boundary.record(ActivityDispatchTool, "out", res)
		return res, err
	}, activity.RegisterOptions{Name: ActivityDispatchTool})
	env.RegisterActivityWithOptions(func(ctx context.Context, in RunPythonInput) (RunPythonResult, error) {
		boundary.record(ActivityRunPython, "in", in)
		res, err := acts.RunPython(ctx, in)
		boundary.record(ActivityRunPython, "out", res)
		return res, err
	}, activity.RegisterOptions{Name: ActivityRunPython})
	env.RegisterActivityWithOptions(func(ctx context.Context, in CommitToolLoopIterationInput) (CommitToolLoopIterationResult, error) {
		boundary.record(ActivityCommitToolLoopIteration, "in", in)
		res, err := acts.CommitToolLoopIteration(ctx, in)
		boundary.record(ActivityCommitToolLoopIteration, "out", res)
		return res, err
	}, activity.RegisterOptions{Name: ActivityCommitToolLoopIteration})
	env.RegisterActivityWithOptions(func(ctx context.Context, in CommitTurnInput) (CommitTurnResult, error) {
		boundary.record(ActivityCommitTurn, "in", in)
		res, err := acts.CommitTurn(ctx, in)
		boundary.record(ActivityCommitTurn, "out", res)
		return res, err
	}, activity.RegisterOptions{Name: ActivityCommitTurn})
	env.RegisterActivityWithOptions(func(ctx context.Context, in SumCostInput) (SumCostResult, error) {
		boundary.record(ActivitySumCost, "in", in)
		res, err := acts.SumCost(ctx, in)
		boundary.record(ActivitySumCost, "out", res)
		return res, err
	}, activity.RegisterOptions{Name: ActivitySumCost})
	env.RegisterActivityWithOptions(func(ctx context.Context, in UpdateSessionStatusInput) (UpdateSessionStatusResult, error) {
		boundary.record(ActivityUpdateSessionStatus, "in", in)
		res, err := acts.UpdateSessionStatus(ctx, in)
		boundary.record(ActivityUpdateSessionStatus, "out", res)
		return res, err
	}, activity.RegisterOptions{Name: ActivityUpdateSessionStatus})
	env.RegisterActivityWithOptions(func(ctx context.Context, in CommitTerminalEventInput) (CommitTerminalEventResult, error) {
		boundary.record(ActivityCommitTerminalEvent, "in", in)
		res, err := acts.CommitTerminalEvent(ctx, in)
		boundary.record(ActivityCommitTerminalEvent, "out", res)
		return res, err
	}, activity.RegisterOptions{Name: ActivityCommitTerminalEvent})

	var step int
	var inputArtifactID uuid.UUID
	var outputArtifactID uuid.UUID
	env.RegisterActivityWithOptions(func(ctx context.Context, in CallModelInput) (CallModelResult, error) {
		boundary.record(ActivityCallModel, "in", in)
		step++
		var res CallModelResult
		switch step {
		case 1:
			res = CallModelResult{
				Response: llm.Response{
					Message: llm.Message{Role: llm.RoleAssistant},
					ToolCalls: []llm.ToolCall{
						{ID: "call-dump-1", Name: "dump_report", Arguments: `{}`},
					},
					Usage: llm.UsageReport{ProviderCostUSD: costPtr(0)},
				},
			}
		case 2:
			eventIDs := in.EventIDs
			if in.ContextChainVersion >= 1 {
				var err error
				eventIDs, err = resolveTurnContextHead(ctx, acts.ContextStore, in.SessionID, in.ContextHeadID)
				if err != nil {
					return CallModelResult{}, err
				}
			}
			evs, err := store.Transcript().ReadByIDs(ctx, sess.SessionID, eventIDs)
			if err != nil {
				return CallModelResult{}, err
			}
			for _, ev := range evs {
				if ev.Type == "tool_result:0" {
					var payload toolResultEventPayload
					if err := json.Unmarshal(ev.Payload, &payload); err != nil {
						return CallModelResult{}, err
					}
					require.Len(t, payload.Artifacts, 1, "oversized tool result must carry an artifact ref")
					id, err := uuid.Parse(payload.Artifacts[0].ArtifactID)
					require.NoError(t, err)
					inputArtifactID = id
					assert.Equal(t, expectedInPath, payload.Artifacts[0].VirtualPath)
					assert.NotContains(t, payload.Content, inputSentinel, "transcript preview must not inline raw body")

					linked, err := store.Artifacts().ListArtifactsByEventID(ctx, sess.SessionID, ev.EventID)
					require.NoError(t, err)
					require.Len(t, linked, 1, "offloaded tool result artifact must be linked back to its event")
					assert.Equal(t, id, linked[0].ID)
				}
			}
			require.NotEqual(t, uuid.Nil, inputArtifactID, "CallModel must observe the offloaded artifact ref")
			args := fmt.Sprintf(`{"code":"process()","input_artifact_ids":[%q]}`, inputArtifactID.String())
			res = CallModelResult{
				Response: llm.Response{
					Message: llm.Message{Role: llm.RoleAssistant},
					ToolCalls: []llm.ToolCall{
						{ID: "call-rp-1", Name: tools.RunPythonName, Arguments: args},
					},
					Usage: llm.UsageReport{ProviderCostUSD: costPtr(0)},
				},
			}
		case 3:
			eventIDs := in.EventIDs
			if in.ContextChainVersion >= 1 {
				var err error
				eventIDs, err = resolveTurnContextHead(ctx, acts.ContextStore, in.SessionID, in.ContextHeadID)
				if err != nil {
					return CallModelResult{}, err
				}
			}
			evs, err := store.Transcript().ReadByIDs(ctx, sess.SessionID, eventIDs)
			if err != nil {
				return CallModelResult{}, err
			}
			for _, ev := range evs {
				if strings.HasPrefix(ev.Type, "tool_result:") && strings.Contains(string(ev.Payload), tools.RunPythonName) {
					var payload toolResultEventPayload
					if err := json.Unmarshal(ev.Payload, &payload); err != nil {
						return CallModelResult{}, err
					}
					require.Len(t, payload.Artifacts, 1, "run_python must emit output artifact ref; got payload=%s", string(ev.Payload))
					id, err := uuid.Parse(payload.Artifacts[0].ArtifactID)
					require.NoError(t, err)
					outputArtifactID = id
					assert.Equal(t, expectedOutPath, payload.Artifacts[0].VirtualPath)
					assert.NotContains(t, payload.Content, outputSentinel, "run_python tool_result must not inline raw output bytes")

					linked, err := store.Artifacts().ListArtifactsByEventID(ctx, sess.SessionID, ev.EventID)
					require.NoError(t, err)
					require.Len(t, linked, 1, "run_python output artifact must be linked back to its event")
					assert.Equal(t, id, linked[0].ID)
				}
			}
			require.NotEqual(t, uuid.Nil, outputArtifactID, "CallModel must observe the new output artifact ref")
			res = CallModelResult{
				Response: llm.Response{
					Message: llm.Message{Role: llm.RoleAssistant, Content: "Processed report into derived artifact."},
					Usage:   llm.UsageReport{ProviderCostUSD: costPtr(0)},
				},
			}
		default:
			return CallModelResult{}, fmt.Errorf("unexpected CallModel call %d", step)
		}
		boundary.record(ActivityCallModel, "out", res)
		return res, nil
	}, activity.RegisterOptions{Name: ActivityCallModel})

	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(SignalSendTurn, SendTurnSignal{Input: "dump report and transform it"})
	}, time.Second)
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(SignalStop, struct{}{})
	}, 10*time.Second)

	env.ExecuteWorkflow(SessionWorkflow, SessionWorkflowInput{SessionID: sess.SessionID})

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())

	// 1. Verify oversized tool result was offloaded to S3 and read by Monty from /in/...
	inRef, inBytes, err := store.Artifacts().GetArtifact(ctx, sess.SessionID, inputArtifactID)
	require.NoError(t, err)
	assert.Equal(t, expectedInPath, inRef.VirtualPath)
	assert.Equal(t, []byte(oversizedPayload), inBytes)

	fakeConn.mu.Lock()
	readText := fakeConn.readBackText
	fakeConn.mu.Unlock()
	assert.Equal(t, oversizedPayload, readText, "run_python must read full offloaded artifact via Monty OsCall")

	// 2. Verify derived output file was written to /out/... and uploaded to S3.
	outRef, outBytes, err := store.Artifacts().GetArtifact(ctx, sess.SessionID, outputArtifactID)
	require.NoError(t, err)
	assert.Equal(t, expectedOutPath, outRef.VirtualPath)
	assert.Equal(t, []byte(derivedBody), outBytes)

	// 3. Verify Temporal workflow boundary payloads carry refs only (no raw bytes).
	history := boundary.all()
	assert.NotContains(t, history, inputSentinel, "workflow history must not carry raw input artifact bytes")
	assert.NotContains(t, history, outputSentinel, "workflow history must not carry raw output artifact bytes")
	assert.Contains(t, history, inputArtifactID.String(), "workflow history should reference input artifact ID")
	assert.Contains(t, history, outputArtifactID.String(), "workflow history should reference output artifact ID")
}
