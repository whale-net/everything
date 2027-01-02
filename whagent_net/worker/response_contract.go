package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/whale-net/everything/libs/go/logging"
	"github.com/whale-net/everything/whagent_net/events"
	"github.com/whale-net/everything/whagent_net/llm"
	whagentpb "github.com/whale-net/everything/whagent_net/protos"
	"github.com/whale-net/everything/whagent_net/responsecontract"
	"github.com/whale-net/everything/whagent_net/session"
)

// responseContractChangeID gates response contract enforcement in the
// session workflow (NFR1). Runs opened before it deploys keep their
// ordinary text-generation path.
const responseContractChangeID = "session-workflow-response-contract"

// ResponseContract is the effective response contract for one turn, resolved
// from the pinned agent revision and any one-turn override. A nil
// ResponseContract on CallModelInput means no effective schema and ordinary
// text behavior.
type ResponseContract struct {
	Schema       *whagentpb.ResponseSchema
	AttemptLimit int32
}

// resolveTurnResponseContract resolves the pinned settings and one-turn
// override through the single shared precedence rule.
func resolveTurnResponseContract(pinned *whagentpb.ResponseSettings, override *whagentpb.TurnResponseOverride) (*ResponseContract, error) {
	resolved, err := responsecontract.Resolve(pinned, override)
	if err != nil {
		return nil, err
	}
	if resolved.Schema == nil {
		return nil, nil
	}
	return &ResponseContract{Schema: resolved.Schema, AttemptLimit: resolved.AttemptLimit}, nil
}

// responseContractInstruction renders the deterministic contract guidance
// the model receives before its first answer. It contains only the contract
// schema, never any candidate content.
func responseContractInstruction(contract *ResponseContract) string {
	raw, err := protojson.MarshalOptions{UseProtoNames: true}.Marshal(contract.Schema)
	if err != nil {
		raw = []byte("{}")
	}
	return fmt.Sprintf("Response contract (enforced): respond with exactly one JSON value matching this schema and nothing else - no prose, no markdown fences, no trailing values. Duplicate keys, non-JSON numbers and undeclared fields are rejected according to the schema. Attempts allowed: %d.\nSchema: %s",
		contract.AttemptLimit, string(raw))
}

// withResponseContractInstruction inserts the contract guidance after the
// leading system messages, before any transcript content.
func withResponseContractInstruction(msgs []llm.Message, contract *ResponseContract) []llm.Message {
	if contract == nil || contract.Schema == nil {
		return msgs
	}
	insertAt := 0
	for insertAt < len(msgs) && msgs[insertAt].Role == llm.RoleSystem {
		insertAt++
	}
	out := make([]llm.Message, 0, len(msgs)+1)
	out = append(out, msgs[:insertAt]...)
	out = append(out, llm.Message{Role: llm.RoleSystem, Content: responseContractInstruction(contract)})
	out = append(out, msgs[insertAt:]...)
	return out
}

// correctionPrompt asks the model to answer again using only the safe
// failing path and reason.
func correctionPrompt(violation *responsecontract.Violation, attempt, limit int32) string {
	path, reason := "root", "response did not satisfy the contract"
	if violation != nil {
		if violation.Path != "" {
			path = violation.Path
		}
		if violation.Reason != "" {
			reason = violation.Reason
		}
	}
	return fmt.Sprintf("Your previous answer violated the response contract at %s: %s. Return only a corrected JSON value satisfying the schema. Do not call any tools. This is attempt %d of %d.",
		path, reason, attempt, limit)
}

// sanitizeProviderError reduces a provider error raised during correction to
// a classification-preserving summary. It deliberately drops the
// provider's message text so rejected candidates or offending values can
// never leak into workflow history, diagnostics or traces.
func sanitizeProviderError(err error) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	lower := strings.ToLower(msg)
	switch {
	case strings.Contains(lower, "context deadline exceeded"),
		strings.Contains(lower, "timeout"),
		strings.Contains(lower, "timed out"),
		isNetTimeout(err):
		return fmt.Errorf("provider timeout during correction")
	case strings.Contains(lower, "rate limit"), hasStatusCode(msg, 429):
		return fmt.Errorf("provider rate limit during correction")
	case isServerErrorStatus(msg),
		strings.Contains(lower, "connection reset"),
		strings.Contains(lower, "connection refused"),
		strings.Contains(lower, "no such host"),
		strings.Contains(lower, "eof"):
		return fmt.Errorf("transient transport failure during correction")
	case hasStatusCode(msg, 401), hasStatusCode(msg, 403),
		strings.Contains(lower, "unauthorized"),
		strings.Contains(lower, "forbidden"),
		strings.Contains(lower, "permission"),
		strings.Contains(lower, "invalid api key"),
		strings.Contains(lower, "invalid_api_key"):
		return fmt.Errorf("auth/permission failure during correction")
	case hasStatusCode(msg, 404),
		strings.Contains(lower, "not served"),
		strings.Contains(lower, "model_not_found"),
		strings.Contains(lower, "does not exist"):
		return fmt.Errorf("model not served during correction")
	default:
		return fmt.Errorf("provider error during correction")
	}
}

// responseUsageAccumulator folds every provider call of one enforced answer
// into one usage report so the turn's single turn_usage row charges all
// attempts.
type responseUsageAccumulator struct {
	promptTokens     int64
	completionTokens int64
	costUSD          llm.CostUSD

	providerCostInitialized bool
	providerCostAllReported bool
	providerCostSum         llm.CostUSD

	webSearchRequests int64
	webSearchReported bool
	webSearchMissing  bool

	generationID string
}

func newResponseUsageAccumulator() *responseUsageAccumulator {
	return &responseUsageAccumulator{providerCostAllReported: true}
}

func (a *responseUsageAccumulator) add(u llm.UsageReport, cost llm.CostUSD, searchLimit int) {
	a.promptTokens += u.PromptTokens
	a.completionTokens += u.CompletionTokens
	a.costUSD += cost
	if u.GenerationID != "" {
		a.generationID = u.GenerationID
	}
	if u.ProviderCostUSD == nil {
		a.providerCostAllReported = false
	} else {
		if !a.providerCostInitialized {
			a.providerCostInitialized = true
			a.providerCostSum = 0
		}
		if a.providerCostAllReported {
			a.providerCostSum += *u.ProviderCostUSD
		}
	}
	if u.WebSearchRequests != nil {
		a.webSearchReported = true
		a.webSearchRequests += *u.WebSearchRequests
	} else if searchLimit > 0 {
		a.webSearchMissing = true
	}
}

func (a *responseUsageAccumulator) usage() llm.UsageReport {
	var providerCost *llm.CostUSD
	if a.providerCostInitialized && a.providerCostAllReported {
		v := a.providerCostSum
		providerCost = &v
	}
	var webSearch *int64
	if a.webSearchReported && !a.webSearchMissing {
		v := a.webSearchRequests
		webSearch = &v
	}
	return llm.UsageReport{
		PromptTokens:      a.promptTokens,
		CompletionTokens:  a.completionTokens,
		ProviderCostUSD:   providerCost,
		GenerationID:      a.generationID,
		WebSearchRequests: webSearch,
	}
}

// responseContractOps isolates the correction loop's side effects so tests
// can script attempts, provider faults and cost-cap reads deterministically.
type responseContractOps struct {
	complete       func(context.Context, llm.Request) (llm.Response, error)
	recordProgress func(context.Context, uuid.UUID, int, events.ResponseProgress) error
	sumCost        func(context.Context, uuid.UUID) (float64, error)
	prices         *llm.PriceTable
	// recordCall writes one response's cost on arrival and reports whether it
	// landed. Nil leaves persistence to the caller.
	recordCall func(ctx context.Context, usage llm.UsageReport, searchLimit int) bool
}

// enforceResponseContract validates the first answer candidate and runs the
// bounded, tool-free correction loop entirely inside the activity. Rejected
// candidates and offending values stay in this activity's local variables
// and never cross the Temporal history boundary.
func (a *Activities) enforceResponseContract(ctx context.Context, in CallModelInput, baseMessages []llm.Message, firstResp llm.Response) (CallModelResult, error) {
	ops := responseContractOps{
		prices: a.Prices,
		complete: func(ctx context.Context, req llm.Request) (llm.Response, error) {
			return a.LLM.Complete(ctx, req)
		},
		recordProgress: func(ctx context.Context, sessionID uuid.UUID, turn int, progress events.ResponseProgress) error {
			_, err := a.Store.RecordResponseProgress(ctx, sessionID, turn, progress)
			return err
		},
		sumCost: func(ctx context.Context, sessionID uuid.UUID) (float64, error) {
			// This turn's own responses are already in turn_usage; the cap check
			// adds this turn's tally itself, so leave the turn out here.
			return a.Store.Usage().SumCostExcludingTurn(ctx, sessionID, in.Turn)
		},
		recordCall: func(ctx context.Context, usage llm.UsageReport, searchLimit int) bool {
			return a.recordArrivedUsage(ctx, in, usage, searchLimit)
		},
	}
	return enforceResponseContractWithOps(ctx, in, baseMessages, firstResp, ops)
}

func enforceResponseContractWithOps(ctx context.Context, in CallModelInput, baseMessages []llm.Message, firstResp llm.Response, ops responseContractOps) (CallModelResult, error) {
	contract := in.ResponseContract
	if contract == nil || contract.Schema == nil {
		return CallModelResult{}, fmt.Errorf("call model: response contract missing")
	}
	limit := contract.AttemptLimit
	if limit == 0 {
		limit = responsecontract.DefaultAttemptLimit
	}
	if limit < responsecontract.MinAttemptLimit || limit > responsecontract.MaxAttemptLimit {
		return CallModelResult{}, fmt.Errorf("call model: response contract attempt limit %d invalid", limit)
	}

	accumulator := newResponseUsageAccumulator()
	// Price missing writes individually so mixed estimates and provider charges
	// keep their original costs, even when only part of the loop is unrecorded.
	var unrecorded *session.TurnUsage
	fail := func(err error) (CallModelResult, error) {
		if unrecorded == nil {
			return CallModelResult{}, err
		}
		return CallModelResult{Failure: err.Error(), UnrecordedUsage: unrecorded}, nil
	}
	addUnrecorded := func(usage llm.UsageReport, searchLimit int, cost llm.CostUSD, estimated bool) {
		if unrecorded == nil {
			unrecorded = &session.TurnUsage{Model: in.Model}
		}
		searches, incomplete := webSearchCount(usage, searchLimit)
		unrecorded.PromptTokens += usage.PromptTokens
		unrecorded.CompletionTokens += usage.CompletionTokens
		unrecorded.CostUSD += cost.Float64()
		unrecorded.CostEstimated = unrecorded.CostEstimated || estimated
		unrecorded.WebSearchRequests += searches
		unrecorded.WebSearchCountIncomplete = unrecorded.WebSearchCountIncomplete || incomplete
		if usage.GenerationID != "" {
			genID := usage.GenerationID
			unrecorded.GenerationID = &genID
		}
	}
	resp := firstResp
	attempt := int32(1)
	searchLimit := in.searchLimit()
	if firstResp.Message.Role == "" {
		resp.Message.Role = llm.RoleAssistant
	}

	var (
		baseCost    float64
		costCapRead bool
	)

	for {
		attemptCost, estimated, err := resolveCost(ops.prices, resp.Usage, in.Model, searchLimit)
		if err != nil {
			return fail(fmt.Errorf("call model: response contract cost: %w", err))
		}
		// Every response is recorded on arrival, before anything can stop the
		// loop: a response the provider charged for is a cost.
		recorded := ops.recordCall != nil && ops.recordCall(ctx, resp.Usage, searchLimit)
		accumulator.add(resp.Usage, attemptCost, searchLimit)
		if ops.recordCall != nil && !recorded {
			addUnrecorded(resp.Usage, searchLimit, attemptCost, estimated)
		}
		if err := ctx.Err(); err != nil {
			return fail(err)
		}

		candidate := resp.Message.Content
		var violation *responsecontract.Violation
		if attempt > 1 && len(resp.ToolCalls) > 0 {
			violation = &responsecontract.Violation{Path: "root", Reason: "tool calls are not allowed during correction"}
		} else {
			if validated, v := responsecontract.ValidateCandidate(contract.Schema, candidate); v == nil {
				outcome := events.AcceptedResponseOutcome(validated)
				usage := accumulator.usage()
				var adjustment llm.CostUSD
				if ops.recordCall != nil && usage.ProviderCostUSD == nil {
					// Accepted turns keep aggregate pricing; interrupted turns keep the actual per-call charges.
					if legacyCost, _, err := resolveCost(ops.prices, usage, in.Model, in.searchLimit()); err == nil {
						adjustment = legacyCost - accumulator.costUSD
					} else {
						logging.Get("worker").WarnContext(ctx, "cannot price aggregate response usage; keeping per-call charges",
							"session_id", in.SessionID, "turn", in.Turn, "error", err)
					}
				}
				return CallModelResult{
					Response: llm.Response{
						Message: llm.Message{Role: llm.RoleAssistant, Content: validated},
						Usage:   usage,
					},
					ResponseOutcome:        &outcome,
					UsageRecorded:          ops.recordCall != nil && unrecorded == nil,
					UnrecordedUsage:        unrecorded,
					AcceptedCostAdjustment: adjustment,
				}, nil
			} else {
				violation = v
			}
		}
		if attempt >= limit {
			outcome := events.ExhaustedResponseOutcome(attempt, limit, violation.Path, violation.Reason)
			return CallModelResult{
				Response:        llm.Response{Usage: accumulator.usage()},
				ResponseOutcome: &outcome,
				UsageRecorded:   ops.recordCall != nil && unrecorded == nil,
				UnrecordedUsage: unrecorded,
			}, nil
		}

		// Charge every attempt plus any earlier tool-loop iteration cost from
		// this same turn against the original turn's cumulative cost cap
		// before generating another attempt.
		if in.ResponseMaxCostUSD > 0 {
			if !costCapRead {
				sum, err := ops.sumCost(ctx, in.SessionID)
				if err != nil {
					return fail(fmt.Errorf("call model: sum cost: %w", err))
				}
				baseCost = sum + in.ResponsePriorCostUSD
				costCapRead = true
			}
			if check := checkCostCap(ResolveAgentDefinitionResult{MaxCostUSD: in.ResponseMaxCostUSD}, baseCost+accumulator.costUSD.Float64()); check.Capped {
				return CallModelResult{
					Response:        llm.Response{Usage: accumulator.usage()},
					Capped:          true,
					CapKind:         check.CapKind,
					UsageRecorded:   ops.recordCall != nil && unrecorded == nil,
					UnrecordedUsage: unrecorded,
				}, nil
			}
		}

		nextAttempt := attempt + 1
		if err := ops.recordProgress(ctx, in.SessionID, in.Turn, events.ResponseProgress{
			Attempt:      nextAttempt,
			AttemptLimit: limit,
		}); err != nil {
			return fail(fmt.Errorf("call model: record response progress: %w", err))
		}
		if err := ctx.Err(); err != nil {
			return fail(err)
		}

		correctionMessages := make([]llm.Message, 0, len(baseMessages)+2)
		correctionMessages = append(correctionMessages, baseMessages...)
		// The rejected candidate stays activity-local: it is sent back to
		// the provider for correction, never committed or returned.
		correctionMessages = append(correctionMessages, llm.Message{Role: llm.RoleAssistant, Content: candidate})
		correctionMessages = append(correctionMessages, llm.Message{Role: llm.RoleUser, Content: correctionPrompt(violation, nextAttempt, limit)})

		nextResp, err := ops.complete(ctx, llm.Request{
			SessionID:    in.SessionID.String(),
			Model:        in.Model,
			Messages:     correctionMessages,
			Provider:     in.Provider,
			ResponseMode: llm.ResponseModeBuffered,
		})
		// Correction requests cannot search, even if the provider reports a count.
		nextResp.Usage.WebSearchRequests = nil
		if err != nil {
			if ops.recordCall != nil && hasReportedUsage(nextResp.Usage) && !ops.recordCall(ctx, nextResp.Usage, 0) {
				cost, estimated, costErr := resolveCost(ops.prices, nextResp.Usage, in.Model, 0)
				if costErr != nil {
					return fail(fmt.Errorf("call model: correction attempt %d: cannot price unrecorded usage: %w", nextAttempt, costErr))
				}
				addUnrecorded(nextResp.Usage, 0, cost, estimated)
			}
			if ctxErr := ctx.Err(); ctxErr != nil {
				return fail(ctxErr)
			}
			return fail(fmt.Errorf("call model: correction attempt %d: %w", nextAttempt, sanitizeProviderError(err)))
		}

		resp = nextResp
		searchLimit = 0
		attempt = nextAttempt
	}
}
