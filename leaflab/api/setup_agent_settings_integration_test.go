//go:build integration

package main

import (
	"context"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/libs/go/grpcauth"
)

func TestSetupAgentChanges_DefaultOffAndPerUserRoundTrip(t *testing.T) {
	ctx := context.Background()
	repo, pool := newTestRepository(t)

	var nullable, columnDefault string
	require.NoError(t, pool.QueryRow(ctx, `
		SELECT is_nullable, COALESCE(column_default, '')
		FROM information_schema.columns
		WHERE table_name = 'leaflab_user' AND column_name = 'setup_agent_changes_enabled'
	`).Scan(&nullable, &columnDefault))
	assert.Equal(t, "NO", nullable)
	assert.Equal(t, "false", columnDefault, "existing rows get the off default from the migration")

	aliceID := seedLeafLabUser(t, pool, "setup-int-alice")
	bobID := seedLeafLabUser(t, pool, "setup-int-bob")

	got, err := repo.GetSetupAgentChangesEnabled(ctx, aliceID)
	require.NoError(t, err)
	assert.False(t, got, "new users default off")

	srv := NewLeafLabAPIServer(repo, nil, slog.Default())
	aliceCtx := grpcauth.ContextWithClaims(ctx, &grpcauth.Claims{Subject: "setup-int-alice"})
	bobCtx := grpcauth.ContextWithClaims(ctx, &grpcauth.Claims{Subject: "setup-int-bob"})

	resp, err := srv.GetSetupAgentSettings(aliceCtx, &pb.GetSetupAgentSettingsRequest{})
	require.NoError(t, err)
	assert.False(t, resp.GetSetupAgentChangesEnabled())

	setResp, err := srv.SetSetupAgentChanges(aliceCtx, &pb.SetSetupAgentChangesRequest{Enabled: true})
	require.NoError(t, err)
	assert.True(t, setResp.GetSetupAgentChangesEnabled())

	allowed, err := srv.setupAgentChangesAllowed(ctx, aliceID)
	require.NoError(t, err)
	assert.True(t, allowed)

	got, err = repo.GetSetupAgentChangesEnabled(ctx, bobID)
	require.NoError(t, err)
	assert.False(t, got, "another user's setting stays off")

	bobResp, err := srv.GetSetupAgentSettings(bobCtx, &pb.GetSetupAgentSettingsRequest{})
	require.NoError(t, err)
	assert.False(t, bobResp.GetSetupAgentChangesEnabled())

	_, err = srv.SetSetupAgentChanges(aliceCtx, &pb.SetSetupAgentChangesRequest{Enabled: false})
	require.NoError(t, err)
	allowed, err = srv.setupAgentChangesAllowed(ctx, aliceID)
	require.NoError(t, err)
	assert.False(t, allowed, "the helper reads the database value on every call")
}
