package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bazelbuild/rules_go/go/runfiles"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/testsuite"

	"github.com/whale-net/everything/whagent_net/events"
	"github.com/whale-net/everything/whagent_net/llm"
	whagentpb "github.com/whale-net/everything/whagent_net/protos"
	"github.com/whale-net/everything/whagent_net/responsecontract"
	"github.com/whale-net/everything/whagent_net/session"
)

// Deterministic clock used by the scripted provider so call ordering,
// timestamps and deadline expiry are reproducible across runs.
type rcConformanceClock struct {
	mu  sync.Mutex
	now time.Time
}

func newRCConformanceClock() *rcConformanceClock {
	return &rcConformanceClock{now: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
}

func (c *rcConformanceClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *rcConformanceClock) Advance(d time.Duration) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
	return c.now
}

// rcClockContext is a context whose Deadline/Err are driven only by the
// deterministic clock, never wall time.
type rcClockContext struct {
	context.Context
	clock    *rcConformanceClock
	deadline time.Time
	mu       sync.Mutex
	err      error
	done     chan struct{}
}

func newRCClockContext(clock *rcConformanceClock, d time.Duration) *rcClockContext {
	deadline := clock.Now().Add(d)
	return &rcClockContext{
		Context:  context.Background(),
		clock:    clock,
		deadline: deadline,
		done:     make(chan struct{}),
	}
}

func (c *rcClockContext) Deadline() (time.Time, bool) { return c.deadline, true }
func (c *rcClockContext) Done() <-chan struct{}       { return c.done }

func (c *rcClockContext) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return c.err
	}
	if !c.clock.Now().Before(c.deadline) {
		c.err = context.DeadlineExceeded
		close(c.done)
		return c.err
	}
	return nil
}

type rcFixtureResponse struct {
	Content   string       `json:"content,omitempty"`
	Fault     string       `json:"fault,omitempty"`
	ToolCalls []rcToolCall `json:"tool_calls,omitempty"`
}

type rcToolCall struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type rcFixtureProgress struct {
	Attempt      int32 `json:"attempt"`
	AttemptLimit int32 `json:"attempt_limit"`
}

type rcFixtureFailure struct {
	Code         string `json:"code"`
	AttemptsUsed int32  `json:"attempts_used"`
	AttemptLimit int32  `json:"attempt_limit"`
	Path         string `json:"path"`
	Reason       string `json:"reason"`
}

type rcFixtureEngineCase struct {
	Name         string              `json:"name"`
	Schema       string              `json:"schema"`
	Limit        int32               `json:"limit"`
	Responses    []rcFixtureResponse `json:"responses"`
	Valid        bool                `json:"valid"`
	AcceptedJSON string              `json:"accepted_json"`
	Failure      *rcFixtureFailure   `json:"failure"`
	Fault        bool                `json:"fault"`
	Calls        int                 `json:"calls"`
	Progress     []rcFixtureProgress `json:"progress"`
}

type rcFixtureOverrideCase struct {
	Name              string `json:"name"`
	PinnedSchema      string `json:"pinned_schema"`
	PinnedLimit       int32  `json:"pinned_limit"`
	Mode              string `json:"mode"`
	ReplacementSchema string `json:"replacement_schema"`
	OverrideLimit     int32  `json:"override_limit"`
	OverrideLimitSet  bool   `json:"override_limit_set"`
	Valid             bool   `json:"valid"`
	Enforced          bool   `json:"enforced"`
	Limit             int32  `json:"limit"`
	Path              string `json:"path"`
}

type rcConformanceFixture struct {
	Canary        string                  `json:"canary"`
	EngineCases   []rcFixtureEngineCase   `json:"engine_cases"`
	OverrideCases []rcFixtureOverrideCase `json:"override_cases"`
}

func loadRCConformanceFixture(t *testing.T) rcConformanceFixture {
	t.Helper()
	path, err := runfiles.Rlocation("_main/whagent_net/conformance/testdata/response_cases.json")
	require.NoError(t, err)
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	var f rcConformanceFixture
	require.NoError(t, json.Unmarshal(raw, &f))
	require.NotEmpty(t, f.Canary)
	require.NotEmpty(t, f.EngineCases)
	require.NotEmpty(t, f.OverrideCases)
	return f
}

func rcConformanceSchema(name string) *whagentpb.ResponseSchema {
	switch name {
	case "string_enum":
		return &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
			Type:       whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING,
			EnumValues: []string{"ok", "retry"},
		}}
	case "nested":
		return &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
			Type:             whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_OBJECT,
			ExtraFieldPolicy: whagentpb.ResponseExtraFieldPolicy_RESPONSE_EXTRA_FIELD_POLICY_ALLOW,
			Fields: []*whagentpb.ResponseField{
				{Name: "label", Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING, Required: true, Nullable: true, EnumValues: []string{"é", "日本", ""}, MinLength: rcI32(0), MaxLength: rcI32(2)},
				{Name: "count", Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_INTEGER, Required: true},
				{Name: "ratio", Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_NUMBER, Nullable: true},
				{Name: "active", Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_BOOLEAN, Required: true},
				{Name: "tags", Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_ARRAY, Nullable: true, MinItems: rcI32(0), MaxItems: rcI32(3), Items: &whagentpb.ResponseField{Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING}},
				{Name: "nested", Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_OBJECT, Required: true, ExtraFieldPolicy: whagentpb.ResponseExtraFieldPolicy_RESPONSE_EXTRA_FIELD_POLICY_REJECT, Fields: []*whagentpb.ResponseField{
					{Name: "id", Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING, Required: true, MinLength: rcI32(1)},
				}},
			},
		}}
	default:
		return rcStringSchema("text")
	}
}

type rcScriptedProvider struct {
	mu      sync.Mutex
	clock   *rcConformanceClock
	replies []rcFixtureResponse
	calls   []llm.Request
	times   []time.Time
}

func (p *rcScriptedProvider) complete(_ context.Context, req llm.Request) (llm.Response, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = append(p.calls, req)
	p.times = append(p.times, p.clock.Now())
	p.clock.Advance(time.Second)
	idx := len(p.calls) - 1
	if idx >= len(p.replies) {
		return llm.Response{}, fmt.Errorf("scripted provider exhausted after %d calls", len(p.calls))
	}
	reply := p.replies[idx]
	if reply.Fault != "" {
		return llm.Response{}, errors.New(reply.Fault)
	}
	resp := llm.Response{
		Message: llm.Message{Role: llm.RoleAssistant, Content: reply.Content},
		Usage:   llm.UsageReport{PromptTokens: 2, CompletionTokens: 1, ProviderCostUSD: rcProviderCost(10)},
	}
	for _, tc := range reply.ToolCalls {
		resp.ToolCalls = append(resp.ToolCalls, llm.ToolCall{ID: tc.ID, Name: tc.Name, Arguments: tc.Arguments})
	}
	return resp, nil
}

func (p *rcScriptedProvider) snapshotCalls() []llm.Request {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]llm.Request, len(p.calls))
	copy(out, p.calls)
	return out
}

func (p *rcScriptedProvider) snapshotTimes() []time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]time.Time, len(p.times))
	copy(out, p.times)
	return out
}

func rcFixtureResponseToLLM(reply rcFixtureResponse) llm.Response {
	resp := llm.Response{
		Message: llm.Message{Role: llm.RoleAssistant, Content: reply.Content},
		Usage:   llm.UsageReport{PromptTokens: 2, CompletionTokens: 1, ProviderCostUSD: rcProviderCost(10)},
	}
	for _, tc := range reply.ToolCalls {
		resp.ToolCalls = append(resp.ToolCalls, llm.ToolCall{ID: tc.ID, Name: tc.Name, Arguments: tc.Arguments})
	}
	return resp
}

func TestResponseEngineConformance_DefineAndValidateContract(t *testing.T) {
	fixture := loadRCConformanceFixture(t)
	for _, tc := range fixture.EngineCases {
		t.Run(tc.Name, func(t *testing.T) {
			schema := rcConformanceSchema(tc.Schema)
			_, err := responsecontract.ParseSchema(schema)
			require.NoError(t, err, "fixture schema %q must be valid", tc.Schema)
		})
	}
	// A valid candidate is accepted on the first attempt with no correction.
	caseName := "first_attempt_valid"
	for _, tc := range fixture.EngineCases {
		if tc.Name != caseName {
			continue
		}
		clock := newRCConformanceClock()
		prov := &rcScriptedProvider{clock: clock}
		contract := &ResponseContract{Schema: rcConformanceSchema(tc.Schema), AttemptLimit: tc.Limit}
		result, err := enforceResponseContractWithOps(context.Background(), CallModelInput{
			SessionID: uuid.New(), Turn: 1, Model: "test-model", ResponseContract: contract,
		}, nil, rcFixtureResponseToLLM(tc.Responses[0]), responseContractOps{
			complete:       prov.complete,
			recordProgress: func(context.Context, uuid.UUID, int, events.ResponseProgress) error { return nil },
			sumCost:        func(context.Context, uuid.UUID) (float64, error) { return 0, nil },
		})
		require.NoError(t, err)
		require.NotNil(t, result.ResponseOutcome)
		require.NotNil(t, result.ResponseOutcome.AcceptedJSON)
		assert.Equal(t, tc.Responses[0].Content, *result.ResponseOutcome.AcceptedJSON)
		assert.Empty(t, prov.snapshotCalls(), "first valid attempt must not generate a correction")
		return
	}
	t.Fatalf("fixture missing engine case %q", caseName)
}

func TestResponseEngineConformance_RejectInvalidConfigBeforeModel(t *testing.T) {
	// Invalid schema / attempt limits are rejected before any model call.
	invalid := []struct {
		name   string
		limit  int32
		schema *whagentpb.ResponseSchema
	}{
		{"limit_11", 11, rcConformanceSchema("string_enum")},
		{"limit_negative", -1, rcConformanceSchema("string_enum")},
		{"missing_type", 3, &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{}}},
		{"duplicate_fields", 3, &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
			Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_OBJECT,
			Fields: []*whagentpb.ResponseField{
				{Name: "dup", Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING},
				{Name: "dup", Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING},
			},
		}}},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			err := responsecontract.ValidateSettings(&whagentpb.ResponseSettings{Schema: tc.schema, AttemptLimit: rcI32(tc.limit)})
			if tc.name == "limit_11" || tc.name == "limit_negative" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), "attemptLimit")
			} else {
				require.Error(t, err)
				assert.Contains(t, err.Error(), "root")
				return
			}

			calls := 0
			contract := &ResponseContract{Schema: tc.schema, AttemptLimit: tc.limit}
			_, err = enforceResponseContractWithOps(context.Background(), CallModelInput{
				SessionID: uuid.New(), Turn: 1, Model: "test-model", ResponseContract: contract,
			}, nil, llm.Response{Message: llm.Message{Role: llm.RoleAssistant, Content: "bad"}, Usage: llm.UsageReport{ProviderCostUSD: rcProviderCost(1)}}, responseContractOps{
				complete: func(context.Context, llm.Request) (llm.Response, error) {
					calls++
					return llm.Response{}, errors.New("must not call model for invalid config")
				},
				recordProgress: func(context.Context, uuid.UUID, int, events.ResponseProgress) error { return nil },
				sumCost:        func(context.Context, uuid.UUID) (float64, error) { return 0, nil },
			})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "attempt limit")
			assert.Zero(t, calls)
		})
	}
}

func TestResponseEngineConformance_SelectOneTurnPrecedence(t *testing.T) {
	fixture := loadRCConformanceFixture(t)
	for _, tc := range fixture.OverrideCases {
		t.Run(tc.Name, func(t *testing.T) {
			var pinned *whagentpb.ResponseSettings
			if tc.PinnedSchema != "" {
				pinned = &whagentpb.ResponseSettings{Schema: rcConformanceSchema(tc.PinnedSchema)}
				if tc.PinnedLimit > 0 {
					pinned.AttemptLimit = rcI32(tc.PinnedLimit)
				}
			}
			var override *whagentpb.TurnResponseOverride
			if tc.Name != "inherit_omitted" && tc.Name != "no_pinned_no_override" {
				override = &whagentpb.TurnResponseOverride{}
				switch tc.Mode {
				case "inherit":
					override.Mode = whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_INHERIT
				case "replace":
					override.Mode = whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_REPLACE
				case "disable":
					override.Mode = whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_DISABLE
				}
				if tc.ReplacementSchema != "" {
					override.Schema = rcConformanceSchema(tc.ReplacementSchema)
				}
				if tc.OverrideLimitSet || tc.OverrideLimit != 0 {
					override.AttemptLimit = rcI32(tc.OverrideLimit)
				}
			}
			contract, err := resolveTurnResponseContract(pinned, override)
			if !tc.Valid {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.Path)
				return
			}
			require.NoError(t, err)
			if !tc.Enforced {
				assert.Nil(t, contract)
				return
			}
			require.NotNil(t, contract)
			assert.Equal(t, tc.Limit, contract.AttemptLimit)
		})
	}
}

func TestResponseEngineConformance_AttemptLoopMatrix(t *testing.T) {
	fixture := loadRCConformanceFixture(t)
	for _, tc := range fixture.EngineCases {
		t.Run(tc.Name, func(t *testing.T) {
			clock := newRCConformanceClock()
			prov := &rcScriptedProvider{clock: clock, replies: tc.Responses[1:]}
			var progress []events.ResponseProgress
			var progressTimes []time.Time
			contract := &ResponseContract{Schema: rcConformanceSchema(tc.Schema), AttemptLimit: tc.Limit}
			in := CallModelInput{
				SessionID: uuid.New(), Turn: 1, Model: "test-model", ResponseContract: contract,
			}
			first := rcFixtureResponseToLLM(tc.Responses[0])
			result, err := enforceResponseContractWithOps(context.Background(), in, []llm.Message{{Role: llm.RoleUser, Content: "answer"}}, first, responseContractOps{
				complete: prov.complete,
				recordProgress: func(_ context.Context, _ uuid.UUID, _ int, p events.ResponseProgress) error {
					progress = append(progress, p)
					progressTimes = append(progressTimes, clock.Now())
					return nil
				},
				sumCost: func(context.Context, uuid.UUID) (float64, error) { return 0, nil },
			})

			if tc.Fault {
				require.Error(t, err)
				assert.Contains(t, err.Error(), "correction attempt 2")
				assert.NotContains(t, err.Error(), fixture.Canary)
				// Provider fault classifies as retryable transport failure, not a schema retry/exhaustion.
				assert.Contains(t, err.Error(), "transient transport failure during correction")
				_, hasOutcome := result.ResponseOutcome, result.ResponseOutcome != nil
				assert.False(t, hasOutcome, "provider fault mid-correction must not synthesize a schema outcome")
			} else {
				require.NoError(t, err)
				require.NotNil(t, result.ResponseOutcome)
				if tc.Valid {
					require.NotNil(t, result.ResponseOutcome.AcceptedJSON)
					assert.Equal(t, tc.AcceptedJSON, *result.ResponseOutcome.AcceptedJSON)
					assert.Equal(t, tc.AcceptedJSON, result.Response.Message.Content)
					assert.Nil(t, result.ResponseOutcome.Failure)
				} else {
					require.NotNil(t, result.ResponseOutcome.Failure)
					f := result.ResponseOutcome.Failure
					assert.Equal(t, tc.Failure.Code, f.Code)
					assert.Equal(t, tc.Failure.AttemptsUsed, f.AttemptsUsed)
					assert.Equal(t, tc.Failure.AttemptLimit, f.AttemptLimit)
					assert.Equal(t, tc.Failure.Path, f.Path)
					assert.Contains(t, f.Reason, tc.Failure.Reason)
					assert.Empty(t, result.Response.Message.Content, "failure must publish no assistant answer")
				}
			}

			calls := prov.snapshotCalls()
			assert.Len(t, calls, tc.Calls, "correction generation count")
			wantProgress := make([]events.ResponseProgress, len(tc.Progress))
			for i, p := range tc.Progress {
				wantProgress[i] = events.ResponseProgress{Attempt: p.Attempt, AttemptLimit: p.AttemptLimit}
			}
			if len(wantProgress) == 0 {
				assert.Empty(t, progress)
			} else {
				assert.Equal(t, wantProgress, progress)
			}
			for i, req := range calls {
				assert.Equal(t, llm.ResponseModeBuffered, req.ResponseMode)
				assert.Empty(t, req.Tools, "correction requests must be tool-free")
				assert.Contains(t, req.Messages[len(req.Messages)-1].Content, fmt.Sprintf("attempt %d of %d", i+2, tc.Limit))
				assert.NotContains(t, req.Messages[len(req.Messages)-1].Content, fixture.Canary)
			}
			// Deterministic clock proves one-second spacing per provider call
			// regardless of wall time.
			times := prov.snapshotTimes()
			for i, ts := range times {
				assert.Equal(t, clockTime(0, i), ts.Sub(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)))
			}
			for i, ts := range progressTimes {
				assert.Equal(t, time.Duration(i)*time.Second, ts.Sub(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)))
			}
			if !tc.Valid && !tc.Fault {
				raw, err := json.Marshal(result.ResponseOutcome)
				require.NoError(t, err)
				assert.NotContains(t, string(raw), fixture.Canary)
				assert.NotContains(t, result.ResponseOutcome.Failure.Reason, fixture.Canary)
			}
		})
	}
}

func clockTime(offsetSeconds, i int) time.Duration {
	return time.Duration(offsetSeconds+i) * time.Second
}

func TestResponseEngineConformance_BoundedAttemptLoop(t *testing.T) {
	fixture := loadRCConformanceFixture(t)
	// Every exhaustion boundary stops with no further generation.
	for _, limit := range []int32{1, 3, 10} {
		t.Run(fmt.Sprintf("limit_%d", limit), func(t *testing.T) {
			replies := make([]rcFixtureResponse, int(limit))
			for i := range replies {
				replies[i] = rcFixtureResponse{Content: fmt.Sprintf("not-json-%d", i)}
			}
			clock := newRCConformanceClock()
			prov := &rcScriptedProvider{clock: clock, replies: replies[1:]}
			var progress []events.ResponseProgress
			contract := &ResponseContract{Schema: rcConformanceSchema("string_enum"), AttemptLimit: limit}
			result, err := enforceResponseContractWithOps(context.Background(), CallModelInput{
				SessionID: uuid.New(), Turn: 1, Model: "test-model", ResponseContract: contract,
			}, nil, rcFixtureResponseToLLM(replies[0]), responseContractOps{
				complete: prov.complete,
				recordProgress: func(_ context.Context, _ uuid.UUID, _ int, p events.ResponseProgress) error {
					progress = append(progress, p)
					return nil
				},
				sumCost: func(context.Context, uuid.UUID) (float64, error) { return 0, nil },
			})
			require.NoError(t, err)
			require.NotNil(t, result.ResponseOutcome)
			require.NotNil(t, result.ResponseOutcome.Failure)
			f := result.ResponseOutcome.Failure
			assert.Equal(t, events.ResponseValidationExhaustedCode, f.Code)
			assert.Equal(t, limit, f.AttemptsUsed)
			assert.Equal(t, limit, f.AttemptLimit)
			assert.Equal(t, "root", f.Path)
			assert.Len(t, prov.snapshotCalls(), int(limit)-1, "exhaustion stops with no further generation")
			assert.Len(t, progress, int(limit)-1)
			assert.Empty(t, result.Response.Message.Content)
			_ = fixture
		})
	}
}

func TestResponseEngineConformance_PreserveTurnSafety(t *testing.T) {
	contract := &ResponseContract{Schema: rcConformanceSchema("string_enum"), AttemptLimit: 3}
	first := llm.Response{Message: llm.Message{Role: llm.RoleAssistant, Content: "bad"}, Usage: llm.UsageReport{PromptTokens: 2, CompletionTokens: 1, ProviderCostUSD: rcProviderCost(300000)}}

	t.Run("cancellation_mid_retry", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		calls := 0
		_, err := enforceResponseContractWithOps(ctx, CallModelInput{SessionID: uuid.New(), Turn: 1, Model: "test-model", ResponseContract: contract}, nil, first, responseContractOps{
			complete: func(context.Context, llm.Request) (llm.Response, error) {
				calls++
				cancel()
				return llm.Response{}, context.Canceled
			},
			recordProgress: func(context.Context, uuid.UUID, int, events.ResponseProgress) error { return nil },
			sumCost:        func(context.Context, uuid.UUID) (float64, error) { return 0, nil },
		})
		require.Error(t, err)
		assert.True(t, errors.Is(err, context.Canceled))
		assert.Equal(t, 1, calls)
	})

	t.Run("deterministic_deadline_mid_retry", func(t *testing.T) {
		clock := newRCConformanceClock()
		ctx := newRCClockContext(clock, 2*time.Second)
		calls := 0
		_, err := enforceResponseContractWithOps(ctx, CallModelInput{SessionID: uuid.New(), Turn: 1, Model: "test-model", ResponseContract: contract}, nil, first, responseContractOps{
			complete: func(context.Context, llm.Request) (llm.Response, error) {
				calls++
				clock.Advance(3 * time.Second)
				return llm.Response{Message: llm.Message{Role: llm.RoleAssistant, Content: `"ok"`}, Usage: llm.UsageReport{ProviderCostUSD: rcProviderCost(10)}}, nil
			},
			recordProgress: func(context.Context, uuid.UUID, int, events.ResponseProgress) error { return nil },
			sumCost:        func(context.Context, uuid.UUID) (float64, error) { return 0, nil },
		})
		require.Error(t, err)
		assert.True(t, errors.Is(err, context.DeadlineExceeded))
		assert.Equal(t, 1, calls)
	})

	t.Run("provider_error_classified_not_schema_retry", func(t *testing.T) {
		calls := 0
		_, err := enforceResponseContractWithOps(context.Background(), CallModelInput{SessionID: uuid.New(), Turn: 1, Model: "test-model", ResponseContract: contract}, nil, first, responseContractOps{
			complete: func(context.Context, llm.Request) (llm.Response, error) {
				calls++
				return llm.Response{}, errors.New("dial tcp: lookup api: no such host candidate-secret")
			},
			recordProgress: func(context.Context, uuid.UUID, int, events.ResponseProgress) error { return nil },
			sumCost:        func(context.Context, uuid.UUID) (float64, error) { return 0, nil },
		})
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "candidate-secret")
		assert.Contains(t, err.Error(), "transient transport failure during correction")
		category, detail := classifyError(err)
		assert.Equal(t, session.ErrorCategoryRetryable, category)
		assert.NotContains(t, detail, "candidate-secret")
		assert.Equal(t, 1, calls)
	})

	t.Run("cumulative_cost_cap_charges_prior_tool_loop_and_attempt", func(t *testing.T) {
		calls := 0
		result, err := enforceResponseContractWithOps(context.Background(), CallModelInput{
			SessionID: uuid.New(), Turn: 1, Model: "test-model", ResponseContract: contract,
			ResponseMaxCostUSD: 1.0, ResponsePriorCostUSD: 0.65,
		}, nil, first, responseContractOps{
			complete: func(context.Context, llm.Request) (llm.Response, error) {
				calls++
				return llm.Response{}, errors.New("must not call model after cap")
			},
			recordProgress: func(context.Context, uuid.UUID, int, events.ResponseProgress) error { return nil },
			sumCost:        func(context.Context, uuid.UUID) (float64, error) { return 0.10, nil },
		})
		require.NoError(t, err)
		assert.True(t, result.Capped)
		assert.Equal(t, session.CapKindCost, result.CapKind)
		assert.Zero(t, calls)
		assert.Nil(t, result.ResponseOutcome)
		require.NotNil(t, result.Response.Usage.ProviderCostUSD)
		assert.Equal(t, llm.CostUSD(300000), *result.Response.Usage.ProviderCostUSD)
	})
}

func TestResponseEngineConformance_ToolSideEffectSafety(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()
	env.SetStartTime(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))

	cap := &rcCapture{}
	rcWireWorkflow(env, rcResolvedSettings(rcSettings(rcConformanceSchema("string_enum"), 3)), cap, func(int) bool { return true })

	clock := newRCConformanceClock()
	prov := &rcScriptedProvider{clock: clock, replies: []rcFixtureResponse{{Content: `"ok"`}}}
	var mu sync.Mutex
	call := 0
	env.OnActivity(ActivityCallModel, mock.Anything, mock.Anything).Return(
		func(ctx context.Context, in CallModelInput) (CallModelResult, error) {
			cap.addCallModel(in)
			mu.Lock()
			call++
			n := call
			mu.Unlock()
			if n == 1 {
				return CallModelResult{Response: llm.Response{
					Message:   llm.Message{Role: llm.RoleAssistant},
					ToolCalls: []llm.ToolCall{{ID: "call-1", Name: "search", Arguments: "{}"}},
					Usage:     llm.UsageReport{ProviderCostUSD: rcProviderCost(10)},
				}}, nil
			}
			// Second model call enters the real bounded correction engine
			// with an invalid first candidate; the correction provider must
			// receive no tools and the workflow must dispatch nothing.
			var progress []events.ResponseProgress
			first := llm.Response{Message: llm.Message{Role: llm.RoleAssistant, Content: "not-json"}, Usage: llm.UsageReport{ProviderCostUSD: rcProviderCost(10)}}
			result, err := enforceResponseContractWithOps(ctx, in, []llm.Message{{Role: llm.RoleUser, Content: "answer"}}, first, responseContractOps{
				complete: prov.complete,
				recordProgress: func(_ context.Context, _ uuid.UUID, _ int, p events.ResponseProgress) error {
					progress = append(progress, p)
					return nil
				},
				sumCost: func(context.Context, uuid.UUID) (float64, error) { return 0, nil },
			})
			if err != nil {
				return CallModelResult{}, err
			}
			assert.Equal(t, []events.ResponseProgress{{Attempt: 2, AttemptLimit: 3}}, progress)
			return result, nil
		})

	rcRunOneTurn(t, env, SendTurnSignal{Input: "use a tool"})

	assert.Equal(t, 1, cap.dispatchCalls, "the first-pass tool call is dispatched exactly once; corrections cannot repeat side effects")
	require.Len(t, cap.snapshotCallModel(), 2)
	for _, req := range prov.snapshotCalls() {
		assert.Empty(t, req.Tools, "correction requests carry no tools")
	}
	commits := cap.snapshotCommits()
	require.Len(t, commits, 1)
	require.NotNil(t, commits[0].ResponseOutcome)
	require.NotNil(t, commits[0].ResponseOutcome.AcceptedJSON)
	assert.Equal(t, `"ok"`, *commits[0].ResponseOutcome.AcceptedJSON)
}

func TestResponseEngineConformance_ExposeOnlyAcceptedJSON(t *testing.T) {
	contract := &ResponseContract{Schema: rcConformanceSchema("string_enum"), AttemptLimit: 3}
	sawCandidate := false
	prov := &rcScriptedProvider{clock: newRCConformanceClock(), replies: []rcFixtureResponse{{Content: `"ok"`}}}
	first := llm.Response{Message: llm.Message{Role: llm.RoleAssistant, Content: `candidate-secret`}, Usage: llm.UsageReport{ProviderCostUSD: rcProviderCost(10)}}
	result, err := enforceResponseContractWithOps(context.Background(), CallModelInput{
		SessionID: uuid.New(), Turn: 1, Model: "test-model", ResponseContract: contract,
	}, nil, first, responseContractOps{
		complete: func(ctx context.Context, req llm.Request) (llm.Response, error) {
			// The rejected candidate is only sent back to the provider for
			// correction, never to committed history or caller results.
			if strings.Contains(req.Messages[len(req.Messages)-2].Content, "candidate-secret") {
				sawCandidate = true
			}
			return prov.complete(ctx, req)
		},
		recordProgress: func(context.Context, uuid.UUID, int, events.ResponseProgress) error { return nil },
		sumCost:        func(context.Context, uuid.UUID) (float64, error) { return 0, nil },
	})
	require.NoError(t, err)
	assert.True(t, sawCandidate, "rejected candidate must be provided to the model for correction")
	require.NotNil(t, result.ResponseOutcome)
	require.NotNil(t, result.ResponseOutcome.AcceptedJSON)
	assert.Equal(t, `"ok"`, *result.ResponseOutcome.AcceptedJSON)
	assert.Equal(t, `"ok"`, result.Response.Message.Content)
	raw, err := json.Marshal(result.ResponseOutcome)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "candidate-secret")
}

func TestResponseEngineConformance_StructuredFailureSafe(t *testing.T) {
	contract := &ResponseContract{Schema: rcConformanceSchema("string_enum"), AttemptLimit: 2}
	first := llm.Response{Message: llm.Message{Role: llm.RoleAssistant, Content: "not-json"}, Usage: llm.UsageReport{ProviderCostUSD: rcProviderCost(10)}}
	prov := &rcScriptedProvider{clock: newRCConformanceClock(), replies: []rcFixtureResponse{{Content: `"nope"`}}}
	result, err := enforceResponseContractWithOps(context.Background(), CallModelInput{
		SessionID: uuid.New(), Turn: 1, Model: "test-model", ResponseContract: contract,
	}, nil, first, responseContractOps{
		complete:       prov.complete,
		recordProgress: func(context.Context, uuid.UUID, int, events.ResponseProgress) error { return nil },
		sumCost:        func(context.Context, uuid.UUID) (float64, error) { return 0, nil },
	})
	require.NoError(t, err)
	require.NotNil(t, result.ResponseOutcome)
	require.NotNil(t, result.ResponseOutcome.Failure)
	f := result.ResponseOutcome.Failure
	assert.Equal(t, events.ResponseValidationExhaustedCode, f.Code)
	assert.NotEqual(t, "configuration_error", f.Code)
	assert.NotEqual(t, "provider_error", f.Code)
	assert.Equal(t, int32(2), f.AttemptsUsed)
	assert.Equal(t, int32(2), f.AttemptLimit)
	assert.Equal(t, "root", f.Path)
	assert.Contains(t, f.Reason, "enum")
	require.NoError(t, result.ResponseOutcome.Validate())
}

func TestResponseEngineConformance_CanaryNeverInOutcomeOrLogs(t *testing.T) {
	fixture := loadRCConformanceFixture(t)
	var logBuf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(prev)

	contract := &ResponseContract{Schema: rcConformanceSchema("string_enum"), AttemptLimit: 1}
	canaryCandidate := `"` + fixture.Canary + `"`
	first := llm.Response{Message: llm.Message{Role: llm.RoleAssistant, Content: canaryCandidate}, Usage: llm.UsageReport{ProviderCostUSD: rcProviderCost(10)}}
	result, err := enforceResponseContractWithOps(context.Background(), CallModelInput{
		SessionID: uuid.New(), Turn: 1, Model: "test-model", ResponseContract: contract,
	}, nil, first, responseContractOps{
		complete: func(context.Context, llm.Request) (llm.Response, error) {
			return llm.Response{}, fmt.Errorf("provider echo %s", fixture.Canary)
		},
		recordProgress: func(context.Context, uuid.UUID, int, events.ResponseProgress) error { return nil },
		sumCost:        func(context.Context, uuid.UUID) (float64, error) { return 0, nil },
	})
	require.NoError(t, err)
	rawOutcome, err := json.Marshal(result.ResponseOutcome)
	require.NoError(t, err)
	assert.NotContains(t, string(rawOutcome), fixture.Canary)
	assert.NotContains(t, result.Response.Message.Content, fixture.Canary)
	assert.NotContains(t, logBuf.String(), fixture.Canary, "diagnostics/logs must not reveal rejected candidate content")

	faultFirst := llm.Response{Message: llm.Message{Role: llm.RoleAssistant, Content: "not-json"}, Usage: llm.UsageReport{ProviderCostUSD: rcProviderCost(10)}}
	_, err = enforceResponseContractWithOps(context.Background(), CallModelInput{
		SessionID: uuid.New(), Turn: 1, Model: "test-model", ResponseContract: &ResponseContract{Schema: rcConformanceSchema("string_enum"), AttemptLimit: 2},
	}, nil, faultFirst, responseContractOps{
		complete: func(context.Context, llm.Request) (llm.Response, error) {
			return llm.Response{}, fmt.Errorf("POST /chat: 503 candidate echo %s", fixture.Canary)
		},
		recordProgress: func(context.Context, uuid.UUID, int, events.ResponseProgress) error { return nil },
		sumCost:        func(context.Context, uuid.UUID) (float64, error) { return 0, nil },
	})
	require.Error(t, err)
	assert.NotContains(t, err.Error(), fixture.Canary)
	assert.NotContains(t, logBuf.String(), fixture.Canary)
}

func TestResponseEngineConformance_WorkflowOverrideThenInheritance(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()
	env.SetStartTime(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))

	pinnedSchema := rcConformanceSchema("string_enum")
	replacement := rcConformanceSchema("nested")
	cap := &rcCapture{}
	rcWireWorkflow(env, rcResolvedSettings(rcSettings(pinnedSchema, 4)), cap, func(n int) bool { return n >= 2 })

	var mu sync.Mutex
	calls := 0
	env.OnActivity(ActivityCallModel, mock.Anything, mock.Anything).Return(
		func(ctx context.Context, in CallModelInput) (CallModelResult, error) {
			cap.addCallModel(in)
			mu.Lock()
			calls++
			n := calls
			mu.Unlock()
			if n == 1 {
				exhausted := events.ExhaustedResponseOutcome(1, 1, "root", "malformed JSON")
				return CallModelResult{
					Response:        llm.Response{Message: llm.Message{Role: llm.RoleAssistant}, Usage: llm.UsageReport{ProviderCostUSD: rcProviderCost(10)}},
					ResponseOutcome: &exhausted,
				}, nil
			}
			accepted := events.AcceptedResponseOutcome(`"ok"`)
			return CallModelResult{
				Response:        llm.Response{Message: llm.Message{Role: llm.RoleAssistant, Content: `"ok"`}, Usage: llm.UsageReport{ProviderCostUSD: rcProviderCost(10)}},
				ResponseOutcome: &accepted,
			}, nil
		})

	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(SignalSendTurn, SendTurnSignal{
			Input: "first",
			ResponseOverride: &whagentpb.TurnResponseOverride{
				Mode:         whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_REPLACE,
				Schema:       replacement,
				AttemptLimit: rcI32(1),
			},
		})
	}, time.Second)
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(SignalSendTurn, SendTurnSignal{Input: "second"})
	}, 2*time.Second)
	env.ExecuteWorkflow(SessionWorkflow, SessionWorkflowInput{SessionID: testSessionID()})
	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())

	callIns := cap.snapshotCallModel()
	require.Len(t, callIns, 2)
	require.NotNil(t, callIns[0].ResponseContract)
	assert.Equal(t, int32(1), callIns[0].ResponseContract.AttemptLimit)
	assert.Equal(t, whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_OBJECT, callIns[0].ResponseContract.Schema.GetRoot().GetType())
	require.NotNil(t, callIns[1].ResponseContract)
	assert.Equal(t, int32(4), callIns[1].ResponseContract.AttemptLimit, "next turn defaults back to the pinned limit")
	assert.Equal(t, whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING, callIns[1].ResponseContract.Schema.GetRoot().GetType())
	commits := cap.snapshotCommits()
	require.Len(t, commits, 2)
	require.NotNil(t, commits[0].ResponseOutcome)
	require.NotNil(t, commits[0].ResponseOutcome.Failure)
	require.NotNil(t, commits[1].ResponseOutcome)
	require.NotNil(t, commits[1].ResponseOutcome.AcceptedJSON)
}
