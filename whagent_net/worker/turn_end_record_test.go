// Turn-end operational record (a024244c, worker half): cause labels, the
// record's fields and levels, and the Cause each terminal path hands its
// CommitTerminalEvent activity, checked hermetically. The activity-level
// emission after the commit is in turn_end_record_integration_test.go.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	enumspb "go.temporal.io/api/enums/v1"
	failurepb "go.temporal.io/api/failure/v1"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"

	"github.com/whale-net/everything/whagent_net/events"
	"github.com/whale-net/everything/whagent_net/llm"
	"github.com/whale-net/everything/whagent_net/session"
)

// turnEndLogEntry is one slog record captured by turnEndLogCapture.
type turnEndLogEntry struct {
	level slog.Level
	msg   string
	attrs map[string]string
}

// turnEndLogCapture is a slog.Handler that keeps every record it handles.
type turnEndLogCapture struct {
	mu      sync.Mutex
	entries []turnEndLogEntry
}

func (c *turnEndLogCapture) Enabled(context.Context, slog.Level) bool { return true }

func (c *turnEndLogCapture) Handle(_ context.Context, r slog.Record) error {
	e := turnEndLogEntry{level: r.Level, msg: r.Message, attrs: map[string]string{}}
	r.Attrs(func(a slog.Attr) bool {
		e.attrs[a.Key] = a.Value.String()
		return true
	})
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = append(c.entries, e)
	return nil
}

func (c *turnEndLogCapture) WithAttrs([]slog.Attr) slog.Handler { return c }
func (c *turnEndLogCapture) WithGroup(string) slog.Handler      { return c }

func (c *turnEndLogCapture) snapshot() []turnEndLogEntry {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]turnEndLogEntry(nil), c.entries...)
}

// captureTurnEndLogs swaps slog's default logger for a capture until t ends.
func captureTurnEndLogs(t *testing.T) *turnEndLogCapture {
	t.Helper()
	c := &turnEndLogCapture{}
	prev := slog.Default()
	slog.SetDefault(slog.New(c))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return c
}

// assertTurnEndNoText fails if seeded appears in any captured message or
// attribute value: a record never carries message, context, reply or
// error-detail text.
func assertTurnEndNoText(t *testing.T, entries []turnEndLogEntry, seeded string) {
	t.Helper()
	for _, e := range entries {
		assert.NotContains(t, e.msg, seeded)
		for k, v := range e.attrs {
			assert.NotContains(t, v, seeded, "attribute %q must not carry text", k)
		}
	}
}

// turnEndActivityFailure returns the *temporal.ActivityError a workflow
// sees when an activity fails with retryState. It decodes the failure the
// server would send, since the workflow testsuite never reports
// RETRY_STATE_MAXIMUM_ATTEMPTS_REACHED on its own.
func turnEndActivityFailure(t *testing.T, retryState enumspb.RetryState) error {
	t.Helper()
	f := &failurepb.Failure{
		Message: "activity failed",
		FailureInfo: &failurepb.Failure_ActivityFailureInfo{
			ActivityFailureInfo: &failurepb.ActivityFailureInfo{RetryState: retryState},
		},
		Cause: &failurepb.Failure{
			Message: "upstream 500",
			FailureInfo: &failurepb.Failure_ApplicationFailureInfo{
				ApplicationFailureInfo: &failurepb.ApplicationFailureInfo{Type: "UpstreamError"},
			},
		},
	}
	err := temporal.GetDefaultFailureConverter().FailureToError(f)
	var activityErr *temporal.ActivityError
	require.ErrorAs(t, err, &activityErr)
	return err
}

func TestTurnEndRecord_ErrorCauseLabels_RetryExhaustionIsDistinct(t *testing.T) {
	assert.Equal(t, events.CauseError, turnEndCauseForError(errors.New("call model: 500")))
	assert.Equal(t, events.CauseError,
		turnEndCauseForError(turnEndActivityFailure(t, enumspb.RETRY_STATE_NON_RETRYABLE_FAILURE)))
	assert.Equal(t, events.CauseRetryExhausted,
		turnEndCauseForError(turnEndActivityFailure(t, enumspb.RETRY_STATE_MAXIMUM_ATTEMPTS_REACHED)))
}

func TestTurnEndRecord_CapCauseLabels_OneDistinctLabelPerGuardrail(t *testing.T) {
	assert.Equal(t, events.CauseTurnCap, turnEndCauseForCap(session.CapKindTurns))
	assert.Equal(t, events.CauseSpendCap, turnEndCauseForCap(session.CapKindCost))
	assert.Equal(t, events.CauseToolIterationCap, turnEndCauseForCap(session.CapKindToolIterations))

	labels := map[events.RecordCause]bool{
		turnEndCauseForCap(session.CapKindTurns):          true,
		turnEndCauseForCap(session.CapKindCost):           true,
		turnEndCauseForCap(session.CapKindToolIterations): true,
	}
	assert.Len(t, labels, 3, "each cap trip needs its own label")
}

// TestTurnEndRecord_LogsFieldsAtLevel_NoTurnText proves the record carries
// the shared fields with the right level and session state, and that text
// seeded into the terminal payload never reaches the log.
func TestTurnEndRecord_LogsFieldsAtLevel_NoTurnText(t *testing.T) {
	const seeded = "SEEDED-TURN-END-TEXT-7f3a"
	sid := uuid.New()
	subject := session.Subject{Iss: "https://issuer.example.com", Sub: "user-42", Kind: session.SubjectKindHuman}

	tests := []struct {
		name      string
		eventType string
		cause     events.RecordCause
		wantLevel slog.Level
		wantState session.Status
	}{
		{"capped_is_info", events.EventTypeCapped, events.CauseSpendCap, slog.LevelInfo, session.StatusCapped},
		{"failed_is_error", events.EventTypeFailure, events.CauseRetryExhausted, slog.LevelError, session.StatusFailed},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			capture := captureTurnEndLogs(t)
			in := CommitTerminalEventInput{
				SessionID: sid,
				Turn:      3,
				EventType: tc.eventType,
				Payload:   json.RawMessage(`{"error_detail":"` + seeded + `"}`),
				Cause:     tc.cause,
			}
			logTurnEndRecord(context.Background(), in, subject)

			entries := capture.snapshot()
			require.Len(t, entries, 1, "one terminal event must emit exactly one record")
			e := entries[0]
			assert.Equal(t, tc.wantLevel, e.level)
			assert.Equal(t, events.RecordTurnEnd, e.attrs[events.AttrRecord])
			assert.Equal(t, sid.String(), e.attrs[events.AttrSessionID])
			assert.Equal(t, "3", e.attrs[events.AttrTurn])
			assert.Equal(t, string(tc.cause), e.attrs[events.AttrCause])
			assert.Equal(t, string(tc.wantState), e.attrs[events.AttrSessionState])
			assert.Equal(t, subject.Iss, e.attrs[events.AttrUserIss])
			assert.Equal(t, subject.Sub, e.attrs[events.AttrUserSub])
			assert.Len(t, e.attrs, 7, "the record carries exactly the shared operational fields")
			assertTurnEndNoText(t, entries, seeded)
		})
	}
}

// turnEndTerminalCause is one CommitTerminalEvent call's event type and Cause.
type turnEndTerminalCause struct {
	eventType string
	cause     events.RecordCause
}

// turnEndTerminalCauses collects every CommitTerminalEvent input it is shown.
type turnEndTerminalCauses struct {
	mu    sync.Mutex
	calls []turnEndTerminalCause
}

func (c *turnEndTerminalCauses) record(in CommitTerminalEventInput) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, turnEndTerminalCause{eventType: in.EventType, cause: in.Cause})
}

// terminalCausesFor returns the Cause of every recorded call whose event
// type is eventType.
func (c *turnEndTerminalCauses) terminalCausesFor(eventType string) []events.RecordCause {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []events.RecordCause
	for _, call := range c.calls {
		if call.eventType == eventType {
			out = append(out, call.cause)
		}
	}
	return out
}

// wireTurnEndCauseActivities registers the shared mocks for the Cause
// wiring tests. It leaves SumCost and CallModel to each test, as the
// existing cap tests do, so no activity is registered twice.
func wireTurnEndCauseActivities(env *testsuite.TestWorkflowEnvironment, def session.AgentDefinition, seen *turnEndTerminalCauses) {
	registerActivityStubs(env)
	env.OnActivity(ActivityUpdateSessionStatus, mock.Anything, mock.Anything).
		Return(UpdateSessionStatusResult{}, nil)
	env.OnActivity(ActivityResolveAgentDefinition, mock.Anything, mock.Anything).
		Return(compactResolveResult("test-model", def), nil)
	env.OnActivity(ActivityBuildContext, mock.Anything, mock.Anything).
		Return(BuildContextResult{EventIDs: []uuid.UUID{uuid.New()}}, nil)
	env.OnActivity(ActivityCommitTurn, mock.Anything, mock.Anything).
		Return(CommitTurnResult{Done: false}, nil)
	env.OnActivity(ActivityCommitTerminalEvent, mock.Anything, mock.Anything).
		Return(CommitTerminalEventResult{}, nil).
		Run(func(args mock.Arguments) {
			seen.record(args.Get(1).(CommitTerminalEventInput))
		})
}

// TestTurnEndRecord_TurnCap_TerminalEventCarriesTurnCause: the turn cap
// trips on turn two, and its capped event carries CauseTurnCap.
func TestTurnEndRecord_TurnCap_TerminalEventCarriesTurnCause(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()

	seen := &turnEndTerminalCauses{}
	wireTurnEndCauseActivities(env, session.AgentDefinition{MaxTurns: 2, MaxCostUSD: 100}, seen)
	env.OnActivity(ActivitySumCost, mock.Anything, mock.Anything).
		Return(SumCostResult{CostUSD: 0}, nil)
	wireSuccessfulCallModel(env)

	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(SignalSendTurn, SendTurnSignal{Input: "turn one"})
	}, time.Second)
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(SignalSendTurn, SendTurnSignal{Input: "turn two"})
	}, 2*time.Second)

	env.ExecuteWorkflow(SessionWorkflow, SessionWorkflowInput{SessionID: testSessionID()})
	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())

	assert.Equal(t, []events.RecordCause{events.CauseTurnCap}, seen.terminalCausesFor(events.EventTypeCapped))
	assert.Empty(t, seen.terminalCausesFor(events.EventTypeFailure))
}

// TestTurnEndRecord_CostCap_TerminalEventCarriesSpendCause: the cost cap
// trips on turn one, and its capped event carries CauseSpendCap.
func TestTurnEndRecord_CostCap_TerminalEventCarriesSpendCause(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()

	seen := &turnEndTerminalCauses{}
	wireTurnEndCauseActivities(env, session.AgentDefinition{MaxTurns: 100, MaxCostUSD: 0.50}, seen)
	wireSuccessfulCallModel(env)
	// Before the turn SumCost reads 0; after it, the committed cost reaches the cap.
	var sumCalls int
	var sumMu sync.Mutex
	env.OnActivity(ActivitySumCost, mock.Anything, mock.Anything).
		Return(func(ctx context.Context, _ SumCostInput) (SumCostResult, error) {
			sumMu.Lock()
			defer sumMu.Unlock()
			sumCalls++
			if sumCalls == 1 {
				return SumCostResult{CostUSD: 0}, nil
			}
			return SumCostResult{CostUSD: 0.50}, nil
		})

	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(SignalSendTurn, SendTurnSignal{Input: "turn one"})
	}, time.Second)

	env.ExecuteWorkflow(SessionWorkflow, SessionWorkflowInput{SessionID: testSessionID()})
	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())

	assert.Equal(t, []events.RecordCause{events.CauseSpendCap}, seen.terminalCausesFor(events.EventTypeCapped))
}

// TestTurnEndRecord_ToolIterationCap_TerminalEventCarriesToolIterationCause:
// the tool-iteration guardrail trips after MaxToolIterations model calls.
func TestTurnEndRecord_ToolIterationCap_TerminalEventCarriesToolIterationCause(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()

	seen := &turnEndTerminalCauses{}
	wireTurnEndCauseActivities(env, session.AgentDefinition{MaxTurns: 100, MaxCostUSD: 100, MaxToolIterations: 2}, seen)
	env.OnActivity(ActivitySumCost, mock.Anything, mock.Anything).
		Return(SumCostResult{CostUSD: 0}, nil)

	alwaysToolCalls := llm.Response{
		Message:   llm.Message{Role: llm.RoleAssistant},
		ToolCalls: []llm.ToolCall{{ID: "call-1", Name: "search", Arguments: "{}"}},
	}
	callModelFn, _ := sequencedCallModel([]llm.Response{alwaysToolCalls, alwaysToolCalls, alwaysToolCalls})
	env.OnActivity(ActivityCallModel, mock.Anything, mock.Anything).Return(callModelFn)
	env.OnActivity(ActivityDispatchTool, mock.Anything, mock.Anything).Return(DispatchToolResult{}, nil)
	env.OnActivity(ActivityCommitToolLoopIteration, mock.Anything, mock.Anything).
		Return(CommitToolLoopIterationResult{}, nil)

	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(SignalSendTurn, SendTurnSignal{Input: "turn one"})
	}, time.Second)

	env.ExecuteWorkflow(SessionWorkflow, SessionWorkflowInput{SessionID: testSessionID()})
	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())

	assert.Equal(t, []events.RecordCause{events.CauseToolIterationCap}, seen.terminalCausesFor(events.EventTypeCapped))
}

// TestTurnEndRecord_ModelFailure_TerminalEventCarriesErrorCause: a model
// error that ends the session failed carries CauseError. The testsuite
// reports no retry-exhaustion state, so CauseRetryExhausted is covered by
// TestTurnEndRecord_ErrorCauseLabels_RetryExhaustionIsDistinct.
func TestTurnEndRecord_ModelFailure_TerminalEventCarriesErrorCause(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()

	seen := &turnEndTerminalCauses{}
	wireTurnEndCauseActivities(env, session.AgentDefinition{MaxTurns: 100, MaxCostUSD: 100}, seen)
	env.OnActivity(ActivitySumCost, mock.Anything, mock.Anything).
		Return(SumCostResult{CostUSD: 0}, nil)
	env.OnActivity(ActivityCallModel, mock.Anything, mock.Anything).
		Return(CallModelResult{}, errors.New("call model: 500 upstream error"))

	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(SignalSendTurn, SendTurnSignal{Input: "turn one"})
	}, time.Second)

	env.ExecuteWorkflow(SessionWorkflow, SessionWorkflowInput{SessionID: testSessionID()})
	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())

	assert.Equal(t, []events.RecordCause{events.CauseError}, seen.terminalCausesFor(events.EventTypeFailure))
	assert.Empty(t, seen.terminalCausesFor(events.EventTypeCapped))
}
