//go:build integration

// Proves model definition create/update/retire: admin gating, validation,
// reference rules, retired visibility and the agent-write/retire race.
package handlers_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/whale-net/everything/whagent_net/api/handlers"
	pb "github.com/whale-net/everything/whagent_net/protos"
	"github.com/whale-net/everything/whagent_net/session"
)

func modelWriteCreate(t *testing.T, srv *handlers.SessionServer, name string) *pb.ModelDefinition {
	t.Helper()
	resp, err := srv.CreateModelDefinition(lifecycleAdmin(), &pb.CreateModelDefinitionRequest{
		Name: name, Model: "vendor/one", Provider: `{"only":["a"],"allow_fallbacks":false}`,
	})
	require.NoError(t, err)
	return resp.GetModelDefinition()
}

func modelWriteAgentReq(agentID, modelDefID string) *pb.CreateAgentRequest {
	req := lifecycleCreateReq(agentID)
	req.Model, req.ModelDefinitionId = "", &modelDefID
	return req
}

func modelWriteRow(t *testing.T, store *session.Store, id string) session.ModelDefinition {
	t.Helper()
	d, err := store.ModelDefinitions().GetByID(context.Background(), uuid.MustParse(id))
	require.NoError(t, err)
	require.NotNil(t, d)
	return *d
}

func modelWriteCount(t *testing.T, store *session.Store) int {
	t.Helper()
	defs, err := store.ModelDefinitions().List(context.Background())
	require.NoError(t, err)
	return len(defs)
}

func TestCreateModelDefinition_UsableByAgentAndRejections(t *testing.T) {
	srv, store, _ := newAgentsServer(t, testAdminRole)
	md := modelWriteCreate(t, srv, "fast")
	assert.False(t, md.GetRetired())
	got, err := srv.GetModelDefinition(ctxAs(humanClaims("u")), &pb.GetModelDefinitionRequest{Id: md.GetId()})
	require.NoError(t, err)
	assert.Equal(t, "vendor/one", got.GetModelDefinition().GetModel())
	assert.JSONEq(t, `{"only":["a"],"allow_fallbacks":false}`, got.GetModelDefinition().GetProvider())
	_, err = srv.CreateAgent(lifecycleAdmin(), modelWriteAgentReq("uses-fast", md.GetId()))
	require.NoError(t, err)

	cases := map[string]struct {
		req  *pb.CreateModelDefinitionRequest
		code codes.Code
	}{
		"duplicate":     {&pb.CreateModelDefinitionRequest{Name: "fast", Model: "m"}, codes.AlreadyExists},
		"no name":       {&pb.CreateModelDefinitionRequest{Name: " ", Model: "m"}, codes.InvalidArgument},
		"no model":      {&pb.CreateModelDefinitionRequest{Name: "n"}, codes.InvalidArgument},
		"unknown field": {&pb.CreateModelDefinitionRequest{Name: "n", Model: "m", Provider: `{"onyl":[]}`}, codes.InvalidArgument},
		"not object":    {&pb.CreateModelDefinitionRequest{Name: "n", Model: "m", Provider: `null`}, codes.InvalidArgument},
		"trailing":      {&pb.CreateModelDefinitionRequest{Name: "n", Model: "m", Provider: `{}{}`}, codes.InvalidArgument},
		"wrong type":    {&pb.CreateModelDefinitionRequest{Name: "n", Model: "m", Provider: `{"only":"a"}`}, codes.InvalidArgument},
	}
	for name, tc := range cases {
		_, err := srv.CreateModelDefinition(lifecycleAdmin(), tc.req)
		assert.Equal(t, tc.code, status.Code(err), "%s: %v", name, err)
	}
	assert.Equal(t, 1, modelWriteCount(t, store))
}

func TestModelDefinitionWrites_NonAdminAndUnsetRole_NoWrite(t *testing.T) {
	for name, tc := range map[string]struct {
		adminRole string
		roles     []string
	}{
		"non-admin":       {testAdminRole, []string{"other"}},
		"admin env unset": {"", []string{testAdminRole, ""}},
	} {
		t.Run(name, func(t *testing.T) {
			srv, store, _ := newAgentsServer(t, tc.adminRole)
			seed := &session.ModelDefinition{Name: "seed", Model: "m"}
			require.NoError(t, store.ModelDefinitions().Create(context.Background(), seed))
			caller := ctxAs(humanClaims("u", tc.roles...))

			_, err := srv.CreateModelDefinition(caller, &pb.CreateModelDefinitionRequest{Name: "x", Model: "m"})
			assert.Equal(t, codes.PermissionDenied, status.Code(err))
			_, err = srv.UpdateModelDefinition(caller, &pb.UpdateModelDefinitionRequest{Id: seed.ID.String(), Model: "m2"})
			assert.Equal(t, codes.PermissionDenied, status.Code(err))
			_, err = srv.RetireModelDefinition(caller, &pb.RetireModelDefinitionRequest{Id: seed.ID.String()})
			assert.Equal(t, codes.PermissionDenied, status.Code(err))

			assert.Equal(t, 1, modelWriteCount(t, store))
			row := modelWriteRow(t, store, seed.ID.String())
			assert.Equal(t, "m", row.Model)
			assert.Nil(t, row.RetiredAt)
		})
	}
}

func TestUpdateModelDefinition_OnlyWhileUnreferenced(t *testing.T) {
	srv, store, _ := newAgentsServer(t, testAdminRole)
	md := modelWriteCreate(t, srv, "upd")

	resp, err := srv.UpdateModelDefinition(lifecycleAdmin(), &pb.UpdateModelDefinitionRequest{Id: md.GetId(), Model: "vendor/two"})
	require.NoError(t, err)
	assert.Equal(t, "vendor/two", resp.GetModelDefinition().GetModel())
	assert.Equal(t, "upd", resp.GetModelDefinition().GetName())
	assert.JSONEq(t, `{}`, resp.GetModelDefinition().GetProvider())

	for name, tc := range map[string]struct {
		req  *pb.UpdateModelDefinitionRequest
		code codes.Code
	}{
		"no model":     {&pb.UpdateModelDefinitionRequest{Id: md.GetId()}, codes.InvalidArgument},
		"bad provider": {&pb.UpdateModelDefinitionRequest{Id: md.GetId(), Model: "m", Provider: "[]"}, codes.InvalidArgument},
		"unknown id":   {&pb.UpdateModelDefinitionRequest{Id: uuid.NewString(), Model: "m"}, codes.NotFound},
		"bad id":       {&pb.UpdateModelDefinitionRequest{Id: "nope", Model: "m"}, codes.InvalidArgument},
	} {
		_, err := srv.UpdateModelDefinition(lifecycleAdmin(), tc.req)
		assert.Equal(t, tc.code, status.Code(err), "%s: %v", name, err)
	}
	assert.Equal(t, "vendor/two", modelWriteRow(t, store, md.GetId()).Model)

	// A closed agent row still counts as a reference.
	_, err = srv.CreateAgent(lifecycleAdmin(), modelWriteAgentReq("once", md.GetId()))
	require.NoError(t, err)
	lifecycleRetire(t, srv, "once")
	_, err = srv.UpdateModelDefinition(lifecycleAdmin(), &pb.UpdateModelDefinitionRequest{Id: md.GetId(), Model: "vendor/three"})
	assert.Equal(t, codes.FailedPrecondition, status.Code(err))
	assert.Contains(t, status.Convert(err).Message(), "referenced")
	assert.Equal(t, "vendor/two", modelWriteRow(t, store, md.GetId()).Model)
}

func TestRetireModelDefinition_InUseThenRetiredVisibility(t *testing.T) {
	srv, store, _ := newAgentsServer(t, testAdminRole)
	user := ctxAs(humanClaims("u"))
	md := modelWriteCreate(t, srv, "ret")
	for _, id := range []string{"z-user", "a-user"} {
		_, err := srv.CreateAgent(lifecycleAdmin(), modelWriteAgentReq(id, md.GetId()))
		require.NoError(t, err)
	}
	retire := &pb.RetireModelDefinitionRequest{Id: md.GetId()}

	_, err := srv.RetireModelDefinition(lifecycleAdmin(), retire)
	assert.Equal(t, codes.FailedPrecondition, status.Code(err))
	assert.Contains(t, status.Convert(err).Message(), "a-user, z-user")
	assert.Nil(t, modelWriteRow(t, store, md.GetId()).RetiredAt)

	lifecycleRetire(t, srv, "a-user")
	lifecycleRetire(t, srv, "z-user")
	resp, err := srv.RetireModelDefinition(lifecycleAdmin(), retire)
	require.NoError(t, err)
	assert.True(t, resp.GetModelDefinition().GetRetired())

	for name, req := range map[string]*pb.RetireModelDefinitionRequest{"again": retire, "unknown": {Id: uuid.NewString()}} {
		_, err := srv.RetireModelDefinition(lifecycleAdmin(), req)
		assert.Equal(t, codes.NotFound, status.Code(err), "%s: %v", name, err)
	}
	_, err = srv.UpdateModelDefinition(lifecycleAdmin(), &pb.UpdateModelDefinitionRequest{Id: md.GetId(), Model: "m"})
	assert.Equal(t, codes.NotFound, status.Code(err))
	_, err = srv.CreateModelDefinition(lifecycleAdmin(), &pb.CreateModelDefinitionRequest{Name: "ret", Model: "m"})
	assert.Equal(t, codes.AlreadyExists, status.Code(err), "retired names stay taken")

	get := &pb.GetModelDefinitionRequest{Id: md.GetId()}
	_, err = srv.GetModelDefinition(user, get)
	assert.Equal(t, codes.NotFound, status.Code(err))
	got, err := srv.GetModelDefinition(lifecycleAdmin(), get)
	require.NoError(t, err)
	assert.True(t, got.GetModelDefinition().GetRetired())
	for name, tc := range map[string]struct {
		ctx     context.Context
		include bool
		want    int
	}{
		"user default":  {user, false, 0},
		"user include":  {user, true, 0},
		"admin default": {lifecycleAdmin(), false, 0},
		"admin include": {lifecycleAdmin(), true, 1},
	} {
		list, err := srv.ListModelDefinitions(tc.ctx, &pb.ListModelDefinitionsRequest{IncludeRetired: tc.include})
		require.NoError(t, err)
		assert.Len(t, list.GetModelDefinitions(), tc.want, name)
	}

	// Neither a create nor an update may choose it, and neither writes.
	_, err = srv.CreateAgent(lifecycleAdmin(), modelWriteAgentReq("late", md.GetId()))
	assert.Equal(t, codes.InvalidArgument, status.Code(err))
	assert.Zero(t, lifecycleHistoryLen(t, store, "late"))
	_, err = srv.CreateAgent(lifecycleAdmin(), lifecycleCreateReq("plain"))
	require.NoError(t, err)
	upd := validUpdate("plain")
	id := md.GetId()
	upd.Model, upd.ModelDefinitionId = "", &id
	_, err = srv.UpdateAgent(lifecycleAdmin(), upd)
	assert.Equal(t, codes.InvalidArgument, status.Code(err))
	assert.Equal(t, 1, lifecycleHistoryLen(t, store, "plain"))
}

// An agent write that races a retire waits on the model row lock and then
// sees the retirement, even though its earlier validation passed.
func TestModelDefinitionRetire_RacingAgentWrites_Rejected(t *testing.T) {
	_, store, db := newAgentsServer(t, testAdminRole)
	ctx := context.Background()
	md := &session.ModelDefinition{Name: "race", Model: "m"}
	require.NoError(t, store.ModelDefinitions().Create(ctx, md))
	plain := "m"
	require.NoError(t, store.AgentDefinitions().Create(ctx, &session.AgentDefinition{AgentID: "old", Model: &plain, MaxTurns: 1, MaxCostUSD: 1}))

	tx, err := db.Pool.Begin(ctx)
	require.NoError(t, err)
	defer tx.Rollback(ctx)
	_, err = tx.Exec(ctx, `SELECT 1 FROM model_definition WHERE id = $1 FOR UPDATE`, md.ID)
	require.NoError(t, err)
	_, err = tx.Exec(ctx, `UPDATE model_definition SET retired_at = NOW() WHERE id = $1`, md.ID)
	require.NoError(t, err)

	def := func(agentID string) *session.AgentDefinition {
		return &session.AgentDefinition{AgentID: agentID, ModelDefinitionID: &md.ID, MaxTurns: 1, MaxCostUSD: 1}
	}
	created, superseded := make(chan error, 1), make(chan error, 1)
	go func() { created <- store.AgentDefinitions().Create(ctx, def("new")) }()
	go func() {
		_, err := store.AgentDefinitions().Supersede(ctx, "old", def("old"))
		superseded <- err
	}()
	time.Sleep(time.Second)
	assert.Empty(t, created, "create must wait for the retiring transaction")
	assert.Empty(t, superseded, "supersede must wait for the retiring transaction")
	require.NoError(t, tx.Commit(ctx))

	assert.ErrorIs(t, <-created, session.ErrModelDefinitionRetired)
	assert.ErrorIs(t, <-superseded, session.ErrModelDefinitionRetired)
	assert.Zero(t, lifecycleHistoryLen(t, store, "new"))
	assert.Equal(t, 1, lifecycleHistoryLen(t, store, "old"))
}
