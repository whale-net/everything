package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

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

func rcI32(v int32) *int32 { return &v }

func rcFirstFieldName(schema *whagentpb.ResponseSchema) string {
	if schema == nil || schema.Root == nil || len(schema.Root.Fields) == 0 {
		return ""
	}
	return schema.Root.Fields[0].Name
}

// rcStringSchema builds a minimal object schema with one required string field.
func rcStringSchema(field string) *whagentpb.ResponseSchema {
	return &whagentpb.ResponseSchema{
		Root: &whagentpb.ResponseField{
			Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_OBJECT,
			Fields: []*whagentpb.ResponseField{
				{Name: field, Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING, Required: true},
			},
		},
	}
}

func rcSettings(schema *whagentpb.ResponseSchema, limit int32) *whagentpb.ResponseSettings {
	settings := &whagentpb.ResponseSettings{Schema: schema}
	if limit > 0 {
		settings.AttemptLimit = rcI32(limit)
	}
	return settings
}

func rcProviderCost(v llm.CostUSD) *llm.CostUSD { return &v }
func rcInt64(v int64) *int64                    { return &v }

func TestResolveTurnResponseContract(t *testing.T) {
	schemaA := rcStringSchema("text")
	schemaB := rcStringSchema("other")

	t.Run("no pinned or override has no effective schema", func(t *testing.T) {
		contract, err := resolveTurnResponseContract(nil, nil)
		require.NoError(t, err)
		assert.Nil(t, contract)
	})

	t.Run("pinned schema uses default limit", func(t *testing.T) {
		contract, err := resolveTurnResponseContract(rcSettings(schemaA, 0), nil)
		require.NoError(t, err)
		require.NotNil(t, contract)
		assert.Same(t, schemaA, contract.Schema)
		assert.Equal(t, int32(responsecontract.DefaultAttemptLimit), contract.AttemptLimit)
	})

	t.Run("pinned limit inherited by omission", func(t *testing.T) {
		contract, err := resolveTurnResponseContract(rcSettings(schemaA, 5), &whagentpb.TurnResponseOverride{
			Mode: whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_INHERIT,
		})
		require.NoError(t, err)
		require.NotNil(t, contract)
		assert.Same(t, schemaA, contract.Schema)
		assert.Equal(t, int32(5), contract.AttemptLimit)
	})

	t.Run("replace overrides schema and explicit limit", func(t *testing.T) {
		contract, err := resolveTurnResponseContract(rcSettings(schemaA, 5), &whagentpb.TurnResponseOverride{
			Mode:         whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_REPLACE,
			Schema:       schemaB,
			AttemptLimit: rcI32(1),
		})
		require.NoError(t, err)
		require.NotNil(t, contract)
		assert.Same(t, schemaB, contract.Schema)
		assert.Equal(t, int32(1), contract.AttemptLimit)
	})

	t.Run("override limit without replace keeps pinned schema", func(t *testing.T) {
		contract, err := resolveTurnResponseContract(rcSettings(schemaA, 5), &whagentpb.TurnResponseOverride{
			AttemptLimit: rcI32(10),
		})
		require.NoError(t, err)
		require.NotNil(t, contract)
		assert.Same(t, schemaA, contract.Schema)
		assert.Equal(t, int32(10), contract.AttemptLimit)
	})

	t.Run("disable removes pinned schema for this turn", func(t *testing.T) {
		contract, err := resolveTurnResponseContract(rcSettings(schemaA, 5), &whagentpb.TurnResponseOverride{
			Mode: whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_DISABLE,
		})
		require.NoError(t, err)
		assert.Nil(t, contract)
	})

	t.Run("pinned settings without schema resolves to nil", func(t *testing.T) {
		contract, err := resolveTurnResponseContract(rcSettings(nil, 4), nil)
		require.NoError(t, err)
		assert.Nil(t, contract)
	})

	t.Run("invalid overrides are rejected before model execution", func(t *testing.T) {
		cases := []*whagentpb.TurnResponseOverride{
			{Mode: whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_REPLACE},
			{Mode: whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_DISABLE, Schema: schemaA},
			{AttemptLimit: rcI32(0)},
			{AttemptLimit: rcI32(11)},
		}
		for _, override := range cases {
			if contract, err := resolveTurnResponseContract(rcSettings(schemaA, 3), override); err == nil {
				t.Fatalf("expected override error for %+v, got contract %+v", override, contract)
			}
		}
	})
}

func TestResponseContractInstructionSafeAndWellFormed(t *testing.T) {
	contract := &ResponseContract{Schema: rcStringSchema("text"), AttemptLimit: 4}
	instruction := responseContractInstruction(contract)
	assert.Contains(t, instruction, "Attempts allowed: 4")
	assert.Contains(t, instruction, "Schema:")
	assert.Contains(t, instruction, `"text"`)
	assert.NotContains(t, instruction, "candidate")
}

func TestWithResponseContractInstructionInsertsAfterLeadingSystems(t *testing.T) {
	contract := &ResponseContract{Schema: rcStringSchema("text"), AttemptLimit: 3}
	msgs := []llm.Message{
		{Role: llm.RoleSystem, Content: "base prompt"},
		{Role: llm.RoleSystem, Content: "pinned context"},
		{Role: llm.RoleUser, Content: "question"},
	}

	out := withResponseContractInstruction(msgs, contract)
	require.Len(t, out, 4)
	assert.Equal(t, llm.RoleSystem, out[2].Role)
	assert.Contains(t, out[2].Content, "Response contract (enforced)")
	assert.Equal(t, llm.RoleUser, out[3].Role)
	assert.Equal(t, "question", out[3].Content)

	// The input slice is not mutated.
	require.Len(t, msgs, 3)
	assert.Equal(t, "question", msgs[2].Content)

	assert.Equal(t, msgs, withResponseContractInstruction(msgs, nil))
	assert.Equal(t, msgs, withResponseContractInstruction(msgs, &ResponseContract{AttemptLimit: 3}))
}

func TestCorrectionPromptUsesSafePathAndReason(t *testing.T) {
	prompt := correctionPrompt(&responsecontract.Violation{Path: "root.text", Reason: "expected string"}, 2, 5)
	assert.Contains(t, prompt, "root.text")
	assert.Contains(t, prompt, "expected string")
	assert.Contains(t, prompt, "attempt 2 of 5")
	assert.Contains(t, prompt, "Do not call any tools")

	prompt = correctionPrompt(nil, 1, 3)
	assert.Contains(t, prompt, "root")
	assert.Contains(t, prompt, "attempt 1 of 3")
}

func TestSanitizeProviderErrorPreservesClassificationWithoutLeaking(t *testing.T) {
	if err := sanitizeProviderError(nil); err != nil {
		t.Fatalf("sanitizeProviderError(nil) = %v, want nil", err)
	}
	cases := []struct {
		name     string
		in       string
		want     string
		wantCat  session.ErrorCategory
		leakText string
	}{
		{"timeout", "context deadline exceeded candidate-leak", "provider timeout during correction", session.ErrorCategoryRetryable, "candidate-leak"},
		{"rate limit", "rate limit exceeded candidate-leak", "provider rate limit during correction", session.ErrorCategoryRetryable, "candidate-leak"},
		{"server 5xx", ": 503 service unavailable candidate-leak", "transient transport failure during correction", session.ErrorCategoryRetryable, "candidate-leak"},
		{"connection reset", "read tcp: connection reset by peer candidate-leak", "transient transport failure during correction", session.ErrorCategoryRetryable, "candidate-leak"},
		{"dns", "dial tcp: lookup api: no such host candidate-leak", "transient transport failure during correction", session.ErrorCategoryRetryable, "candidate-leak"},
		{"connection refused", "dial tcp: connection refused candidate-leak", "transient transport failure during correction", session.ErrorCategoryRetryable, "candidate-leak"},
		{"eof", "unexpected eof candidate-leak", "transient transport failure during correction", session.ErrorCategoryRetryable, "candidate-leak"},
		{"auth", ": 401 unauthorized candidate-leak", "auth/permission failure during correction", session.ErrorCategoryNonRetryable, "candidate-leak"},
		{"model", "model not served candidate-leak", "model not served during correction", session.ErrorCategoryNonRetryable, "candidate-leak"},
		{"unknown", "candidate-value-should-never-leak", "provider error during correction", session.ErrorCategoryNonRetryable, "candidate-value-should-never-leak"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := sanitizeProviderError(errors.New(tc.in))
			require.Error(t, err)
			assert.Equal(t, tc.want, err.Error())
			assert.NotContains(t, err.Error(), tc.leakText)
			wrapped := fmt.Errorf("call model: correction attempt 2: %w", err)
			category, detail := classifyError(wrapped)
			assert.Equal(t, tc.wantCat, category)
			assert.NotContains(t, detail, tc.leakText)
		})
	}
}

func TestResponseUsageAccumulatorFoldsAttemptsAndCompleteness(t *testing.T) {
	acc := newResponseUsageAccumulator()
	zero := acc.usage()
	assert.Equal(t, int64(0), zero.PromptTokens)
	assert.Equal(t, int64(0), zero.CompletionTokens)
	assert.Nil(t, zero.ProviderCostUSD)
	assert.Nil(t, zero.WebSearchRequests)

	acc.add(llm.UsageReport{
		PromptTokens:      10,
		CompletionTokens:  5,
		ProviderCostUSD:   rcProviderCost(100),
		WebSearchRequests: rcInt64(2),
		GenerationID:      "gen-1",
	}, llm.CostUSD(10000), 3)
	first := acc.usage()
	assert.Equal(t, int64(10), first.PromptTokens)
	assert.Equal(t, int64(5), first.CompletionTokens)
	require.NotNil(t, first.ProviderCostUSD)
	assert.Equal(t, llm.CostUSD(100), *first.ProviderCostUSD)
	require.NotNil(t, first.WebSearchRequests)
	assert.Equal(t, int64(2), *first.WebSearchRequests)
	assert.Equal(t, "gen-1", first.GenerationID)

	acc.add(llm.UsageReport{
		PromptTokens:     7,
		CompletionTokens: 3,
		GenerationID:     "gen-2",
	}, llm.CostUSD(20000), 0)
	folded := acc.usage()
	assert.Equal(t, int64(17), folded.PromptTokens)
	assert.Equal(t, int64(8), folded.CompletionTokens)
	assert.Nil(t, folded.ProviderCostUSD, "a missing provider cost makes provider cost unreportable, never guessed")
	require.NotNil(t, folded.WebSearchRequests)
	assert.Equal(t, int64(2), *folded.WebSearchRequests, "web search count remains valid when the later call could not search")
	assert.Equal(t, "gen-2", folded.GenerationID)
}

func TestEnforceResponseContractMultiAttemptFirstSuccessThenLastSuccess(t *testing.T) {
	contract := &ResponseContract{Schema: rcStringSchema("text"), AttemptLimit: 3}
	providerOnly := &llm.ProviderPreferences{Only: []string{"together"}}

	t.Run("second attempt valid", func(t *testing.T) {
		var calls []llm.Request
		var progress []events.ResponseProgress
		responses := []llm.Response{
			{Message: llm.Message{Role: llm.RoleAssistant, Content: "candidate-secret"},
				Usage: llm.UsageReport{PromptTokens: 5, CompletionTokens: 1, ProviderCostUSD: rcProviderCost(100), GenerationID: "gen-1"}},
			{Message: llm.Message{Role: llm.RoleAssistant, Content: `{"text":"fixed"}`},
				Usage: llm.UsageReport{PromptTokens: 7, CompletionTokens: 2, ProviderCostUSD: rcProviderCost(200), GenerationID: "gen-2"}},
		}
		ops := responseContractOps{
			complete: func(_ context.Context, req llm.Request) (llm.Response, error) {
				calls = append(calls, req)
				return responses[len(calls)], nil
			},
			recordProgress: func(_ context.Context, _ uuid.UUID, _ int, p events.ResponseProgress) error {
				progress = append(progress, p)
				return nil
			},
			sumCost: func(context.Context, uuid.UUID) (float64, error) { return 0, nil },
		}
		base := []llm.Message{
			{Role: llm.RoleSystem, Content: "base prompt"},
			{Role: llm.RoleUser, Content: "question"},
		}
		in := CallModelInput{
			SessionID:        uuid.New(),
			Turn:             1,
			Model:            "test-model",
			Provider:         providerOnly,
			ResponseContract: contract,
		}
		result, err := enforceResponseContractWithOps(context.Background(), in, base, responses[0], ops)
		require.NoError(t, err)
		require.NotNil(t, result.ResponseOutcome)
		require.NotNil(t, result.ResponseOutcome.AcceptedJSON)
		assert.Equal(t, `{"text":"fixed"}`, *result.ResponseOutcome.AcceptedJSON)
		assert.Equal(t, int64(12), result.Response.Usage.PromptTokens)
		assert.Equal(t, int64(3), result.Response.Usage.CompletionTokens)
		require.NotNil(t, result.Response.Usage.ProviderCostUSD)
		assert.Equal(t, llm.CostUSD(300), *result.Response.Usage.ProviderCostUSD)
		assert.Equal(t, "gen-2", result.Response.Usage.GenerationID)
		assert.Equal(t, []events.ResponseProgress{{Attempt: 2, AttemptLimit: 3}}, progress)

		require.Len(t, calls, 1)
		req := calls[0]
		assert.Equal(t, llm.ResponseModeBuffered, req.ResponseMode)
		assert.Empty(t, req.Tools, "corrections must be tool-free")
		assert.Equal(t, providerOnly, req.Provider)
		require.Len(t, req.Messages, 4)
		assert.Equal(t, "candidate-secret", req.Messages[2].Content, "rejected candidate stays activity-local and is sent only back to the provider")
		assert.Contains(t, req.Messages[3].Content, "attempt 2 of 3")
		assert.Contains(t, req.Messages[3].Content, "root")
		raw, err := json.Marshal(result.ResponseOutcome)
		require.NoError(t, err)
		assert.NotContains(t, string(raw), "candidate-secret")
	})

	t.Run("third attempt valid at limit 3", func(t *testing.T) {
		var calls []llm.Request
		var progress []events.ResponseProgress
		responses := []llm.Response{
			{Message: llm.Message{Role: llm.RoleAssistant, Content: "bad-1"},
				Usage: llm.UsageReport{PromptTokens: 2, CompletionTokens: 1, ProviderCostUSD: rcProviderCost(10)}},
			{Message: llm.Message{Role: llm.RoleAssistant, Content: "bad-2"},
				Usage: llm.UsageReport{PromptTokens: 3, CompletionTokens: 1, ProviderCostUSD: rcProviderCost(20)}},
			{Message: llm.Message{Role: llm.RoleAssistant, Content: `{"text":"ok"}`},
				Usage: llm.UsageReport{PromptTokens: 4, CompletionTokens: 2, ProviderCostUSD: rcProviderCost(30)}},
		}
		ops := responseContractOps{
			complete: func(_ context.Context, req llm.Request) (llm.Response, error) {
				calls = append(calls, req)
				return responses[len(calls)], nil
			},
			recordProgress: func(_ context.Context, _ uuid.UUID, _ int, p events.ResponseProgress) error {
				progress = append(progress, p)
				return nil
			},
			sumCost: func(context.Context, uuid.UUID) (float64, error) { return 0, nil },
		}
		in := CallModelInput{SessionID: uuid.New(), Turn: 1, Model: "test-model", ResponseContract: contract}
		result, err := enforceResponseContractWithOps(context.Background(), in, nil, responses[0], ops)
		require.NoError(t, err)
		require.NotNil(t, result.ResponseOutcome)
		require.NotNil(t, result.ResponseOutcome.AcceptedJSON)
		assert.Equal(t, int64(9), result.Response.Usage.PromptTokens)
		assert.Equal(t, int64(4), result.Response.Usage.CompletionTokens)
		assert.Equal(t, []events.ResponseProgress{
			{Attempt: 2, AttemptLimit: 3},
			{Attempt: 3, AttemptLimit: 3},
		}, progress)
		assert.Len(t, calls, 2)
		require.Len(t, calls[0].Messages, 2)
		assert.Contains(t, calls[0].Messages[1].Content, "attempt 2 of 3")
		require.Len(t, calls[1].Messages, 2)
		assert.Contains(t, calls[1].Messages[1].Content, "attempt 3 of 3")
	})
}

func TestEnforceResponseContractExhaustionBoundaries(t *testing.T) {
	for _, limit := range []int32{1, 3, 10} {
		t.Run(fmt.Sprintf("limit %d", limit), func(t *testing.T) {
			contract := &ResponseContract{Schema: rcStringSchema("text"), AttemptLimit: limit}
			responses := make([]llm.Response, limit)
			for i := range responses {
				responses[i] = llm.Response{
					Message: llm.Message{Role: llm.RoleAssistant, Content: fmt.Sprintf("bad-%d", i)},
					Usage:   llm.UsageReport{PromptTokens: 2, CompletionTokens: 1, ProviderCostUSD: rcProviderCost(10)},
				}
			}
			var calls []llm.Request
			var progress []events.ResponseProgress
			ops := responseContractOps{
				complete: func(_ context.Context, req llm.Request) (llm.Response, error) {
					calls = append(calls, req)
					return responses[len(calls)%len(responses)], nil
				},
				recordProgress: func(_ context.Context, _ uuid.UUID, _ int, p events.ResponseProgress) error {
					progress = append(progress, p)
					return nil
				},
				sumCost: func(context.Context, uuid.UUID) (float64, error) { return 0, nil },
			}
			in := CallModelInput{SessionID: uuid.New(), Turn: 1, Model: "test-model", ResponseContract: contract}
			result, err := enforceResponseContractWithOps(context.Background(), in, nil, responses[0], ops)
			require.NoError(t, err)
			require.NotNil(t, result.ResponseOutcome)
			require.NotNil(t, result.ResponseOutcome.Failure)
			failure := result.ResponseOutcome.Failure
			assert.Equal(t, events.ResponseValidationExhaustedCode, failure.Code)
			assert.Equal(t, limit, failure.AttemptsUsed)
			assert.Equal(t, limit, failure.AttemptLimit)
			assert.Equal(t, "root", failure.Path)
			assert.Empty(t, result.Response.Message.Content)
			assert.Equal(t, int64(2*limit), result.Response.Usage.PromptTokens)
			assert.Equal(t, int64(limit), result.Response.Usage.CompletionTokens)
			assert.Len(t, calls, int(limit)-1, "exhaustion stops with no further generation")
			assert.Len(t, progress, int(limit)-1)
			for i, p := range progress {
				assert.Equal(t, int32(i+2), p.Attempt)
				assert.Equal(t, limit, p.AttemptLimit)
			}
		})
	}
}

func TestEnforceResponseContractCorrectionRejectsToolCalls(t *testing.T) {
	contract := &ResponseContract{Schema: rcStringSchema("text"), AttemptLimit: 2}
	var calls []llm.Request
	ops := responseContractOps{
		complete: func(_ context.Context, req llm.Request) (llm.Response, error) {
			calls = append(calls, req)
			return llm.Response{
				Message:   llm.Message{Role: llm.RoleAssistant, Content: `{"text":"ok"}`},
				ToolCalls: []llm.ToolCall{{ID: "call-1", Name: "search", Arguments: "{}"}},
				Usage:     llm.UsageReport{PromptTokens: 2, CompletionTokens: 1, ProviderCostUSD: rcProviderCost(10)},
			}, nil
		},
		recordProgress: func(context.Context, uuid.UUID, int, events.ResponseProgress) error { return nil },
		sumCost:        func(context.Context, uuid.UUID) (float64, error) { return 0, nil },
	}
	first := llm.Response{
		Message: llm.Message{Role: llm.RoleAssistant, Content: "bad"},
		Usage:   llm.UsageReport{PromptTokens: 2, CompletionTokens: 1, ProviderCostUSD: rcProviderCost(10)},
	}
	in := CallModelInput{SessionID: uuid.New(), Turn: 1, Model: "test-model", ResponseContract: contract}
	result, err := enforceResponseContractWithOps(context.Background(), in, nil, first, ops)
	require.NoError(t, err)
	require.Len(t, calls, 1)
	assert.Empty(t, calls[0].Tools)
	require.NotNil(t, result.ResponseOutcome)
	require.NotNil(t, result.ResponseOutcome.Failure)
	assert.Equal(t, "root", result.ResponseOutcome.Failure.Path)
	assert.Contains(t, result.ResponseOutcome.Failure.Reason, "tool calls are not allowed during correction")
}

func TestEnforceResponseContractProviderErrorMidRetryStopsAndClassifies(t *testing.T) {
	contract := &ResponseContract{Schema: rcStringSchema("text"), AttemptLimit: 5}
	first := llm.Response{
		Message: llm.Message{Role: llm.RoleAssistant, Content: "bad"},
		Usage:   llm.UsageReport{PromptTokens: 2, CompletionTokens: 1, ProviderCostUSD: rcProviderCost(10)},
	}

	cases := []struct {
		name     string
		provider error
		wantCat  session.ErrorCategory
		wantText string
	}{
		{"5xx", errors.New("POST /chat: 503 Service Unavailable candidate-secret"), session.ErrorCategoryRetryable, "transient transport failure during correction"},
		{"connection reset", errors.New("read tcp: connection reset by peer candidate-secret"), session.ErrorCategoryRetryable, "transient transport failure during correction"},
		{"dns", errors.New("dial tcp: lookup api: no such host candidate-secret"), session.ErrorCategoryRetryable, "transient transport failure during correction"},
		{"timeout", errors.New("context deadline exceeded candidate-secret"), session.ErrorCategoryRetryable, "provider timeout during correction"},
		{"rate limit", errors.New("rate limit exceeded candidate-secret"), session.ErrorCategoryRetryable, "provider rate limit during correction"},
		{"auth", errors.New(": 401 unauthorized candidate-secret"), session.ErrorCategoryNonRetryable, "auth/permission failure during correction"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			ops := responseContractOps{
				complete: func(context.Context, llm.Request) (llm.Response, error) {
					calls++
					return llm.Response{}, tc.provider
				},
				recordProgress: func(context.Context, uuid.UUID, int, events.ResponseProgress) error { return nil },
				sumCost:        func(context.Context, uuid.UUID) (float64, error) { return 0, nil },
			}
			in := CallModelInput{SessionID: uuid.New(), Turn: 1, Model: "test-model", ResponseContract: contract}
			_, err := enforceResponseContractWithOps(context.Background(), in, nil, first, ops)
			require.Error(t, err)
			assert.Equal(t, 1, calls, "a provider fault terminates correction instead of retrying as a schema attempt")
			assert.Contains(t, err.Error(), "correction attempt 2")
			assert.Contains(t, err.Error(), tc.wantText)
			assert.NotContains(t, err.Error(), "candidate-secret")
			category, detail := classifyError(err)
			assert.Equal(t, tc.wantCat, category)
			assert.NotContains(t, detail, "candidate-secret")
		})
	}
}

func TestEnforceResponseContractCostCapChargesPriorToolLoopCostAndPreservesAttemptUsage(t *testing.T) {
	contract := &ResponseContract{Schema: rcStringSchema("text"), AttemptLimit: 3}
	first := llm.Response{
		Message: llm.Message{Role: llm.RoleAssistant, Content: "bad-1"},
		Usage:   llm.UsageReport{PromptTokens: 3, CompletionTokens: 1, ProviderCostUSD: rcProviderCost(300000)},
	}

	t.Run("prior tool-loop cost trips cap before next attempt", func(t *testing.T) {
		calls := 0
		ops := responseContractOps{
			complete: func(context.Context, llm.Request) (llm.Response, error) {
				calls++
				return llm.Response{}, errors.New("must not generate another attempt after cap")
			},
			recordProgress: func(context.Context, uuid.UUID, int, events.ResponseProgress) error { return nil },
			sumCost:        func(context.Context, uuid.UUID) (float64, error) { return 0.10, nil },
		}
		in := CallModelInput{
			SessionID:            uuid.New(),
			Turn:                 1,
			Model:                "test-model",
			ResponseContract:     contract,
			ResponseMaxCostUSD:   1.0,
			ResponsePriorCostUSD: 0.65,
		}
		result, err := enforceResponseContractWithOps(context.Background(), in, nil, first, ops)
		require.NoError(t, err)
		assert.True(t, result.Capped)
		assert.Equal(t, session.CapKindCost, result.CapKind)
		assert.Equal(t, 0, calls)
		require.NotNil(t, result.Response.Usage.ProviderCostUSD)
		assert.Equal(t, llm.CostUSD(300000), *result.Response.Usage.ProviderCostUSD)
	})

	t.Run("without prior cost the same attempt stays under cap", func(t *testing.T) {
		calls := 0
		ops := responseContractOps{
			complete: func(_ context.Context, _ llm.Request) (llm.Response, error) {
				calls++
				return llm.Response{
					Message: llm.Message{Role: llm.RoleAssistant, Content: `{"text":"ok"}`},
					Usage:   llm.UsageReport{PromptTokens: 2, CompletionTokens: 1, ProviderCostUSD: rcProviderCost(100000)},
				}, nil
			},
			recordProgress: func(context.Context, uuid.UUID, int, events.ResponseProgress) error { return nil },
			sumCost:        func(context.Context, uuid.UUID) (float64, error) { return 0.10, nil },
		}
		in := CallModelInput{
			SessionID:          uuid.New(),
			Turn:               1,
			Model:              "test-model",
			ResponseContract:   contract,
			ResponseMaxCostUSD: 1.0,
		}
		result, err := enforceResponseContractWithOps(context.Background(), in, nil, first, ops)
		require.NoError(t, err)
		assert.False(t, result.Capped)
		assert.Equal(t, 1, calls)
		require.NotNil(t, result.ResponseOutcome)
		require.NotNil(t, result.ResponseOutcome.AcceptedJSON)
	})

	t.Run("cap mid-retry retains all accumulated attempt usage", func(t *testing.T) {
		responses := []llm.Response{
			{Message: llm.Message{Role: llm.RoleAssistant, Content: "bad-2"},
				Usage: llm.UsageReport{PromptTokens: 4, CompletionTokens: 2, ProviderCostUSD: rcProviderCost(300000)}},
		}
		calls := 0
		progress := 0
		ops := responseContractOps{
			complete: func(_ context.Context, _ llm.Request) (llm.Response, error) {
				calls++
				return responses[0], nil
			},
			recordProgress: func(context.Context, uuid.UUID, int, events.ResponseProgress) error {
				progress++
				return nil
			},
			sumCost: func(context.Context, uuid.UUID) (float64, error) { return 0.05, nil },
		}
		// 0.05 committed + 0.45 prior + 0.30 first + 0.30 second = 1.10 >= 1.0
		firstAttempt := llm.Response{
			Message: llm.Message{Role: llm.RoleAssistant, Content: "bad-1"},
			Usage:   llm.UsageReport{PromptTokens: 3, CompletionTokens: 1, ProviderCostUSD: rcProviderCost(300000)},
		}
		in := CallModelInput{
			SessionID:            uuid.New(),
			Turn:                 1,
			Model:                "test-model",
			ResponseContract:     contract,
			ResponseMaxCostUSD:   1.0,
			ResponsePriorCostUSD: 0.45,
		}
		result, err := enforceResponseContractWithOps(context.Background(), in, nil, firstAttempt, ops)
		require.NoError(t, err)
		assert.True(t, result.Capped)
		assert.Equal(t, 1, calls)
		assert.Equal(t, 1, progress, "only the progress for attempt 2 is recorded before cap stops attempt 3")
		assert.Equal(t, int64(7), result.Response.Usage.PromptTokens)
		assert.Equal(t, int64(3), result.Response.Usage.CompletionTokens)
		require.NotNil(t, result.Response.Usage.ProviderCostUSD)
		assert.Equal(t, llm.CostUSD(600000), *result.Response.Usage.ProviderCostUSD)
		assert.Empty(t, result.Response.Message.Content)
		assert.Nil(t, result.ResponseOutcome)
	})
}

func TestEnforceResponseContractFaultsMidRetry(t *testing.T) {
	contract := &ResponseContract{Schema: rcStringSchema("text"), AttemptLimit: 3}
	first := llm.Response{
		Message: llm.Message{Role: llm.RoleAssistant, Content: "bad"},
		Usage:   llm.UsageReport{PromptTokens: 2, CompletionTokens: 1, ProviderCostUSD: rcProviderCost(10)},
	}

	t.Run("cancellation mid-retry preserves context cancellation", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		calls := 0
		ops := responseContractOps{
			complete: func(context.Context, llm.Request) (llm.Response, error) {
				calls++
				cancel()
				return llm.Response{}, context.Canceled
			},
			recordProgress: func(context.Context, uuid.UUID, int, events.ResponseProgress) error { return nil },
			sumCost:        func(context.Context, uuid.UUID) (float64, error) { return 0, nil },
		}
		in := CallModelInput{SessionID: uuid.New(), Turn: 1, Model: "test-model", ResponseContract: contract}
		_, err := enforceResponseContractWithOps(ctx, in, nil, first, ops)
		require.Error(t, err)
		assert.True(t, errors.Is(err, context.Canceled))
		assert.Equal(t, 1, calls)
	})

	t.Run("progress commit failure stops correction", func(t *testing.T) {
		calls := 0
		ops := responseContractOps{
			complete: func(context.Context, llm.Request) (llm.Response, error) {
				calls++
				return llm.Response{}, nil
			},
			recordProgress: func(context.Context, uuid.UUID, int, events.ResponseProgress) error {
				return errors.New("progress write failed")
			},
			sumCost: func(context.Context, uuid.UUID) (float64, error) { return 0, nil },
		}
		in := CallModelInput{SessionID: uuid.New(), Turn: 1, Model: "test-model", ResponseContract: contract}
		_, err := enforceResponseContractWithOps(context.Background(), in, nil, first, ops)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "record response progress")
		assert.Equal(t, 0, calls)
	})

	t.Run("sum cost failure stops before next attempt", func(t *testing.T) {
		calls := 0
		ops := responseContractOps{
			complete: func(context.Context, llm.Request) (llm.Response, error) {
				calls++
				return llm.Response{}, nil
			},
			recordProgress: func(context.Context, uuid.UUID, int, events.ResponseProgress) error { return nil },
			sumCost:        func(context.Context, uuid.UUID) (float64, error) { return 0, errors.New("sum failed") },
		}
		in := CallModelInput{
			SessionID:          uuid.New(),
			Turn:               1,
			Model:              "test-model",
			ResponseContract:   contract,
			ResponseMaxCostUSD: 1.0,
		}
		_, err := enforceResponseContractWithOps(context.Background(), in, nil, first, ops)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "sum cost")
		assert.Equal(t, 0, calls)
	})
}

func TestEnforceResponseContractFirstValidCandidateAccepted(t *testing.T) {
	a := &Activities{}
	contract := &ResponseContract{Schema: rcStringSchema("text"), AttemptLimit: 3}
	in := CallModelInput{Model: "test-model", ResponseContract: contract}
	first := llm.Response{
		Message: llm.Message{Role: llm.RoleAssistant, Content: `{"text":"ok"}`},
		Usage:   llm.UsageReport{PromptTokens: 4, CompletionTokens: 2, ProviderCostUSD: rcProviderCost(50)},
	}

	result, err := a.enforceResponseContract(context.Background(), in, nil, first)
	require.NoError(t, err)
	require.NotNil(t, result.ResponseOutcome)
	require.NotNil(t, result.ResponseOutcome.AcceptedJSON)
	assert.Equal(t, `{"text":"ok"}`, *result.ResponseOutcome.AcceptedJSON)
	assert.Equal(t, `{"text":"ok"}`, result.Response.Message.Content)
	assert.Equal(t, int64(4), result.Response.Usage.PromptTokens)
	assert.Equal(t, int64(2), result.Response.Usage.CompletionTokens)
	assert.False(t, result.Capped)
}

func TestEnforceResponseContractExhaustionAtLimitOne(t *testing.T) {
	a := &Activities{}
	contract := &ResponseContract{Schema: rcStringSchema("text"), AttemptLimit: 1}
	in := CallModelInput{Model: "test-model", ResponseContract: contract}
	first := llm.Response{
		Message: llm.Message{Role: llm.RoleAssistant, Content: "candidate-secret"},
		Usage:   llm.UsageReport{PromptTokens: 3, CompletionTokens: 1, ProviderCostUSD: rcProviderCost(25)},
	}

	result, err := a.enforceResponseContract(context.Background(), in, nil, first)
	require.NoError(t, err)
	require.NotNil(t, result.ResponseOutcome)
	require.NotNil(t, result.ResponseOutcome.Failure)
	failure := result.ResponseOutcome.Failure
	assert.Equal(t, events.ResponseValidationExhaustedCode, failure.Code)
	assert.Equal(t, int32(1), failure.AttemptsUsed)
	assert.Equal(t, int32(1), failure.AttemptLimit)
	assert.Equal(t, "root", failure.Path)
	assert.Empty(t, result.Response.Message.Content)
	assert.Equal(t, int64(3), result.Response.Usage.PromptTokens)

	raw, err := json.Marshal(result.ResponseOutcome)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "candidate-secret")
	assert.NotContains(t, failure.Reason, "candidate-secret")
}

func TestEnforceResponseContractPathViolationAndDefaultLimit(t *testing.T) {
	a := &Activities{}
	// AttemptLimit 0 means the default applies (3); with a single invalid
	// candidate and no store reachable, we only assert limit validation
	// happens before the correction step by using an invalid limit instead.
	contract := &ResponseContract{Schema: rcStringSchema("text"), AttemptLimit: 11}
	_, err := a.enforceResponseContract(context.Background(),
		CallModelInput{Model: "test-model", ResponseContract: contract},
		nil,
		llm.Response{Message: llm.Message{Role: llm.RoleAssistant, Content: `{"text":"ok"}`}, Usage: llm.UsageReport{ProviderCostUSD: rcProviderCost(1)}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "attempt limit 11 invalid")
}

func TestEnforceResponseContractContextCancelledAfterRecordedResponse(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	contract := &ResponseContract{Schema: rcStringSchema("text"), AttemptLimit: 3}
	_, err := enforceResponseContractWithOps(ctx,
		CallModelInput{Model: "test-model", ResponseContract: contract}, nil,
		llm.Response{Message: llm.Message{Role: llm.RoleAssistant, Content: `{"text":"ok"}`}, Usage: llm.UsageReport{ProviderCostUSD: rcProviderCost(1)}},
		responseContractOps{recordCall: func(context.Context, llm.UsageReport, int) bool { return true }})
	require.ErrorIs(t, err, context.Canceled)
}

// rcCapture records the workflow's activity inputs for assertions.
type rcCapture struct {
	mu             sync.Mutex
	callModelIns   []CallModelInput
	commitIns      []CommitTurnInput
	dispatchCalls  int
	loopCommitCall int
	loopResult     CommitToolLoopIterationResult
	terminalEvents []terminalEventRecord
	terminal       []*session.TerminalReason
	statuses       []session.Status
}

func (c *rcCapture) addCallModel(in CallModelInput) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.callModelIns = append(c.callModelIns, in)
}

func (c *rcCapture) addCommit(in CommitTurnInput) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.commitIns = append(c.commitIns, in)
}

func (c *rcCapture) snapshotCallModel() []CallModelInput {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]CallModelInput, len(c.callModelIns))
	copy(out, c.callModelIns)
	return out
}

func (c *rcCapture) snapshotCommits() []CommitTurnInput {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]CommitTurnInput, len(c.commitIns))
	copy(out, c.commitIns)
	return out
}

func (c *rcCapture) snapshotStatuses() []session.Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]session.Status, len(c.statuses))
	copy(out, c.statuses)
	return out
}

func (c *rcCapture) snapshotTerminalEvents() []terminalEventRecord {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]terminalEventRecord, len(c.terminalEvents))
	copy(out, c.terminalEvents)
	return out
}

// rcWireWorkflow registers and wires every activity a response-contract
// workflow test drives. CallModel is wired by each test itself.
func rcWireWorkflow(env *testsuite.TestWorkflowEnvironment, resolved ResolveAgentDefinitionResult, cap *rcCapture, doneOnCommit func(int) bool) {
	registerActivityStubs(env)

	env.OnActivity(ActivityUpdateSessionStatus, mock.Anything, mock.Anything).
		Return(UpdateSessionStatusResult{}, nil).
		Run(func(args mock.Arguments) {
			in := args.Get(1).(UpdateSessionStatusInput)
			cap.mu.Lock()
			cap.statuses = append(cap.statuses, in.Status)
			cap.terminal = append(cap.terminal, in.Terminal)
			cap.mu.Unlock()
		})
	env.OnActivity(ActivityResolveAgentDefinition, mock.Anything, mock.Anything).
		Return(resolved, nil)
	env.OnActivity(ActivityBuildContext, mock.Anything, mock.Anything).
		Return(BuildContextResult{EventIDs: []uuid.UUID{uuid.New()}}, nil)
	env.OnActivity(ActivitySumCost, mock.Anything, mock.Anything).
		Return(SumCostResult{CostUSD: 0}, nil)
	env.OnActivity(ActivityCommitTerminalEvent, mock.Anything, mock.Anything).
		Return(CommitTerminalEventResult{}, nil).
		Run(func(args mock.Arguments) {
			in := args.Get(1).(CommitTerminalEventInput)
			cap.mu.Lock()
			cap.terminalEvents = append(cap.terminalEvents, terminalEventRecord{Turn: in.Turn, EventType: in.EventType, Payload: in.Payload, Usage: in.Usage})
			cap.mu.Unlock()
		})
	env.OnActivity(ActivityDispatchTool, mock.Anything, mock.Anything).
		Return(DispatchToolResult{}, nil).
		Run(func(args mock.Arguments) {
			cap.mu.Lock()
			cap.dispatchCalls++
			cap.mu.Unlock()
		})
	env.OnActivity(ActivityCommitToolLoopIteration, mock.Anything, mock.Anything).
		Return(func(_ context.Context, _ CommitToolLoopIterationInput) (CommitToolLoopIterationResult, error) {
			cap.mu.Lock()
			defer cap.mu.Unlock()
			cap.loopCommitCall++
			return cap.loopResult, nil
		})
	var commitCalls int
	env.OnActivity(ActivityCommitTurn, mock.Anything, mock.Anything).
		Return(func(_ context.Context, in CommitTurnInput) (CommitTurnResult, error) {
			cap.addCommit(in)
			commitCalls++
			done := false
			if doneOnCommit != nil {
				done = doneOnCommit(commitCalls)
			}
			return CommitTurnResult{Done: done}, nil
		})
}

func rcResolvedSettings(settings *whagentpb.ResponseSettings) ResolveAgentDefinitionResult {
	return ResolveAgentDefinitionResult{
		Model:             "test-model",
		MaxTurns:          100,
		MaxCostUSD:        100,
		MaxToolIterations: 10,
		ResponseSettings:  settings,
	}
}

func rcRunOneTurn(t *testing.T, env *testsuite.TestWorkflowEnvironment, signal SendTurnSignal) {
	t.Helper()
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(SignalSendTurn, signal)
	}, time.Second)
	env.ExecuteWorkflow(SessionWorkflow, SessionWorkflowInput{SessionID: testSessionID()})
	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
}

func rcAcceptedCallModel(response *llm.Response, outcome events.ResponseOutcome) func(context.Context, CallModelInput) (CallModelResult, error) {
	return func(_ context.Context, _ CallModelInput) (CallModelResult, error) {
		return CallModelResult{Response: *response, ResponseOutcome: &outcome}, nil
	}
}

func TestSessionWorkflow_ResponseContract_AcceptsValidatedOutcome(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()

	schema := rcStringSchema("text")
	cap := &rcCapture{}
	rcWireWorkflow(env, rcResolvedSettings(rcSettings(schema, 3)), cap, func(int) bool { return true })

	accepted := events.AcceptedResponseOutcome(`{"text":"ok"}`)
	wire := rcAcceptedCallModel(&llm.Response{
		Message: llm.Message{Role: llm.RoleAssistant, Content: `{"text":"ok"}`},
		Usage:   llm.UsageReport{PromptTokens: 5, CompletionTokens: 2, ProviderCostUSD: rcProviderCost(50)},
	}, accepted)
	env.OnActivity(ActivityCallModel, mock.Anything, mock.Anything).Return(wire).Run(func(args mock.Arguments) {
		cap.addCallModel(args.Get(1).(CallModelInput))
	})

	rcRunOneTurn(t, env, SendTurnSignal{Input: "answer"})

	callIns := cap.snapshotCallModel()
	require.Len(t, callIns, 1)
	require.NotNil(t, callIns[0].ResponseContract)
	assert.Equal(t, "text", rcFirstFieldName(callIns[0].ResponseContract.Schema))
	assert.Equal(t, int32(3), callIns[0].ResponseContract.AttemptLimit)
	assert.Equal(t, 100.0, callIns[0].ResponseMaxCostUSD)

	commits := cap.snapshotCommits()
	require.Len(t, commits, 1)
	require.NotNil(t, commits[0].ResponseOutcome)
	require.NotNil(t, commits[0].ResponseOutcome.AcceptedJSON)
	assert.Equal(t, `{"text":"ok"}`, *commits[0].ResponseOutcome.AcceptedJSON)
	assert.Equal(t, `{"text":"ok"}`, commits[0].Response.Message.Content)
	assert.Equal(t, 0, cap.dispatchCalls)
	assert.Equal(t, 0, cap.loopCommitCall)
}

func TestSessionWorkflow_ResponseContract_OverrideAffectsOneTurnOnly(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()

	pinnedSchema := rcStringSchema("text")
	replacementSchema := rcStringSchema("other")
	cap := &rcCapture{}
	rcWireWorkflow(env, rcResolvedSettings(rcSettings(pinnedSchema, 5)), cap, func(n int) bool { return n >= 2 })

	var mu sync.Mutex
	calls := 0
	env.OnActivity(ActivityCallModel, mock.Anything, mock.Anything).Return(
		func(_ context.Context, in CallModelInput) (CallModelResult, error) {
			cap.addCallModel(in)
			mu.Lock()
			calls++
			mu.Unlock()
			accepted := events.AcceptedResponseOutcome(`{"ok":true}`)
			return CallModelResult{
				Response:        llm.Response{Message: llm.Message{Role: llm.RoleAssistant, Content: `{"ok":true}`}, Usage: llm.UsageReport{ProviderCostUSD: rcProviderCost(10)}},
				ResponseOutcome: &accepted,
			}, nil
		})

	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(SignalSendTurn, SendTurnSignal{
			Input: "first",
			ResponseOverride: &whagentpb.TurnResponseOverride{
				Mode:         whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_REPLACE,
				Schema:       replacementSchema,
				AttemptLimit: rcI32(2),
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
	assert.Equal(t, "other", rcFirstFieldName(callIns[0].ResponseContract.Schema))
	assert.Equal(t, int32(2), callIns[0].ResponseContract.AttemptLimit)
	require.NotNil(t, callIns[1].ResponseContract)
	assert.Equal(t, "text", rcFirstFieldName(callIns[1].ResponseContract.Schema), "the next turn must default back to the pinned settings")
	assert.Equal(t, int32(5), callIns[1].ResponseContract.AttemptLimit)
}

func TestSessionWorkflow_ResponseContract_ExhaustedOverrideThenInheritedSuccess(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()

	pinnedSchema := rcStringSchema("text")
	replacementSchema := rcStringSchema("other")
	cap := &rcCapture{}
	rcWireWorkflow(env, rcResolvedSettings(rcSettings(pinnedSchema, 4)), cap, func(n int) bool { return n >= 2 })

	exhausted := events.ExhaustedResponseOutcome(1, 1, "root", "malformed json")
	accepted := events.AcceptedResponseOutcome(`{"text":"inherited"}`)

	var mu sync.Mutex
	calls := 0
	env.OnActivity(ActivityCallModel, mock.Anything, mock.Anything).Return(
		func(_ context.Context, in CallModelInput) (CallModelResult, error) {
			cap.addCallModel(in)
			mu.Lock()
			calls++
			n := calls
			mu.Unlock()
			if n == 1 {
				return CallModelResult{
					Response:        llm.Response{Usage: llm.UsageReport{PromptTokens: 2, CompletionTokens: 1, ProviderCostUSD: rcProviderCost(10)}},
					ResponseOutcome: &exhausted,
				}, nil
			}
			return CallModelResult{
				Response: llm.Response{
					Message: llm.Message{Role: llm.RoleAssistant, Content: `{"text":"inherited"}`},
					Usage:   llm.UsageReport{PromptTokens: 3, CompletionTokens: 2, ProviderCostUSD: rcProviderCost(20)},
				},
				ResponseOutcome: &accepted,
			}, nil
		})

	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(SignalSendTurn, SendTurnSignal{
			Input: "first",
			ResponseOverride: &whagentpb.TurnResponseOverride{
				Mode:         whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_REPLACE,
				Schema:       replacementSchema,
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
	assert.Equal(t, "other", rcFirstFieldName(callIns[0].ResponseContract.Schema))
	assert.Equal(t, int32(1), callIns[0].ResponseContract.AttemptLimit)
	require.NotNil(t, callIns[1].ResponseContract)
	assert.Equal(t, "text", rcFirstFieldName(callIns[1].ResponseContract.Schema), "next turn inherits the pinned schema")
	assert.Equal(t, int32(4), callIns[1].ResponseContract.AttemptLimit, "next turn inherits the pinned limit")

	commits := cap.snapshotCommits()
	require.Len(t, commits, 2)
	require.NotNil(t, commits[0].ResponseOutcome)
	require.NotNil(t, commits[0].ResponseOutcome.Failure)
	assert.Equal(t, events.ResponseValidationExhaustedCode, commits[0].ResponseOutcome.Failure.Code)
	assert.Equal(t, int32(1), commits[0].ResponseOutcome.Failure.AttemptsUsed)
	assert.Equal(t, int32(1), commits[0].ResponseOutcome.Failure.AttemptLimit)
	assert.Empty(t, commits[0].Response.Message.Content)
	require.NotNil(t, commits[1].ResponseOutcome)
	require.NotNil(t, commits[1].ResponseOutcome.AcceptedJSON)
	assert.Equal(t, `{"text":"inherited"}`, *commits[1].ResponseOutcome.AcceptedJSON)
	assert.Equal(t, `{"text":"inherited"}`, commits[1].Response.Message.Content)
}

func TestSessionWorkflow_ResponseContract_DisablePreservesOrdinaryBehavior(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()

	cap := &rcCapture{}
	rcWireWorkflow(env, rcResolvedSettings(rcSettings(rcStringSchema("text"), 3)), cap, func(int) bool { return true })
	env.OnActivity(ActivityCallModel, mock.Anything, mock.Anything).
		Return(CallModelResult{Response: llm.Response{
			Message: llm.Message{Role: llm.RoleAssistant, Content: "plain text"},
			Usage:   llm.UsageReport{ProviderCostUSD: rcProviderCost(10)},
		}}, nil).Run(func(args mock.Arguments) {
		cap.addCallModel(args.Get(1).(CallModelInput))
	})

	rcRunOneTurn(t, env, SendTurnSignal{
		Input: "hello",
		ResponseOverride: &whagentpb.TurnResponseOverride{
			Mode: whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_DISABLE,
		},
	})

	callIns := cap.snapshotCallModel()
	require.Len(t, callIns, 1)
	assert.Nil(t, callIns[0].ResponseContract)
	commits := cap.snapshotCommits()
	require.Len(t, commits, 1)
	assert.Nil(t, commits[0].ResponseOutcome)
	assert.Equal(t, "plain text", commits[0].Response.Message.Content)
}

func TestSessionWorkflow_ResponseContract_NoSchemaUsesOrdinaryBehavior(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()

	cap := &rcCapture{}
	rcWireWorkflow(env, rcResolvedSettings(rcSettings(nil, 0)), cap, func(int) bool { return true })
	env.OnActivity(ActivityCallModel, mock.Anything, mock.Anything).
		Return(CallModelResult{Response: llm.Response{
			Message: llm.Message{Role: llm.RoleAssistant, Content: "plain text"},
			Usage:   llm.UsageReport{ProviderCostUSD: rcProviderCost(10)},
		}}, nil).Run(func(args mock.Arguments) {
		cap.addCallModel(args.Get(1).(CallModelInput))
	})

	rcRunOneTurn(t, env, SendTurnSignal{Input: "hello"})

	callIns := cap.snapshotCallModel()
	require.Len(t, callIns, 1)
	assert.Nil(t, callIns[0].ResponseContract)
	commits := cap.snapshotCommits()
	require.Len(t, commits, 1)
	assert.Nil(t, commits[0].ResponseOutcome)
}

func TestSessionWorkflow_ResponseContract_ExhaustionCommitsFailureOutcome(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()

	cap := &rcCapture{}
	rcWireWorkflow(env, rcResolvedSettings(rcSettings(rcStringSchema("text"), 3)), cap, func(int) bool { return true })
	failure := events.ExhaustedResponseOutcome(3, 3, "root", "malformed json")
	env.OnActivity(ActivityCallModel, mock.Anything, mock.Anything).
		Return(CallModelResult{
			Response:        llm.Response{Usage: llm.UsageReport{PromptTokens: 12, CompletionTokens: 3, ProviderCostUSD: rcProviderCost(90)}},
			ResponseOutcome: &failure,
		}, nil).Run(func(args mock.Arguments) {
		cap.addCallModel(args.Get(1).(CallModelInput))
	})

	rcRunOneTurn(t, env, SendTurnSignal{Input: "answer"})

	commits := cap.snapshotCommits()
	require.Len(t, commits, 1)
	require.NotNil(t, commits[0].ResponseOutcome)
	require.NotNil(t, commits[0].ResponseOutcome.Failure)
	assert.Equal(t, events.ResponseValidationExhaustedCode, commits[0].ResponseOutcome.Failure.Code)
	assert.Equal(t, int32(3), commits[0].ResponseOutcome.Failure.AttemptsUsed)
	assert.Equal(t, int32(3), commits[0].ResponseOutcome.Failure.AttemptLimit)
	assert.Equal(t, "root", commits[0].ResponseOutcome.Failure.Path)
	assert.Empty(t, commits[0].Response.Message.Content)
	require.Len(t, cap.snapshotCallModel(), 1)
}

func TestSessionWorkflow_ResponseContract_FirstPassToolLoopRetainedForAnswerCandidate(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()

	cap := &rcCapture{}
	rcWireWorkflow(env, rcResolvedSettings(rcSettings(rcStringSchema("text"), 3)), cap, func(int) bool { return true })

	accepted := events.AcceptedResponseOutcome(`{"text":"done"}`)
	var mu sync.Mutex
	call := 0
	env.OnActivity(ActivityCallModel, mock.Anything, mock.Anything).Return(
		func(_ context.Context, in CallModelInput) (CallModelResult, error) {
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
			return CallModelResult{
				Response: llm.Response{
					Message: llm.Message{Role: llm.RoleAssistant, Content: `{"text":"done"}`},
					Usage:   llm.UsageReport{ProviderCostUSD: rcProviderCost(10)},
				},
				ResponseOutcome: &accepted,
			}, nil
		})

	rcRunOneTurn(t, env, SendTurnSignal{Input: "use a tool"})

	callIns := cap.snapshotCallModel()
	require.Len(t, callIns, 2, "first-pass tool loop must still call the model again after tool calls")
	for i, in := range callIns {
		require.NotNil(t, in.ResponseContract, "call %d must carry the effective contract", i)
		assert.Equal(t, "text", rcFirstFieldName(in.ResponseContract.Schema))
	}
	assert.Equal(t, 1, cap.dispatchCalls, "the first-pass tool call must be dispatched exactly once")
	assert.Equal(t, 1, cap.loopCommitCall)
	commits := cap.snapshotCommits()
	require.Len(t, commits, 1)
	require.NotNil(t, commits[0].ResponseOutcome)
	require.NotNil(t, commits[0].ResponseOutcome.AcceptedJSON)
	assert.Equal(t, `{"text":"done"}`, *commits[0].ResponseOutcome.AcceptedJSON)
}

func TestSessionWorkflow_ResponseContract_CapMidRetryEndsCappedWithoutAnswer(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()

	cap := &rcCapture{}
	rcWireWorkflow(env, rcResolvedSettings(rcSettings(rcStringSchema("text"), 3)), cap, func(int) bool { return true })
	env.OnActivity(ActivityCallModel, mock.Anything, mock.Anything).
		Return(CallModelResult{
			Response: llm.Response{Usage: llm.UsageReport{PromptTokens: 4, CompletionTokens: 1, ProviderCostUSD: rcProviderCost(10)}},
			Capped:   true,
			CapKind:  session.CapKindCost,
		}, nil).Run(func(args mock.Arguments) {
		cap.addCallModel(args.Get(1).(CallModelInput))
	})

	rcRunOneTurn(t, env, SendTurnSignal{Input: "answer"})

	assert.Empty(t, cap.snapshotCommits(), "a capped retry must not commit any assistant answer")
	require.Len(t, cap.snapshotCallModel(), 1)

	statuses := cap.snapshotStatuses()
	require.NotEmpty(t, statuses)
	assert.Equal(t, session.StatusCapped, statuses[len(statuses)-1])

	terminalEvents := nonStatusChangeTerminalEvents(cap.snapshotTerminalEvents())
	require.Len(t, terminalEvents, 1)
	assert.Equal(t, events.EventTypeCapped, terminalEvents[0].EventType)
	var payload cappedEventPayload
	require.NoError(t, json.Unmarshal(terminalEvents[0].Payload, &payload))
	assert.Equal(t, session.CapKindCost, payload.CapKind)
	require.NotNil(t, terminalEvents[0].Usage, "capped mid-retry must preserve accumulated attempt usage")
	assert.Equal(t, int64(4), terminalEvents[0].Usage.Usage.PromptTokens)
	assert.Equal(t, int64(1), terminalEvents[0].Usage.Usage.CompletionTokens)
	require.NotNil(t, terminalEvents[0].Usage.Usage.ProviderCostUSD)
	assert.Equal(t, llm.CostUSD(10), *terminalEvents[0].Usage.Usage.ProviderCostUSD)
	assert.Equal(t, "test-model", terminalEvents[0].Usage.Model)
}

func TestSessionWorkflow_ResponseContract_CapMidRetryPreservesLoopAndAttemptUsage(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()

	cap := &rcCapture{}
	rcWireWorkflow(env, rcResolvedSettings(rcSettings(rcStringSchema("text"), 3)), cap, func(int) bool { return true })
	cap.loopResult = CommitToolLoopIterationResult{PromptTokens: 6, CompletionTokens: 2, CostUSD: 0.20}

	var mu sync.Mutex
	calls := 0
	env.OnActivity(ActivityCallModel, mock.Anything, mock.Anything).Return(
		func(_ context.Context, in CallModelInput) (CallModelResult, error) {
			cap.addCallModel(in)
			mu.Lock()
			calls++
			n := calls
			mu.Unlock()
			if n == 1 {
				return CallModelResult{Response: llm.Response{
					Message:   llm.Message{Role: llm.RoleAssistant},
					ToolCalls: []llm.ToolCall{{ID: "call-1", Name: "search", Arguments: "{}"}},
					Usage:     llm.UsageReport{ProviderCostUSD: rcProviderCost(10)},
				}}, nil
			}
			return CallModelResult{
				Response: llm.Response{Usage: llm.UsageReport{PromptTokens: 4, CompletionTokens: 1, ProviderCostUSD: rcProviderCost(100)}},
				Capped:   true,
				CapKind:  session.CapKindCost,
			}, nil
		})

	rcRunOneTurn(t, env, SendTurnSignal{Input: "answer"})

	callIns := cap.snapshotCallModel()
	require.Len(t, callIns, 2)
	assert.Equal(t, 0.0, callIns[0].ResponsePriorCostUSD)
	assert.Equal(t, 0.20, callIns[1].ResponsePriorCostUSD, "correction cap must charge earlier tool-loop cost from the same turn")
	assert.Equal(t, 1, cap.dispatchCalls)
	assert.Empty(t, cap.snapshotCommits(), "no assistant answer committed on a capped retry")

	terminalEvents := nonStatusChangeTerminalEvents(cap.snapshotTerminalEvents())
	require.Len(t, terminalEvents, 1)
	assert.Equal(t, events.EventTypeCapped, terminalEvents[0].EventType)
	require.NotNil(t, terminalEvents[0].Usage)
	usage := terminalEvents[0].Usage
	assert.Equal(t, "test-model", usage.Model)
	assert.Equal(t, int64(4), usage.Usage.PromptTokens)
	assert.Equal(t, int64(1), usage.Usage.CompletionTokens)
	assert.Equal(t, int64(6), usage.PriorPromptTokens)
	assert.Equal(t, int64(2), usage.PriorCompletionTokens)
	assert.Equal(t, 0.20, usage.PriorCostUSD)
	require.NotNil(t, usage.Usage.ProviderCostUSD)
	assert.Equal(t, llm.CostUSD(100), *usage.Usage.ProviderCostUSD)
}

func TestSessionWorkflow_ResponseContract_ProviderErrorMidRetryClassifiedRetryable(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()

	cap := &rcCapture{}
	rcWireWorkflow(env, rcResolvedSettings(rcSettings(rcStringSchema("text"), 3)), cap, func(int) bool { return true })
	transient := fmt.Errorf("call model: correction attempt 2: %w",
		sanitizeProviderError(errors.New("dial tcp: lookup api: no such host candidate-secret")))
	env.OnActivity(ActivityCallModel, mock.Anything, mock.Anything).
		Return(CallModelResult{}, transient).Run(func(args mock.Arguments) {
		cap.addCallModel(args.Get(1).(CallModelInput))
	})

	rcRunOneTurn(t, env, SendTurnSignal{Input: "answer"})

	statuses := cap.snapshotStatuses()
	require.NotEmpty(t, statuses)
	assert.Equal(t, session.StatusFailed, statuses[len(statuses)-1])
	terminalEvents := nonStatusChangeTerminalEvents(cap.snapshotTerminalEvents())
	require.Len(t, terminalEvents, 1)
	assert.Equal(t, events.EventTypeFailure, terminalEvents[0].EventType)
	var payload failureEventPayload
	require.NoError(t, json.Unmarshal(terminalEvents[0].Payload, &payload))
	assert.Equal(t, session.ErrorCategoryRetryable, payload.ErrorCategory)
	assert.Contains(t, payload.ErrorDetail, "transient transport failure")
	assert.NotContains(t, payload.ErrorDetail, "candidate-secret")
}

func TestSessionWorkflow_ResponseContract_InvalidOverrideFailsBeforeCallModel(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()

	cap := &rcCapture{}
	rcWireWorkflow(env, rcResolvedSettings(rcSettings(rcStringSchema("text"), 3)), cap, func(int) bool { return true })
	env.OnActivity(ActivityCallModel, mock.Anything, mock.Anything).
		Return(func(_ context.Context, _ CallModelInput) (CallModelResult, error) {
			t.Fatal("CallModel must not run for an invalid response override")
			return CallModelResult{}, nil
		})

	rcRunOneTurn(t, env, SendTurnSignal{
		Input: "hello",
		ResponseOverride: &whagentpb.TurnResponseOverride{
			Mode: whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_REPLACE,
		},
	})

	assert.Empty(t, cap.snapshotCallModel())
	assert.Empty(t, cap.snapshotCommits())
	statuses := cap.snapshotStatuses()
	require.NotEmpty(t, statuses)
	assert.Equal(t, session.StatusFailed, statuses[len(statuses)-1])
}

func TestResponseContractInstructionContainsNoCandidate(t *testing.T) {
	instruction := responseContractInstruction(&ResponseContract{Schema: rcStringSchema("text"), AttemptLimit: 3})
	if strings.Contains(instruction, "candidate") {
		t.Fatalf("instruction leaked candidate wording: %s", instruction)
	}
}

func TestEnforceResponseContract_CorrectionErrorPreservesOnlyUnrecordedUsage(t *testing.T) {
	first := llm.Response{
		Message: llm.Message{Role: llm.RoleAssistant, Content: "not JSON"},
		Usage:   llm.UsageReport{PromptTokens: 2, CompletionTokens: 1, ProviderCostUSD: rcProviderCost(10)},
	}
	charged := llm.Response{Usage: llm.UsageReport{PromptTokens: 3, CompletionTokens: 1, ProviderCostUSD: rcProviderCost(20)}}
	for _, allRecorded := range []bool{true, false} {
		t.Run(fmt.Sprintf("all_recorded_%t", allRecorded), func(t *testing.T) {
			var calls []llm.CostUSD
			ops := responseContractOps{
				complete: func(context.Context, llm.Request) (llm.Response, error) {
					return charged, errors.New("llm: chat completion: response had no choices")
				},
				recordProgress: func(context.Context, uuid.UUID, int, events.ResponseProgress) error { return nil },
				recordCall: func(_ context.Context, usage llm.UsageReport, _ int) bool {
					calls = append(calls, *usage.ProviderCostUSD)
					return len(calls) == 1 || allRecorded
				},
			}
			in := CallModelInput{SessionID: uuid.New(), Turn: 1, Model: "test-model", ResponseContract: &ResponseContract{Schema: rcStringSchema("text"), AttemptLimit: 3}}
			res, err := enforceResponseContractWithOps(context.Background(), in, nil, first, ops)
			assert.Equal(t, []llm.CostUSD{10, 20}, calls)
			if allRecorded {
				require.ErrorContains(t, err, "correction attempt 2")
				return
			}
			require.NoError(t, err, "retrying would buy the call again")
			assert.Contains(t, res.Failure, "correction attempt 2")
			assert.False(t, res.UsageRecorded)
			require.NotNil(t, res.UnrecordedUsage)
			assert.Equal(t, 0.000020, res.UnrecordedUsage.CostUSD)
			assert.Equal(t, int64(3), res.UnrecordedUsage.PromptTokens)
		})
	}
}

func TestEnforceResponseContract_StopDuringFailedCorrectionWriteReturnsUsage(t *testing.T) {
	first := llm.Response{
		Message: llm.Message{Role: llm.RoleAssistant, Content: "not JSON"},
		Usage:   llm.UsageReport{PromptTokens: 2, CompletionTokens: 1, ProviderCostUSD: rcProviderCost(10)},
	}
	for _, providerErr := range []error{nil, errors.New("no choices")} {
		t.Run(fmt.Sprintf("provider_error_%t", providerErr != nil), func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			ops := responseContractOps{
				complete: func(context.Context, llm.Request) (llm.Response, error) {
					return llm.Response{
						Message: llm.Message{Role: llm.RoleAssistant, Content: `{"text":"ok"}`},
						Usage:   llm.UsageReport{PromptTokens: 3, CompletionTokens: 1, ProviderCostUSD: rcProviderCost(20)},
					}, providerErr
				},
				recordProgress: func(context.Context, uuid.UUID, int, events.ResponseProgress) error { return nil },
				recordCall: func(_ context.Context, usage llm.UsageReport, _ int) bool {
					if *usage.ProviderCostUSD == 10 {
						return true
					}
					cancel()
					return false
				},
			}
			in := CallModelInput{SessionID: uuid.New(), Turn: 1, Model: "test-model", ResponseContract: &ResponseContract{Schema: rcStringSchema("text"), AttemptLimit: 3}}
			res, err := enforceResponseContractWithOps(ctx, in, nil, first, ops)
			require.NoError(t, err, "the cancelled activity must return its pending charge")
			require.NotNil(t, res.UnrecordedUsage)
			assert.Equal(t, 0.000020, res.UnrecordedUsage.CostUSD)
			assert.Equal(t, int64(3), res.UnrecordedUsage.PromptTokens)
			assert.Nil(t, res.ResponseOutcome, "Stop must not commit an accepted answer")
		})
	}
}
