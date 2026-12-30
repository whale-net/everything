//go:build integration

// Proves CreateAgent/RetireAgent and retired-agent reads: admin gating, id
// reuse, validation, and that sessions started before retirement carry on.
package handlers_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/whale-net/everything/whagent_net/api/handlers"
	pb "github.com/whale-net/everything/whagent_net/protos"
	"github.com/whale-net/everything/whagent_net/session"
)

func lifecycleCreateReq(agentID string) *pb.CreateAgentRequest {
	return &pb.CreateAgentRequest{
		AgentId: agentID, Model: "model-v1", ToolSet: `[{"server_url":"https://mcp.example.com/x"}]`,
		MaxTurns: 9, MaxCostUsd: 3.5, MaxToolIterations: 6, ToolLoadingMode: "search",
		Scope: "sc", SystemPrompt: "be nice",
	}
}

func lifecycleAdmin() context.Context { return ctxAs(humanClaims("u", testAdminRole)) }

func lifecycleHistoryLen(t *testing.T, store *session.Store, agentID string) int {
	t.Helper()
	hist, err := store.AgentDefinitions().History(context.Background(), agentID)
	require.NoError(t, err)
	return len(hist)
}

func lifecycleRetire(t *testing.T, srv *handlers.SessionServer, agentID string) {
	t.Helper()
	resp, err := srv.RetireAgent(lifecycleAdmin(), &pb.RetireAgentRequest{AgentId: agentID})
	require.NoError(t, err)
	assert.True(t, resp.GetDefinition().GetRetired())
	assert.NotNil(t, resp.GetDefinition().GetValidTo())
}

func TestCreateAgent_EveryField_StartsSession(t *testing.T) {
	srv, _, _ := newAgentsServer(t, testAdminRole)
	req := lifecycleCreateReq("new")
	role, idle, limit := "r", "2m", int32(3)
	req.RequiredRole, req.IdleTimeout, req.WebSearch, req.WebSearchMaxSearches = &role, &idle, true, &limit

	_, err := srv.CreateAgent(lifecycleAdmin(), req)
	require.NoError(t, err)
	got, err := srv.GetAgent(lifecycleAdmin(), &pb.GetAgentRequest{AgentId: "new"})
	require.NoError(t, err)
	c := got.GetCurrent()
	assert.Equal(t, "model-v1", c.GetModel())
	assert.Equal(t, int32(9), c.GetMaxTurns())
	assert.Equal(t, 3.5, c.GetMaxCostUsd())
	assert.Equal(t, int32(6), c.GetMaxToolIterations())
	assert.Equal(t, "search", c.GetToolLoadingMode())
	assert.Equal(t, "sc", c.GetScope())
	assert.Equal(t, "be nice", c.GetSystemPrompt())
	assert.Equal(t, "r", c.GetRequiredRole())
	assert.Equal(t, "2m", c.GetIdleTimeout())
	assert.True(t, c.GetWebSearch())
	assert.Equal(t, int32(3), c.GetWebSearchMaxSearches())
	assert.Contains(t, c.GetToolSet(), "mcp.example.com/x")
	assert.False(t, c.GetRetired())

	_, err = srv.StartSession(ctxAs(humanClaims("u", "r")), &pb.StartSessionRequest{AgentId: "new"})
	assert.NoError(t, err)
}

// A create request must carry every definition field an update does.
func TestCreateAgentRequest_FieldsMatchUpdate(t *testing.T) {
	create := (&pb.CreateAgentRequest{}).ProtoReflect().Descriptor().Fields()
	update := (&pb.UpdateAgentRequest{}).ProtoReflect().Descriptor().Fields()
	require.Equal(t, update.Len(), create.Len())
	for i := range update.Len() {
		f := create.ByName(update.Get(i).Name())
		require.NotNil(t, f, "%s", update.Get(i).Name())
		assert.Equal(t, update.Get(i).Kind(), f.Kind())
	}
}

func TestCreateAgent_UsedID_AlreadyExists_NoWrite(t *testing.T) {
	srv, store, _ := newAgentsServer(t, testAdminRole)
	ctx := context.Background()
	seedServiceTestAgent(t, ctx, store, "live", nil)
	seedServiceTestAgent(t, ctx, store, "gone", nil)
	lifecycleRetire(t, srv, "gone")

	for _, id := range []string{"live", "gone"} {
		_, err := srv.CreateAgent(lifecycleAdmin(), lifecycleCreateReq(id))
		assert.Equal(t, codes.AlreadyExists, status.Code(err), "%s: %v", id, err)
		assert.Equal(t, 1, lifecycleHistoryLen(t, store, id))
	}
}

func TestCreateAgent_Invalid_NoWrite(t *testing.T) {
	srv, store, _ := newAgentsServer(t, testAdminRole)
	missing := uuid.NewString()
	cases := map[string]func(r *pb.CreateAgentRequest){
		"neither model":     func(r *pb.CreateAgentRequest) { r.Model = "" },
		"missing mdef":      func(r *pb.CreateAgentRequest) { r.Model = ""; r.ModelDefinitionId = &missing },
		"zero max_turns":    func(r *pb.CreateAgentRequest) { r.MaxTurns = 0 },
		"zero cost":         func(r *pb.CreateAgentRequest) { r.MaxCostUsd = 0 },
		"cost over ceiling": func(r *pb.CreateAgentRequest) { r.MaxCostUsd = 1e9 },
		"zero iterations":   func(r *pb.CreateAgentRequest) { r.MaxToolIterations = 0 },
		"bad mode":          func(r *pb.CreateAgentRequest) { r.ToolLoadingMode = "weird" },
		"blank scope":       func(r *pb.CreateAgentRequest) { r.Scope = "  " },
		"bad tool_set":      func(r *pb.CreateAgentRequest) { r.ToolSet = `[{}]` },
		"bad idle":          func(r *pb.CreateAgentRequest) { v := "soon"; r.IdleTimeout = &v },
		"bad search limit":  func(r *pb.CreateAgentRequest) { v := int32(6); r.WebSearchMaxSearches = &v },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			req := lifecycleCreateReq("bad")
			mutate(req)
			_, err := srv.CreateAgent(lifecycleAdmin(), req)
			assert.Equal(t, codes.InvalidArgument, status.Code(err), "%v", err)
			assert.Zero(t, lifecycleHistoryLen(t, store, "bad"))
		})
	}
	empty := lifecycleCreateReq("")
	_, err := srv.CreateAgent(lifecycleAdmin(), empty)
	assert.Equal(t, codes.InvalidArgument, status.Code(err))
}

func TestAgentDefinitionWrites_NonAdminAndUnsetRole_NoWrite(t *testing.T) {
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
			caller := ctxAs(humanClaims("u", tc.roles...))

			_, err := srv.CreateAgent(caller, lifecycleCreateReq("other"))
			assert.Equal(t, codes.PermissionDenied, status.Code(err))
			_, err = srv.UpdateAgent(caller, validUpdate("ag"))
			assert.Equal(t, codes.PermissionDenied, status.Code(err))
			_, err = srv.RetireAgent(caller, &pb.RetireAgentRequest{AgentId: "ag"})
			assert.Equal(t, codes.PermissionDenied, status.Code(err))

			assert.Zero(t, lifecycleHistoryLen(t, store, "other"))
			assert.Equal(t, 1, lifecycleHistoryLen(t, store, "ag"))
			cur, err := store.AgentDefinitions().GetCurrent(ctx, "ag")
			require.NoError(t, err)
			assert.NotNil(t, cur)
		})
	}
}

func TestRetiredAgent_RejectionsAndReads(t *testing.T) {
	srv, store, _ := newAgentsServer(t, testAdminRole)
	ctx := context.Background()
	for _, id := range []string{"a-gone", "b-live"} {
		seedServiceTestAgent(t, ctx, store, id, nil)
	}
	_, err := srv.UpdateAgent(lifecycleAdmin(), validUpdate("a-gone"))
	require.NoError(t, err)
	lifecycleRetire(t, srv, "a-gone")

	for _, id := range []string{"a-gone", "never"} {
		_, err = srv.RetireAgent(lifecycleAdmin(), &pb.RetireAgentRequest{AgentId: id})
		assert.Equal(t, codes.NotFound, status.Code(err), "retire %s: %v", id, err)
		_, err = srv.UpdateAgent(lifecycleAdmin(), validUpdate(id))
		assert.Equal(t, codes.NotFound, status.Code(err), "update %s: %v", id, err)
	}
	assert.Equal(t, 2, lifecycleHistoryLen(t, store, "a-gone"))

	user := ctxAs(humanClaims("u"))
	list, err := srv.ListAgents(user, &pb.ListAgentsRequest{})
	require.NoError(t, err)
	require.Len(t, list.GetAgents(), 1)
	assert.Equal(t, "b-live", list.Agents[0].GetAgentId())
	_, err = srv.ListAgents(user, &pb.ListAgentsRequest{IncludeRetired: true})
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	_, err = srv.GetAgent(user, &pb.GetAgentRequest{AgentId: "a-gone"})
	assert.Equal(t, codes.NotFound, status.Code(err))
	_, err = srv.StartSession(user, &pb.StartSessionRequest{AgentId: "a-gone"})
	assert.Equal(t, codes.NotFound, status.Code(err))

	list, err = srv.ListAgents(lifecycleAdmin(), &pb.ListAgentsRequest{IncludeRetired: true})
	require.NoError(t, err)
	require.Len(t, list.GetAgents(), 2)
	assert.Equal(t, "a-gone", list.Agents[0].GetAgentId())
	assert.True(t, list.Agents[0].GetRetired())
	assert.Equal(t, "model-v2", list.Agents[0].GetModel(), "latest definition")
	assert.False(t, list.Agents[1].GetRetired())

	got, err := srv.GetAgent(lifecycleAdmin(), &pb.GetAgentRequest{AgentId: "a-gone", IncludeHistory: true})
	require.NoError(t, err)
	assert.True(t, got.GetCurrent().GetRetired())
	assert.Equal(t, "model-v2", got.GetCurrent().GetModel())
	assert.Len(t, got.GetHistory(), 2)
	_, err = srv.GetAgent(lifecycleAdmin(), &pb.GetAgentRequest{AgentId: "never"})
	assert.Equal(t, codes.NotFound, status.Code(err))
}

func TestRetireAgent_EarlierSessionCarriesOn(t *testing.T) {
	srv, store, _ := newAgentsServer(t, testAdminRole)
	ctx := context.Background()
	seedServiceTestAgent(t, ctx, store, "ag", nil)
	orig, err := store.AgentDefinitions().GetCurrent(ctx, "ag")
	require.NoError(t, err)
	user := ctxAs(humanClaims("u"))
	started, err := srv.StartSession(user, &pb.StartSessionRequest{AgentId: "ag"})
	require.NoError(t, err)
	id := started.GetSession().GetSessionId()

	lifecycleRetire(t, srv, "ag")

	_, err = srv.SendTurn(user, &pb.SendTurnRequest{SessionId: id, Input: "again"})
	require.NoError(t, err)
	a, err := store.AgentDefinitions().CurrentAssignment(ctx, mustUUID(t, id))
	require.NoError(t, err)
	assert.Equal(t, orig.ID, a.AgentDefinitionID)
	def, err := store.AgentDefinitions().GetByID(ctx, a.AgentDefinitionID)
	require.NoError(t, err)
	assert.Equal(t, orig.Model, def.Model)
	assert.Equal(t, orig.ToolSet, def.ToolSet)
	assert.Equal(t, orig.MaxTurns, def.MaxTurns)
	assert.Equal(t, orig.WebSearch, def.WebSearch)

	_, err = srv.GetSession(user, &pb.GetSessionRequest{SessionId: id})
	require.NoError(t, err)
	_, err = srv.StopSession(user, &pb.StopSessionRequest{SessionId: id})
	require.NoError(t, err)
}
