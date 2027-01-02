// Package main is whagent-net's Temporal worker (issue #2114;
// ARCHITECTURE.md "Session workflow", "Component map"): one long-lived
// SessionWorkflow execution per session, started by whagent_net/api's
// StartSession with workflow ID == session ID (LB2), plus the per-turn
// activities it drives. Unlike tools/app_registry/worker (release,
// writeback, outbox each their own subpackage) this worker hosts exactly
// one workflow, so main.go/workflow.go/activities.go/context.go all live
// flat in this one package rather than splitting into a workflow-specific
// subpackage -- there is nothing else here for a subpackage boundary to
// protect yet.
//
// # Determinism
//
// SessionWorkflow is replayed by the Temporal SDK, so its code must be
// deterministic: no direct network/disk I/O, no time.Now(), nothing that
// could produce a different result on replay than it did the first time.
// Every side effect (resolving the agent definition, building context,
// calling the model, committing transcript events, writing session
// status) lives behind the activity methods on *Activities (activities.go,
// context.go) and is invoked only via workflow.ExecuteActivity -- mirrors
// tools/app_registry/worker/release/workflow.go's and
// audience_score_system/worker/sync's identical discipline and
// AGENTS.md/PLAN.md's "Workflow determinism" hazard. workflow.WithCancel/
// workflow.Go/workflow.NewSelector/workflow.NewBufferedChannel (below) are
// all part of the Temporal SDK's deterministic workflow API -- safe to use
// here for exactly that reason, unlike a raw goroutine/channel/select.
//
// # NFR1 -- Temporal versioning discipline
//
// Every change to this workflow's code must go through workflow.GetVersion
// (or equivalent) so a run already open across a deploy continues
// correctly under the new code rather than replaying into a
// non-determinism error (see ARCHITECTURE.md "Workflow versioning
// (NFR1)"). Convention for this package: one change ID per
// behavior-changing edit, named "session-workflow-<short-slug>", added at
// the exact point in SessionWorkflow/processTurn where the new branch
// diverges from old behavior:
//
//	v := workflow.GetVersion(ctx, "session-workflow-<slug>", workflow.DefaultVersion, 1)
//	if v >= 1 {
//	    // new behavior
//	} else {
//	    // old behavior, preserved for any run already open when this
//	    // change deployed
//	}
//
// updateSessionStatus below (change ID "session-workflow-status-
// transitions") was this convention's first real usage (issue #2114): the
// Scaffold-phase loop never wrote `sessions.status` at all, so that
// Implementation-phase addition of a genuinely new control-flow branch was
// exactly the shape NFR1 exists to protect. issue #2119 (turn/cost caps,
// terminal classification, failure events) is the second: every new
// branch it adds to processTurn -- the pre/post cap checks (evaluateCaps)
// and the classify-and-commit failure path (failTurn) -- lives behind one
// shared change ID, "session-workflow-cap-enforcement", gated at the top
// of processTurn, per this task's own scope note (one change ID per task
// here, not per individual branch, since every branch this task adds
// ships in the same deploy and a run open across that deploy must keep
// taking the pre-#2119 path for all of them uniformly, not some subset).
// issue #2121 (agent definition seeding, tool dispatch wiring, M1
// close-out) is the third: its own change ID,
// "session-workflow-tool-dispatch", gates the ActivityListToolDefinitions
// call ahead of ActivityCallModel and the per-tool-call
// ActivityDispatchTool loop after it, both added to processTurn below.
// "add the inner tool loop" is the fourth: its own change ID,
// "session-workflow-tool-loop", gates replacing that single dispatch-once
// pass with a bounded loop back to ActivityCallModel (dispatch this
// response's tool calls, commit an intermediate assistant-message event via
// the new ActivityCommitToolLoopIteration, rebuild context, call the model
// again) that keeps running until a response has no more tool calls or
// maxToolIterations (caps.go) is reached, in which case the turn ends
// capped with session.CapKindToolIterations -- see processTurn's own doc
// comment below for the full sequence. A run already open when this change
// deploys keeps taking the old single-pass path (v ==
// workflow.DefaultVersion for this changeID), dispatching whatever tool
// calls the turn's one model response carried and committing the turn
// immediately after, exactly as before this task.
// M4's "search-mode per-turn Tools resolution" (issue #2669, root plan
// #2602) is the fifth: its own change ID,
// "session-workflow-tool-search-loading". Issue #2673 (FR10, same
// milestone) extends this same change ID rather than adding a sixth: it
// moves the GetVersion("session-workflow-tool-search-loading", ...) call
// itself to ahead of ActivityBuildContext (previously it sat immediately
// before ActivityListToolDefinitions, inside the toolVersion >= 1 block,
// i.e. after ActivityBuildContext), so a search-mode turn's Tools are
// known before BuildContext runs and can be charged against FR10's shared
// budget. A search-mode turn now runs ActivityUnlockedTools ->
// ActivityListToolDefinitions -> ActivityBuildContext; a bulk-mode turn's
// order is untouched: ActivityBuildContext -> ActivityListToolDefinitions,
// exactly as #2669 left it, since toolVersion's own GetVersion call is not
// moved (processTurn's doc comment on why that one specifically must stay
// put). A run already open across this deploy keeps taking the pre-M4
// path for every definition, search-mode or not: no ActivityUnlockedTools
// call, and a zero-valued ListToolDefinitionsInput.Mode/Unlocked, which
// tools.ListToolDefinitions treats as bulk regardless of the resolved
// definition's actual ToolLoadingMode.
// M5's "SessionWorkflow status_change emission" (issue #2753, root plan
// #2747) is the sixth: its own change ID,
// "session-workflow-status-change-event", gates commitStatusChangeEvent's
// new ActivityCommitTerminalEvent call inside updateSessionStatus -- see
// commitStatusChangeEvent's own doc comment below. A run already open
// across this deploy keeps taking the pre-M5 path: updateSessionStatus
// writes the session's status without committing any status_change
// transcript event first.
// The idle expiry change (ResolveIdleTimeout at start, see idle.go) is gated
// behind "session-workflow-idle-expiry": a pre-change run never calls it and
// starts an idle clock only when the pre-deploy ArmIdleTimer sweep arrives.
// Code execution (`run_python` tool exposure, dispatch, and metadata-only
// artifact guidance) is gated behind "session-workflow-code-execution": a
// pre-change run never sets CodeExecution/ToolResultOffloadMode on activity
// inputs and dispatches run_python through ActivityDispatchTool like any other
// unknown tool name.
// Response contract enforcement is gated behind
// "session-workflow-response-contract" (resolveTurnResponseContract,
// buffered CallModel contract inputs, progress/outcome commits and
// correction cost-cap handling).
// The next behavior-changing edit to this file must add its own change ID
// the same way.
//
// # Implementation status (issues #2114, #2119, #2121)
//
// SessionWorkflow's signal-per-turn loop, Stop/cancellation handling,
// session-status transitions, turn/cost cap enforcement (FR6/FR7), tool
// dispatch (FR8, FR10, FR11), the inner tool-call loop and its own
// tool-iteration cap (session.CapKindToolIterations), and failure
// classification (FR2/FR3) are all real. Still deferred: CommitTurnResult.
// Done (activities.go) is always false (no task yet teaches CommitTurn to
// recognize a real agent-initiated finish signal), so this workflow can
// reach `awaiting_input`, `stopped`, `capped`, or `failed`, but never `done`.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"go.temporal.io/sdk/log"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/whale-net/everything/whagent_net/events"
	"github.com/whale-net/everything/whagent_net/llm"
	whagentpb "github.com/whale-net/everything/whagent_net/protos"
	"github.com/whale-net/everything/whagent_net/session"
	"github.com/whale-net/everything/whagent_net/worker/tools"
)

// TaskQueue is the Temporal task queue SessionWorkflow and its activities
// are registered/dispatched on. A constant (not env-configurable) because
// nothing outside this binary needs to override it -- api starts/signals
// workflows on this same queue name, not via TEMPORAL_TASK_QUEUE (see
// libs/go/temporal's Config.TaskQueue doc comment for the same
// distinction tools/app_registry/worker/writeback.TaskQueue draws).
const TaskQueue = "whagent-net-session"

// Signal name constants. SendTurn (FR1) delivers one turn's user input to
// a running SessionWorkflow; Stop (FR1) requests immediate, best-effort
// interruption of whatever the session is doing right now.
const (
	SignalSendTurn = "SendTurn"
	SignalStop     = "Stop"
)

// SessionWorkflowInput is SessionWorkflow's single argument. SessionID is
// carried explicitly (rather than read back from workflow.GetInfo) so
// activities and processTurn depend on a plain value, not the Temporal SDK
// context -- the same "activities depend on the interface, not on
// Temporal-specific state" discipline the package doc comment's
// Determinism section describes for I/O.
type SessionWorkflowInput struct {
	SessionID uuid.UUID
	// IdleTimeoutSeconds is the session's effective idle timeout, resolved by
	// api StartSession and fixed in workflow history. Zero means the caller
	// did not resolve one (runs started before this field existed).
	IdleTimeoutSeconds int32
}

// SendTurnSignal is SendTurn's signal payload -- mirrors
// whagent_net/protos/session.proto's SendTurnRequest.input field (the only
// caller-supplied field besides session_id, which is already the workflow
// ID and so is never re-sent in the signal itself).
type SendTurnSignal struct {
	Input string
	// ResponseOverride is the optional one-turn response contract override;
	// nil inherits the pinned settings.
	ResponseOverride *whagentpb.TurnResponseOverride
	// HostContext is the optional host-supplied untrusted context; empty when
	// the host sent none.
	HostContext string
}

// defaultActivityOptions applies to every activity SessionWorkflow
// executes, unless overridden per call site. MaximumAttempts is bounded --
// no infinite retry -- matching every other workflow precedent in this
// repo (tools/app_registry/worker/writeback, audience_score_system/worker/
// sync). Sized for the store-backed activities (BuildContext,
// ListToolDefinitions, CommitTurn, the dispatch bookkeeping), which are
// Postgres reads and writes and finish in milliseconds. The one activity
// that is categorically not of that kind -- CallModel, which waits on a
// third-party inference provider -- overrides it; see
// callModelActivityOptions.
var defaultActivityOptions = workflow.ActivityOptions{
	StartToCloseTimeout: 2 * time.Minute,
	RetryPolicy: &temporal.RetryPolicy{
		MaximumAttempts: 5,
	},
}

// callModelActivityOptions overrides defaultActivityOptions for the
// ActivityCallModel call sites, because an LLM completion is bounded by
// neither a database nor our own latency budget.
//
// The 2-minute default was measurably wrong for it. In dev, a
// research-agent turn's model calls ran 95s, 96s, 99s, 89s and 150s --
// each one either brushing or crossing the 2-minute ceiling, and the
// 150s one only completing because Temporal retried it. Every such retry
// re-sends the entire request to the provider and is billed for it, while
// the abandoned attempt records PromptTokens: 0, so the cost cap that
// was supposed to bound spend silently under-counts exactly the calls
// that overspend. Five attempts at a ceiling the call cannot meet turns
// one slow model into ten minutes of duplicated, unbilled-to-us work.
//
// 5 minutes is the ceiling for a single attempt, 3 attempts the total
// budget: enough headroom for a genuinely slow model on a large context,
// few enough that a hopeless call still fails in minutes rather than
// consuming a turn's entire wall clock. This is a ceiling, not a target --
// the context budget in budget.go is what keeps a normal call fast; this
// only stops a slow one from being killed and re-sent. A web-searching call
// runs its searches (at most session.MaxWebSearchMaxSearches) inside the
// same attempt, under the same ceiling.
var callModelActivityOptions = workflow.ActivityOptions{
	StartToCloseTimeout: 5 * time.Minute,
	RetryPolicy: &temporal.RetryPolicy{
		MaximumAttempts: 3,
	},
}

// modelFailureUsageChangeID gates terminal commits for unusable responses with unrecorded usage.
const modelFailureUsageChangeID = "session-workflow-model-failure-usage"

const toolLoopTerminalUsageChangeID = "session-workflow-tool-loop-terminal-usage"

const stoppedTurnUsageChangeID = "session-workflow-stopped-turn-usage"

// codeExecutionChangeID gates exposing/dispatching run_python and passing
// artifact-guidance flags to CallModel (NFR1).
const codeExecutionChangeID = "session-workflow-code-execution"

// contextChainChangeID gates threading compact context references instead of
// full event-ID lists through processTurn's activity inputs/outputs (NFR1).
const contextChainChangeID = "session-workflow-context-chain"

// runPythonContextRefsChangeID gates passing the compact context-reference
// version on RunPythonInput (NFR1).
const runPythonContextRefsChangeID = "session-workflow-run-python-context-refs"

// runPythonActivityOptions bounds ActivityRunPython execution time and retries.
// A run can execute up to DefaultMontyMaxSubcalls call_tool subcalls, each a
// round-trip to a remote MCP server, so the ceiling allows MCP latency beyond
// the 2-minute default.
var runPythonActivityOptions = workflow.ActivityOptions{
	StartToCloseTimeout: 5 * time.Minute,
	RetryPolicy: &temporal.RetryPolicy{
		MaximumAttempts: 3,
	},
}

// SessionWorkflow is the long-lived, one-per-session loop (LB2,
// ARCHITECTURE.md "Session workflow"): started by api.StartSession with
// workflow ID == in.SessionID, it never returns between turns. It blocks
// on SignalSendTurn/SignalStop while in the `awaiting_input` status,
// writes `running` for the duration of a signalled turn (runTurn), then
// writes `awaiting_input` again (or `done`, once a future task teaches
// CommitTurn real terminal classification) once the turn finishes. It
// exits, writing `stopped`, on a SignalStop (FR1's emergency-brake path,
// whether it arrives between turns or cancels an in-flight turn) or an
// unrecoverable processTurn error.
//
// Bounded tasks (~100 turns) are the target; Continue-As-New is
// deliberately not used here -- see ARCHITECTURE.md "Session workflow".
func SessionWorkflow(ctx workflow.Context, in SessionWorkflowInput) error {
	ctx = workflow.WithActivityOptions(ctx, defaultActivityOptions)
	logger := workflow.GetLogger(ctx)

	turnCh := workflow.GetSignalChannel(ctx, SignalSendTurn)
	stopCh := workflow.GetSignalChannel(ctx, SignalStop)
	armCh := workflow.GetSignalChannel(ctx, SignalArmIdleTimer)

	idle := &idleState{}
	if workflow.GetVersion(ctx, idleExpiryChangeID, workflow.DefaultVersion, 1) >= 1 {
		var resolved ResolveIdleTimeoutResult
		if err := workflow.ExecuteActivity(ctx, ActivityResolveIdleTimeout, in.SessionID).Get(ctx, &resolved); err != nil {
			return err
		}
		idle.timeout = resolved.EffectiveTimeout
	}

	if err := updateSessionStatus(ctx, in.SessionID, 0, session.StatusAwaitingInput, nil); err != nil {
		return err
	}

	turn := 0
	for {
		waited, signal := awaitInput(ctx, idle, turnCh, stopCh, armCh)

		if waited == waitStop {
			// Nothing is in flight in this branch (awaitInput only ever
			// unblocks between turns, where the session is already idle) --
			// writing `stopped` is the only work left to do.
			logger.Info("session stop signal received while awaiting input", "session_id", in.SessionID.String(), "turn", turn)
			return updateSessionStatus(ctx, in.SessionID, turn, session.StatusStopped, nil)
		}
		if waited == waitExpired {
			logger.Info("session idle timeout elapsed while awaiting input", "session_id", in.SessionID.String(), "turn", turn)
			return updateSessionStatusWithReason(ctx, in.SessionID, turn, session.StatusExpired, nil, events.StatusChangeReasonIdleTimeout)
		}

		turn++
		if err := updateSessionStatus(ctx, in.SessionID, turn, session.StatusRunning, nil); err != nil {
			return err
		}

		outcome, err := runTurn(ctx, stopCh, in.SessionID, turn, signal, logger)
		if err != nil {
			return err
		}
		if outcome.stopped {
			return updateSessionStatusWithUsage(ctx, in.SessionID, turn, session.StatusStopped, nil, "", outcome.stoppedUsage)
		}
		if outcome.failed {
			// FR2/FR3: category/detail are exactly what failTurn
			// (processTurn) already classified and committed to the
			// failure transcript event -- never recomputed here, so
			// GetSession and that event always agree.
			category, detail := outcome.errorCategory, outcome.errorDetail
			return updateSessionStatus(ctx, in.SessionID, turn, session.StatusFailed, &session.TerminalReason{
				ErrorCategory: &category,
				ErrorDetail:   &detail,
			})
		}
		if outcome.capped {
			// FR6/FR7: capKind is exactly what cappedTurn (processTurn)
			// already committed to the capped transcript event.
			capKind := outcome.capKind
			return updateSessionStatus(ctx, in.SessionID, turn, session.StatusCapped, &session.TerminalReason{
				CapKind: &capKind,
			})
		}

		nextStatus := session.StatusAwaitingInput
		if outcome.done {
			nextStatus = session.StatusDone
		}
		if err := updateSessionStatusWithReason(ctx, in.SessionID, turn, nextStatus, nil, outcome.doneReason); err != nil {
			return err
		}
		if outcome.done {
			return nil
		}
	}
}

// turnOutcome is runTurn's result: at most one of done/stopped/failed/
// capped is ever set when err is nil (none set means the turn simply
// completed and the session should keep waiting for the next signalled
// turn). errorCategory/errorDetail are only meaningful when failed is
// true; capKind is only meaningful when capped is true.
type turnOutcome struct {
	done         bool
	stopped      bool
	stoppedUsage *TerminalTurnUsage
	failed       bool
	capped       bool

	errorCategory session.ErrorCategory
	errorDetail   string
	capKind       session.CapKind
	doneReason    string
}

// turnGoroutineResult carries processTurn's result across the
// workflow.Go coroutine boundary in runTurn.
type turnGoroutineResult struct {
	commit CommitTurnResult
	err    error
}

// turnUsageSettlement tracks what a stopped turn still owes after its coroutine drains.
// waitCtx survives Stop so the workflow can receive a cancelled model call's usage.
type turnUsageSettlement struct {
	waitCtx workflow.Context
	pending *TerminalTurnUsage
}

func (u *turnUsageSettlement) modelCall(ctx workflow.Context, in CallModelInput, result *CallModelResult) error {
	opts := callModelActivityOptions
	waitCtx := ctx
	if u != nil {
		opts.WaitForCancellation = true
		opts.HeartbeatTimeout = 10 * time.Second
		waitCtx = u.waitCtx
	}
	return workflow.ExecuteActivity(workflow.WithActivityOptions(ctx, opts), ActivityCallModel, in).Get(waitCtx, result)
}

func (u *turnUsageSettlement) track(resolved ResolveAgentDefinitionResult, current *CallModelResult, prior CommitToolLoopIterationResult) {
	if u == nil {
		return
	}
	u.pending = nil
	if current != nil && !current.UsageRecorded && (current.UnrecordedUsage != nil || hasReportedUsage(current.Response.Usage)) {
		u.pending = terminalModelUsage(resolved, *current, prior)
	} else if prior != (CommitToolLoopIterationResult{}) {
		u.pending = terminalModelUsage(resolved, CallModelResult{UsageRecorded: true}, prior)
	}
}

// Let a usage commit that started before Stop finish, so the stopped event never bills it again.
func (u *turnUsageSettlement) commitContext(ctx workflow.Context) workflow.Context {
	if u != nil && u.pending != nil && ctx.Err() == nil {
		return u.waitCtx
	}
	return ctx
}

// runTurn runs processTurn under a cancellable child context, racing it
// against stopCh so a Stop signal that arrives mid-turn interrupts
// whatever activity is currently in flight rather than waiting for it to
// finish (FR1: "an in-flight tool call or in-flight model call is
// cancelled, not allowed to run to completion"). This is the
// "cancellable-context wiring... guarding the case where Stop arrives
// mid-turn instead of between turns" the package doc comment's
// Implementation-status section describes.
func runTurn(ctx workflow.Context, stopCh workflow.ReceiveChannel, sessionID uuid.UUID, turn int, signal SendTurnSignal, logger log.Logger) (turnOutcome, error) {
	turnCtx, cancelTurn := workflow.WithCancel(ctx)
	defer cancelTurn()

	var settlement *turnUsageSettlement
	if workflow.GetVersion(ctx, stoppedTurnUsageChangeID, workflow.DefaultVersion, 1) >= 1 {
		settlement = &turnUsageSettlement{}
	}
	resultCh := workflow.NewBufferedChannel(ctx, 1)
	workflow.Go(turnCtx, func(gctx workflow.Context) {
		if settlement != nil {
			settlement.waitCtx, _ = workflow.NewDisconnectedContext(gctx)
		}
		commitResult, err := processTurn(gctx, sessionID, turn, signal, settlement)
		resultCh.Send(gctx, turnGoroutineResult{commit: commitResult, err: err})
	})

	var result turnGoroutineResult
	stopped := false
	sel := workflow.NewSelector(ctx)
	sel.AddReceive(resultCh, func(c workflow.ReceiveChannel, more bool) {
		c.Receive(ctx, &result)
	})
	sel.AddReceive(stopCh, func(c workflow.ReceiveChannel, more bool) {
		var empty struct{}
		c.Receive(ctx, &empty)
		stopped = true
	})
	sel.Select(ctx)

	if stopped {
		logger.Info("session stop signal received mid-turn; cancelling in-flight work", "session_id", sessionID.String(), "turn", turn)
		cancelTurn()

		// Drain cancellation before reading the last charge or publishing Stop.
		drain := workflow.NewSelector(ctx)
		drain.AddReceive(resultCh, func(c workflow.ReceiveChannel, more bool) {
			c.Receive(ctx, &result)
		})
		drain.Select(ctx)
		outcome := turnOutcome{stopped: true}
		if settlement != nil && result.err != nil {
			outcome.stoppedUsage = settlement.pending
		}
		return outcome, nil
	}

	if result.err != nil {
		return turnOutcome{}, result.err
	}
	return turnOutcome{
		done:          result.commit.Done,
		failed:        result.commit.Failed,
		capped:        result.commit.Capped,
		errorCategory: result.commit.ErrorCategory,
		errorDetail:   result.commit.ErrorDetail,
		capKind:       result.commit.CapKind,
		doneReason:    result.commit.DoneReason,
	}, nil
}

// dispatchToolCall executes one model-requested tool call: ActivitySearchTools
// (FR4, the write half of FR5) when call is a search-mode search_tools call,
// ActivityDispatchTool (FR2/FR8/FR10/FR11) otherwise -- the ordinary,
// unchanged dispatch path every non-search_tools call still takes, including
// a search_tools call in a bulk-mode session (which falls through to
// ActivityDispatchTool and fails with the existing "no configured server
// exposes this tool" error, since search_tools is never offered in bulk
// mode, FR2, and no domain server may expose it, FR8).
//
// Gated by the same "session-workflow-tool-search-loading" change ID #2669
// added at the ActivityListToolDefinitions call site above -- extended here
// to its dispatch-time branch rather than given a second change ID, per
// this file's NFR1 doc comment ("one change ID per behavior-changing
// edit... unless it diverges at a different point"): this is the same
// milestone branch, just reached from two call sites within one turn.
// workflow.GetVersion caches its decision per change ID within one workflow
// execution, so calling it again here returns the identical value the
// ActivityListToolDefinitions call site already recorded, without writing a
// second marker.
//
// mode/unlocked are processTurn's toolMode/toolUnlocked, the exact values
// ActivityListToolDefinitions resolved this turn's tools from -- threaded
// through verbatim into DispatchToolInput.Mode/.Unlocked so dispatch's
// search-mode refusal gate (FR9) always agrees with what was offered, never
// a value re-derived here.
func dispatchToolCall(ctx workflow.Context, sessionID uuid.UUID, turn int, callIndex int, resolved ResolveAgentDefinitionResult, call llm.ToolCall, mode session.ToolLoadingMode, unlocked []string) error {
	if workflow.GetVersion(ctx, codeExecutionChangeID, workflow.DefaultVersion, 1) >= 1 && resolved.CodeExecution && call.Name == tools.RunPythonName {
		runIn := RunPythonInput{
			SessionID:    sessionID,
			Turn:         turn,
			CallIndex:    callIndex,
			CallID:       call.ID,
			RawArguments: call.Arguments,
		}
		if v := workflow.GetVersion(ctx, runPythonContextRefsChangeID, workflow.DefaultVersion, 1); v >= 1 {
			runIn.ContextRefsVersion = int(v)
		}
		return workflow.ExecuteActivity(workflow.WithActivityOptions(ctx, runPythonActivityOptions), ActivityRunPython, runIn).Get(ctx, nil)
	}

	searchVersion := workflow.GetVersion(ctx, "session-workflow-tool-search-loading", workflow.DefaultVersion, 1)
	if searchVersion >= 1 && resolved.ToolLoadingMode == session.ToolLoadingModeSearch && call.Name == tools.SearchToolsName {
		searchIn := SearchToolsInput{
			SessionID:    sessionID,
			AgentID:      resolved.AgentID,
			DefinitionID: resolved.DefinitionID,
			Turn:         turn,
			CallIndex:    callIndex,
			Call:         call,
		}
		return workflow.ExecuteActivity(ctx, ActivitySearchTools, searchIn).Get(ctx, nil)
	}

	dispatchIn := DispatchToolInput{
		SessionID:             sessionID,
		AgentID:               resolved.AgentID,
		DefinitionID:          resolved.DefinitionID,
		Turn:                  turn,
		CallIndex:             callIndex,
		Call:                  call,
		Mode:                  mode,
		Unlocked:              unlocked,
		ToolResultOffloadMode: resolved.ToolResultOffloadMode,
	}
	return workflow.ExecuteActivity(ctx, ActivityDispatchTool, dispatchIn).Get(ctx, nil)
}

// processTurn runs one turn's activity sequence (ARCHITECTURE.md "Session
// workflow"): resolve the current agent definition, check caps (FR6/FR7,
// "before" half), build context, list the tools this turn's model call may
// use (FR8), call the model, then -- "add the inner tool loop" -- while the
// model keeps requesting tool calls: dispatch them (FR8/FR10/FR11), commit
// an intermediate assistant-message event, re-check the turn/cost caps
// against this turn's own running cost, rebuild context, and call the model
// again, until a response has no more tool calls or the agent definition's
// MaxToolIterations is reached (in which case the turn ends capped with
// session.CapKindToolIterations). Once the model stops requesting tools,
// commit the turn (folding in every loop iteration's usage), check caps
// again ("after" half), then return. Any activity error along the way is
// routed to failTurn (FR2/FR3) instead of propagating as a raw workflow
// error -- see failTurn's doc comment for why.
//
// issue #2119's change ID ("session-workflow-cap-enforcement", this
// file's package doc comment "NFR1") gates every branch below that did
// not exist before this task: for a run already open when this change
// deploys, v == workflow.DefaultVersion and processTurn takes exactly the
// pre-#2119 path -- no cap check, and an activity error still propagates
// as a raw error (the old, pre-failTurn behavior) rather than writing a
// failed status.
func processTurn(ctx workflow.Context, sessionID uuid.UUID, turn int, in SendTurnSignal, settlement *turnUsageSettlement) (CommitTurnResult, error) {
	// contextChainVersion gates compact context references: under v1,
	// BuildContext persists the event-ID list as an immutable context record
	// and the workflow threads only its ContextHeadID (plus the definition ID)
	// across activity inputs/outputs (FR6/NFR1).
	contextChainVersion := workflow.GetVersion(ctx, contextChainChangeID, workflow.DefaultVersion, 1)
	v := workflow.GetVersion(ctx, "session-workflow-cap-enforcement", workflow.DefaultVersion, 1)
	// turnCapAfterFinal moves the turn cap out of the tool loop and onto the
	// post-final-response check, and adds the single-turn done outcome (a
	// max_turns of 1 ends as done, not capped). Runs opened before it deploys
	// keep the in-loop turn cap and capped-on-first-turn behavior.
	turnCapAfterFinal := workflow.GetVersion(ctx, "session-workflow-turn-cap-after-final", workflow.DefaultVersion, 1)
	responseContractVersion := workflow.GetVersion(ctx, responseContractChangeID, workflow.DefaultVersion, 1)

	var resolved ResolveAgentDefinitionResult
	if err := workflow.ExecuteActivity(ctx, ActivityResolveAgentDefinition, sessionID).Get(ctx, &resolved); err != nil {
		if v == workflow.DefaultVersion {
			return CommitTurnResult{}, err
		}
		return failTurn(ctx, sessionID, turn, err)
	}

	var responseContract *ResponseContract
	if responseContractVersion >= 1 {
		resolvedContract, err := resolveTurnResponseContract(resolved.ResponseSettings, in.ResponseOverride)
		if err != nil {
			return failTurn(ctx, sessionID, turn, err)
		}
		responseContract = resolvedContract
	}

	if v >= 1 {
		// "Before" half of FR6/FR7's "before each turn and after each LLM
		// response" (ARCHITECTURE.md "Guardrails"): evaluated against
		// turn-1 (turns already completed, not this one), so the turn
		// that actually reaches a cap is still allowed to run once and
		// produce its own transcript event -- see evaluateCaps' doc
		// comment for the full reasoning. In ordinary operation this
		// never trips (the "after" check on the prior turn already ended
		// the session and this workflow's own loop never calls
		// processTurn again once terminal); it exists as defense in
		// depth against a resumed/replayed run whose prior "after" check
		// committed the cap event but was interrupted before the session
		// status write landed.
		check, err := evaluateCaps(ctx, sessionID, turn-1, resolved)
		if err != nil {
			return failTurn(ctx, sessionID, turn, err)
		}
		if check.Capped {
			return cappedTurn(ctx, sessionID, turn, check.CapKind)
		}
	}

	// searchVersion gates M4's search-based tool loading (root plan #2602)
	// and, as of issue #2673 (FR10), WHERE in this sequence that gate is
	// even checked: a search-mode turn's Tools must be resolved BEFORE
	// ActivityBuildContext runs, so BuildContext can charge them against
	// FR10's shared budget (worker/budget.go's fitToBudget) instead of
	// building context blind to them. Checked here, ahead of
	// ActivityBuildContext, under the SAME "session-workflow-tool-search-
	// loading" change ID #2669 introduced -- extended at the exact point
	// control flow newly diverges, per this file's NFR1 doc comment.
	//
	// Moving where this GetVersion call sits is the one part of this
	// reordering that could look like an NFR1 hazard, so the reasoning for
	// why it is safe: this change ID has no marker recorded in any history
	// from before this task (issue #2669 is the same deploy that
	// introduced it), so workflow.GetVersion's documented default-version
	// fallback for a changeID absent from history applies here exactly as
	// it does at #2669's own original call site -- there is nothing an
	// older recorded history could have positioned differently for this
	// changeID to conflict with. toolVersion below is deliberately NOT
	// moved -- real histories already carry ITS marker (issue #2121), and
	// relocating an EXISTING marker's call site is exactly the thing this
	// reordering must not do; a search-mode turn is only reachable once
	// toolVersion is already established >=1 for this execution anyway
	// (search-loading's own gate is nested under toolVersion>=1 in
	// #2669's original placement), so nothing here needs to re-check it.
	searchVersion := workflow.GetVersion(ctx, "session-workflow-tool-search-loading", workflow.DefaultVersion, 1)
	searchMode := searchVersion >= 1 && resolved.ToolLoadingMode == session.ToolLoadingModeSearch
	codeExecVersion := workflow.GetVersion(ctx, codeExecutionChangeID, workflow.DefaultVersion, 1)

	// toolMode/toolUnlocked mirror whichever listIn below actually ran
	// (this search-mode block, or the bulk-mode block after BuildContext)
	// -- every DispatchToolInput this turn constructs, via dispatchToolCall,
	// carries these two verbatim so dispatch's search-mode refusal gate
	// (FR9) always agrees with exactly what ActivityListToolDefinitions
	// resolved, never a value re-derived separately. The resolved tool
	// list itself never enters a workflow variable at all (unlike Mode/
	// Unlocked, which are small and legitimately workflow state) -- it is
	// persisted by ListToolDefinitions to a turn_tool_defs row and re-read
	// activity-side by CallModel/BuildContext (ListToolDefinitionsResult's
	// doc comment, activities.go).
	var (
		toolMode     session.ToolLoadingMode
		toolUnlocked []string
	)
	if searchMode {
		// FR6's sticky-unlocked set, then this turn's Tools -- both ahead
		// of BuildContext now. A bulk-mode definition never executes
		// ActivityUnlockedTools at all (see the toolVersion block below).
		var unlockedResult UnlockedToolsResult
		if err := workflow.ExecuteActivity(ctx, ActivityUnlockedTools, UnlockedToolsInput{SessionID: sessionID}).Get(ctx, &unlockedResult); err != nil {
			return failTurn(ctx, sessionID, turn, err)
		}
		listIn := ListToolDefinitionsInput{
			SessionID:    sessionID,
			Turn:         turn,
			AgentID:      resolved.AgentID,
			DefinitionID: resolved.DefinitionID,
			Mode:         session.ToolLoadingModeSearch,
			Unlocked:     unlockedResult.ToolNames,
		}
		if codeExecVersion >= 1 {
			listIn.CodeExecution = resolved.CodeExecution
		}
		if err := workflow.ExecuteActivity(ctx, ActivityListToolDefinitions, listIn).Get(ctx, nil); err != nil {
			return failTurn(ctx, sessionID, turn, err)
		}
		toolMode = listIn.Mode
		toolUnlocked = listIn.Unlocked
	}

	var built BuildContextResult
	// No GetVersion gate: activity inputs are not re-compared on replay, and
	// a run from before this deploy only ever signalled an empty HostContext.
	buildIn := BuildContextInput{
		SessionID:           sessionID,
		Turn:                turn,
		Input:               in.Input,
		HostContext:         in.HostContext,
		DefinitionID:        resolved.DefinitionID,
		ContextChainVersion: int(contextChainVersion),
	}
	if err := workflow.ExecuteActivity(ctx, ActivityBuildContext, buildIn).Get(ctx, &built); err != nil {
		if v == workflow.DefaultVersion {
			return CommitTurnResult{}, err
		}
		return failTurn(ctx, sessionID, turn, err)
	}

	// FR8's tool-attach step: resolves what CallModel below may offer the
	// model this turn (ActivityListToolDefinitions, for a bulk-mode turn --
	// a search-mode turn already resolved this above, ahead of
	// BuildContext), then, once the model responds, dispatches each
	// requested call (ActivityDispatchTool). Gated behind its own change ID
	// ("session-workflow-tool-dispatch") per this file's NFR1 doc comment,
	// at its original position (right here, unmoved by #2673) -- issue
	// #2121 is the first task to add either call, and a run already open
	// across this deploy must keep taking the old no-tools/no-dispatch path
	// (no turn_tool_defs row that turn, so CallModel attaches no tools; no
	// dispatch loop) rather than replay into a non-determinism error.
	toolVersion := workflow.GetVersion(ctx, "session-workflow-tool-dispatch", workflow.DefaultVersion, 1)

	if toolVersion >= 1 && !searchMode {
		listIn := ListToolDefinitionsInput{
			SessionID:    sessionID,
			Turn:         turn,
			AgentID:      resolved.AgentID,
			DefinitionID: resolved.DefinitionID,
		}
		if codeExecVersion >= 1 {
			listIn.CodeExecution = resolved.CodeExecution
		}
		if err := workflow.ExecuteActivity(ctx, ActivityListToolDefinitions, listIn).Get(ctx, nil); err != nil {
			return failTurn(ctx, sessionID, turn, err)
		}
		toolMode = listIn.Mode
		toolUnlocked = listIn.Unlocked
	}

	failWithUsage := func(cause error, usage *TerminalTurnUsage) (CommitTurnResult, error) {
		return failTurnWithUsage(settlement.commitContext(ctx), sessionID, turn, cause, usage)
	}
	capWithUsage := func(capKind session.CapKind, usage *TerminalTurnUsage) (CommitTurnResult, error) {
		return cappedTurnWithUsage(settlement.commitContext(ctx), sessionID, turn, capKind, usage)
	}

	var modelResult CallModelResult
	callIn := CallModelInput{
		SessionID:           sessionID,
		Turn:                turn,
		Model:               resolved.Model,
		Provider:            resolved.Provider,
		WebSearch:           webSearchOptions(resolved),
		ContextChainVersion: int(contextChainVersion),
	}
	if contextChainVersion >= 1 {
		callIn.ContextHeadID = built.ContextHeadID
		callIn.DefinitionID = resolved.DefinitionID
	} else {
		callIn.EventIDs = built.EventIDs
		callIn.SystemPrompt = resolved.legacySystemPrompt
	}
	if codeExecVersion >= 1 {
		callIn.ToolResultOffloadMode = resolved.ToolResultOffloadMode
		callIn.CodeExecution = resolved.CodeExecution
	}
	if responseContractVersion >= 1 && responseContract != nil {
		callIn.ResponseContract = responseContract
		callIn.ResponseMaxCostUSD = resolved.MaxCostUSD
	}
	if err := settlement.modelCall(ctx, callIn, &modelResult); err != nil {
		if v == workflow.DefaultVersion {
			return CommitTurnResult{}, err
		}
		return failTurn(ctx, sessionID, turn, err)
	}
	settlement.track(resolved, &modelResult, CommitToolLoopIterationResult{})
	if settlement != nil && ctx.Err() != nil {
		return CommitTurnResult{}, ctx.Err()
	}
	if modelResult.Failure != "" && workflow.GetVersion(ctx, modelFailureUsageChangeID, workflow.DefaultVersion, 1) >= 1 {
		return failWithUsage(errors.New(modelResult.Failure),
			terminalModelUsage(resolved, modelResult, CommitToolLoopIterationResult{}))
	}
	if responseContractVersion >= 1 && modelResult.Capped {
		return capWithUsage(modelResult.CapKind,
			terminalModelUsage(resolved, modelResult, CommitToolLoopIterationResult{}))
	}

	// loopVersion gates "add the inner tool loop" (this file's package doc
	// comment, fourth NFR1 entry): a run already open across this deploy
	// takes the else branch below, dispatching this one response's tool
	// calls and committing the turn immediately after -- exactly issue
	// #2121's original behavior, never looping back to the model.
	loopVersion := workflow.GetVersion(ctx, "session-workflow-tool-loop", workflow.DefaultVersion, 1)

	// This turn's tools (search-mode or bulk alike) are resolved once, ahead
	// of CallModel above, and every loopCallIn/rebuildIn below re-reads the
	// same turn_tool_defs row (keyed on (SessionID, Turn), CallModel/
	// BuildContext's own readTurnToolDefs, context.go) rather than
	// re-executing ActivityListToolDefinitions per iteration (FR6 permits
	// either: "starting with the turn immediately after" makes per-iteration
	// re-resolution optional, not required). A tool unlocked mid-turn -- a
	// search_tools call this turn's own loop dispatches -- therefore is not
	// offered until the next processTurn invocation that re-lists, i.e. the
	// next external turn, not the next inner-loop iteration of this one.
	//
	// Every DispatchToolInput below (both loop bodies) carries toolMode/
	// toolUnlocked verbatim -- the exact same values ActivityListToolDefinitions
	// resolved this turn's tools from above, never re-derived per call or
	// per iteration (FR9, dispatch.go's package doc comment "Tool
	// selection"). So a tool a search_tools call unlocks mid-turn is
	// refused by DispatchTool at every call index within that same turn,
	// consistent with it not being offered until the next external turn.

	var (
		callIndex          int
		finalEvents        []uuid.UUID
		finalContextHeadID uuid.UUID
		// prior is every loop iteration's full usage, for the cost caps.
		prior CommitToolLoopIterationResult
		// priorUnrecorded is the part of prior the turn's commit still adds: the
		// iterations whose response was not recorded on arrival.
		priorUnrecorded CommitToolLoopIterationResult
	)
	if contextChainVersion >= 1 {
		finalContextHeadID = built.ContextHeadID
	} else {
		finalEvents = built.EventIDs
	}

	// current is nil once its usage has been folded into priorUnrecorded.
	terminalToolUsage := func(current *CallModelResult) *TerminalTurnUsage {
		if (current == nil || current.UsageRecorded) && priorUnrecorded == (CommitToolLoopIterationResult{}) {
			return nil
		}
		if workflow.GetVersion(ctx, toolLoopTerminalUsageChangeID, workflow.DefaultVersion, 1) == workflow.DefaultVersion {
			return nil
		}
		if current == nil {
			return terminalModelUsage(resolved, CallModelResult{UsageRecorded: true}, priorUnrecorded)
		}
		return terminalModelUsage(resolved, *current, priorUnrecorded)
	}

	if toolVersion >= 1 && loopVersion >= 1 {
		// The bounded inner loop: dispatch this response's tool calls,
		// commit an intermediate assistant-message event for it, fold its
		// usage into prior, rebuild context (so the next model call sees
		// this iteration's own message and tool results), and call the
		// model again -- until a response carries no more tool calls, or
		// modelCalls reaches the agent definition's MaxToolIterations
		// (caps.go's maxToolIterations), in which case the turn ends capped
		// (session.CapKindToolIterations) rather than looping without
		// bound. modelCalls starts at 1 -- the CallModel call above already
		// made the turn's first.
		maxIter := maxToolIterations(resolved)
		modelCalls := 1
		intermediateIndex := 0

		// baseCostUSD is the session's cost committed by every EARLIER turn
		// -- combined with prior.CostUSD (this turn's own loop iterations,
		// tallied in-workflow as they complete) it lets the loop re-evaluate
		// FR7's cost cap after each of this turn's own model responses, not
		// just once at the very end of the turn (ARCHITECTURE.md
		// "Guardrails": "checks... after each LLM response"). This turn's
		// responses are already in turn_usage (recorded on arrival), so the
		// read leaves this turn out (ExcludeTurn) and prior.CostUSD supplies
		// its cost instead, with nothing counted twice. Read lazily, only once the
		// loop actually runs at least one iteration -- a turn whose first
		// response already has no tool calls (by far the common case) never
		// enters this loop body at all, and must not spend an extra
		// ActivitySumCost call it has no use for.
		var (
			baseCostUSD   float64
			baseCostReady bool
		)

		for modelResult.ResponseOutcome == nil && len(modelResult.Response.ToolCalls) > 0 {
			if modelCalls >= maxIter {
				return capWithUsage(session.CapKindToolIterations, terminalToolUsage(&modelResult))
			}

			// Dispatch every tool call this response requested, in order
			// (FR2's "tool calls, tool results in commit order"). CallIndex
			// runs across the whole turn, not reset per response --
			// context.go's toolCallEventType doc comment.
			for _, call := range modelResult.Response.ToolCalls {
				if err := dispatchToolCall(ctx, sessionID, turn, callIndex, resolved, call, toolMode, toolUnlocked); err != nil {
					return failWithUsage(err, terminalToolUsage(&modelResult))
				}
				callIndex++
			}

			var loopResult CommitToolLoopIterationResult
			commitLoopIn := CommitToolLoopIterationInput{
				SessionID: sessionID,
				Turn:      turn,
				Iteration: intermediateIndex,
				Model:     resolved.Model,
				Response:  modelResult.Response,

				WebSearchMaxSearches: webSearchLimit(resolved),
			}
			if err := workflow.ExecuteActivity(ctx, ActivityCommitToolLoopIteration, commitLoopIn).Get(ctx, &loopResult); err != nil {
				return failWithUsage(err, terminalToolUsage(&modelResult))
			}
			prior.PromptTokens += loopResult.PromptTokens
			prior.CompletionTokens += loopResult.CompletionTokens
			prior.CostUSD += loopResult.CostUSD
			prior.CostEstimated = prior.CostEstimated || loopResult.CostEstimated
			prior.WebSearchRequests += loopResult.WebSearchRequests
			prior.WebSearchCountIncomplete = prior.WebSearchCountIncomplete || loopResult.WebSearchCountIncomplete
			if !modelResult.UsageRecorded {
				priorUnrecorded.PromptTokens += loopResult.PromptTokens
				priorUnrecorded.CompletionTokens += loopResult.CompletionTokens
				priorUnrecorded.CostUSD += loopResult.CostUSD
				priorUnrecorded.CostEstimated = priorUnrecorded.CostEstimated || loopResult.CostEstimated
				priorUnrecorded.WebSearchRequests += loopResult.WebSearchRequests
				priorUnrecorded.WebSearchCountIncomplete = priorUnrecorded.WebSearchCountIncomplete || loopResult.WebSearchCountIncomplete
			}
			settlement.track(resolved, nil, priorUnrecorded)
			intermediateIndex++
			modelCalls++

			if !baseCostReady {
				var baseSum SumCostResult
				if err := workflow.ExecuteActivity(ctx, ActivitySumCost, SumCostInput{SessionID: sessionID, ExcludeTurn: turn}).Get(ctx, &baseSum); err != nil {
					return failWithUsage(err, terminalToolUsage(nil))
				}
				baseCostUSD = baseSum.CostUSD
				baseCostReady = true
			}

			// "After each LLM response" cap re-check, extended to every
			// iteration of this turn's own loop, not just its last (see
			// baseCostUSD's doc comment above for why this reads the
			// in-workflow tally rather than SumCost). Reuses checkCaps
			// unchanged -- turn is invariant across this turn's own
			// iterations, so only the cost half can newly trip here.
			if turnCapAfterFinal >= 1 {
				// Cost only: the turn cap waits for this turn's final response.
				if check := checkCostCap(resolved, baseCostUSD+prior.CostUSD); check.Capped {
					return capWithUsage(check.CapKind, terminalToolUsage(nil))
				}
			} else if check, err := checkCaps(turn, resolved, baseCostUSD+prior.CostUSD); err != nil {
				return failWithUsage(err, terminalToolUsage(nil))
			} else if check.Capped {
				return capWithUsage(check.CapKind, terminalToolUsage(nil))
			}

			var rebuilt BuildContextResult
			rebuildIn := BuildContextInput{
				SessionID:           sessionID,
				Turn:                turn,
				Input:               in.Input,
				HostContext:         in.HostContext,
				DefinitionID:        resolved.DefinitionID,
				ContextChainVersion: int(contextChainVersion),
			}
			if err := workflow.ExecuteActivity(ctx, ActivityBuildContext, rebuildIn).Get(ctx, &rebuilt); err != nil {
				return failWithUsage(err, terminalToolUsage(nil))
			}
			if contextChainVersion >= 1 {
				finalContextHeadID = rebuilt.ContextHeadID
			} else {
				finalEvents = rebuilt.EventIDs
			}

			loopCallIn := CallModelInput{
				SessionID:           sessionID,
				Turn:                turn,
				Model:               resolved.Model,
				Provider:            resolved.Provider,
				WebSearch:           webSearchOptions(resolved),
				ContextChainVersion: int(contextChainVersion),
			}
			if contextChainVersion >= 1 {
				loopCallIn.ContextHeadID = rebuilt.ContextHeadID
				loopCallIn.DefinitionID = resolved.DefinitionID
			} else {
				loopCallIn.EventIDs = rebuilt.EventIDs
				loopCallIn.SystemPrompt = resolved.legacySystemPrompt
			}
			if codeExecVersion >= 1 {
				loopCallIn.ToolResultOffloadMode = resolved.ToolResultOffloadMode
				loopCallIn.CodeExecution = resolved.CodeExecution
			}
			if responseContractVersion >= 1 && responseContract != nil {
				loopCallIn.ResponseContract = responseContract
				loopCallIn.ResponseMaxCostUSD = resolved.MaxCostUSD
				loopCallIn.ResponsePriorCostUSD = prior.CostUSD
			}
			if err := settlement.modelCall(ctx, loopCallIn, &modelResult); err != nil {
				return failWithUsage(err, terminalToolUsage(nil))
			}
			settlement.track(resolved, &modelResult, priorUnrecorded)
			if settlement != nil && ctx.Err() != nil {
				return CommitTurnResult{}, ctx.Err()
			}
			if modelResult.Failure != "" && workflow.GetVersion(ctx, modelFailureUsageChangeID, workflow.DefaultVersion, 1) >= 1 {
				return failWithUsage(errors.New(modelResult.Failure), terminalModelUsage(resolved, modelResult, priorUnrecorded))
			}
			if responseContractVersion >= 1 && modelResult.Capped {
				return capWithUsage(modelResult.CapKind, terminalModelUsage(resolved, modelResult, priorUnrecorded))
			}
		}
	} else if toolVersion >= 1 {
		// Pre-tool-loop behavior, preserved for a run already open when
		// "session-workflow-tool-loop" deploys: dispatch this one response's
		// tool calls once, never looping back to the model.
		for i, call := range modelResult.Response.ToolCalls {
			if err := dispatchToolCall(ctx, sessionID, turn, i, resolved, call, toolMode, toolUnlocked); err != nil {
				return failWithUsage(err, terminalToolUsage(&modelResult))
			}
		}
	}

	var commitResult CommitTurnResult
	commitIn := CommitTurnInput{
		SessionID:              sessionID,
		Turn:                   turn,
		Model:                  resolved.Model,
		Response:               modelResult.Response,
		PriorPromptTokens:      priorUnrecorded.PromptTokens,
		PriorCompletionTokens:  priorUnrecorded.CompletionTokens,
		PriorCostUSD:           priorUnrecorded.CostUSD,
		PriorCostEstimated:     priorUnrecorded.CostEstimated,
		WebSearchMaxSearches:   webSearchLimit(resolved),
		ContextChainVersion:    int(contextChainVersion),
		UsageRecorded:          modelResult.UsageRecorded,
		UnrecordedUsage:        modelResult.UnrecordedUsage,
		AcceptedCostAdjustment: modelResult.AcceptedCostAdjustment,

		PriorWebSearchRequests:        priorUnrecorded.WebSearchRequests,
		PriorWebSearchCountIncomplete: priorUnrecorded.WebSearchCountIncomplete,
	}
	if contextChainVersion >= 1 {
		commitIn.ContextHeadID = finalContextHeadID
	} else {
		commitIn.EventIDs = finalEvents
	}
	if responseContractVersion >= 1 && modelResult.ResponseOutcome != nil {
		commitIn.ResponseOutcome = modelResult.ResponseOutcome
	}
	commitCtx := settlement.commitContext(ctx)
	if err := workflow.ExecuteActivity(commitCtx, ActivityCommitTurn, commitIn).Get(commitCtx, &commitResult); err != nil {
		if v == workflow.DefaultVersion {
			return CommitTurnResult{}, err
		}
		return failTurn(ctx, sessionID, turn, err)
	}

	if settlement != nil {
		settlement.pending = nil
	}
	if v >= 1 {
		// "After" half of the same FR6/FR7 check: this turn's own cost
		// (just committed above) is now included in SumCost's running
		// total, so this is where a turn or cost cap this turn itself
		// reaches actually gets caught, ending the session immediately
		// rather than waiting for a further signal that will never come
		// (Testing phase's "does not process a further signalled turn").
		if turnCapAfterFinal >= 1 {
			final, err := evaluateFinalCaps(ctx, sessionID, turn, resolved)
			if err != nil {
				return failTurn(ctx, sessionID, turn, err)
			}
			if final.singleTurnDone {
				commitResult.Done = true
				commitResult.DoneReason = events.StatusChangeReasonSingleTurn
				return commitResult, nil
			}
			if final.capped {
				return cappedTurn(ctx, sessionID, turn, final.capKind)
			}
			return commitResult, nil
		}
		check, err := evaluateCaps(ctx, sessionID, turn, resolved)
		if err != nil {
			return failTurn(ctx, sessionID, turn, err)
		}
		if check.Capped {
			return cappedTurn(ctx, sessionID, turn, check.CapKind)
		}
	}

	return commitResult, nil
}

// webSearchOptions is res's search setting for CallModel; nil when off.
func webSearchOptions(res ResolveAgentDefinitionResult) *llm.WebSearchOptions {
	if !res.WebSearch {
		return nil
	}
	return &llm.WebSearchOptions{MaxSearches: res.WebSearchMaxSearches}
}

// webSearchLimit is res's search limit for cost estimation; 0 when off.
func webSearchLimit(res ResolveAgentDefinitionResult) int {
	if opts := webSearchOptions(res); opts != nil {
		return opts.MaxSearches
	}
	return 0
}

// evaluateCaps reads FR7's cost-cap input fresh (the SumCost activity;
// caps.go's package doc comment: "never a separately-mutated counter")
// and evaluates it, together with turnForCapCheck, against def via
// checkCaps (caps.go). processTurn calls this twice per turn with two
// different turnForCapCheck values, both named "the turn number just
// reached" by checkCaps' own doc comment:
//
//   - the "before" call passes turn-1 (this turn has not run yet, so the
//     turns/cost "just reached" are whatever the previous turn left
//     committed);
//   - the "after" call passes turn (this turn's own commit has already
//     landed by the time it runs).
//
// Both calls read SumCost fresh rather than sharing one read, since the
// "after" call's whole point is to observe this turn's own
// just-committed cost, which the "before" call's read necessarily
// predates.
func evaluateCaps(ctx workflow.Context, sessionID uuid.UUID, turnForCapCheck int, res ResolveAgentDefinitionResult) (capCheck, error) {
	var sum SumCostResult
	if err := workflow.ExecuteActivity(ctx, ActivitySumCost, SumCostInput{SessionID: sessionID}).Get(ctx, &sum); err != nil {
		return capCheck{}, err
	}
	return checkCaps(turnForCapCheck, res, sum.CostUSD)
}

// finalCapResult is evaluateFinalCaps' outcome for a turn whose final
// response has been committed. At most one field group is set.
type finalCapResult struct {
	capped         bool
	capKind        session.CapKind
	singleTurnDone bool
}

// evaluateFinalCaps is the post-final-response cap check (FR6/FR7, C6): cost
// is checked first so a cost cap reached on the same turn wins, then the turn
// cap. An effective max_turns of 1 ends the session as done rather than capped.
func evaluateFinalCaps(ctx workflow.Context, sessionID uuid.UUID, turn int, res ResolveAgentDefinitionResult) (finalCapResult, error) {
	var sum SumCostResult
	if err := workflow.ExecuteActivity(ctx, ActivitySumCost, SumCostInput{SessionID: sessionID}).Get(ctx, &sum); err != nil {
		return finalCapResult{}, err
	}
	if check := checkCostCap(res, sum.CostUSD); check.Capped {
		return finalCapResult{capped: true, capKind: check.CapKind}, nil
	}
	if turn >= effectiveMaxTurns(res) {
		if effectiveMaxTurns(res) == 1 {
			return finalCapResult{singleTurnDone: true}, nil
		}
		return finalCapResult{capped: true, capKind: session.CapKindTurns}, nil
	}
	return finalCapResult{}, nil
}

// cappedTurn is processTurn's shared cap-trip terminal path (FR6/FR7):
// commits the capped transcript event (CommitTerminalEvent,
// AppendIfAbsent-backed and therefore safe to retry) carrying capKind,
// then returns a CommitTurnResult reporting Capped so SessionWorkflow's
// loop (workflow.go) writes the session's `capped` status with the same
// capKind in its terminal reason -- the event is committed before that
// status write, per the issue body ("Tripping either cap writes its own
// transcript event before the session goes terminal").
func cappedTurn(ctx workflow.Context, sessionID uuid.UUID, turn int, capKind session.CapKind) (CommitTurnResult, error) {
	return cappedTurnWithUsage(ctx, sessionID, turn, capKind, nil)
}

// cappedTurnWithUsage commits the capped event and any unrecorded turn usage atomically.
func cappedTurnWithUsage(ctx workflow.Context, sessionID uuid.UUID, turn int, capKind session.CapKind, usage *TerminalTurnUsage) (CommitTurnResult, error) {
	payload, err := marshalCappedEvent(capKind)
	if err != nil {
		return CommitTurnResult{}, fmt.Errorf("marshal capped event payload: %w", err)
	}
	if err := workflow.ExecuteActivity(ctx, ActivityCommitTerminalEvent, CommitTerminalEventInput{
		SessionID: sessionID,
		Turn:      turn,
		EventType: events.EventTypeCapped,
		Payload:   payload,
		Usage:     usage,
		Cause:     turnEndCauseForCap(capKind),
	}).Get(ctx, nil); err != nil {
		return CommitTurnResult{}, err
	}
	return CommitTurnResult{Capped: true, CapKind: capKind}, nil
}

// failureEventPayload is EventTypeFailure's transcript-event payload
// (FR2). ErrorCategory/ErrorDetail are exactly the pair classifyError
// (classify.go) produced -- the same pair failTurn folds into the
// CommitTurnResult SessionWorkflow's loop uses for the session's
// error_category/error_detail columns (FR3), never independently
// recomputed.
type failureEventPayload struct {
	ErrorCategory session.ErrorCategory `json:"error_category"`
	ErrorDetail   string                `json:"error_detail"`
}

func terminalModelUsage(res ResolveAgentDefinitionResult, result CallModelResult, prior CommitToolLoopIterationResult) *TerminalTurnUsage {
	return &TerminalTurnUsage{
		Model:                         res.Model,
		Usage:                         result.Response.Usage,
		UsageRecorded:                 result.UsageRecorded,
		UnrecordedUsage:               result.UnrecordedUsage,
		WebSearchMaxSearches:          webSearchLimit(res),
		PriorPromptTokens:             prior.PromptTokens,
		PriorCompletionTokens:         prior.CompletionTokens,
		PriorCostUSD:                  prior.CostUSD,
		PriorCostEstimated:            prior.CostEstimated,
		PriorWebSearchRequests:        prior.WebSearchRequests,
		PriorWebSearchCountIncomplete: prior.WebSearchCountIncomplete,
	}
}

// failTurn is processTurn's shared terminal-failure path (FR2/FR3):
// classifies cause exactly once via classifyError, commits the failure
// transcript event carrying that classification (CommitTerminalEvent,
// AppendIfAbsent-backed and therefore safe to retry), and returns a
// CommitTurnResult reporting Failed so SessionWorkflow's loop writes the
// session's `failed` status with the same category/detail -- one
// classification, two surfaces (issue body), computed exactly once here,
// never independently derived a second time for the status write.
//
// Returns a nil error deliberately: a session ending `failed` is a
// legitimate terminal business outcome this workflow execution completes
// normally over, not a Temporal workflow execution failure --
// SessionWorkflow itself still finishes (returns nil, same as the done/
// stopped/capped paths) once the session's terminal status is durably
// written. Only commitTerminalEvent's own activity failure (i.e.
// whagent-net cannot even record why the session failed) propagates a
// real error here, since there is nothing safe to report in that case.
func failTurn(ctx workflow.Context, sessionID uuid.UUID, turn int, cause error) (CommitTurnResult, error) {
	return failTurnWithUsage(ctx, sessionID, turn, cause, nil)
}

func failTurnWithUsage(ctx workflow.Context, sessionID uuid.UUID, turn int, cause error, usage *TerminalTurnUsage) (CommitTurnResult, error) {
	category, detail := classifyError(cause)

	payload, err := json.Marshal(failureEventPayload{ErrorCategory: category, ErrorDetail: detail})
	if err != nil {
		return CommitTurnResult{}, fmt.Errorf("marshal failure event payload: %w", err)
	}
	if err := workflow.ExecuteActivity(ctx, ActivityCommitTerminalEvent, CommitTerminalEventInput{
		SessionID: sessionID,
		Turn:      turn,
		EventType: events.EventTypeFailure,
		Payload:   payload,
		Usage:     usage,
		Cause:     turnEndCauseForError(cause),
	}).Get(ctx, nil); err != nil {
		return CommitTurnResult{}, err
	}

	return CommitTurnResult{Failed: true, ErrorCategory: category, ErrorDetail: detail}, nil
}

// updateSessionStatus is SessionWorkflow's write path for a session's
// control-plane status (`sessions.status`, ARCHITECTURE.md "Session
// workflow" step 6) -- see this file's package doc comment, "NFR1", for
// why this is gated behind workflow.GetVersion rather than called
// unconditionally. terminal carries cap_kind/error_category/error_detail
// for a capped or failed status (nil for every other status, issue
// #2119) -- passed straight through to UpdateSessionStatusInput.Terminal,
// which the underlying compare-and-swap (session.SessionStore.UpdateStatus)
// applies only when status is itself terminal. turn is the loop's current
// turn variable at the call site (0 for the pre-loop call) -- threaded
// through to commitStatusChangeEvent below so FR1's status_change event
// shares its Turn with whatever other event this same iteration commits
// (FR2's collision guard).
func updateSessionStatus(ctx workflow.Context, sessionID uuid.UUID, turn int, status session.Status, terminal *session.TerminalReason) error {
	return updateSessionStatusWithReason(ctx, sessionID, turn, status, terminal, "")
}

// updateSessionStatusWithReason is updateSessionStatus plus the optional
// status_change reason (events.StatusChangeEventPayload.Reason); reason is
// empty for every status except a single-turn done.
func updateSessionStatusWithReason(ctx workflow.Context, sessionID uuid.UUID, turn int, status session.Status, terminal *session.TerminalReason, reason string) error {
	return updateSessionStatusWithUsage(ctx, sessionID, turn, status, terminal, reason, nil)
}

func updateSessionStatusWithUsage(ctx workflow.Context, sessionID uuid.UUID, turn int, status session.Status, terminal *session.TerminalReason, reason string, usage *TerminalTurnUsage) error {
	v := workflow.GetVersion(ctx, "session-workflow-status-transitions", workflow.DefaultVersion, 1)
	if v == workflow.DefaultVersion {
		// Pre-existing behavior for any run whose history predates this
		// change: no status write.
		return nil
	}
	if err := commitStatusChangeEvent(ctx, sessionID, turn, status, reason, usage); err != nil {
		return err
	}
	return workflow.ExecuteActivity(ctx, ActivityUpdateSessionStatus, UpdateSessionStatusInput{
		SessionID: sessionID,
		Status:    status,
		Terminal:  terminal,
	}).Get(ctx, nil)
}

// commitStatusChangeEvent commits FR1/FR2's status_change transcript
// event for status, gated behind its own change ID so a workflow
// execution already in flight when this milestone deploys replays its
// pre-existing history without this activity call. Skips capped/failed:
// those already commit an equivalent signal (cappedTurn/failTurn)
// immediately before updateSessionStatus is even called, and FR1
// explicitly does not duplicate it.
func commitStatusChangeEvent(ctx workflow.Context, sessionID uuid.UUID, turn int, status session.Status, reason string, usage *TerminalTurnUsage) error {
	v := workflow.GetVersion(ctx, "session-workflow-status-change-event", workflow.DefaultVersion, 1)
	if v == workflow.DefaultVersion {
		return nil
	}
	switch status {
	case session.StatusRunning, session.StatusAwaitingInput, session.StatusDone, session.StatusStopped, session.StatusExpired:
	default:
		return nil
	}
	payload, err := json.Marshal(events.StatusChangeEventPayload{Status: string(status), Reason: reason})
	if err != nil {
		return fmt.Errorf("marshal status_change event payload: %w", err)
	}
	return workflow.ExecuteActivity(ctx, ActivityCommitTerminalEvent, CommitTerminalEventInput{
		SessionID: sessionID,
		Turn:      turn,
		EventType: events.StatusChangeEventType(string(status)),
		Payload:   payload,
		Usage:     usage,
	}).Get(ctx, nil)
}
