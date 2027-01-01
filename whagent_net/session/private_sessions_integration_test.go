//go:build integration

package session_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/google/uuid"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/libs/go/dbtest"
	"github.com/whale-net/everything/libs/go/migrate"
	"github.com/whale-net/everything/whagent_net/migrate/schema"
	"github.com/whale-net/everything/whagent_net/session"
)

var (
	privateOwner   = session.Subject{Iss: "https://issuer.example.com", Sub: "owner-user", Kind: session.SubjectKindHuman}
	privateStarter = session.Subject{Iss: "https://issuer.example.com", Sub: "starter-client", Kind: session.SubjectKindService}
	privateOther   = session.Subject{Iss: "https://issuer.example.com", Sub: "other-user", Kind: session.SubjectKindHuman}
)

func newPrivateSessionRow(t *testing.T, ctx context.Context, s *session.Store, subject, onBehalfOf session.Subject, private bool, parent *uuid.UUID) *session.Session {
	t.Helper()
	sess := newTestSession()
	sess.Subject = subject
	sess.OnBehalfOf = onBehalfOf
	sess.PrivateSessions = private
	sess.ParentSessionID = parent
	require.NoError(t, s.Sessions().Create(ctx, sess))
	return sess
}

func TestSessionVisibility_Allows(t *testing.T) {
	privateSess := &session.Session{Subject: privateStarter, OnBehalfOf: privateOwner, PrivateSessions: true}
	publicSess := &session.Session{Subject: privateOwner, OnBehalfOf: privateOwner}

	assert.True(t, session.SessionVisibility{Caller: privateOther}.Allows(publicSess))
	assert.True(t, session.SessionVisibility{Caller: privateOwner}.Allows(privateSess))
	assert.True(t, session.SessionVisibility{Caller: privateStarter, Allowlisted: true}.Allows(privateSess))
	assert.False(t, session.SessionVisibility{Caller: privateStarter}.Allows(privateSess), "the starter without an allowlisted client must not read a private session")
	assert.False(t, session.SessionVisibility{Caller: privateOther, Allowlisted: true}.Allows(privateSess), "an allowlisted client id must not grant a caller who is neither owner nor starter")
	assert.False(t, session.SessionVisibility{Allowlisted: true}.Allows(privateSess), "an empty caller must fail closed")
}

func TestSessionStore_List_VisibilityOmitsPrivateAndDerivedSessions(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)

	public := newPrivateSessionRow(t, ctx, s, privateOther, privateOther, false, nil)
	private := newPrivateSessionRow(t, ctx, s, privateStarter, privateOwner, true, nil)
	child := newPrivateSessionRow(t, ctx, s, privateOwner, privateOwner, false, &private.SessionID)
	grandchild := newPrivateSessionRow(t, ctx, s, privateOwner, privateOwner, false, &child.SessionID)

	ids := func(list []*session.Session) map[uuid.UUID]bool {
		out := map[uuid.UUID]bool{}
		for _, sess := range list {
			out[sess.SessionID] = true
		}
		return out
	}
	maxPage := session.SessionPage{PageSize: 100}

	ownerVis := session.SessionVisibility{Caller: privateOwner}
	ownerList, _, err := s.Sessions().List(ctx, session.SessionFilter{Visibility: &ownerVis}, maxPage)
	require.NoError(t, err)
	assert.Len(t, ownerList, 4, "the on_behalf_of subject sees the private session and its descendants")

	starterAllowed := session.SessionVisibility{Caller: privateStarter, Allowlisted: true}
	allowedList, _, err := s.Sessions().List(ctx, session.SessionFilter{Visibility: &starterAllowed}, maxPage)
	require.NoError(t, err)
	assert.Len(t, allowedList, 4, "the allowlisted starting subject sees the private session and its descendants")

	starterDenied := session.SessionVisibility{Caller: privateStarter}
	deniedList, _, err := s.Sessions().List(ctx, session.SessionFilter{Visibility: &starterDenied}, maxPage)
	require.NoError(t, err)
	deniedIDs := ids(deniedList)
	assert.True(t, deniedIDs[public.SessionID])
	assert.False(t, deniedIDs[private.SessionID])
	assert.False(t, deniedIDs[child.SessionID], "a child of a private session must be omitted for a caller who cannot read the parent")
	assert.False(t, deniedIDs[grandchild.SessionID], "a derived session must inherit the parent restriction")

	strangerVis := session.SessionVisibility{Caller: privateOther}
	strangerList, _, err := s.Sessions().List(ctx, session.SessionFilter{Visibility: &strangerVis}, maxPage)
	require.NoError(t, err)
	strangerIDs := ids(strangerList)
	assert.True(t, strangerIDs[public.SessionID])
	assert.False(t, strangerIDs[private.SessionID])
	assert.False(t, strangerIDs[child.SessionID])
	assert.False(t, strangerIDs[grandchild.SessionID])
}

func TestSessionStore_DashboardAndUsageReport_VisibilityOmitsUnreadablePrivateSessions(t *testing.T) {
	ctx := context.Background()
	s, db := newStore(t)

	public := createTestSessionAt(t, ctx, s, db, time.Date(2026, 3, 15, 10, 0, 0, 0, time.UTC), func(sess *session.Session) {
		sess.Subject = privateOther
		sess.OnBehalfOf = privateOther
	})
	private := createTestSessionAt(t, ctx, s, db, time.Date(2026, 3, 15, 11, 0, 0, 0, time.UTC), func(sess *session.Session) {
		sess.Subject = privateStarter
		sess.OnBehalfOf = privateOwner
		sess.PrivateSessions = true
	})

	def := upsertAgent(t, ctx, s, "dash-agent")
	require.NoError(t, s.AgentDefinitions().AssignToSession(ctx, public.SessionID, def.ID))
	require.NoError(t, s.AgentDefinitions().AssignToSession(ctx, private.SessionID, def.ID))

	require.NoError(t, s.Usage().RecordTurn(ctx, session.TurnUsage{SessionID: public.SessionID, Turn: 1, Model: "m", CostUSD: 0.25}))
	require.NoError(t, s.Usage().RecordTurn(ctx, session.TurnUsage{SessionID: private.SessionID, Turn: 1, Model: "m", CostUSD: 0.50}))
	_, err := db.Pool.Exec(ctx, `UPDATE turn_usage SET created_at = $3::timestamptz WHERE session_id = $1 AND turn = $2`, public.SessionID, 1, dashDay+"T10:01:00Z")
	require.NoError(t, err)
	_, err = db.Pool.Exec(ctx, `UPDATE turn_usage SET created_at = $3::timestamptz WHERE session_id = $1 AND turn = $2`, private.SessionID, 1, dashDay+"T11:01:00Z")
	require.NoError(t, err)

	ownerVis := session.SessionVisibility{Caller: privateOwner}
	ownerDash, err := s.GetDashboardSummaryFor(ctx, dashDay, ownerVis)
	require.NoError(t, err)
	ownerTraffic, ok := trafficFor(ownerDash, "dash-agent")
	require.True(t, ok)
	assert.EqualValues(t, 2, ownerTraffic.SessionsToday)
	assert.EqualValues(t, 2, ownerTraffic.TurnsToday)
	assert.InDelta(t, 0.75, ownerDash.TotalCostUSDToday, 1e-9)

	strangerVis := session.SessionVisibility{Caller: privateOther}
	strangerDash, err := s.GetDashboardSummaryFor(ctx, dashDay, strangerVis)
	require.NoError(t, err)
	strangerTraffic, ok := trafficFor(strangerDash, "dash-agent")
	require.True(t, ok)
	assert.EqualValues(t, 1, strangerTraffic.SessionsToday)
	assert.EqualValues(t, 1, strangerTraffic.TurnsToday)
	assert.InDelta(t, 0.25, strangerDash.TotalCostUSDToday, 1e-9)

	ownerRep, err := s.Usage().UsageReport(ctx, session.UsageReportQuery{Period: session.UsagePeriodAllTime, Visibility: &ownerVis})
	require.NoError(t, err)
	assert.Equal(t, int64(2), ownerRep.Total.Turns)
	assert.InDelta(t, 0.75, ownerRep.Total.CostUSD, 1e-9)

	strangerRep, err := s.Usage().UsageReport(ctx, session.UsageReportQuery{Period: session.UsagePeriodAllTime, Visibility: &strangerVis})
	require.NoError(t, err)
	assert.Equal(t, int64(1), strangerRep.Total.Turns)
	assert.InDelta(t, 0.25, strangerRep.Total.CostUSD, 1e-9)
}

func TestMigration031_PrivateSessions_UpDownUp(t *testing.T) {
	ctx := context.Background()
	const privateSessionsMigration = 31

	db := dbtest.NewPostgres(ctx, t, dbtest.Options{})
	sqlDB, err := sql.Open("pgx", db.ConnString)
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })

	runner := migrate.NewRunner(sqlDB, schema.Migrations, schema.Dir)
	latest, err := runner.LatestVersion()
	require.NoError(t, err)
	require.GreaterOrEqual(t, latest, uint(privateSessionsMigration))

	require.NoError(t, runner.Migrate(privateSessionsMigration-1))

	columnExists := func(table, column string) bool {
		var exists bool
		require.NoError(t, sqlDB.QueryRowContext(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM information_schema.columns
				WHERE table_schema = 'public' AND table_name = $1 AND column_name = $2
			)
		`, table, column).Scan(&exists))
		return exists
	}
	assert.False(t, columnExists("agent_definition", "private_sessions"))
	assert.False(t, columnExists("sessions", "private_sessions"))

	require.NoError(t, runner.Migrate(privateSessionsMigration))
	assert.True(t, columnExists("agent_definition", "private_sessions"))
	assert.True(t, columnExists("sessions", "private_sessions"))

	s := session.New(db.Pool, nil)
	def := newTestAgentDefinition("private-agent")
	def.PrivateSessions = true
	require.NoError(t, s.AgentDefinitions().Upsert(ctx, def))
	got, err := s.AgentDefinitions().GetCurrent(ctx, "private-agent")
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.True(t, got.PrivateSessions)

	kept, err := s.AgentDefinitions().Supersede(ctx, "private-agent", &session.AgentDefinition{
		AgentID:  "private-agent",
		Model:    strPtr("test-model-v2"),
		ToolSet:  []session.ToolServerRef{},
		MaxTurns: 100,
	}, session.PreservePrivateSessions())
	require.NoError(t, err)
	assert.True(t, kept.PrivateSessions, "an update that preserves private_sessions must not silently unrestrict the agent")

	require.NoError(t, runner.Migrate(privateSessionsMigration-1))
	assert.False(t, columnExists("agent_definition", "private_sessions"))
	assert.False(t, columnExists("sessions", "private_sessions"))

	require.NoError(t, runner.Migrate(privateSessionsMigration))
	assert.True(t, columnExists("agent_definition", "private_sessions"))
	assert.True(t, columnExists("sessions", "private_sessions"))
}
