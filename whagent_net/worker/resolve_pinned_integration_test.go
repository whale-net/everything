//go:build integration

// See //whagent_net/session:session_integration_test's BUILD comment for
// why this file only builds under the "integration" tag.
package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/whagent_net/session"
)

func pinnedTestDefinition(agentID, model string, maxTurns int) *session.AgentDefinition {
	return &session.AgentDefinition{AgentID: agentID, Model: &model, MaxTurns: maxTurns}
}

// TestActivities_ResolveAgentDefinition_SupersededMidSession_ResolvesPinnedID
// proves a session keeps running the definition it is pinned to after the
// agent is edited (SCD2 close-and-open), and picks up a new definition only
// when re-assigned.
func TestActivities_ResolveAgentDefinition_SupersededMidSession_ResolvesPinnedID(t *testing.T) {
	ctx := context.Background()
	store, db := newTestStore(t)
	sess := newTestSessionRow(t, ctx, store)
	a := &Activities{Store: store}

	pinned := pinnedTestDefinition("pin-agent", "model-v1", 10)
	require.NoError(t, store.AgentDefinitions().Upsert(ctx, pinned))
	require.NoError(t, store.AgentDefinitions().AssignToSession(ctx, sess.SessionID, pinned.ID))

	res, err := a.ResolveAgentDefinition(ctx, sess.SessionID)
	require.NoError(t, err)
	assert.Equal(t, pinned.ID, res.DefinitionID)
	assert.Equal(t, "model-v1", res.Model)

	// The agent is edited: the pinned row is closed and a new current row opens.
	_, err = db.Pool.Exec(ctx, `UPDATE agent_definition SET valid_to = NOW() WHERE id = $1`, pinned.ID)
	require.NoError(t, err)
	edited := pinnedTestDefinition("pin-agent", "model-v2", 99)
	require.NoError(t, store.AgentDefinitions().Upsert(ctx, edited))

	// The next turn still runs the pinned (now superseded) definition.
	res, err = a.ResolveAgentDefinition(ctx, sess.SessionID)
	require.NoError(t, err)
	assert.Equal(t, pinned.ID, res.DefinitionID, "a superseded pinned definition must still be what the session runs")
	assert.Equal(t, "model-v1", res.Model)
	assert.Equal(t, 10, res.MaxTurns)
	storedPinned, err := store.AgentDefinitions().GetByID(ctx, res.DefinitionID)
	require.NoError(t, err)
	require.NotNil(t, storedPinned)
	require.NotNil(t, storedPinned.ValidTo)

	// Re-assigning picks up the edit.
	require.NoError(t, store.AgentDefinitions().AssignToSession(ctx, sess.SessionID, edited.ID))
	res, err = a.ResolveAgentDefinition(ctx, sess.SessionID)
	require.NoError(t, err)
	assert.Equal(t, edited.ID, res.DefinitionID)
	assert.Equal(t, "model-v2", res.Model)
}

// TestActivities_ResolveAgentDefinition_NoAssignment_ErrorsWithoutVersion
// proves an unassigned session errors and the message cites no version.
func TestActivities_ResolveAgentDefinition_NoAssignment_ErrorsWithoutVersion(t *testing.T) {
	ctx := context.Background()
	store, _ := newTestStore(t)
	sess := newTestSessionRow(t, ctx, store)

	_, err := (&Activities{Store: store}).ResolveAgentDefinition(ctx, sess.SessionID)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "version")
}

// TestActivities_ResolveAgentDefinition_CostOverrideIsEffectiveCap proves the
// pinned max_cost_usd_override replaces the definition's cap for the turn,
// without mutating the stored definition, and that an unset override falls
// back to the definition's value.
func TestActivities_ResolveAgentDefinition_CostOverrideIsEffectiveCap(t *testing.T) {
	ctx := context.Background()
	store, db := newTestStore(t)
	a := &Activities{Store: store}

	def := &session.AgentDefinition{AgentID: "cost-agent", Model: strPtrW("model-c"), MaxTurns: 10, MaxCostUSD: 3}
	require.NoError(t, store.AgentDefinitions().Upsert(ctx, def))

	overridden := newTestSessionRow(t, ctx, store)
	require.NoError(t, store.AgentDefinitions().AssignToSession(ctx, overridden.SessionID, def.ID))
	_, err := db.Pool.Exec(ctx, `UPDATE sessions SET max_cost_usd_override = $1 WHERE session_id = $2`, 7.5, overridden.SessionID)
	require.NoError(t, err)

	res, err := a.ResolveAgentDefinition(ctx, overridden.SessionID)
	require.NoError(t, err)
	assert.Equal(t, 7.5, res.MaxCostUSD, "pinned override must be the effective cap")

	plain := newTestSessionRow(t, ctx, store)
	require.NoError(t, store.AgentDefinitions().AssignToSession(ctx, plain.SessionID, def.ID))
	res, err = a.ResolveAgentDefinition(ctx, plain.SessionID)
	require.NoError(t, err)
	assert.Equal(t, 3.0, res.MaxCostUSD, "no override falls back to the definition's cap")

	stored, err := store.AgentDefinitions().GetByID(ctx, def.ID)
	require.NoError(t, err)
	require.NotNil(t, stored)
	assert.Equal(t, 3.0, stored.MaxCostUSD, "the stored definition is never mutated by an override")
}

// TestActivities_ResolveAgentDefinition_MaxTurnsOverrideIsEffectiveTurnCap
// proves the pinned max_turns_override replaces the definition's turn cap for
// the turn (including override=1 on a multi-turn definition), without mutating
// the stored definition, and that an unset override falls back to the
// definition's value, then the platform default when that is 0.
func TestActivities_ResolveAgentDefinition_MaxTurnsOverrideIsEffectiveTurnCap(t *testing.T) {
	ctx := context.Background()
	store, db := newTestStore(t)
	a := &Activities{Store: store}

	def := &session.AgentDefinition{AgentID: "turns-agent", Model: strPtrW("model-t"), MaxTurns: 10, MaxCostUSD: 3}
	require.NoError(t, store.AgentDefinitions().Upsert(ctx, def))

	overridden := newTestSessionRow(t, ctx, store)
	require.NoError(t, store.AgentDefinitions().AssignToSession(ctx, overridden.SessionID, def.ID))
	_, err := db.Pool.Exec(ctx, `UPDATE sessions SET max_turns_override = $1 WHERE session_id = $2`, 1, overridden.SessionID)
	require.NoError(t, err)

	res, err := a.ResolveAgentDefinition(ctx, overridden.SessionID)
	require.NoError(t, err)
	assert.Equal(t, 1, res.MaxTurns, "pinned override=1 must be the effective turn cap")

	plain := newTestSessionRow(t, ctx, store)
	require.NoError(t, store.AgentDefinitions().AssignToSession(ctx, plain.SessionID, def.ID))
	res, err = a.ResolveAgentDefinition(ctx, plain.SessionID)
	require.NoError(t, err)
	assert.Equal(t, 10, res.MaxTurns, "no override falls back to the definition's max_turns")

	unlimited := &session.AgentDefinition{AgentID: "turns-default", Model: strPtrW("model-d"), MaxTurns: 0}
	require.NoError(t, store.AgentDefinitions().Upsert(ctx, unlimited))
	defaulted := newTestSessionRow(t, ctx, store)
	require.NoError(t, store.AgentDefinitions().AssignToSession(ctx, defaulted.SessionID, unlimited.ID))
	res, err = a.ResolveAgentDefinition(ctx, defaulted.SessionID)
	require.NoError(t, err)
	assert.Equal(t, session.DefaultMaxTurns, res.MaxTurns, "unset definition max_turns resolves to the platform default")

	stored, err := store.AgentDefinitions().GetByID(ctx, def.ID)
	require.NoError(t, err)
	require.NotNil(t, stored)
	assert.Equal(t, 10, stored.MaxTurns, "the stored definition is never mutated by an override")
}

// A session pinned to a definition whose model was since retired still
// resolves that model for its next turn.
func TestActivities_ResolveAgentDefinition_RetiredModel_StillResolves(t *testing.T) {
	ctx := context.Background()
	store, _ := newTestStore(t)
	sess := newTestSessionRow(t, ctx, store)

	md := &session.ModelDefinition{Name: "later-retired", Model: "model-r"}
	require.NoError(t, store.ModelDefinitions().Create(ctx, md))
	def := &session.AgentDefinition{AgentID: "retired-model-agent", ModelDefinitionID: &md.ID, MaxTurns: 4, MaxCostUSD: 1}
	require.NoError(t, store.AgentDefinitions().Create(ctx, def))
	require.NoError(t, store.AgentDefinitions().AssignToSession(ctx, sess.SessionID, def.ID))
	_, err := store.AgentDefinitions().Retire(ctx, def.AgentID)
	require.NoError(t, err)
	_, err = store.ModelDefinitions().Retire(ctx, md.ID)
	require.NoError(t, err)

	res, err := (&Activities{Store: store}).ResolveAgentDefinition(ctx, sess.SessionID)
	require.NoError(t, err)
	assert.Equal(t, "model-r", res.Model)
}

func strPtrW(s string) *string { return &s }
