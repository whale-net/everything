//go:build integration

// Runs only as //libs/go/auth:auth_integration_test (needs Docker); see
// credential_integration_test.go.
package auth

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/libs/go/dbtest"
)

const boundSchema = `
	CREATE TABLE mcp_bound_credential (
		id           UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
		identity     TEXT        NOT NULL,
		token_hash   TEXT        NOT NULL UNIQUE,
		persona      TEXT        NOT NULL CHECK (persona <> ''),
		resource     TEXT        NOT NULL CHECK (resource <> ''),
		origin       TEXT        NOT NULL,
		name         TEXT,
		created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
		last_used_at TIMESTAMPTZ,
		expires_at   TIMESTAMPTZ,
		revoked_at   TIMESTAMPTZ
	);
	CREATE UNIQUE INDEX mcp_bound_credential_identity_name_live
		ON mcp_bound_credential(identity, name)
		WHERE revoked_at IS NULL AND name IS NOT NULL;
	CREATE TABLE mcp_bound_auth_code (
		code_hash             TEXT        PRIMARY KEY,
		client_id             TEXT        NOT NULL,
		redirect_uri          TEXT        NOT NULL,
		identity              TEXT        NOT NULL,
		code_challenge        TEXT        NOT NULL,
		code_challenge_method TEXT        NOT NULL,
		expires_at            TIMESTAMPTZ NOT NULL,
		created_at            TIMESTAMPTZ NOT NULL DEFAULT NOW(),
		persona               TEXT,
		resource              TEXT        NOT NULL CHECK (resource <> '')
	);
`

func TestPostgresBoundCredentialStore_Contract(t *testing.T) {
	ctx := t.Context()
	db := dbtest.NewPostgres(ctx, t, dbtest.Options{Schema: boundSchema})
	store, err := NewBoundCredentialStore(ctx, BoundStoreConfig{Pool: db.Pool})
	require.NoError(t, err)

	testBoundCredentialContract(t, store, func(id uuid.UUID, at *time.Time) error {
		_, err := db.Pool.Exec(ctx, "UPDATE mcp_bound_credential SET expires_at = $2 WHERE id = $1", id, at)
		return err
	})
}

func TestPostgresBoundAuthCodeStore_Contract(t *testing.T) {
	ctx := t.Context()
	db := dbtest.NewPostgres(ctx, t, dbtest.Options{Schema: boundSchema})
	store, err := NewPostgresBoundAuthCodeStore(ctx, BoundAuthCodeStoreConfig{Pool: db.Pool})
	require.NoError(t, err)
	testBoundAuthCodeContract(t, store)
}

func TestBoundPreflight_NamesTheTable(t *testing.T) {
	ctx := t.Context()
	db := dbtest.NewPostgres(ctx, t, dbtest.Options{Schema: genericCredentialSchema + authCodeSchema})

	_, err := NewBoundCredentialStore(ctx, BoundStoreConfig{Pool: db.Pool})
	assert.ErrorContains(t, err, "mcp_bound_credential")
	_, err = NewPostgresBoundAuthCodeStore(ctx, BoundAuthCodeStoreConfig{Pool: db.Pool})
	assert.ErrorContains(t, err, "mcp_bound_auth_code")

	// The unbound tables lack the resource column, so they are refused too.
	_, err = NewBoundCredentialStore(ctx, BoundStoreConfig{Pool: db.Pool, TableName: "mcp_credential"})
	assert.Error(t, err)
	_, err = NewPostgresBoundAuthCodeStore(ctx, BoundAuthCodeStoreConfig{Pool: db.Pool, TableName: "mcp_auth_code"})
	assert.Error(t, err)

	_, err = NewBoundCredentialStore(ctx, BoundStoreConfig{Pool: db.Pool, TableName: "x; DROP TABLE y"})
	assert.ErrorContains(t, err, "identifier")
	_, err = NewPostgresBoundAuthCodeStore(ctx, BoundAuthCodeStoreConfig{Pool: db.Pool, TableName: "x; DROP TABLE y"})
	assert.ErrorContains(t, err, "identifier")
}

// A server that knows only the unbound stores shares the database during a
// rollout. It must refuse bound tokens and codes, not treat them as unbound.
func TestBoundRowsAreInvisibleToUnboundStores(t *testing.T) {
	ctx := WithPersona(t.Context(), boundTestPersona)
	db := dbtest.NewPostgres(ctx, t, dbtest.Options{Schema: genericCredentialSchema + authCodeSchema + boundSchema})
	bound, err := NewBoundCredentialStore(ctx, BoundStoreConfig{Pool: db.Pool})
	require.NoError(t, err)
	unbound, err := NewCredentialStore(ctx, StoreConfig{Pool: db.Pool})
	require.NoError(t, err)
	boundCodes, err := NewPostgresBoundAuthCodeStore(ctx, BoundAuthCodeStoreConfig{Pool: db.Pool})
	require.NoError(t, err)
	unboundCodes, err := NewPostgresAuthCodeStore(ctx, AuthCodeStoreConfig{Pool: db.Pool})
	require.NoError(t, err)

	boundToken, _, err := bound.MintBound(ctx, "person-1", boundTestResource)
	require.NoError(t, err)
	_, _, err = unbound.Verify(ctx, boundToken)
	assert.Equal(t, ErrInvalidCredential, err)
	creds, err := unbound.List(ctx, "person-1")
	require.NoError(t, err)
	assert.Empty(t, creds)

	unboundToken, _, err := unbound.Mint(ctx, "person-1")
	require.NoError(t, err)
	_, _, err = bound.Verify(ctx, unboundToken, boundTestResource)
	assert.Equal(t, ErrInvalidCredential, err)

	require.NoError(t, boundCodes.Save(ctx, boundTestCode("bound code")))
	_, err = unboundCodes.Consume(ctx, "bound code")
	assert.ErrorIs(t, err, ErrAuthCodeNotFound)
	_, err = boundCodes.Consume(ctx, "bound code")
	assert.NoError(t, err, "the refused attempt must not use the code up")
}

func TestOriginColumn_RoundTrips(t *testing.T) {
	ctx := t.Context()
	db := dbtest.NewPostgres(ctx, t, dbtest.Options{Schema: genericCredentialSchema + `
		ALTER TABLE mcp_credential ADD COLUMN name TEXT;
		ALTER TABLE mcp_credential ADD COLUMN origin TEXT;
	`})
	store, err := NewCredentialStore(ctx, StoreConfig{Pool: db.Pool, NameColumn: "name", OriginColumn: "origin"})
	require.NoError(t, err)

	_, cred, err := store.Mint(withOrigin(ctx, OriginSignIn), "signed-in")
	require.NoError(t, err)
	assert.Equal(t, "sign_in", cred.Origin)

	_, cred, err = store.(NamedCredentialStore).MintNamed(ctx, "named", "deploy")
	require.NoError(t, err)
	assert.Equal(t, "named", cred.Origin)
	assert.Equal(t, "deploy", cred.Name)

	raw, cred, err := store.Mint(ctx, "unknown")
	require.NoError(t, err)
	assert.Empty(t, cred.Origin)
	var isNull bool
	require.NoError(t, db.Pool.QueryRow(ctx, "SELECT origin IS NULL FROM mcp_credential WHERE id = $1", cred.ID).Scan(&isNull))
	assert.True(t, isNull, "an unstated origin must be NULL, not empty")
	_, _, err = store.Verify(ctx, raw)
	assert.NoError(t, err, "a row with no origin must still read back")

	creds, err := store.List(ctx, "signed-in")
	require.NoError(t, err)
	require.Len(t, creds, 1)
	assert.Equal(t, "sign_in", creds[0].Origin)
}

func TestOriginColumn_RejectsUnsafeIdentifier(t *testing.T) {
	ctx := t.Context()
	db := dbtest.NewPostgres(ctx, t, dbtest.Options{Schema: genericCredentialSchema})
	_, err := NewCredentialStore(ctx, StoreConfig{Pool: db.Pool, OriginColumn: "x; DROP TABLE y"})
	assert.ErrorContains(t, err, "OriginColumn")
}

// A RequireExpiry store refuses a bound row with no expiry, without stamping
// last_used_at, and accepts it once an expiry is recorded.
func TestPostgresBoundCredentialStore_RequireExpiryRefusesNoExpiry(t *testing.T) {
	ctx := WithPersona(t.Context(), boundTestPersona)
	db := dbtest.NewPostgres(ctx, t, dbtest.Options{Schema: boundSchema})
	strict, err := NewBoundCredentialStore(ctx, BoundStoreConfig{Pool: db.Pool, RequireExpiry: true})
	require.NoError(t, err)
	lenient, err := NewBoundCredentialStore(ctx, BoundStoreConfig{Pool: db.Pool})
	require.NoError(t, err)

	raw, cred, err := lenient.MintBound(ctx, "person-1", boundTestResource)
	require.NoError(t, err)
	_, _, err = strict.Verify(ctx, raw, boundTestResource)
	assert.ErrorIs(t, err, ErrInvalidCredential)
	var stamped *time.Time
	require.NoError(t, db.Pool.QueryRow(ctx, "SELECT last_used_at FROM mcp_bound_credential WHERE id = $1", cred.ID).Scan(&stamped))
	assert.Nil(t, stamped, "a refused credential is not stamped as used")

	later := time.Now().Add(time.Hour)
	_, err = db.Pool.Exec(ctx, "UPDATE mcp_bound_credential SET expires_at = $2 WHERE id = $1", cred.ID, later)
	require.NoError(t, err)
	_, _, err = strict.Verify(ctx, raw, boundTestResource)
	assert.NoError(t, err)
}
