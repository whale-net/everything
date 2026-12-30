//go:build integration

package session_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/whagent_net/session"
)

func TestAgentDefinitionStore_WebSearch_RoundTrips(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	defs := s.AgentDefinitions()

	on := newTestAgentDefinition("web-upsert")
	on.WebSearch, on.WebSearchMaxSearches = true, 4
	require.NoError(t, defs.Upsert(ctx, on))

	registered := newTestAgentDefinition("web-register")
	registered.WebSearch, registered.WebSearchMaxSearches = true, 5
	created, err := defs.Register(ctx, registered)
	require.NoError(t, err)
	require.True(t, created)

	assertStored := func(agentID string, search bool, max int) {
		t.Helper()
		got, err := defs.GetCurrent(ctx, agentID)
		require.NoError(t, err)
		require.NotNil(t, got)
		assert.Equal(t, search, got.WebSearch, agentID)
		assert.Equal(t, max, got.WebSearchMaxSearches, agentID)
	}
	assertStored("web-upsert", true, 4)
	assertStored("web-register", true, 5)

	next := newTestAgentDefinition("web-upsert")
	next.WebSearch, next.WebSearchMaxSearches = true, 2
	out, err := defs.Supersede(ctx, "web-upsert", next)
	require.NoError(t, err)
	assert.Equal(t, 2, out.WebSearchMaxSearches)
	assertStored("web-upsert", true, 2)

	old, err := defs.GetByID(ctx, on.ID)
	require.NoError(t, err)
	assert.Equal(t, 4, old.WebSearchMaxSearches, "superseded row keeps its values")
}

// A caller that sets neither field gets off with the default bound.
func TestAgentDefinitionStore_WebSearch_UnsetStoresDefaults(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	defs := s.AgentDefinitions()

	upserted := newTestAgentDefinition("plain-upsert")
	require.NoError(t, defs.Upsert(ctx, upserted))
	assert.Equal(t, session.DefaultWebSearchMaxSearches, upserted.WebSearchMaxSearches)

	registered := newTestAgentDefinition("plain-register")
	_, err := defs.Register(ctx, registered)
	require.NoError(t, err)
	assert.Equal(t, session.DefaultWebSearchMaxSearches, registered.WebSearchMaxSearches)

	out, err := defs.Supersede(ctx, "plain-upsert", newTestAgentDefinition("plain-upsert"))
	require.NoError(t, err)
	assert.Equal(t, session.DefaultWebSearchMaxSearches, out.WebSearchMaxSearches)

	current, err := defs.ListCurrent(ctx)
	require.NoError(t, err)
	require.Len(t, current, 2)
	for _, d := range current {
		assert.False(t, d.WebSearch, d.AgentID)
		assert.Equal(t, session.DefaultWebSearchMaxSearches, d.WebSearchMaxSearches, d.AgentID)
	}
}
