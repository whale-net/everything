//go:build integration

// See //whagent_net/session:session_integration_test's BUILD comment for
// why this file only builds under the "integration" tag (real Postgres via
// dbtest, requires Docker) and is excluded from `bazel test //...`.
package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"

	"github.com/whale-net/everything/libs/go/dbtest"
	"github.com/whale-net/everything/whagent_net/api/handlers"
	"github.com/whale-net/everything/whagent_net/events"
	"github.com/whale-net/everything/whagent_net/llm"
	pb "github.com/whale-net/everything/whagent_net/protos"
	"github.com/whale-net/everything/whagent_net/session"
)

// usageE2EReply answers one chat completion request.
type usageE2EReply func(w http.ResponseWriter, r *http.Request)

// usageE2EBody answers with a fixed JSON body.
func usageE2EBody(body string) usageE2EReply {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}
}

// usageE2EToolCall answers with one call to list_widgets and a provider cost.
func usageE2EToolCall(costUSD float64) usageE2EReply {
	return usageE2EBody(usageE2EToolCompletion(costUSD, "list_widgets"))
}

func usageE2EToolCompletion(costUSD float64, name string) string {
	return `{"id":"g","object":"chat.completion","choices":[{"index":0,"finish_reason":"tool_calls","message":{"role":"assistant","content":null,` +
		`"tool_calls":[{"id":"call-` + uuid.NewString() + `","type":"function","function":{"name":"` + name + `","arguments":"{}"}}]}}],` +
		`"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15,"server_tool_use_details":{"web_search_requests":1},"cost":` + jsonFloat(costUSD) + `}}`
}

// usageE2EHang signals reached when it serves its request, then holds the
// request open until the client gives up -- a call cancelled mid-flight.
func usageE2EHang(reached chan<- struct{}) usageE2EReply {
	var once sync.Once
	return func(_ http.ResponseWriter, r *http.Request) {
		once.Do(func() { close(reached) })
		<-r.Context().Done()
	}
}

// usageE2EProvider serves chat completions from replies, in order, and counts
// every request it receives. A request past the script fails with a 500.
func usageE2EProvider(t *testing.T, replies ...usageE2EReply) (string, *atomic.Int64) {
	t.Helper()
	var hits atomic.Int64
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		i := int(hits.Add(1)) - 1
		if i >= len(replies) {
			http.Error(w, "script exhausted", http.StatusInternalServerError)
			return
		}
		replies[i](w, r)
	}))
	t.Cleanup(func() {
		ts.CloseClientConnections() // the stopped activity may still be blocked in HTTP
		ts.Close()
	})
	return ts.URL, &hits
}

// usageE2ECase is one SessionWorkflow run's scripted inputs.
type usageE2ECase struct {
	// def is the agent definition; ToolSet is filled in by runUsageE2E.
	def     session.AgentDefinition
	replies []usageE2EReply
	// refuseLedgerWrite rejects $0.02 charges in the per-call ledger.
	refuseLedgerWrite bool
	prices            *llm.PriceTable
	// stopAt, when non-nil, sends Stop once it is closed (mid-call cancel).
	stopAt      chan struct{}
	queueSecond bool
}

// usageE2EResult is what a run leaves behind for assertions.
type usageE2EResult struct {
	store     *session.Store
	db        *dbtest.Postgres
	sessionID uuid.UUID
	hits      *atomic.Int64
	status    string
}

// runUsageE2E runs one turn of SessionWorkflow against real activities and the
// scripted provider, then reads the session's final status back. A turn that
// reaches awaiting_input is stopped, so the workflow always ends.
func runUsageE2E(t *testing.T, c usageE2ECase) usageE2EResult {
	t.Helper()
	ctx := context.Background()
	store, db := newTestStore(t)
	sess := newTestSessionRow(t, ctx, store)
	toolURL, _ := newE2ESearchModeServer(t)
	providerURL, hits := usageE2EProvider(t, c.replies...)

	def := c.def
	def.ToolSet = []session.ToolServerRef{{ServerURL: toolURL, AllowedTools: []string{"list_widgets"}}}
	require.NoError(t, store.AgentDefinitions().Upsert(ctx, &def))
	require.NoError(t, store.AgentDefinitions().AssignToSession(ctx, sess.SessionID, def.ID))

	act := newSearchToolsTestActivities(t, store)
	act.LLM = llm.NewClient("k", providerURL)
	act.Prices = c.prices
	if c.refuseLedgerWrite {
		_, err := db.Pool.Exec(ctx, `ALTER TABLE model_call_usage ADD CHECK (cost_usd <> 0.02)`)
		require.NoError(t, err)
	}
	holder := newActivityHolder(act)
	counters := newActivityCounters()

	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()
	stop := func() { env.SignalWorkflow(SignalStop, struct{}{}) }
	// Stop once a turn has committed and the session waits for input, so the
	// workflow ends on its own. A cap, failure or Stop mid-turn ends it first.
	registerE2EActivities(env, holder, counters, func(st session.Status) {
		if st == session.StatusAwaitingInput && hits.Load() > 0 && !c.queueSecond {
			stop()
		}
	})
	env.RegisterActivityWithOptions(func(ctx context.Context, in CallModelInput) (CallModelResult, error) {
		res, err := holder.get().CallModel(ctx, in)
		if c.queueSecond && hits.Load() == 1 && err == nil && res.UsageRecorded {
			env.SignalWorkflow(SignalSendTurn, SendTurnSignal{Input: "queued"})
		}
		return res, err
	}, activity.RegisterOptions{Name: ActivityCallModel})

	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(SignalSendTurn, SendTurnSignal{Input: "go"})
	}, time.Second)
	if c.stopAt != nil {
		done := make(chan struct{})
		defer close(done)
		go func() {
			select {
			case <-c.stopAt:
				stop()
			case <-done:
			}
		}()
	}

	env.ExecuteWorkflow(SessionWorkflow, SessionWorkflowInput{SessionID: sess.SessionID})
	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())

	var status string
	require.NoError(t, db.Pool.QueryRow(ctx, `SELECT status FROM sessions WHERE session_id = $1`, sess.SessionID).Scan(&status))
	return usageE2EResult{store: store, db: db, sessionID: sess.SessionID, hits: hits, status: status}
}

// assertUsageE2EEveryResponseOnce checks the three readers agree on want, each
// response counted once: SumCost (the cap input), the session usage read
// (Summary) and the /cost report (UsageReport).
func assertUsageE2EEveryResponseOnce(t *testing.T, r usageE2EResult, want float64, responses, searches int64, turns int32) {
	t.Helper()
	ctx := context.Background()
	total, err := r.store.Usage().SumCost(ctx, r.sessionID)
	require.NoError(t, err)
	assert.InDelta(t, want, total, 0.0000001, "SumCost must count every charged response exactly once")

	api := handlers.NewSessionServer(ctx, r.store, "", nil, "", nil, nil, nil)
	usage, err := api.GetSessionUsage(ctx, &pb.GetSessionUsageRequest{SessionId: r.sessionID.String()})
	require.NoError(t, err)
	assert.InDelta(t, want, usage.GetUsage().GetCostUsd(), 0.0000001)
	assert.Equal(t, turns, usage.GetUsage().GetTurnsUsed())
	assert.False(t, usage.GetUsage().GetCostEstimated())
	assert.Equal(t, searches, usage.GetUsage().GetWebSearchRequests())
	assert.False(t, usage.GetUsage().GetWebSearchCountIncomplete())

	report, err := api.GetUsageReport(ctx, &pb.GetUsageReportRequest{Period: pb.UsagePeriod_USAGE_PERIOD_ALL_TIME})
	require.NoError(t, err)
	assert.InDelta(t, want, report.GetTotal().GetCostUsd(), 0.0000001)
	assert.Equal(t, responses*10, report.GetTotal().GetPromptTokens())
	assert.Equal(t, responses*5, report.GetTotal().GetCompletionTokens())
	assert.Equal(t, int64(turns), report.GetTotal().GetTurns())
}

// usageE2EDef is the baseline agent definition: generous caps, one tool.
func usageE2EDef(agentID string) session.AgentDefinition {
	return session.AgentDefinition{
		AgentID:              agentID,
		Model:                modelPtr("test-model"),
		MaxTurns:             100,
		MaxCostUSD:           100,
		MaxToolIterations:    20,
		WebSearch:            true,
		WebSearchMaxSearches: 3,
	}
}

func TestSessionWorkflow_ProviderErrorOnSecondCallKeepsAllCharges(t *testing.T) {
	r := runUsageE2E(t, usageE2ECase{def: usageE2EDef("usage-e2e-provider-error"), replies: []usageE2EReply{
		usageE2EToolCall(0.01),
		usageE2EBody(modelCallUsageNoChoicesBody(0.02)),
		usageE2EBody(modelCallUsageNoChoicesBody(0.03)),
		usageE2EBody(modelCallUsageNoChoicesBody(0.04)),
	}})
	assert.Equal(t, int64(4), r.hits.Load(), "the second model call exhausts its activity retry budget")
	assert.Equal(t, "failed", r.status)
	assertUsageE2EEveryResponseOnce(t, r, 0.10, 4, 4, 1)
}

// TestSessionWorkflow_SessionCostCapMidLoop_TripsAtSameResponseCountingEachOnce
// proves the cost cap trips on the response that first reaches it, mid-loop,
// and each response up to then is counted exactly once. With $0.01 per
// response and a $0.025 cap, the third response is the one that trips it.
func TestSessionWorkflow_SessionCostCapMidLoop_TripsAtSameResponseCountingEachOnce(t *testing.T) {
	def := usageE2EDef("usage-e2e-cost-cap")
	def.MaxCostUSD = 0.025
	r := runUsageE2E(t, usageE2ECase{def: def, replies: []usageE2EReply{
		usageE2EToolCall(0.01),
		usageE2EToolCall(0.01),
		usageE2EToolCall(0.01),
		usageE2EBody(modelCallUsageBody("done", 0.01)),
	}})

	assert.Equal(t, int64(3), r.hits.Load(), "the cap must trip on the third response, before a fourth call")
	assert.Equal(t, "capped", r.status)
	assertUsageE2EEveryResponseOnce(t, r, 0.03, 3, 3, 1)
}

// TestSessionWorkflow_ToolIterationCapCountsEveryResponseOnce proves the tool
// iteration cap ends the turn after the response that reaches it, and each
// response that was received is counted exactly once.
func TestSessionWorkflow_ToolIterationCapCountsEveryResponseOnce(t *testing.T) {
	def := usageE2EDef("usage-e2e-tool-iterations")
	def.MaxToolIterations = 2
	r := runUsageE2E(t, usageE2ECase{def: def, replies: []usageE2EReply{
		usageE2EToolCall(0.01),
		usageE2EToolCall(0.01),
		usageE2EToolCall(0.01),
	}})

	assert.Equal(t, int64(2), r.hits.Load(), "the iteration cap ends the turn before a third call")
	assert.Equal(t, "capped", r.status)
	assertUsageE2EEveryResponseOnce(t, r, 0.02, 2, 2, 1)
}

// TestSessionWorkflow_ToolFailureAfterFirstResponse_ChargeKeptAndTurnFails
// proves a turn that fails in its tool dispatch after a charged response keeps
// that response's cost, though the turn never commits.
func TestSessionWorkflow_ToolFailureAfterFirstResponse_ChargeKeptAndTurnFails(t *testing.T) {
	r := runUsageE2E(t, usageE2ECase{def: usageE2EDef("usage-e2e-tool-failure"), replies: []usageE2EReply{
		usageE2EBody(usageE2EToolCompletion(0.01, "unknown_tool")),
	}})

	assert.Equal(t, "failed", r.status)
	assertUsageE2EEveryResponseOnce(t, r, 0.01, 1, 1, 1)
}

// TestSessionWorkflow_StopWhileSecondCallRuns_ChargeOfFirstKept proves Stop
// arriving while the second call is in flight ends the turn stopped: the first
// response's charge is kept, and the cancelled call, which never returned,
// leaves no record.
func TestSessionWorkflow_StopWhileSecondCallRuns_ChargeOfFirstKept(t *testing.T) {
	reached := make(chan struct{})
	r := runUsageE2E(t, usageE2ECase{def: usageE2EDef("usage-e2e-stop-mid-call"), stopAt: reached, replies: []usageE2EReply{
		usageE2EToolCall(0.01),
		usageE2EHang(reached),
	}})

	assert.Equal(t, "stopped", r.status)
	assert.Equal(t, int64(2), r.hits.Load())
	assertUsageE2EEveryResponseOnce(t, r, 0.01, 1, 1, 1)
}

func TestSessionWorkflow_StopSettlesUnrecordedToolResponse(t *testing.T) {
	reached := make(chan struct{})
	r := runUsageE2E(t, usageE2ECase{def: usageE2EDef("usage-e2e-stop-unrecorded"), refuseLedgerWrite: true, stopAt: reached, replies: []usageE2EReply{
		usageE2EToolCall(0.02),
		usageE2EHang(reached),
	}})

	assert.Equal(t, "stopped", r.status)
	assert.Equal(t, int64(2), r.hits.Load())
	assertUsageE2EEveryResponseOnce(t, r, 0.02, 1, 1, 1)
}

func TestSessionWorkflow_CorrectionWriteFailureSettlesUsageWithoutProviderRetry(t *testing.T) {
	def := usageE2EDef("usage-e2e-correction-write")
	attemptLimit := int32(3)
	def.ResponseSettings = &pb.ResponseSettings{Schema: modelCallUsageSchema(), AttemptLimit: &attemptLimit}
	r := runUsageE2E(t, usageE2ECase{def: def, refuseLedgerWrite: true, replies: []usageE2EReply{
		usageE2EBody(modelCallUsageBody("not JSON", 0.01)),
		usageE2EBody(modelCallUsageNoChoicesBody(0.02)),
	}})
	assert.Equal(t, "failed", r.status)
	assert.Equal(t, int64(2), r.hits.Load())
	assertUsageE2EEveryResponseOnce(t, r, 0.03, 2, 1, 1)
	var calls int
	require.NoError(t, r.db.Pool.QueryRow(context.Background(), `SELECT count(*) FROM model_call_usage`).Scan(&calls))
	assert.Equal(t, 1, calls, "the second charge must come from the terminal commit")
}

func TestSessionWorkflow_RecordedInFlightTurnDoesNotConsumeAnExtraTurnSlot(t *testing.T) {
	def := usageE2EDef("usage-e2e-turn-cap")
	def.MaxTurns = 2
	r := runUsageE2E(t, usageE2ECase{def: def, queueSecond: true, replies: []usageE2EReply{
		usageE2EToolCall(0.01),
		usageE2EBody(modelCallUsageBody("reply one", 0.01)),
		usageE2EBody(modelCallUsageBody("reply two", 0.01)),
	}})
	assert.Equal(t, "capped", r.status)
	assert.Equal(t, int64(3), r.hits.Load())
	ctx := context.Background()
	var turn int
	require.NoError(t, r.db.Pool.QueryRow(ctx, `SELECT turn FROM transcript_event WHERE session_id = $1 AND type = $2`, r.sessionID, events.EventTypeCapped).Scan(&turn))
	assert.Equal(t, 2, turn)
	var capKind string
	require.NoError(t, r.db.Pool.QueryRow(ctx, `SELECT cap_kind FROM sessions WHERE session_id = $1`, r.sessionID).Scan(&capKind))
	assert.Equal(t, string(session.CapKindTurns), capKind)
	assertUsageE2EEveryResponseOnce(t, r, 0.03, 3, 3, 2)
}

func TestSessionWorkflow_CorrectionFailureKeepsChargesOfRejectedResponses(t *testing.T) {
	def := usageE2EDef("usage-e2e-correction-error")
	def.ResponseSettings = &pb.ResponseSettings{Schema: modelCallUsageSchema()}
	badRequest := func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "provider failure", http.StatusBadRequest) }
	r := runUsageE2E(t, usageE2ECase{def: def, replies: []usageE2EReply{
		usageE2EBody(modelCallUsageBody("not JSON", 0.01)),
		usageE2EBody(modelCallUsageNoChoicesBody(0.02)),
		badRequest,
		badRequest,
	}})
	assert.Equal(t, "failed", r.status)
	assert.Equal(t, int64(4), r.hits.Load())
	assertUsageE2EEveryResponseOnce(t, r, 0.03, 2, 1, 1)
}

func TestSessionWorkflow_CorrectionCostCapDoesNotCountPriorToolResponsesTwice(t *testing.T) {
	def := usageE2EDef("usage-e2e-correction-cap")
	def.MaxCostUSD = 0.035
	attemptLimit := int32(5)
	def.ResponseSettings = &pb.ResponseSettings{Schema: modelCallUsageSchema(), AttemptLimit: &attemptLimit}
	r := runUsageE2E(t, usageE2ECase{def: def, replies: []usageE2EReply{
		usageE2EToolCall(0.01),
		usageE2EBody(modelCallUsageBody("first rejected candidate", 0.01)),
		usageE2EBody(modelCallUsageBody("second rejected candidate", 0.01)),
		usageE2EBody(modelCallUsageBody("third rejected candidate", 0.01)),
	}})
	assert.Equal(t, "capped", r.status)
	assert.Equal(t, int64(4), r.hits.Load())
	assertUsageE2EEveryResponseOnce(t, r, 0.04, 4, 2, 1)
}

func TestSessionWorkflow_CorrectionDoesNotEstimateSearchCharges(t *testing.T) {
	def := usageE2EDef("usage-e2e-correction-search-disabled")
	def.ResponseSettings = &pb.ResponseSettings{Schema: modelCallUsageSchema()}
	path := filepath.Join(t.TempDir(), "prices.json")
	require.NoError(t, os.WriteFile(path, []byte(`{
		"test-model": {"prompt_usd_per_million": 1, "completion_usd_per_million": 2},
		"web_search": {"usd_per_search": 0.007}}`), 0o600))
	prices, err := llm.LoadPriceTable(path)
	require.NoError(t, err)
	for _, tc := range []struct {
		name        string
		quote       float64
		refuseWrite bool
	}{
		{name: "all recorded", quote: 0.01},
		{name: "provider quote settled at commit", quote: 0.02, refuseWrite: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := runUsageE2E(t, usageE2ECase{def: def, prices: prices, refuseLedgerWrite: tc.refuseWrite, replies: []usageE2EReply{
				usageE2EBody(modelCallUsageBody("not JSON", tc.quote)),
				usageE2EBody(`{"id":"correction","object":"chat.completion","choices":[{"index":0,"finish_reason":"stop",` +
					`"message":{"role":"assistant","content":"{\"text\":\"valid\"}"}}],"usage":{"prompt_tokens":10,"completion_tokens":5}}`),
			}})
			require.Equal(t, "stopped", r.status, "the accepted answer returned to awaiting input")
			require.Equal(t, int64(2), r.hits.Load())
			ctx := context.Background()
			var cost float64
			var estimated, incomplete bool
			var searches int64
			require.NoError(t, r.db.Pool.QueryRow(ctx, `SELECT cost_usd, cost_estimated, web_search_requests, web_search_count_incomplete
				FROM model_call_usage WHERE session_id = $1 AND generation_id = 'correction'`, r.sessionID).Scan(&cost, &estimated, &searches, &incomplete))
			assert.InDelta(t, 0.000020, cost, 0.0000001, "only tokens should be charged for the correction")
			assert.True(t, estimated)
			assert.Zero(t, searches)
			assert.False(t, incomplete, "the correction could not search")
			summary, err := r.store.Usage().Summary(ctx, r.sessionID)
			require.NoError(t, err)
			assert.InDelta(t, 0.007040, summary.CostUSD, 0.0000001, "an accepted mixed-cost answer keeps the aggregate estimate: all tokens and the first call's search")
			assert.Equal(t, int64(1), summary.WebSearchRequests, "the initial search still counts")
			assert.False(t, summary.WebSearchCountIncomplete)
			assert.True(t, summary.CostEstimated)
			api := handlers.NewSessionServer(ctx, r.store, "", nil, "", nil, nil, nil)
			report, err := api.GetUsageReport(ctx, &pb.GetUsageReportRequest{Period: pb.UsagePeriod_USAGE_PERIOD_ALL_TIME})
			require.NoError(t, err)
			assert.InDelta(t, 0.007040, report.GetTotal().GetCostUsd(), 0.0000001)
			assert.Equal(t, int64(20), report.GetTotal().GetPromptTokens())
			assert.Equal(t, int64(10), report.GetTotal().GetCompletionTokens())
		})
	}
}

func TestSessionWorkflow_ToolLoopTerminalEventsSettleUnrecordedUsage(t *testing.T) {
	badRequest := func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "provider failure", http.StatusBadRequest) }
	for _, tc := range []struct {
		name          string
		def           func(*session.AgentDefinition)
		replies       []usageE2EReply
		wantStatus    session.Status
		wantCap       session.CapKind
		wantCost      float64
		wantResponses int64
	}{
		{
			name: "dispatch failure", wantStatus: session.StatusFailed, wantCost: 0.05, wantResponses: 3,
			replies: []usageE2EReply{usageE2EToolCall(0.02), usageE2EToolCall(0.01), usageE2EBody(usageE2EToolCompletion(0.02, "unknown_tool"))},
		},
		{
			name: "iteration cap", wantStatus: session.StatusCapped, wantCap: session.CapKindToolIterations, wantCost: 0.05, wantResponses: 3,
			def:     func(d *session.AgentDefinition) { d.MaxToolIterations = 3 },
			replies: []usageE2EReply{usageE2EToolCall(0.02), usageE2EToolCall(0.01), usageE2EToolCall(0.02)},
		},
		{
			name: "cost cap", wantStatus: session.StatusCapped, wantCap: session.CapKindCost, wantCost: 0.05, wantResponses: 3,
			def:     func(d *session.AgentDefinition) { d.MaxCostUSD = 0.045 },
			replies: []usageE2EReply{usageE2EToolCall(0.02), usageE2EToolCall(0.01), usageE2EToolCall(0.02)},
		},
		{
			name: "provider failure", wantStatus: session.StatusFailed, wantCost: 0.02, wantResponses: 1,
			replies: []usageE2EReply{usageE2EToolCall(0.02), badRequest, badRequest, badRequest},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			def := usageE2EDef("usage-e2e-tool-loop-unrecorded")
			if tc.def != nil {
				tc.def(&def)
			}
			r := runUsageE2E(t, usageE2ECase{def: def, refuseLedgerWrite: true, replies: tc.replies})
			assert.Equal(t, string(tc.wantStatus), r.status)
			assert.Equal(t, int64(len(tc.replies)), r.hits.Load())
			if tc.wantCap != "" {
				var capKind string
				require.NoError(t, r.db.Pool.QueryRow(context.Background(), `SELECT cap_kind FROM sessions WHERE session_id = $1`, r.sessionID).Scan(&capKind))
				assert.Equal(t, string(tc.wantCap), capKind)
			}
			assertUsageE2EEveryResponseOnce(t, r, tc.wantCost, tc.wantResponses, tc.wantResponses, 1)
		})
	}
}
