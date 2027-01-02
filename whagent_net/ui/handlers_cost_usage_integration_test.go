//go:build integration

package main

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/libs/go/dbtest"
	"github.com/whale-net/everything/libs/go/migrate"
	"github.com/whale-net/everything/whagent_net/api/handlers"
	"github.com/whale-net/everything/whagent_net/migrate/schema"
	"github.com/whale-net/everything/whagent_net/session"
)

func TestCostPage_CountsResponsesOfUncommittedTurnsOnce(t *testing.T) {
	ctx := context.Background()
	db := dbtest.NewPostgres(ctx, t, dbtest.Options{})
	sqlDB, err := sql.Open("pgx", db.ConnString)
	require.NoError(t, err)
	defer sqlDB.Close()
	require.NoError(t, migrate.NewRunner(sqlDB, schema.Migrations, schema.Dir).Up())
	store := session.New(db.Pool, nil)
	subject := session.Subject{Iss: "https://example.test", Sub: "cost-reader", Kind: session.SubjectKindHuman}
	model := "usage-test-model"
	capKind := session.CapKindCost
	errorCategory := session.ErrorCategoryNonRetryable
	for _, tc := range []struct {
		status session.Status
		reason *session.TerminalReason
		costs  []float64
	}{
		{session.StatusStopped, nil, []float64{0.01, 0.02}},
		{session.StatusFailed, &session.TerminalReason{ErrorCategory: &errorCategory}, []float64{0.04, 0.05}},
		{session.StatusCapped, &session.TerminalReason{CapKind: &capKind}, []float64{0.06, 0.07}},
	} {
		def := &session.AgentDefinition{AgentID: "cost-" + string(tc.status), Model: &model}
		require.NoError(t, store.AgentDefinitions().Upsert(ctx, def))
		sess := &session.Session{SessionID: uuid.New(), AgentID: def.AgentID, Model: model, Status: session.StatusRunning, Subject: subject, OnBehalfOf: subject}
		require.NoError(t, store.Sessions().Create(ctx, sess))
		require.NoError(t, store.AgentDefinitions().AssignToSession(ctx, sess.SessionID, def.ID))
		for _, cost := range tc.costs {
			call := session.ModelCallUsage{CallID: uuid.New(), SessionID: sess.SessionID, Turn: 1, Model: model, CostUSD: cost, WebSearchRequests: 1}
			require.NoError(t, store.Usage().RecordModelCall(ctx, call))
			require.NoError(t, store.Usage().RecordModelCall(ctx, call)) // retry must not add another charge
		}
		require.NoError(t, store.Sessions().UpdateStatus(ctx, sess.SessionID, tc.status, tc.reason))
	}

	api := handlers.NewSessionServer(ctx, store, subject.Iss, nil, "", nil, nil, nil)
	api.SetSpeechStore(store.Speech())
	app := &App{auth: devModeAuthenticator(t), session: newBufconnUISessionClient(t, api)}
	w := httptest.NewRecorder()
	app.auth.RequireAuthFunc(app.auth.WithAccessToken(app.handleCost))(w, httptest.NewRequest(http.MethodGet, "/cost?period=all&agent=1", nil))
	require.Equal(t, http.StatusOK, w.Code)
	for _, cost := range []string{"$0.0300", "$0.0900", "$0.1300", "$0.2500"} {
		require.Equal(t, 1, strings.Count(w.Body.String(), cost), "group or grand total %s must render once", cost)
	}
}
