//go:build integration

package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/whagent_net/llm"
	"github.com/whale-net/everything/whagent_net/session"
)

// A looping, searching turn's recorded cost (the cost cap's input) includes
// each call's provider cost unchanged, or its search charges when estimated.
func TestActivities_SearchTurnCostAccumulatesAcrossToolLoop(t *testing.T) {
	path := filepath.Join(t.TempDir(), "prices.json")
	require.NoError(t, os.WriteFile(path, []byte(`{
		"test-model": {"prompt_usd_per_million": 1, "completion_usd_per_million": 2},
		"web_search": {"usd_per_search": 0.007}}`), 0o600))
	prices, err := llm.LoadPriceTable(path)
	require.NoError(t, err)

	one := int64(1)
	tokens := llm.UsageReport{PromptTokens: 1000, CompletionTokens: 500} // $0.002
	reported, unreported, provider := tokens, tokens, tokens
	reported.WebSearchRequests = &one
	provider.WebSearchRequests, provider.ProviderCostUSD = &one, costPtr(30000)

	cases := []struct {
		name          string
		iteration     llm.UsageReport
		final         llm.UsageReport
		want          float64
		wantEstimated bool
	}{
		// $0.009 (one reported search) + $0.016 (limit of two assumed).
		{name: "estimated", iteration: reported, final: unreported, want: 0.025, wantEstimated: true},
		{name: "provider reported", iteration: provider, final: provider, want: 0.06},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			store, db := newTestStore(t)
			sess := newTestSessionRow(t, ctx, store)
			model := "test-model"
			def := &session.AgentDefinition{AgentID: "search-cost-agent", Model: &model}
			require.NoError(t, store.AgentDefinitions().Upsert(ctx, def))
			require.NoError(t, store.AgentDefinitions().AssignToSession(ctx, sess.SessionID, def.ID))
			a := &Activities{Store: store, Prices: prices}

			loop, err := a.CommitToolLoopIteration(ctx, CommitToolLoopIterationInput{
				SessionID: sess.SessionID, Turn: 1, Model: model, WebSearchMaxSearches: 2,
				Response: llm.Response{Message: llm.Message{Role: llm.RoleAssistant}, Usage: tc.iteration},
			})
			require.NoError(t, err)
			_, err = a.CommitTurn(ctx, CommitTurnInput{
				SessionID: sess.SessionID, Turn: 1, Model: model, WebSearchMaxSearches: 2,
				Response:     llm.Response{Message: llm.Message{Role: llm.RoleAssistant, Content: "done"}, Usage: tc.final},
				PriorCostUSD: loop.CostUSD, PriorCostEstimated: loop.CostEstimated,
			})
			require.NoError(t, err)

			sum, err := a.SumCost(ctx, SumCostInput{SessionID: sess.SessionID})
			require.NoError(t, err)
			assert.InDelta(t, tc.want, sum.CostUSD, 1e-9)

			var estimated bool
			require.NoError(t, db.Pool.QueryRow(ctx,
				`SELECT cost_estimated FROM turn_usage WHERE session_id = $1`, sess.SessionID).Scan(&estimated))
			assert.Equal(t, tc.wantEstimated, estimated)
		})
	}
}

// The turn's row sums every call's reported searches, and is incomplete only
// when a call that could search reported no count.
func TestActivities_WebSearchCountAccumulatesAcrossToolLoop(t *testing.T) {
	one, two := int64(1), int64(2)
	cases := []struct {
		name             string
		limit            int
		iteration, final *int64
		want             int64
		wantIncomplete   bool
	}{
		{name: "both reported", limit: 2, iteration: &two, final: &one, want: 3},
		{name: "iteration unreported", limit: 2, final: &one, want: 1, wantIncomplete: true},
		{name: "final unreported", limit: 2, iteration: &two, want: 2, wantIncomplete: true},
		{name: "search off"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			a, sessionID := newSearchTurnActivities(t, ctx)
			usage := func(n *int64) llm.UsageReport {
				return llm.UsageReport{ProviderCostUSD: costPtr(1), WebSearchRequests: n}
			}

			loop, err := a.CommitToolLoopIteration(ctx, CommitToolLoopIterationInput{
				SessionID: sessionID, Turn: 1, Model: "test-model", WebSearchMaxSearches: tc.limit,
				Response: llm.Response{Message: llm.Message{Role: llm.RoleAssistant}, Usage: usage(tc.iteration)},
			})
			require.NoError(t, err)
			_, err = a.CommitTurn(ctx, CommitTurnInput{
				SessionID: sessionID, Turn: 1, Model: "test-model", WebSearchMaxSearches: tc.limit,
				Response:                      llm.Response{Message: llm.Message{Role: llm.RoleAssistant, Content: "done"}, Usage: usage(tc.final)},
				PriorWebSearchRequests:        loop.WebSearchRequests,
				PriorWebSearchCountIncomplete: loop.WebSearchCountIncomplete,
			})
			require.NoError(t, err)

			sum, err := a.Store.Usage().Summary(ctx, sessionID)
			require.NoError(t, err)
			assert.Equal(t, tc.want, sum.WebSearchRequests)
			assert.Equal(t, tc.wantIncomplete, sum.WebSearchCountIncomplete)
		})
	}
}

// A provider cost that includes search charges counts against the cost cap.
func TestActivities_SearchChargesTripTheCostCap(t *testing.T) {
	ctx := context.Background()
	a, sessionID := newSearchTurnActivities(t, ctx)
	def := ResolveAgentDefinitionResult{MaxCostUSD: 0.05}
	one := int64(1)

	// $0.051 reported: $0.002 of tokens, the rest search charges.
	_, err := a.CommitTurn(ctx, CommitTurnInput{
		SessionID: sessionID, Turn: 1, Model: "test-model", WebSearchMaxSearches: 1,
		Response: llm.Response{
			Message: llm.Message{Role: llm.RoleAssistant, Content: "done"},
			Usage:   llm.UsageReport{ProviderCostUSD: costPtr(51000), WebSearchRequests: &one},
		},
	})
	require.NoError(t, err)

	sum, err := a.SumCost(ctx, SumCostInput{SessionID: sessionID})
	require.NoError(t, err)
	check := checkCostCap(def, sum.CostUSD)
	assert.True(t, check.Capped)
	assert.Equal(t, session.CapKindCost, check.CapKind)
}

func newSearchTurnActivities(t *testing.T, ctx context.Context) (*Activities, uuid.UUID) {
	t.Helper()
	store, _ := newTestStore(t)
	sess := newTestSessionRow(t, ctx, store)
	model := "test-model"
	def := &session.AgentDefinition{AgentID: "search-count-agent", Model: &model}
	require.NoError(t, store.AgentDefinitions().Upsert(ctx, def))
	require.NoError(t, store.AgentDefinitions().AssignToSession(ctx, sess.SessionID, def.ID))
	return &Activities{Store: store}, sess.SessionID
}
