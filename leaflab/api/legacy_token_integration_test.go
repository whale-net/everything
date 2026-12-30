//go:build integration

package main

import (
	"context"
	"database/sql"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/whale-net/everything/leaflab/apitoken"
	"github.com/whale-net/everything/leaflab/migrate/schema"
	"github.com/whale-net/everything/libs/go/dbtest"
	"github.com/whale-net/everything/libs/go/migrate"
)

// A token that could push configuration before change access existed is
// refused with a reason after the upgrade, while its reads keep working.
func TestLegacyToken_RefusedAfterUpgrade(t *testing.T) {
	ctx := context.Background()
	pg := dbtest.NewPostgres(ctx, t, dbtest.Options{Image: leaflabTimescaleImage})
	db, err := sql.Open("pgx", pg.ConnString)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	runner := migrate.NewRunner(db, schema.Migrations, schema.Dir)
	require.NoError(t, runner.Migrate(32))

	store, err := apitoken.NewStore(ctx, pg.Pool)
	require.NoError(t, err)
	raw, _, err := store.MintNamed(ctx, "legacy-owner", "dev-ota")
	require.NoError(t, err)

	latest, err := runner.LatestVersion()
	require.NoError(t, err)
	require.NoError(t, runner.Migrate(latest))

	interceptor := selectiveUnaryInterceptor(nil, store)
	call := func(method string) (bool, error) {
		reached := false
		_, err := interceptor(metadata.NewIncomingContext(ctx, metadata.Pairs("authorization", "Bearer "+raw)), nil,
			&grpc.UnaryServerInfo{FullMethod: "/leaflab.api.v1.LeafLabAPI/" + method},
			func(context.Context, any) (any, error) { reached = true; return nil, nil })
		return reached, err
	}

	reached, err := call("PushDeviceConfig")
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	assert.ErrorContains(t, err, noChangeAccessMsg)
	assert.False(t, reached)

	reached, err = call("ListBoards")
	require.NoError(t, err)
	assert.True(t, reached)
}
