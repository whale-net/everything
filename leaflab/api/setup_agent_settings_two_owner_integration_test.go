//go:build integration

package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"

	pb "github.com/whale-net/everything/leaflab/api/proto"
)

func init() {
	twoOwnerCases["GetSetupAgentSettings"] = twoOwnerSetupAgentSettingsRead
	twoOwnerCases["SetSetupAgentChanges"] = twoOwnerSetupAgentChangesWrite
}

func twoOwnerSetupAgentSetting(t *testing.T, f *twoOwnerFixture, caller twoOwnerCaller) bool {
	t.Helper()
	resp, err := f.client.GetSetupAgentSettings(f.as(caller), &pb.GetSetupAgentSettingsRequest{})
	require.NoError(t, err)
	return resp.GetSetupAgentChangesEnabled()
}

func twoOwnerSetupAgentSettingsRead(t *testing.T, f *twoOwnerFixture) {
	_, err := f.client.SetSetupAgentChanges(f.as(f.ownerA), &pb.SetSetupAgentChangesRequest{Enabled: true})
	require.NoError(t, err)

	assert.True(t, twoOwnerSetupAgentSetting(t, f, f.ownerA), "ownerA reads its own setting")
	assert.False(t, twoOwnerSetupAgentSetting(t, f, f.ownerB), "ownerB must not see ownerA's setting")
	assert.False(t, twoOwnerSetupAgentSetting(t, f, f.admin), "admin reads only its own setting")
	assert.False(t, twoOwnerSetupAgentSetting(t, f, f.noRow), "a signed-in caller with no row reads off")
	assert.True(t, twoOwnerSetupAgentSetting(t, f, f.grantA), "grant sign-in reads ownerA's own setting")

	for _, c := range twoOwnerCurrentCredentials(f) {
		_, err := f.client.GetSetupAgentSettings(f.as(c.caller), &pb.GetSetupAgentSettingsRequest{})
		requireTwoOwnerCurrentRefused(t, c.name, err)
	}
}

func twoOwnerSetupAgentChangesWrite(t *testing.T, f *twoOwnerFixture) {
	set := func(c twoOwnerCaller, enabled bool) func(context.Context) error {
		return func(ctx context.Context) error {
			_, err := f.client.SetSetupAgentChanges(f.as(c), &pb.SetSetupAgentChangesRequest{Enabled: enabled})
			return err
		}
	}

	// Self only; tokens, agents, grant sign-ins and callers with no row are refused.
	twoOwnerBoardWriteRefused(t, f, "noRow", f.noRow, codes.PermissionDenied, set(f.noRow, true))
	twoOwnerBoardWriteRefused(t, f, "grantA", f.grantA, codes.PermissionDenied, set(f.grantA, true))
	twoOwnerBoardWriteRefused(t, f, "tokenRead", f.tokenReadA, codes.PermissionDenied, set(f.tokenReadA, true))
	twoOwnerBoardWriteRefused(t, f, "tokenChange", f.tokenChangeA, codes.PermissionDenied, set(f.tokenChangeA, true))
	twoOwnerBoardWriteRefused(t, f, "agentA", f.agentA, codes.PermissionDenied, set(f.agentA, true))

	twoOwnerBoardWriteAllowed(t, f, "ownerA", f.ownerA, set(f.ownerA, true))
	twoOwnerBoardWriteAllowed(t, f, "ownerB", f.ownerB, set(f.ownerB, true))
	twoOwnerBoardWriteAllowed(t, f, "admin", f.admin, set(f.admin, true))

	// An admin turns only their own setting off, leaving both owners untouched.
	twoOwnerBoardWriteAllowed(t, f, "admin off", f.admin, set(f.admin, false))
	assert.False(t, twoOwnerSetupAgentSetting(t, f, f.admin))
	assert.True(t, twoOwnerSetupAgentSetting(t, f, f.ownerA), "admin write must not touch ownerA")
	assert.True(t, twoOwnerSetupAgentSetting(t, f, f.ownerB), "admin write must not touch ownerB")

	twoOwnerBoardWriteAllowed(t, f, "ownerA off", f.ownerA, set(f.ownerA, false))
	assert.False(t, twoOwnerSetupAgentSetting(t, f, f.ownerA))
	assert.True(t, twoOwnerSetupAgentSetting(t, f, f.ownerB))

	var aliceValue, bobValue, adminValue bool
	require.NoError(t, f.pool.QueryRow(f.ctx,
		`SELECT setup_agent_changes_enabled FROM leaflab_user WHERE leaflab_user_id = $1`, f.ownerAID).Scan(&aliceValue))
	require.NoError(t, f.pool.QueryRow(f.ctx,
		`SELECT setup_agent_changes_enabled FROM leaflab_user WHERE leaflab_user_id = $1`, f.ownerBID).Scan(&bobValue))
	require.NoError(t, f.pool.QueryRow(f.ctx,
		`SELECT setup_agent_changes_enabled FROM leaflab_user WHERE leaflab_user_id = $1`, f.adminID).Scan(&adminValue))
	assert.False(t, aliceValue)
	assert.True(t, bobValue)
	assert.False(t, adminValue)
}
