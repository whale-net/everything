//go:build integration

// Runs only as //krill/migrate/schema:schema_integration_test (needs Docker);
// see schema_integration_test.go.
package schema_test

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"io/fs"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/krill/migrate/schema"
	"github.com/whale-net/everything/libs/go/auth"
	"github.com/whale-net/everything/libs/go/dbtest"
	"github.com/whale-net/everything/libs/go/migrate"
)

const (
	signInMigrationURL    = "https://mcp.example.com/mcp"
	signInMigrationClient = "client-1"
)

// signInMigrationVersion finds the migration by name, so renumbering it needs
// no change here.
func signInMigrationVersion(t *testing.T) uint {
	t.Helper()
	files, err := fs.Glob(schema.Migrations, schema.Dir+"/*_mcp_sign_in.up.sql")
	require.NoError(t, err)
	require.Len(t, files, 1)
	var version uint
	_, err = fmt.Sscanf(files[0], schema.Dir+"/%d_", &version)
	require.NoError(t, err)
	return version
}

func newSignInMigrationDB(t *testing.T) (*dbtest.Postgres, *migrate.Runner) {
	t.Helper()
	db := dbtest.NewPostgres(t.Context(), t, dbtest.Options{})
	sqlDB, err := sql.Open("pgx", db.ConnString)
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	return db, migrate.NewRunner(sqlDB, schema.Migrations, schema.Dir)
}

// TestMigrationMCPSignIn_UpDownUpWithData rolls back past live sign-ins. Their
// access tokens must not outlive the ability to end them, no renewal token may
// become a bearer token, and other credentials must survive. The bound store
// is built before the migration and must work throughout.
func TestMigrationMCPSignIn_UpDownUpWithData(t *testing.T) {
	ctx := auth.WithPersona(t.Context(), "operator")
	db, runner := newSignInMigrationDB(t)
	version := signInMigrationVersion(t)

	require.NoError(t, runner.Migrate(version-1))
	_, err := auth.NewPostgresSignInStore(ctx, auth.SignInStoreConfig{Pool: db.Pool})
	require.ErrorContains(t, err, "mcp_sign_in")
	bound, err := auth.NewBoundCredentialStore(ctx, auth.BoundStoreConfig{Pool: db.Pool})
	require.NoError(t, err)
	unbound, err := auth.NewCredentialStore(ctx, auth.StoreConfig{Pool: db.Pool})
	require.NoError(t, err)

	kept, _, err := bound.MintBound(ctx, "kept", signInMigrationURL)
	require.NoError(t, err)
	boundStoreWorks := func(when string) {
		t.Helper()
		_, _, err := bound.Verify(ctx, kept, signInMigrationURL)
		require.NoError(t, err, when)
		raw, cred, err := bound.MintBound(ctx, when, signInMigrationURL)
		require.NoError(t, err, when)
		_, _, err = bound.Verify(ctx, raw, signInMigrationURL)
		require.NoError(t, err, when)
		require.NoError(t, bound.Revoke(ctx, cred.ID, when))
		_, _, err = bound.Verify(ctx, raw, signInMigrationURL)
		require.Equal(t, auth.ErrInvalidCredential, err, when)
		creds, err := bound.List(ctx, when)
		require.NoError(t, err, when)
		require.Len(t, creds, 1, when)
	}
	boundStoreWorks("before the migration")

	require.NoError(t, runner.Steps(1))
	boundStoreWorks("after the migration")
	signIns, err := auth.NewPostgresSignInStore(ctx, auth.SignInStoreConfig{Pool: db.Pool})
	require.NoError(t, err)
	first, err := signIns.Start(ctx, "signed-in", signInMigrationURL, signInMigrationClient)
	require.NoError(t, err)
	second, err := signIns.Renew(ctx, first.RenewalToken, signInMigrationClient, "")
	require.NoError(t, err)
	pairs := []auth.SignInTokens{first, second}
	for _, pair := range pairs {
		_, _, err := bound.Verify(ctx, pair.AccessToken, signInMigrationURL)
		require.NoError(t, err)
	}

	require.NoError(t, runner.Steps(-1))
	assert.False(t, tableExists(t, ctx, db, "mcp_sign_in"))
	assert.False(t, tableExists(t, ctx, db, "mcp_renewal_token"))
	assert.False(t, columnExists(t, ctx, db, "mcp_bound_credential", "sign_in_id"))
	assert.False(t, hasIndexNamed(t, ctx, db, "mcp_bound_credential", "mcp_bound_credential_identity_name_live"))
	assertGone := func() {
		t.Helper()
		for _, pair := range pairs {
			for _, raw := range []string{pair.AccessToken, pair.RenewalToken} {
				_, _, err := bound.Verify(ctx, raw, signInMigrationURL)
				assert.Equal(t, auth.ErrInvalidCredential, err)
				_, _, err = unbound.Verify(ctx, raw)
				assert.Equal(t, auth.ErrInvalidCredential, err)
			}
		}
	}
	assertGone()
	for _, pair := range pairs {
		sum := sha256.Sum256([]byte(pair.AccessToken))
		var expires, revoked bool
		require.NoError(t, db.Pool.QueryRow(ctx,
			"SELECT expires_at IS NOT NULL, revoked_at IS NOT NULL FROM mcp_bound_credential WHERE token_hash = $1",
			hex.EncodeToString(sum[:])).Scan(&expires, &revoked))
		assert.True(t, expires, "an access token must keep its expiry")
		assert.True(t, revoked, "an access token must not outlive its sign-in")
	}
	boundStoreWorks("after rolling back")

	require.NoError(t, runner.Up())
	latest, err := runner.LatestVersion()
	require.NoError(t, err)
	at, dirty, err := runner.Version()
	require.NoError(t, err)
	assert.False(t, dirty)
	assert.Equal(t, latest, at)
	assertGone()
	boundStoreWorks("after migrating again")
	_, err = signIns.Start(ctx, "signed-in", signInMigrationURL, signInMigrationClient)
	assert.NoError(t, err)
}

func TestMigrationMCPSignIn_SchemaContract(t *testing.T) {
	ctx := t.Context()
	db, runner := newSignInMigrationDB(t)
	require.NoError(t, runner.Migrate(signInMigrationVersion(t)))

	dataType, nullable := nullableColumn(t, ctx, db, "mcp_bound_credential", "sign_in_id")
	assert.Equal(t, "uuid", dataType)
	assert.Equal(t, "YES", nullable)
	def := indexDefinition(t, ctx, db, "mcp_bound_credential_identity_name_live")
	assert.Contains(t, def, "create unique index")
	assert.Contains(t, def, "(identity, name) where ((revoked_at is null) and (name is not null))")

	exec := func(query string, args ...any) error {
		_, err := db.Pool.Exec(ctx, query, args...)
		return err
	}
	named := func(hash, identity string, name *string, revoked bool) error {
		return exec(`INSERT INTO mcp_bound_credential (identity, token_hash, persona, resource, origin, name, revoked_at)
			VALUES ($1, $2, 'operator', $3, 'named', $4, CASE WHEN $5 THEN NOW() END)`,
			identity, hash, signInMigrationURL, name, revoked)
	}
	require.NoError(t, named("n1", "a", ptr("deploy"), false))
	assert.ErrorContains(t, named("n2", "a", ptr("deploy"), false), "mcp_bound_credential_identity_name_live")
	assert.NoError(t, named("n3", "b", ptr("deploy"), false), "another identity may use the name")
	assert.NoError(t, named("n4", "a", ptr("deploy"), true), "a revoked credential holds no name")
	assert.NoError(t, named("n5", "a", nil, false))
	assert.NoError(t, named("n6", "a", nil, false), "unnamed credentials never collide")

	var signIn string
	require.NoError(t, db.Pool.QueryRow(ctx, `INSERT INTO mcp_sign_in (identity, persona, resource, client_id)
		VALUES ('a', 'operator', $1, $2) RETURNING id::text`, signInMigrationURL, signInMigrationClient).Scan(&signIn))
	access := `INSERT INTO mcp_bound_credential (identity, token_hash, persona, resource, origin, sign_in_id, expires_at)
		VALUES ('a', $1, 'operator', $2, 'sign_in', $3::uuid, CASE WHEN $4 THEN NOW() END)`
	assert.NoError(t, exec(access, "s1", signInMigrationURL, signIn, true))
	assert.ErrorContains(t, exec(access, "s2", signInMigrationURL, signIn, false), "mcp_bound_credential_sign_in_expires")
	assert.Error(t, exec("UPDATE mcp_sign_in SET ended_at = NOW()"), "an end needs a reason")
}
