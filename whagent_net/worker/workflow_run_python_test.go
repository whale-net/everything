package main

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/whale-net/everything/whagent_net/llm"
	"github.com/whale-net/everything/whagent_net/session"
	"github.com/whale-net/everything/whagent_net/worker/tools"
)

func TestSessionWorkflow_CodeExecutionEnabled_RunPythonExecutesActivityRunPython(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()

	tracker := &statusTracker{}
	rec := &callRecorder{}
	def := session.AgentDefinition{
		MaxTurns:              100,
		MaxCostUSD:            100,
		MaxToolIterations:     100,
		CodeExecution:         true,
		ToolResultOffloadMode: session.ToolResultOffloadModeAlways,
	}
	wireCapTestActivities(env, def, tracker, rec)
	env.OnActivity(ActivitySumCost, mock.Anything, mock.Anything).
		Return(SumCostResult{CostUSD: 0}, nil)

	var mu sync.Mutex
	var listIns []ListToolDefinitionsInput
	var callIns []CallModelInput
	var runCalls, dispatchCalls int
	var lastRunIn RunPythonInput

	env.OnActivity(ActivityListToolDefinitions, mock.Anything, mock.Anything).
		Return(ListToolDefinitionsResult{}, nil).
		Run(func(args mock.Arguments) {
			mu.Lock()
			defer mu.Unlock()
			listIns = append(listIns, args.Get(1).(ListToolDefinitionsInput))
		})

	seqFn, _ := sequencedCallModel([]llm.Response{
		{
			Message: llm.Message{Role: llm.RoleAssistant},
			ToolCalls: []llm.ToolCall{
				{ID: "call-rp-1", Name: tools.RunPythonName, Arguments: `{"code":"print(1)","input_artifact_ids":[]}`},
			},
		},
		{Message: llm.Message{Role: llm.RoleAssistant, Content: "done"}},
	})
	env.OnActivity(ActivityCallModel, mock.Anything, mock.Anything).
		Return(seqFn).
		Run(func(args mock.Arguments) {
			mu.Lock()
			defer mu.Unlock()
			callIns = append(callIns, args.Get(1).(CallModelInput))
		})

	env.OnActivity(ActivityRunPython, mock.Anything, mock.Anything).
		Return(RunPythonResult{Stdout: "1\n"}, nil).
		Run(func(args mock.Arguments) {
			mu.Lock()
			defer mu.Unlock()
			runCalls++
			lastRunIn = args.Get(1).(RunPythonInput)
		})

	env.OnActivity(ActivityDispatchTool, mock.Anything, mock.Anything).
		Return(DispatchToolResult{}, nil).
		Run(func(args mock.Arguments) {
			mu.Lock()
			defer mu.Unlock()
			dispatchCalls++
		})

	env.OnActivity(ActivityCommitToolLoopIteration, mock.Anything, mock.Anything).
		Return(CommitToolLoopIterationResult{}, nil)

	sid := testSessionID()
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(SignalSendTurn, SendTurnSignal{Input: "run python"})
	}, time.Second)
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(SignalStop, struct{}{})
	}, 2*time.Second)

	env.ExecuteWorkflow(SessionWorkflow, SessionWorkflowInput{SessionID: sid})

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, 1, runCalls)
	assert.Equal(t, 0, dispatchCalls)
	assert.Equal(t, sid, lastRunIn.SessionID)
	assert.Equal(t, 1, lastRunIn.Turn)
	assert.Equal(t, 0, lastRunIn.CallIndex)
	assert.Equal(t, "call-rp-1", lastRunIn.CallID)
	assert.Equal(t, `{"code":"print(1)","input_artifact_ids":[]}`, lastRunIn.RawArguments)
	assert.Equal(t, 1, lastRunIn.ContextRefsVersion)

	require.NotEmpty(t, listIns)
	for _, in := range listIns {
		assert.True(t, in.CodeExecution)
	}
	require.Len(t, callIns, 2)
	for _, in := range callIns {
		assert.True(t, in.CodeExecution)
		assert.Equal(t, session.ToolResultOffloadModeAlways, in.ToolResultOffloadMode)
	}
}

// TestSessionWorkflow_RunPythonContextRefsVersionGated proves the replay
// gate: a current workflow passes ContextRefsVersion=1 on RunPythonInput,
// while a pre-v1 replay (GetVersion returning DefaultVersion) leaves it at
// zero so input_context_ids stays ignored.
func TestSessionWorkflow_RunPythonContextRefsVersionGated(t *testing.T) {
	cases := []struct {
		name     string
		mockOld  bool
		wantVers int
	}{
		{name: "current workflow passes refs", wantVers: 1},
		{name: "pre-v1 replay stays unversioned", mockOld: true, wantVers: 0},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ts := testsuite.WorkflowTestSuite{}
			env := ts.NewTestWorkflowEnvironment()
			if tc.mockOld {
				env.OnGetVersion(runPythonContextRefsChangeID, workflow.DefaultVersion, workflow.Version(1)).
					Return(workflow.DefaultVersion)
			}

			tracker := &statusTracker{}
			rec := &callRecorder{}
			def := session.AgentDefinition{
				MaxTurns:          100,
				MaxCostUSD:        100,
				MaxToolIterations: 100,
				CodeExecution:     true,
			}
			wireCapTestActivities(env, def, tracker, rec)
			env.OnActivity(ActivitySumCost, mock.Anything, mock.Anything).
				Return(SumCostResult{CostUSD: 0}, nil)
			env.OnActivity(ActivityListToolDefinitions, mock.Anything, mock.Anything).
				Return(ListToolDefinitionsResult{}, nil)

			seqFn, _ := sequencedCallModel([]llm.Response{
				{
					Message: llm.Message{Role: llm.RoleAssistant},
					ToolCalls: []llm.ToolCall{{
						ID:        "call-rp-ctx",
						Name:      tools.RunPythonName,
						Arguments: `{"code":"read()","input_context_ids":[]}`,
					}},
				},
				{Message: llm.Message{Role: llm.RoleAssistant, Content: "done"}},
			})
			env.OnActivity(ActivityCallModel, mock.Anything, mock.Anything).Return(seqFn)

			var mu sync.Mutex
			var runIns []RunPythonInput
			env.OnActivity(ActivityRunPython, mock.Anything, mock.Anything).
				Return(RunPythonResult{Stdout: "ok\n"}, nil).
				Run(func(args mock.Arguments) {
					mu.Lock()
					defer mu.Unlock()
					runIns = append(runIns, args.Get(1).(RunPythonInput))
				})
			env.OnActivity(ActivityDispatchTool, mock.Anything, mock.Anything).
				Return(DispatchToolResult{}, nil)
			env.OnActivity(ActivityCommitToolLoopIteration, mock.Anything, mock.Anything).
				Return(CommitToolLoopIterationResult{}, nil)

			env.RegisterDelayedCallback(func() {
				env.SignalWorkflow(SignalSendTurn, SendTurnSignal{Input: "run python"})
			}, time.Second)
			env.RegisterDelayedCallback(func() {
				env.SignalWorkflow(SignalStop, struct{}{})
			}, 2*time.Second)

			env.ExecuteWorkflow(SessionWorkflow, SessionWorkflowInput{SessionID: testSessionID()})
			require.True(t, env.IsWorkflowCompleted())
			require.NoError(t, env.GetWorkflowError())

			mu.Lock()
			defer mu.Unlock()
			require.Len(t, runIns, 1)
			assert.Equal(t, tc.wantVers, runIns[0].ContextRefsVersion)
		})
	}
}

func TestSessionWorkflow_CodeExecutionDisabled_RunPythonFallsThroughToDispatchTool(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()

	tracker := &statusTracker{}
	rec := &callRecorder{}
	def := session.AgentDefinition{
		MaxTurns:          100,
		MaxCostUSD:        100,
		MaxToolIterations: 100,
		CodeExecution:     false,
	}
	wireCapTestActivities(env, def, tracker, rec)
	env.OnActivity(ActivitySumCost, mock.Anything, mock.Anything).
		Return(SumCostResult{CostUSD: 0}, nil)

	var mu sync.Mutex
	var listIns []ListToolDefinitionsInput
	var runCalls, dispatchCalls int

	env.OnActivity(ActivityListToolDefinitions, mock.Anything, mock.Anything).
		Return(ListToolDefinitionsResult{}, nil).
		Run(func(args mock.Arguments) {
			mu.Lock()
			defer mu.Unlock()
			listIns = append(listIns, args.Get(1).(ListToolDefinitionsInput))
		})

	seqFn, _ := sequencedCallModel([]llm.Response{
		{
			Message: llm.Message{Role: llm.RoleAssistant},
			ToolCalls: []llm.ToolCall{
				{ID: "call-rp-1", Name: tools.RunPythonName, Arguments: `{"code":"print(1)"}`},
			},
		},
		{Message: llm.Message{Role: llm.RoleAssistant, Content: "done"}},
	})
	env.OnActivity(ActivityCallModel, mock.Anything, mock.Anything).Return(seqFn)

	env.OnActivity(ActivityRunPython, mock.Anything, mock.Anything).
		Return(RunPythonResult{}, nil).
		Run(func(args mock.Arguments) {
			mu.Lock()
			defer mu.Unlock()
			runCalls++
		})

	env.OnActivity(ActivityDispatchTool, mock.Anything, mock.Anything).
		Return(DispatchToolResult{}, nil).
		Run(func(args mock.Arguments) {
			mu.Lock()
			defer mu.Unlock()
			dispatchCalls++
		})

	env.OnActivity(ActivityCommitToolLoopIteration, mock.Anything, mock.Anything).
		Return(CommitToolLoopIterationResult{}, nil)

	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(SignalSendTurn, SendTurnSignal{Input: "try run python"})
	}, time.Second)
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(SignalStop, struct{}{})
	}, 2*time.Second)

	env.ExecuteWorkflow(SessionWorkflow, SessionWorkflowInput{SessionID: testSessionID()})

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, 0, runCalls, "disabled CodeExecution must never dispatch ActivityRunPython")
	assert.Equal(t, 1, dispatchCalls)
	require.NotEmpty(t, listIns)
	for _, in := range listIns {
		assert.False(t, in.CodeExecution)
	}
}

func TestSessionWorkflow_CodeExecutionEnabled_DomainToolStillUsesDispatchTool(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()

	tracker := &statusTracker{}
	rec := &callRecorder{}
	def := session.AgentDefinition{
		MaxTurns:          100,
		MaxCostUSD:        100,
		MaxToolIterations: 100,
		CodeExecution:     true,
		ToolLoadingMode:   session.ToolLoadingModeSearch,
	}
	wireCapTestActivities(env, def, tracker, rec)
	env.OnActivity(ActivitySumCost, mock.Anything, mock.Anything).
		Return(SumCostResult{CostUSD: 0}, nil)

	var mu sync.Mutex
	var searchCalls, runCalls, dispatchCalls int

	env.OnActivity(ActivityListToolDefinitions, mock.Anything, mock.Anything).
		Return(ListToolDefinitionsResult{}, nil).
		Run(func(args mock.Arguments) {
			in := args.Get(1).(ListToolDefinitionsInput)
			assert.True(t, in.CodeExecution)
			assert.Equal(t, session.ToolLoadingModeSearch, in.Mode)
		})

	seqFn, _ := sequencedCallModel([]llm.Response{
		{
			Message: llm.Message{Role: llm.RoleAssistant},
			ToolCalls: []llm.ToolCall{
				{ID: "call-1", Name: tools.SearchToolsName, Arguments: `{"query":"data"}`},
				{ID: "call-2", Name: "list_items", Arguments: `{}`},
				{ID: "call-3", Name: tools.RunPythonName, Arguments: `{"code":"1+1"}`},
			},
		},
		{Message: llm.Message{Role: llm.RoleAssistant, Content: "done"}},
	})
	env.OnActivity(ActivityCallModel, mock.Anything, mock.Anything).Return(seqFn)

	env.OnActivity(ActivitySearchTools, mock.Anything, mock.Anything).
		Return(SearchToolsResult{Matched: []string{"list_items"}}, nil).
		Run(func(args mock.Arguments) {
			mu.Lock()
			defer mu.Unlock()
			searchCalls++
		})

	env.OnActivity(ActivityDispatchTool, mock.Anything, mock.Anything).
		Return(DispatchToolResult{}, nil).
		Run(func(args mock.Arguments) {
			mu.Lock()
			defer mu.Unlock()
			dispatchCalls++
		})

	env.OnActivity(ActivityRunPython, mock.Anything, mock.Anything).
		Return(RunPythonResult{Value: "2"}, nil).
		Run(func(args mock.Arguments) {
			mu.Lock()
			defer mu.Unlock()
			runCalls++
		})

	env.OnActivity(ActivityCommitToolLoopIteration, mock.Anything, mock.Anything).
		Return(CommitToolLoopIterationResult{}, nil)

	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(SignalSendTurn, SendTurnSignal{Input: "search, call, compute"})
	}, time.Second)
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(SignalStop, struct{}{})
	}, 2*time.Second)

	env.ExecuteWorkflow(SessionWorkflow, SessionWorkflowInput{SessionID: testSessionID()})

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, 1, searchCalls)
	assert.Equal(t, 1, dispatchCalls)
	assert.Equal(t, 1, runCalls)
}

func TestSessionWorkflow_CodeExecutionEnabled_RespectsMaxToolIterationsCap(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()

	tracker := &statusTracker{}
	rec := &callRecorder{}
	def := session.AgentDefinition{
		MaxTurns:          100,
		MaxCostUSD:        100,
		MaxToolIterations: 2,
		CodeExecution:     true,
	}
	wireCapTestActivities(env, def, tracker, rec)
	env.OnActivity(ActivitySumCost, mock.Anything, mock.Anything).
		Return(SumCostResult{CostUSD: 0}, nil)

	var mu sync.Mutex
	var runCalls int
	env.OnActivity(ActivityCallModel, mock.Anything, mock.Anything).
		Return(CallModelResult{
			Response: llm.Response{
				Message: llm.Message{Role: llm.RoleAssistant},
				ToolCalls: []llm.ToolCall{
					{ID: "call-rp", Name: tools.RunPythonName, Arguments: `{"code":"print('loop')"}`},
				},
			},
		}, nil)
	env.OnActivity(ActivityRunPython, mock.Anything, mock.Anything).
		Return(RunPythonResult{Stdout: "loop\n"}, nil).
		Run(func(args mock.Arguments) {
			mu.Lock()
			defer mu.Unlock()
			runCalls++
		})
	env.OnActivity(ActivityCommitToolLoopIteration, mock.Anything, mock.Anything).
		Return(CommitToolLoopIterationResult{}, nil)

	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(SignalSendTurn, SendTurnSignal{Input: "loop"})
	}, time.Second)

	env.ExecuteWorkflow(SessionWorkflow, SessionWorkflowInput{SessionID: testSessionID()})

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, 1, runCalls)
	assert.Contains(t, tracker.statuses, session.StatusCapped)
}

func TestWithRunPythonDefinition(t *testing.T) {
	t.Run("search mode inserts after search_tools", func(t *testing.T) {
		in := []llm.ToolDefinition{
			{Name: tools.SearchToolsName},
			{Name: "alpha"},
			{Name: "beta"},
		}
		out := withRunPythonDefinition(in, session.ToolLoadingModeSearch)
		names := make([]string, len(out))
		for i, d := range out {
			names[i] = d.Name
		}
		assert.Equal(t, []string{tools.SearchToolsName, tools.RunPythonName, "alpha", "beta"}, names)
	})

	t.Run("bulk mode appends", func(t *testing.T) {
		in := []llm.ToolDefinition{
			{Name: "alpha"},
			{Name: "beta"},
		}
		out := withRunPythonDefinition(in, session.ToolLoadingModeBulk)
		names := make([]string, len(out))
		for i, d := range out {
			names[i] = d.Name
		}
		assert.Equal(t, []string{"alpha", "beta", tools.RunPythonName}, names)
	})

	t.Run("empty defs appends", func(t *testing.T) {
		out := withRunPythonDefinition(nil, session.ToolLoadingModeSearch)
		require.Len(t, out, 1)
		assert.Equal(t, tools.RunPythonName, out[0].Name)
	})
}

func TestBuildArtifactGuidance(t *testing.T) {
	t.Run("empty when offload not always and no artifacts", func(t *testing.T) {
		g := buildArtifactGuidance(session.AgentDefinition{
			ToolResultOffloadMode: session.ToolResultOffloadModeThreshold,
			CodeExecution:         true,
		}, nil)
		assert.Empty(t, g)
	})

	t.Run("offload always with code execution mentions run_python", func(t *testing.T) {
		g := buildArtifactGuidance(session.AgentDefinition{
			ToolResultOffloadMode: session.ToolResultOffloadModeAlways,
			CodeExecution:         true,
		}, nil)
		assert.Contains(t, g, "Tool result offloading is set to always")
		assert.Contains(t, g, "run_python")
		assert.Contains(t, g, "/in/...")
		assert.Contains(t, g, "/out/...")
	})

	t.Run("offload always without code execution omits run_python instruction", func(t *testing.T) {
		g := buildArtifactGuidance(session.AgentDefinition{
			ToolResultOffloadMode: session.ToolResultOffloadModeAlways,
			CodeExecution:         false,
		}, nil)
		assert.Contains(t, g, "Tool result offloading is set to always")
		assert.NotContains(t, g, "Use run_python")
	})

	t.Run("lists metadata and caps to latest maxListedSessionArtifacts", func(t *testing.T) {
		refs := make([]session.ArtifactRef, maxListedSessionArtifacts+5)
		for i := range refs {
			refs[i] = session.ArtifactRef{
				ID:          uuid.New(),
				VirtualPath: fmt.Sprintf("/in/file_%02d.txt", i),
				SizeBytes:   int64(i + 1),
				ContentType: "text/plain",
			}
		}
		g := buildArtifactGuidance(session.AgentDefinition{CodeExecution: true}, refs)
		assert.Contains(t, g, fmt.Sprintf("(showing latest %d of %d artifacts)", maxListedSessionArtifacts, len(refs)))
		assert.NotContains(t, g, "/in/file_00.txt")
		assert.Contains(t, g, "/in/file_05.txt")
		assert.Contains(t, g, refs[len(refs)-1].ID.String())
		assert.Contains(t, g, "/in/file_54.txt")
		assert.Contains(t, g, "content_type: text/plain")
	})
}

func TestWithArtifactGuidance(t *testing.T) {
	msgs := []llm.Message{
		{Role: llm.RoleSystem, Content: "system"},
		{Role: llm.RoleSystem, Content: "pinned"},
		{Role: llm.RoleUser, Content: "hello"},
	}
	assert.Equal(t, msgs, withArtifactGuidance(msgs, ""))

	out := withArtifactGuidance(msgs, "artifact guidance")
	require.Len(t, out, 4)
	assert.Equal(t, "system", out[0].Content)
	assert.Equal(t, "pinned", out[1].Content)
	assert.Equal(t, llm.RoleSystem, out[2].Role)
	assert.Equal(t, "artifact guidance", out[2].Content)
	assert.Equal(t, "hello", out[3].Content)
}

func TestDecodeRunPythonCallArgs(t *testing.T) {
	id1 := uuid.New()
	id2 := uuid.New()

	args, err := decodeRunPythonCallArgs(fmt.Sprintf(`{"code":"print(1)","input_artifact_ids":["%s","%s"]}`, id1, id2))
	require.NoError(t, err)
	assert.Equal(t, "print(1)", args.Code)
	assert.Equal(t, []uuid.UUID{id1, id2}, args.ArtifactIDs)
	assert.Nil(t, args.ContextIDs)

	args, err = decodeRunPythonCallArgs(`{"code":"1+1"}`)
	require.NoError(t, err)
	assert.Equal(t, "1+1", args.Code)
	assert.Nil(t, args.ArtifactIDs)
	assert.Nil(t, args.ContextIDs)

	cases := []struct {
		name string
		raw  string
		want string
	}{
		{"malformed json", `{bad`, "malformed arguments"},
		{"missing code", `{}`, "missing required argument"},
		{"empty code", `{"code":""}`, "non-empty string"},
		{"non-string code", `{"code":42}`, "non-empty string"},
		{"ids not array", `{"code":"1","input_artifact_ids":"nope"}`, "array of UUID strings"},
		{"id entry not string", `{"code":"1","input_artifact_ids":[123]}`, "UUID strings"},
		{"invalid uuid", `{"code":"1","input_artifact_ids":["not-a-uuid"]}`, "invalid artifact UUID"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := decodeRunPythonCallArgs(tc.raw)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}

func TestFormatRunPythonToolResult(t *testing.T) {
	assert.Equal(t, "(no output)", formatRunPythonToolResult(RunPythonResult{}))

	id := uuid.New()
	out := formatRunPythonToolResult(RunPythonResult{
		Stdout:    "hi\n",
		Value:     "42",
		Truncated: true,
		Artifacts: []RunPythonArtifactRef{
			{ID: id, VirtualPath: "/out/result.csv", SizeBytes: 128, ContentType: "text/csv"},
		},
	})
	assert.Contains(t, out, "stdout:\nhi\n")
	assert.Contains(t, out, "value:\n42")
	assert.Contains(t, out, "[output truncated]")
	assert.Contains(t, out, "[output artifacts]")
	assert.Contains(t, out, id.String())
	assert.Contains(t, out, "/out/result.csv")
	assert.Contains(t, out, "size_bytes: 128")
	assert.Contains(t, out, "content_type: text/csv")

	errOut := formatRunPythonToolResult(RunPythonResult{IsError: true})
	assert.Equal(t, "error:\nrun_python execution failed", errOut)

	errMsgOut := formatRunPythonToolResult(RunPythonResult{IsError: true, Error: "boom"})
	assert.Equal(t, "error:\nboom", errMsgOut)
}
