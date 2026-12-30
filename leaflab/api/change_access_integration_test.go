//go:build integration

package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/whale-net/everything/leaflab/apitoken"
)

// A token's change access is read from the database on every call, so a
// withdrawal refuses the very next write while reads keep working.
func TestChangeAccess_RealStore_WithdrawalRefusesNextWrite(t *testing.T) {
	ctx := context.Background()
	store, err := apitoken.NewStore(ctx, newLeafLabTestPool(t))
	require.NoError(t, err)
	interceptor := selectiveUnaryInterceptor(nil, store)

	const owner = "change-access-owner"
	writable, writableCred, err := store.MintTokensPage(ctx, owner, "writable", true)
	require.NoError(t, err)
	readOnly, _, err := store.MintTokensPage(ctx, owner, "read-only", false)
	require.NoError(t, err)
	notebook, _, err := store.MintNamed(ctx, owner, "notebook")
	require.NoError(t, err)

	call := func(raw, method string) (bool, error) {
		reached := false
		_, err := interceptor(metadata.NewIncomingContext(ctx, metadata.Pairs("authorization", "Bearer "+raw)), nil,
			&grpc.UnaryServerInfo{FullMethod: "/leaflab.api.v1.LeafLabAPI/" + method},
			func(context.Context, any) (any, error) { reached = true; return nil, nil })
		return reached, err
	}
	writes := []string{"PushDeviceConfig", "QueueDevOffer", "RequestDevUpload"}
	assertRefused := func(raw, method string) {
		t.Helper()
		reached, err := call(raw, method)
		assert.Equal(t, codes.PermissionDenied, status.Code(err), method)
		assert.ErrorContains(t, err, "change access", method)
		assert.False(t, reached, method)
	}

	for _, method := range writes {
		reached, err := call(writable, method)
		require.NoError(t, err, method)
		assert.True(t, reached, method)
		assertRefused(readOnly, method)
		assertRefused(notebook, method)
	}

	require.NoError(t, store.WithdrawChangeAccess(ctx, writableCred.ID, owner))
	for _, method := range writes {
		assertRefused(writable, method)
	}
	reached, err := call(writable, "ListBoards")
	require.NoError(t, err)
	assert.True(t, reached)
}
