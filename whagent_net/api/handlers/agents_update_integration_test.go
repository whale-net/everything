//go:build integration

// Proves UpdateAgent: admin gating, full-field supersede, validation,
// NOT_FOUND, and that pinned sessions keep their original definition.
package handlers_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whale-net/everything/whagent_net/protos"
	"github.com/whale-net/everything/whagent_net/session"
)

func validUpdate(agentID string) *pb.UpdateAgentRequest {
	return &pb.UpdateAgentRequest{
		AgentId: agentID, Model: "model-v2", ToolSet: `[{"server_url":"https://mcp.example.com/x"}]`,
		MaxTurns: 9, MaxCostUsd: 3.5, MaxToolIterations: 6, ToolLoadingMode: "search",
		Scope: "sc", SystemPrompt: "be nice",
	}
}

func TestUpdateAgent_Admin_UpdatesEveryField_HistoryContiguous(t *testing.T) {
	srv, store, _ := newAgentsServer(t, testAdminRole)
	ctx := context.Background()
	seedServiceTestAgent(t, ctx, store, "ag", nil)
	role := "some-role"
	req := validUpdate("ag")
	req.RequiredRole = &role

	resp, err := srv.UpdateAgent(ctxAs(humanClaims("u", testAdminRole)), req)
	require.NoError(t, err)
	assert.Equal(t, "model-v2", resp.GetCurrent().GetModel())

	got, err := srv.GetAgent(ctxAs(humanClaims("u", testAdminRole)), &pb.GetAgentRequest{AgentId: "ag", IncludeHistory: true})
	require.NoError(t, err)
	c := got.GetCurrent()
	assert.Equal(t, "model-v2", c.GetModel())
	assert.Equal(t, int32(9), c.GetMaxTurns())
	assert.Equal(t, 3.5, c.GetMaxCostUsd())
	assert.Equal(t, int32(6), c.GetMaxToolIterations())
	assert.Equal(t, "search", c.GetToolLoadingMode())
	assert.Equal(t, "sc", c.GetScope())
	assert.Equal(t, "be nice", c.GetSystemPrompt())
	assert.Equal(t, "some-role", c.GetRequiredRole())
	assert.Contains(t, c.GetToolSet(), "mcp.example.com/x")
	require.Len(t, got.GetHistory(), 2)
	old, nw := got.History[0], got.History[1]
	require.NotNil(t, old.GetValidTo())
	assert.True(t, old.GetValidTo().AsTime().Equal(nw.GetValidFrom().AsTime()))
}

func TestUpdateAgent_NonAdminAndUnsetRole_PermissionDenied_NoWrite(t *testing.T) {
	for name, tc := range map[string]struct {
		adminRole string
		roles     []string
	}{
		"non-admin":       {testAdminRole, []string{"other"}},
		"admin env unset": {"", []string{testAdminRole, ""}},
	} {
		t.Run(name, func(t *testing.T) {
			srv, store, _ := newAgentsServer(t, tc.adminRole)
			ctx := context.Background()
			seedServiceTestAgent(t, ctx, store, "ag", nil)
			before, err := store.AgentDefinitions().GetCurrent(ctx, "ag")
			require.NoError(t, err)

			_, err = srv.UpdateAgent(ctxAs(humanClaims("u", tc.roles...)), validUpdate("ag"))
			assert.Equal(t, codes.PermissionDenied, status.Code(err))
			after, err := store.AgentDefinitions().GetCurrent(ctx, "ag")
			require.NoError(t, err)
			assert.Equal(t, before.ID, after.ID)
			hist, err := store.AgentDefinitions().History(ctx, "ag")
			require.NoError(t, err)
			assert.Len(t, hist, 1)
		})
	}
}

func TestUpdateAgent_InvalidArguments(t *testing.T) {
	srv, store, _ := newAgentsServer(t, testAdminRole)
	ctx := context.Background()
	seedServiceTestAgent(t, ctx, store, "ag", nil)
	missing := uuid.NewString()
	both := uuid.NewString()
	cases := map[string]func(r *pb.UpdateAgentRequest){
		"empty agent_id":  func(r *pb.UpdateAgentRequest) { r.AgentId = "" },
		"neither model":   func(r *pb.UpdateAgentRequest) { r.Model = "" },
		"both models":     func(r *pb.UpdateAgentRequest) { r.ModelDefinitionId = &both },
		"missing mdef":    func(r *pb.UpdateAgentRequest) { r.Model = ""; r.ModelDefinitionId = &missing },
		"bad mdef uuid":   func(r *pb.UpdateAgentRequest) { bad := "nope"; r.Model = ""; r.ModelDefinitionId = &bad },
		"zero max_turns":  func(r *pb.UpdateAgentRequest) { r.MaxTurns = 0 },
		"neg max_cost":    func(r *pb.UpdateAgentRequest) { r.MaxCostUsd = -1 },
		"zero iterations": func(r *pb.UpdateAgentRequest) { r.MaxToolIterations = 0 },
		"bad mode":        func(r *pb.UpdateAgentRequest) { r.ToolLoadingMode = "weird" },
		"blank scope":     func(r *pb.UpdateAgentRequest) { r.Scope = "   " },
		"zero idle":       func(r *pb.UpdateAgentRequest) { v := "0s"; r.IdleTimeout = &v },
		"neg idle":        func(r *pb.UpdateAgentRequest) { v := "-5m"; r.IdleTimeout = &v },
		"bad idle":        func(r *pb.UpdateAgentRequest) { v := "soon"; r.IdleTimeout = &v },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			req := validUpdate("ag")
			mutate(req)
			_, err := srv.UpdateAgent(ctxAs(humanClaims("u", testAdminRole)), req)
			assert.Equal(t, codes.InvalidArgument, status.Code(err), "%v", err)
		})
	}
	hist, err := store.AgentDefinitions().History(ctx, "ag")
	require.NoError(t, err)
	assert.Len(t, hist, 1)
}

func TestUpdateAgent_UnknownAgent_NotFound(t *testing.T) {
	srv, _, _ := newAgentsServer(t, testAdminRole)
	_, err := srv.UpdateAgent(ctxAs(humanClaims("u", testAdminRole)), validUpdate("ghost"))
	assert.Equal(t, codes.NotFound, status.Code(err))
}

func TestUpdateAgent_PinnedSessionKeepsOriginalDefinition(t *testing.T) {
	srv, store, _ := newAgentsServer(t, testAdminRole)
	ctx := context.Background()
	seedServiceTestAgent(t, ctx, store, "ag", nil)
	orig, err := store.AgentDefinitions().GetCurrent(ctx, "ag")
	require.NoError(t, err)
	sess := createSession(t, ctx, store, devSubject, session.StatusRunning)
	require.NoError(t, store.AgentDefinitions().AssignToSession(ctx, sess.SessionID, orig.ID))

	_, err = srv.UpdateAgent(ctxAs(humanClaims("u", testAdminRole)), validUpdate("ag"))
	require.NoError(t, err)

	a, err := store.AgentDefinitions().CurrentAssignment(ctx, sess.SessionID)
	require.NoError(t, err)
	assert.Equal(t, orig.ID, a.AgentDefinitionID)
	cur, err := store.AgentDefinitions().GetCurrent(ctx, "ag")
	require.NoError(t, err)
	assert.NotEqual(t, orig.ID, cur.ID)
}

// idle_timeout set on UpdateAgent round-trips through GetAgent, and an unset
// field on a later update clears it.
func TestUpdateAgent_IdleTimeout_SetThenCleared(t *testing.T) {
	srv, store, _ := newAgentsServer(t, testAdminRole)
	ctx := context.Background()
	seedServiceTestAgent(t, ctx, store, "ag", nil)
	admin := ctxAs(humanClaims("u", testAdminRole))

	set := validUpdate("ag")
	v := "2m"
	set.IdleTimeout = &v
	_, err := srv.UpdateAgent(admin, set)
	require.NoError(t, err)
	got, err := srv.GetAgent(admin, &pb.GetAgentRequest{AgentId: "ag"})
	require.NoError(t, err)
	require.NotNil(t, got.GetCurrent().IdleTimeout)
	assert.Equal(t, "2m", got.GetCurrent().GetIdleTimeout())

	_, err = srv.UpdateAgent(admin, validUpdate("ag"))
	require.NoError(t, err)
	got, err = srv.GetAgent(admin, &pb.GetAgentRequest{AgentId: "ag"})
	require.NoError(t, err)
	assert.Nil(t, got.GetCurrent().IdleTimeout)
}

// Web search set on UpdateAgent shows in GetAgent and its history, and an
// update omitting both fields resets them to off and 1.
func TestUpdateAgent_WebSearch_SetThenReset(t *testing.T) {
	srv, store, _ := newAgentsServer(t, testAdminRole)
	ctx := context.Background()
	seedServiceTestAgent(t, ctx, store, "ag", nil)
	admin := ctxAs(humanClaims("u", testAdminRole))

	for _, limit := range []int32{1, 5} {
		set := validUpdate("ag")
		set.WebSearch = true
		set.WebSearchMaxSearches = &limit
		resp, err := srv.UpdateAgent(admin, set)
		require.NoError(t, err)
		assert.True(t, resp.GetCurrent().GetWebSearch())
		assert.Equal(t, limit, resp.GetCurrent().GetWebSearchMaxSearches())
	}

	_, err := srv.UpdateAgent(admin, validUpdate("ag"))
	require.NoError(t, err)
	got, err := srv.GetAgent(admin, &pb.GetAgentRequest{AgentId: "ag", IncludeHistory: true})
	require.NoError(t, err)
	assert.False(t, got.GetCurrent().GetWebSearch())
	assert.Equal(t, int32(1), got.GetCurrent().GetWebSearchMaxSearches())

	require.Len(t, got.GetHistory(), 4)
	last := got.History[2]
	assert.True(t, last.GetWebSearch())
	assert.Equal(t, int32(5), last.GetWebSearchMaxSearches())
}

func TestAgentCodeExecutionAndOffloadMode_RoundTrip(t *testing.T) {
	srv, _, _ := newAgentsServer(t, testAdminRole)
	admin := lifecycleAdmin()
	read := func() *pb.GetAgentResponse {
		got, err := srv.GetAgent(admin, &pb.GetAgentRequest{AgentId: "cx", IncludeHistory: true})
		require.NoError(t, err)
		return got
	}
	check := func(d *pb.AgentDefinition, exec bool, mode string) {
		t.Helper()
		assert.Equal(t, exec, d.GetCodeExecution())
		assert.Equal(t, mode, d.GetToolResultOffloadMode())
	}

	create := lifecycleCreateReq("cx")
	off := "off"
	create.ToolResultOffloadMode = &off
	created, err := srv.CreateAgent(admin, create)
	require.NoError(t, err)
	// Omitting code_execution on create defaults to true.
	check(created.GetCurrent(), true, "off")
	check(read().GetCurrent(), true, "off")
	list, err := srv.ListAgents(admin, &pb.ListAgentsRequest{})
	require.NoError(t, err)
	require.Len(t, list.GetAgents(), 1)
	check(list.GetAgents()[0], true, "off")

	// Omitting both keeps the stored values.
	updated, err := srv.UpdateAgent(admin, validUpdate("cx"))
	require.NoError(t, err)
	check(updated.GetCurrent(), true, "off")
	check(read().GetCurrent(), true, "off")

	// Each is kept independently of the other being set.
	req := validUpdate("cx")
	no := false
	req.CodeExecution = &no
	updated, err = srv.UpdateAgent(admin, req)
	require.NoError(t, err)
	check(updated.GetCurrent(), false, "off")
	req = validUpdate("cx")
	threshold := "threshold"
	req.ToolResultOffloadMode = &threshold
	updated, err = srv.UpdateAgent(admin, req)
	require.NoError(t, err)
	check(updated.GetCurrent(), false, "threshold")

	hist := read().GetHistory()
	require.Len(t, hist, 4)
	check(hist[0], true, "off")
	check(hist[1], true, "off")
	check(hist[2], false, "off")
	check(hist[3], false, "threshold")

	for _, bad := range []string{"", "sometimes"} {
		req := validUpdate("cx")
		req.ToolResultOffloadMode = &bad
		_, err := srv.UpdateAgent(admin, req)
		assert.Equal(t, codes.InvalidArgument, status.Code(err), "%q: %v", bad, err)
		c := lifecycleCreateReq("never")
		c.ToolResultOffloadMode = &bad
		_, err = srv.CreateAgent(admin, c)
		assert.Equal(t, codes.InvalidArgument, status.Code(err), "%q: %v", bad, err)
	}
	assert.Len(t, read().GetHistory(), 4)

	plain, err := srv.CreateAgent(admin, lifecycleCreateReq("plain"))
	require.NoError(t, err)
	check(plain.GetCurrent(), false, "threshold")
}
