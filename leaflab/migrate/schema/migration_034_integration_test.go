//go:build integration

package schema_test

import (
	"context"
	"database/sql"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/leaflab/migrate/schema"
	"github.com/whale-net/everything/libs/go/dbtest"
	"github.com/whale-net/everything/libs/go/migrate"
)

// TestChangeAccessUpgradeMigration verifies that upgrading from 032 leaves
// every existing credential read-only and removes every stored grant.
func TestChangeAccessUpgradeMigration(t *testing.T) {
	ctx := context.Background()
	pg := dbtest.NewPostgres(ctx, t, dbtest.Options{Image: timescaleImage})
	db, err := sql.Open("pgx", pg.ConnString)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	runner := migrate.NewRunner(db, schema.Migrations, schema.Dir)
	require.NoError(t, runner.Migrate(32))

	// Includes a token already used to write, and each origin an existing row can have.
	_, err = db.Exec(`
		INSERT INTO leaflab_api_token (identity, token_hash, name, origin, last_used_at)
		VALUES ('owner', 'h-used', 'dev-ota', 'named', NOW()),
		       ('owner', 'h-agent', 'agent', 'sign_in', NOW()),
		       ('owner', 'h-self', 'self', 'self_serve', NULL),
		       ('owner', 'h-null', 'old', NULL, NULL)`)
	require.NoError(t, err)
	_, err = db.Exec(`
		INSERT INTO grpcauth_delegated_grant (subject, grant_key, token_material, status)
		VALUES ('owner', 'mcp', '\x00', 'active'),
		       ('other', 'mcp', '\x00', 'needs_reauth')`)
	require.NoError(t, err)

	latest, err := runner.LatestVersion()
	require.NoError(t, err)
	require.NoError(t, runner.Migrate(latest))

	var tokens, writable, grants int
	require.NoError(t, db.QueryRow(`
		SELECT COUNT(*), COUNT(*) FILTER (WHERE change_access) FROM leaflab_api_token`).Scan(&tokens, &writable))
	assert.Equal(t, 4, tokens, "existing tokens are kept")
	assert.Zero(t, writable, "existing tokens are read-only")
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM grpcauth_delegated_grant`).Scan(&grants))
	assert.Zero(t, grants, "grants from before the separate login client are deleted")
}
