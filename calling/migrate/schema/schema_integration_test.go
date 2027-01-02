//go:build integration

// Proves calling's migrations apply to real Postgres, roll back to an empty
// schema, and re-apply. Needs a Docker daemon. Run it with:
//
//	bazel test //calling/migrate/schema:schema_integration_test --test_output=all
package schema_test

import (
	"context"
	"database/sql"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/calling/migrate/schema"
	"github.com/whale-net/everything/libs/go/dbtest"
	"github.com/whale-net/everything/libs/go/migrate"
)

func uiSessionsTableExists(t *testing.T, ctx context.Context, db *dbtest.Postgres) bool {
	t.Helper()
	var exists bool
	require.NoError(t, db.Pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_schema = 'public' AND table_name = 'ui_sessions')
	`).Scan(&exists))
	return exists
}

func TestMigrationsApplyRollBackAndReapply(t *testing.T) {
	ctx := context.Background()
	db := dbtest.NewPostgres(ctx, t, dbtest.Options{})

	sqlDB, err := sql.Open("pgx", db.ConnString)
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })

	runner := migrate.NewRunner(sqlDB, schema.Migrations, schema.Dir)
	latest, err := runner.LatestVersion()
	require.NoError(t, err)
	require.NotZero(t, latest, "expected at least one embedded migration")

	require.NoError(t, runner.Up(), "apply every migration")
	version, dirty, err := runner.Version()
	require.NoError(t, err)
	assert.False(t, dirty)
	assert.Equal(t, latest, version)
	assert.True(t, uiSessionsTableExists(t, ctx, db), "Up() must create ui_sessions")

	require.NoError(t, runner.Down(), "roll back every migration")
	assert.False(t, uiSessionsTableExists(t, ctx, db), "Down() must drop ui_sessions")

	require.NoError(t, runner.Up(), "re-apply after rollback")
	assert.True(t, uiSessionsTableExists(t, ctx, db), "re-applied Up() must create ui_sessions")
}

// TestUISessionsAcceptHtmxauthSessionRow proves the migrated ui_sessions table
// takes the insert and read that libs/go/htmxauth/db_session.go issues.
func TestUISessionsAcceptHtmxauthSessionRow(t *testing.T) {
	ctx := context.Background()
	db := dbtest.NewPostgres(ctx, t, dbtest.Options{})

	sqlDB, err := sql.Open("pgx", db.ConnString)
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })

	runner := migrate.NewRunner(sqlDB, schema.Migrations, schema.Dir)
	require.NoError(t, runner.Up(), "apply every migration")

	_, err = db.Pool.Exec(ctx, `
		INSERT INTO ui_sessions
			(session_id, user_info, access_token, refresh_token, token_expires_at, expires_at)
		VALUES ($1, '{"sub":"operator-1"}', 'access-1', 'refresh-ciphertext-1',
			NOW() + INTERVAL '5 minutes', NOW() + INTERVAL '1 hour')
	`, "session-test-1")
	require.NoError(t, err, "insert a session row with htmxauth's columns")

	var userInfo string
	require.NoError(t, db.Pool.QueryRow(ctx, `
		SELECT user_info::text FROM ui_sessions WHERE session_id = $1 AND expires_at > NOW()
	`, "session-test-1").Scan(&userInfo))
	assert.JSONEq(t, `{"sub":"operator-1"}`, userInfo)
}
