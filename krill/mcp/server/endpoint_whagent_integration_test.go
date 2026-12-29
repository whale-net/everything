//go:build integration

package server_test

import (
	"net/http"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/libs/go/whagent"
)

// mintEndpointAgent mints an agent token naming one URL, as whagent-net does
// for a tool server configured with that URL.
func (w *endpointWorld) mintEndpointAgent(t *testing.T, audience string) string {
	t.Helper()
	token, err := w.signer.Mint(t.Context(), whagent.MintRequest{
		Subject:       "human-e2e-1",
		SubjectIssuer: endpointHumanIss,
		Actor:         whagent.Actor{Subject: "agent-actor-1", AgentID: "krill-agent-v1"},
		SessionID:     "whagent-session-1",
		Audience:      audience,
	})
	require.NoError(t, err)
	return token
}

func TestEndpointAgentHTTP_InitSessionWhereTheFilterOffersIt(t *testing.T) {
	w := newEndpointWorld(t)
	for query, offered := range map[string]bool{
		"": true, "?personas=design": true, "?personas=work": true, "?personas=ops": true,
		"?personas=spec": false, "?mode=readonly": false,
	} {
		t.Run("/mcp"+query, func(t *testing.T) {
			token := w.mintEndpointAgent(t, w.url(query))
			before := w.dbState(t)
			out, refusal := w.readonlyCall(t, query, token, "init_session", map[string]any{})
			if !offered {
				assert.Contains(t, refusal, "unknown tool")
				assert.Equal(t, before, w.dbState(t))
				return
			}
			require.Empty(t, refusal)
			var actingIss, actingSub, actingKind, forSub, agentSession string
			require.NoError(t, w.pool.QueryRow(t.Context(),
				`SELECT acting_iss, acting_sub, acting_kind, on_behalf_of_sub, whagent_session_id FROM krill_session WHERE id = $1`,
				out["session_id"]).Scan(&actingIss, &actingSub, &actingKind, &forSub, &agentSession))
			assert.Equal(t, []string{"https://whagent.example.test", "agent-actor-1", "agent", "human-e2e-1", "whagent-session-1"},
				[]string{actingIss, actingSub, actingKind, forSub, agentSession})
		})
	}
}

// The session an agent opens at /mcp is good for a write there.
func TestEndpointAgentHTTP_CanWriteWithItsSession(t *testing.T) {
	w := newEndpointWorld(t)
	const query = "?personas=design"
	token := w.mintEndpointAgent(t, w.url(query))
	session, refusal := w.readonlyCall(t, query, token, "init_session", map[string]any{})
	require.Empty(t, refusal)
	out, refusal := w.readonlyCall(t, query, token, "open_design_session", map[string]any{
		"krill_session_id": session["session_id"], "product_id": w.world.Product.ID.String(), "opening_submission": "opened by an agent",
	})
	require.Empty(t, refusal)
	assert.NotEmpty(t, out["id"])
}

func TestEndpointAgentHTTP_OperatorOnlyToolsAreForbidden(t *testing.T) {
	w := newEndpointWorld(t)

	list := func(query string) []string {
		token, _ := w.mintBound(t, "swarm_operator", w.url(query))
		cs, err := connectTo(t, w.url(query), token)
		require.NoError(t, err)
		return endpointToolNames(t, cs)
	}
	others := list("?personas=design,spec,work")
	opsTools := slices.DeleteFunc(list("?personas=ops"), func(name string) bool { return slices.Contains(others, name) })
	require.Contains(t, opsTools, "release_task")

	for _, query := range []string{"", "?personas=ops", "?mode=readonly", "?mode=readonly&personas=ops"} {
		t.Run("/mcp"+query, func(t *testing.T) {
			agent := w.mintEndpointAgent(t, w.url(query))
			operator, _ := w.mintBound(t, "swarm_operator", w.url(query))
			before := w.dbState(t)
			for _, tool := range opsTools {
				if query != "" && query != "?personas=ops" && !isPureRead(tool) {
					_, refusal := w.readonlyCall(t, query, agent, tool, map[string]any{})
					assert.Contains(t, refusal, "unknown tool", tool)
					continue
				}
				// Valid arguments, so that only the persona check can refuse.
				args := endpointOpsArgs(w, tool)
				_, refusal := w.readonlyCall(t, query, agent, tool, args)
				assert.Contains(t, refusal, "forbidden: persona", tool)

				_, refusal = w.readonlyCall(t, query, operator, tool, args)
				if isPureRead(tool) {
					assert.Empty(t, refusal, tool)
				} else {
					assert.Contains(t, refusal, "unknown krill session", "%s must get as far as looking the session up", tool)
				}
			}
			assert.Equal(t, before, w.dbState(t))
		})
	}
}

// endpointOpsArgs satisfies an operator tool's input schema. The ids name
// nothing, so an operator's call reaches the tool and changes nothing.
func endpointOpsArgs(w *endpointWorld, tool string) map[string]any {
	if isPureRead(tool) {
		return map[string]any{"scope_id": w.world.Product.ScopeID.String()}
	}
	return map[string]any{"krill_session_id": uuid.NewString(), "task_id": uuid.NewString()}
}

func TestEndpointAgentHTTP_ReadOnlyModeOffersOnlyReads(t *testing.T) {
	w := newEndpointWorld(t)

	full, err := connectTo(t, w.url(""), w.mintEndpointAgent(t, w.url("")))
	require.NoError(t, err)
	var reads, writes []string
	for _, name := range endpointToolNames(t, full) {
		if isPureRead(name) {
			reads = append(reads, name)
		} else {
			writes = append(writes, name)
		}
	}
	require.NotEmpty(t, reads)
	require.Contains(t, writes, "open_design_session", "a write this agent may make without the filter")

	const query = "?mode=readonly"
	token := w.mintEndpointAgent(t, w.url(query))
	cs, err := connectTo(t, w.url(query), token)
	require.NoError(t, err)
	require.ElementsMatch(t, reads, endpointToolNames(t, cs))

	before := w.dbState(t)
	for _, name := range writes {
		_, refusal := w.readonlyCall(t, query, token, name, map[string]any{})
		assert.Contains(t, refusal, "unknown tool", name)
	}
	doc, refusal := w.readonlyCall(t, query, token, "get_product_slice", map[string]any{"id": w.world.Product.ID.String()})
	assert.Empty(t, refusal)
	assert.NotEmpty(t, doc)
	assert.Equal(t, before, w.dbState(t))
}

func TestEndpointAgentHTTP_TokenWorksOnlyAtItsOwnURL(t *testing.T) {
	w := newEndpointWorld(t)
	queries := []string{"", "?personas=spec", "?personas=spec,work", "?mode=readonly", "?mode=readonly&personas=spec"}
	for _, named := range queries {
		token := w.mintEndpointAgent(t, w.url(named))
		for _, requested := range queries {
			want := http.StatusUnauthorized
			if requested == named {
				want = http.StatusOK
			}
			assert.Equal(t, want, w.listStatus(t, w.url(requested), token), "token for /mcp%s at /mcp%s", named, requested)
		}
	}
	reordered := w.mintEndpointAgent(t, w.url("?personas=work%2Cspec"))
	assert.Equal(t, http.StatusOK, w.listStatus(t, w.url("?personas=spec,work"), reordered))
}
