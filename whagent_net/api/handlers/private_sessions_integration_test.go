//go:build integration

// Coverage for the private_sessions opt-in (FR 147a868c, whagent-net side):
// a private session is readable only by its on_behalf_of subject or by the
// subject that started it while calling from an allowlisted client. Everyone
// else -- including admins -- gets NOT_FOUND and no content, and read-only
// listings/reports omit the session. The restriction is snapshotted on the
// session at start and inherited by derived sessions.
package handlers_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/whale-net/everything/libs/go/dbtest"
	"github.com/whale-net/everything/libs/go/migrate"
	"github.com/whale-net/everything/whagent_net/api/handlers"
	"github.com/whale-net/everything/whagent_net/migrate/schema"
	pb "github.com/whale-net/everything/whagent_net/protos"
	"github.com/whale-net/everything/whagent_net/session"
)

func newPrivateSessionsTestServer(t *testing.T, allowedClientIDs ...string) (*handlers.SessionServer, *session.Store, *fakeTemporalClient) {
	t.Helper()
	ctx := context.Background()
	db := dbtest.NewPostgres(ctx, t, dbtest.Options{})
	sqlDB, err := sql.Open("pgx", db.ConnString)
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })

	runner := migrate.NewRunner(sqlDB, schema.Migrations, schema.Dir)
	require.NoError(t, runner.Up())

	store := session.New(db.Pool, nil)
	temporal := &fakeTemporalClient{}
	srv := handlers.NewSessionServer(ctx, store, testIssuer, temporal, "test-task-queue", nil, nil, allowedClientIDs)
	srv.SetAgentAdminRole(testAdminRole)
	return srv, store, temporal
}

func createPrivateTestSession(t *testing.T, ctx context.Context, store *session.Store, pinned bool) *session.Session {
	t.Helper()
	sess := &session.Session{
		SessionID:       uuid.New(),
		Subject:         fcmServiceSubject,
		OnBehalfOf:      delegatedUserSubject,
		AgentID:         "private-agent",
		Model:           "test-model",
		Status:          session.StatusRunning,
		PrivateSessions: true,
	}
	if pinned {
		text := "private pinned context payload"
		sess.PinnedContext = &text
	}
	require.NoError(t, store.Sessions().Create(ctx, sess))
	_, err := store.Transcript().Append(ctx, sess.SessionID, 1, "user_message", json.RawMessage(`{"text":"private transcript payload"}`))
	require.NoError(t, err)
	return sess
}

func privateOwnerCtx() context.Context { return delegatedUserClaims() }
func privateStarterCtx() context.Context {
	return fcmServiceClaims(fcmClientID)
}
func privateStarterUnallowlistedCtx() context.Context { return fcmServiceClaims("not-allowlisted") }
func privateStrangerCtx() context.Context             { return ctxAs(humanClaims("stranger-user")) }
func privateAdminCtx() context.Context {
	return ctxAs(humanClaims("admin-user", testAdminRole))
}

type privateSessionCaller struct {
	name string
	ctx  context.Context
	ok   bool
}

func privateSessionCallers() []privateSessionCaller {
	return []privateSessionCaller{
		{"owner on_behalf_of subject", privateOwnerCtx(), true},
		{"allowlisted delegating client", privateStarterCtx(), true},
		{"unallowlisted starter", privateStarterUnallowlistedCtx(), false},
		{"stranger", privateStrangerCtx(), false},
		{"agent admin", privateAdminCtx(), false},
	}
}

func TestPrivateSession_GetSession_PerCallerAndPinnedContext(t *testing.T) {
	srv, store, _ := newPrivateSessionsTestServer(t, fcmClientID)
	sess := createPrivateTestSession(t, context.Background(), store, true)

	for _, tc := range privateSessionCallers() {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := srv.GetSession(tc.ctx, &pb.GetSessionRequest{
				SessionId:            sess.SessionID.String(),
				IncludePinnedContext: true,
			})
			if tc.ok {
				require.NoError(t, err)
				require.Equal(t, sess.SessionID.String(), resp.GetSession().GetSessionId())
				require.Equal(t, "private pinned context payload", resp.GetPinnedContext())
			} else {
				require.Error(t, err)
				assert.Equal(t, codes.NotFound, status.Code(err))
				assert.Nil(t, resp)
			}
		})
	}
}

func TestPrivateSession_ReadTranscript_PerCaller(t *testing.T) {
	srv, store, _ := newPrivateSessionsTestServer(t, fcmClientID)
	sess := createPrivateTestSession(t, context.Background(), store, false)

	for _, tc := range privateSessionCallers() {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := srv.ReadTranscript(tc.ctx, &pb.ReadTranscriptRequest{SessionId: sess.SessionID.String()})
			if tc.ok {
				require.NoError(t, err)
				require.NotEmpty(t, resp.GetEvents())
			} else {
				require.Error(t, err)
				assert.Equal(t, codes.NotFound, status.Code(err))
				assert.Nil(t, resp)
			}
		})
	}
}

func TestPrivateSession_GetSessionUsage_PerCaller(t *testing.T) {
	srv, store, _ := newPrivateSessionsTestServer(t, fcmClientID)
	sess := createPrivateTestSession(t, context.Background(), store, false)

	for _, tc := range privateSessionCallers() {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := srv.GetSessionUsage(tc.ctx, &pb.GetSessionUsageRequest{SessionId: sess.SessionID.String()})
			if tc.ok {
				require.NoError(t, err)
				require.NotNil(t, resp.GetUsage())
			} else {
				require.Error(t, err)
				assert.Equal(t, codes.NotFound, status.Code(err))
				assert.Nil(t, resp)
			}
		})
	}
}

func TestPrivateSession_GetContext_PerCaller(t *testing.T) {
	srv, store, _ := newPrivateSessionsTestServer(t, fcmClientID)
	ctx := context.Background()
	sess := createPrivateTestSession(t, ctx, store, false)
	srv.SetContextStore(session.NewCachingContextStore(store.Context(), session.NewContextCache(session.DefaultContextCacheConfig())))
	rec, err := store.Context().PutRecord(ctx, session.PutContextRecordInput{
		SessionID: sess.SessionID,
		Kind:      "turn",
		Payload:   []byte("private context payload"),
	})
	require.NoError(t, err)

	for _, tc := range privateSessionCallers() {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := srv.GetContext(tc.ctx, &pb.GetContextRequest{
				SessionId: sess.SessionID.String(),
				Lookup: &pb.GetContextRequest_ExplicitIds{
					ExplicitIds: &pb.ContextIDList{Ids: []string{rec.ID.String()}},
				},
			})
			if tc.ok {
				require.NoError(t, err)
				require.Len(t, resp.GetRecords(), 1)
				assert.Equal(t, rec.ID.String(), resp.GetRecords()[0].GetId())
			} else {
				require.Error(t, err)
				assert.Equal(t, codes.NotFound, status.Code(err))
				assert.Nil(t, resp)
			}
		})
	}
}

type privateSessionsStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (s *privateSessionsStream) Context() context.Context { return s.ctx }
func (s *privateSessionsStream) Send(*pb.TranscriptEvent) error {
	return nil
}

func TestPrivateSession_StreamEvents_PerCaller(t *testing.T) {
	srv, store, _ := newPrivateSessionsTestServer(t, fcmClientID)
	sess := createPrivateTestSession(t, context.Background(), store, false)

	for _, tc := range privateSessionCallers() {
		t.Run(tc.name, func(t *testing.T) {
			err := srv.StreamEvents(&pb.StreamEventsRequest{SessionId: sess.SessionID.String()}, &privateSessionsStream{ctx: tc.ctx})
			require.Error(t, err)
			if tc.ok {
				assert.Equal(t, codes.Unavailable, status.Code(err), "authorized callers reach the events-consumer check")
			} else {
				assert.Equal(t, codes.NotFound, status.Code(err))
			}
		})
	}
}

func TestPrivateSession_SendTurnAndStopSession_PerCallerAndNoSignalForDenied(t *testing.T) {
	srv, store, temporal := newPrivateSessionsTestServer(t, fcmClientID)
	sess := createPrivateTestSession(t, context.Background(), store, false)
	id := sess.SessionID.String()

	for _, tc := range privateSessionCallers() {
		if tc.ok {
			continue
		}
		t.Run(tc.name, func(t *testing.T) {
			_, err := srv.SendTurn(tc.ctx, &pb.SendTurnRequest{SessionId: id, Input: "must not send"})
			require.Error(t, err)
			assert.Equal(t, codes.NotFound, status.Code(err))

			_, err = srv.StopSession(tc.ctx, &pb.StopSessionRequest{SessionId: id})
			require.Error(t, err)
			assert.Equal(t, codes.NotFound, status.Code(err))
		})
	}
	require.Empty(t, temporal.signalsSnapshot(), "denied SendTurn/StopSession must send nothing")

	_, err := srv.SendTurn(privateStarterCtx(), &pb.SendTurnRequest{SessionId: id, Input: "ok"})
	require.NoError(t, err)
	_, err = srv.StopSession(privateStarterCtx(), &pb.StopSessionRequest{SessionId: id})
	require.NoError(t, err)
	assert.Len(t, temporal.signalsSnapshot(), 2, "the allowlisted delegating client may still control the session")
}

func TestPrivateSession_ListSessionsDashboardAndUsageReport_Authorization(t *testing.T) {
	srv, store, _ := newPrivateSessionsTestServer(t, fcmClientID)
	ctx := context.Background()
	privateSess := createPrivateTestSession(t, ctx, store, false)
	publicSess := createSessionWithSubjects(t, ctx, store, otherSubject, otherSubject, session.StatusRunning)

	def := &session.AgentDefinition{
		AgentID:           "private-report-agent",
		Model:             strPtr2("test-model"),
		ToolSet:           []session.ToolServerRef{},
		MaxTurns:          100,
		MaxCostUSD:        1.0,
		PrivateSessions:   true,
	}
	require.NoError(t, store.AgentDefinitions().Upsert(ctx, def))
	require.NoError(t, store.AgentDefinitions().AssignToSession(ctx, privateSess.SessionID, def.ID))
	require.NoError(t, store.AgentDefinitions().AssignToSession(ctx, publicSess.SessionID, def.ID))
	require.NoError(t, store.Usage().RecordTurn(ctx, session.TurnUsage{SessionID: privateSess.SessionID, Turn: 1, Model: "test-model", CostUSD: 0.50}))
	require.NoError(t, store.Usage().RecordTurn(ctx, session.TurnUsage{SessionID: publicSess.SessionID, Turn: 1, Model: "test-model", CostUSD: 0.25}))

	containsSession := func(resp *pb.ListSessionsResponse, id string) bool {
		for _, s := range resp.GetSessions() {
			if s.GetSessionId() == id {
				return true
			}
		}
		return false
	}

	for _, tc := range []privateSessionCaller{
		{"owner", privateOwnerCtx(), true},
		{"allowlisted delegating client", privateStarterCtx(), true},
		{"stranger", privateStrangerCtx(), false},
		{"agent admin", privateAdminCtx(), false},
	} {
		t.Run("list/"+tc.name, func(t *testing.T) {
			resp, err := srv.ListSessions(tc.ctx, &pb.ListSessionsRequest{})
			require.NoError(t, err)
			assert.True(t, containsSession(resp, publicSess.SessionID.String()))
			assert.Equal(t, tc.ok, containsSession(resp, privateSess.SessionID.String()))
		})
	}

	ownerDash, err := srv.GetDashboardSummary(privateOwnerCtx(), &pb.GetDashboardSummaryRequest{})
	require.NoError(t, err)
	ownerTraffic := dashTraffic(ownerDash, "private-report-agent")
	require.NotNil(t, ownerTraffic)
	assert.EqualValues(t, 2, ownerTraffic.SessionsToday)
	assert.EqualValues(t, 2, ownerTraffic.TurnsToday)
	assert.InDelta(t, 0.75, ownerDash.GetTotalCostUsdToday(), 1e-9)

	strangerDash, err := srv.GetDashboardSummary(privateStrangerCtx(), &pb.GetDashboardSummaryRequest{})
	require.NoError(t, err)
	strangerTraffic := dashTraffic(strangerDash, "private-report-agent")
	require.NotNil(t, strangerTraffic)
	assert.EqualValues(t, 1, strangerTraffic.SessionsToday)
	assert.EqualValues(t, 1, strangerTraffic.TurnsToday)
	assert.InDelta(t, 0.25, strangerDash.GetTotalCostUsdToday(), 1e-9)

	adminDash, err := srv.GetDashboardSummary(privateAdminCtx(), &pb.GetDashboardSummaryRequest{})
	require.NoError(t, err)
	adminTraffic := dashTraffic(adminDash, "private-report-agent")
	require.NotNil(t, adminTraffic)
	assert.EqualValues(t, 1, adminTraffic.SessionsToday)
	assert.InDelta(t, 0.25, adminDash.GetTotalCostUsdToday(), 1e-9)

	ownerReport, err := srv.GetUsageReport(privateOwnerCtx(), &pb.GetUsageReportRequest{Period: pb.UsagePeriod_USAGE_PERIOD_ALL_TIME})
	require.NoError(t, err)
	assert.Equal(t, int64(2), ownerReport.GetTotal().GetTurns())
	assert.InDelta(t, 0.75, ownerReport.GetTotal().GetCostUsd(), 1e-9)

	strangerReport, err := srv.GetUsageReport(privateStrangerCtx(), &pb.GetUsageReportRequest{Period: pb.UsagePeriod_USAGE_PERIOD_ALL_TIME})
	require.NoError(t, err)
	assert.Equal(t, int64(1), strangerReport.GetTotal().GetTurns())
	assert.InDelta(t, 0.25, strangerReport.GetTotal().GetCostUsd(), 1e-9)
}

func dashTraffic(resp *pb.GetDashboardSummaryResponse, agentID string) *pb.AgentTraffic {
	for _, a := range resp.GetAgents() {
		if a.GetAgentId() == agentID {
			return a
		}
	}
	return nil
}

func TestPrivateSession_SnapshotAndAgentFieldPreservation(t *testing.T) {
	srv, store, _ := newPrivateSessionsTestServer(t, fcmClientID)
	ctx := context.Background()
	admin := privateAdminCtx()

	create := &pb.CreateAgentRequest{
		AgentId:               "private-agent",
		Model:                 "test-model",
		ToolSet:               `[]`,
		MaxTurns:              100,
		MaxCostUsd:            1.0,
		MaxToolIterations:     10,
		ToolLoadingMode:       "bulk",
		PrivateSessions:       proto.Bool(true),
	}
	created, err := srv.CreateAgent(admin, create)
	require.NoError(t, err)
	assert.True(t, created.GetCurrent().GetPrivateSessions())

	started, err := srv.StartSession(privateStarterCtx(), &pb.StartSessionRequest{
		AgentId:    "private-agent",
		OnBehalfOf: subjectToTestProto(delegatedUserSubject),
	})
	require.NoError(t, err)
	privateID := started.GetSession().GetSessionId()
	stored, err := store.Sessions().GetByID(ctx, mustUUID(t, privateID))
	require.NoError(t, err)
	require.True(t, stored.PrivateSessions, "the restriction must be snapshotted on the session at start")

	updateWithoutField := &pb.UpdateAgentRequest{
		AgentId:               "private-agent",
		Model:                 "test-model-v2",
		ToolSet:               `[]`,
		MaxTurns:              100,
		MaxCostUsd:            1.0,
		MaxToolIterations:     10,
		ToolLoadingMode:       "bulk",
	}
	updated, err := srv.UpdateAgent(admin, updateWithoutField)
	require.NoError(t, err)
	assert.True(t, updated.GetCurrent().GetPrivateSessions(), "an UpdateAgent omitting private_sessions must not silently unrestrict")

	_, err = srv.GetSession(privateStrangerCtx(), &pb.GetSessionRequest{SessionId: privateID})
	require.Error(t, err)
	assert.Equal(t, codes.NotFound, status.Code(err), "the existing session stays private after a definition update")

	updateExplicitFalse := proto.Clone(updateWithoutField).(*pb.UpdateAgentRequest)
	updateExplicitFalse.PrivateSessions = proto.Bool(false)
	updatedFalse, err := srv.UpdateAgent(admin, updateExplicitFalse)
	require.NoError(t, err)
	assert.False(t, updatedFalse.GetCurrent().GetPrivateSessions())

	_, err = srv.GetSession(privateStrangerCtx(), &pb.GetSessionRequest{SessionId: privateID})
	require.Error(t, err)
	assert.Equal(t, codes.NotFound, status.Code(err), "the restriction is fixed on the session at start and survives an explicit definition change")

	newSession, err := srv.StartSession(privateStarterCtx(), &pb.StartSessionRequest{
		AgentId:    "private-agent",
		OnBehalfOf: subjectToTestProto(delegatedUserSubject),
	})
	require.NoError(t, err)
	_, err = srv.GetSession(privateStrangerCtx(), &pb.GetSessionRequest{SessionId: newSession.GetSession().GetSessionId()})
	require.NoError(t, err, "a session started after the definition is unrestricted follows the old read-any-session rule")
}

func TestPrivateSession_ChildInheritsParentRestriction(t *testing.T) {
	srv, store, _ := newPrivateSessionsTestServer(t, fcmClientID)
	ctx := context.Background()
	parent := createPrivateTestSession(t, ctx, store, false)

	child := &session.Session{
		SessionID:       uuid.New(),
		Subject:         delegatedUserSubject,
		OnBehalfOf:      delegatedUserSubject,
		ParentSessionID: &parent.SessionID,
		AgentID:         "private-agent",
		Model:           "test-model",
		Status:          session.StatusRunning,
		PrivateSessions: false,
	}
	require.NoError(t, store.Sessions().Create(ctx, child))
	_, err := store.Transcript().Append(ctx, child.SessionID, 1, "user_message", json.RawMessage(`{"text":"child payload"}`))
	require.NoError(t, err)

	grandchild := &session.Session{
		SessionID:       uuid.New(),
		Subject:         delegatedUserSubject,
		OnBehalfOf:      delegatedUserSubject,
		ParentSessionID: &child.SessionID,
		AgentID:         "private-agent",
		Model:           "test-model",
		Status:          session.StatusRunning,
		PrivateSessions: false,
	}
	require.NoError(t, store.Sessions().Create(ctx, grandchild))

	_, err = srv.GetSession(privateOwnerCtx(), &pb.GetSessionRequest{SessionId: child.SessionID.String()})
	require.NoError(t, err, "the parent's on_behalf_of subject may read the child")
	_, err = srv.GetSession(privateStrangerCtx(), &pb.GetSessionRequest{SessionId: child.SessionID.String()})
	require.Error(t, err)
	assert.Equal(t, codes.NotFound, status.Code(err))

	_, err = srv.ReadTranscript(privateStrangerCtx(), &pb.ReadTranscriptRequest{SessionId: child.SessionID.String()})
	require.Error(t, err)
	assert.Equal(t, codes.NotFound, status.Code(err))

	_, err = srv.GetSession(privateStrangerCtx(), &pb.GetSessionRequest{SessionId: grandchild.SessionID.String()})
	require.Error(t, err)
	assert.Equal(t, codes.NotFound, status.Code(err))

	list, err := srv.ListSessions(privateStrangerCtx(), &pb.ListSessionsRequest{})
	require.NoError(t, err)
	for _, s := range list.GetSessions() {
		assert.NotEqual(t, parent.SessionID.String(), s.GetSessionId())
		assert.NotEqual(t, child.SessionID.String(), s.GetSessionId())
		assert.NotEqual(t, grandchild.SessionID.String(), s.GetSessionId())
	}
}
