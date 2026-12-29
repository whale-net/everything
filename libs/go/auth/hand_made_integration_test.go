//go:build integration

// Runs only as //libs/go/auth:auth_integration_test (needs Docker); see
// credential_integration_test.go.
package auth

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/libs/go/dbtest"
)

func TestPostgresHandMadeCredential_Contract(t *testing.T) {
	ctx := t.Context()
	db := dbtest.NewPostgres(ctx, t, dbtest.Options{Schema: boundSchema})
	store, err := NewBoundCredentialStore(ctx, BoundStoreConfig{Pool: db.Pool})
	require.NoError(t, err)

	testHandMadeCredentialContract(t, store, func(id uuid.UUID, at *time.Time) error {
		_, err := db.Pool.Exec(ctx, "UPDATE mcp_bound_credential SET expires_at = $2 WHERE id = $1", id, at)
		return err
	})
}

func TestPostgresHandMadeToken_PresentedAsRenewalIssuesNothing(t *testing.T) {
	testHandMadeTokenAsRenewal(t, newPgSignIns(t).signInHarness)
}
