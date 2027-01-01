//go:build integration

package main

// Two-owner cases for the support-access RPCs added as Unimplemented stubs in
// M16-02. They prove every credential class is refused at the auth layer and a
// signed-in web caller reaches the stub; the handlers land in later M16 tasks.

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whale-net/everything/leaflab/api/proto"
)

func init() {
	twoOwnerCases["StartSupportAccess"] = twoOwnerSupportStartSupportAccess
	twoOwnerCases["EndSupportAccess"] = twoOwnerSupportEndSupportAccess
	twoOwnerCases["GetActiveSupportAccess"] = twoOwnerSupportGetActiveSupportAccess
	twoOwnerCases["FindSupportUsers"] = twoOwnerSupportFindSupportUsers
	twoOwnerCases["ListSupportTrail"] = twoOwnerSupportListSupportTrail
	twoOwnerCases["GetSupportNotice"] = twoOwnerSupportGetSupportNotice
	twoOwnerCases["MarkSupportTrailOpened"] = twoOwnerSupportMarkSupportTrailOpened
}

func twoOwnerSupportAccessRefused(t *testing.T, f *twoOwnerFixture, who string, c twoOwnerCaller,
	code codes.Code, call func(context.Context) error) {
	t.Helper()
	before := credentialScopeSnapshot(t, f.pool)
	err := call(f.as(c))
	require.Equalf(t, code, status.Code(err), "%s: %v", who, err)
	after := credentialScopeSnapshot(t, f.pool)
	require.Equalf(t, before, after, "%s changed the database on refusal", who)
}

func twoOwnerSupportAccessUnimplemented(t *testing.T, f *twoOwnerFixture, who string, c twoOwnerCaller,
	call func(context.Context) error) {
	t.Helper()
	before := credentialScopeSnapshot(t, f.pool)
	err := call(f.as(c))
	require.Equalf(t, codes.Unimplemented, status.Code(err), "%s: %v", who, err)
	after := credentialScopeSnapshot(t, f.pool)
	require.Equalf(t, before, after, "%s changed the database on stub call", who)
}

func twoOwnerSupportAccessWebEnv(t *testing.T) {
	t.Helper()
	t.Setenv("GRPC_WEB_CLIENT_ID", twoOwnerUIClient)
	t.Setenv("GRPC_GRANT_CLIENT_ID", twoOwnerGrantClient)
}

func twoOwnerSupportAccessRefuseOpaqueCredentials(t *testing.T, f *twoOwnerFixture, call func(context.Context) error) {
	t.Helper()
	for _, try := range []twoOwnerBoardWriteTry{
		{"tokenRead", f.tokenReadA, codes.PermissionDenied},
		{"tokenChange", f.tokenChangeA, codes.PermissionDenied},
		{"agentA", f.agentA, codes.PermissionDenied},
	} {
		twoOwnerSupportAccessRefused(t, f, try.who, try.c, try.code, call)
	}
}

func twoOwnerSupportStartSupportAccess(t *testing.T, f *twoOwnerFixture) {
	call := func(ctx context.Context) error {
		_, err := f.client.StartSupportAccess(ctx, &pb.StartSupportAccessRequest{
			TargetUserId: f.ownerBID, Reason: "diagnose sensor"})
		return err
	}
	twoOwnerSupportAccessRefuseOpaqueCredentials(t, f, call)
	twoOwnerSupportAccessRefused(t, f, "grantA", f.grantA, codes.PermissionDenied, call)
	twoOwnerSupportAccessWebEnv(t)
	twoOwnerSupportAccessRefused(t, f, "nonAdmin", f.ownerA, codes.PermissionDenied, call)
	resp, err := f.client.StartSupportAccess(f.as(f.admin), &pb.StartSupportAccessRequest{
		TargetUserId: f.ownerBID, Reason: "diagnose sensor"})
	require.NoError(t, err)
	require.NotZero(t, resp.GetSupportAccess().GetSupportAccessId())
}

func twoOwnerSupportEndSupportAccess(t *testing.T, f *twoOwnerFixture) {
	call := func(ctx context.Context) error {
		_, err := f.client.EndSupportAccess(ctx, &pb.EndSupportAccessRequest{SupportAccessId: 1})
		return err
	}
	twoOwnerSupportAccessRefuseOpaqueCredentials(t, f, call)
	twoOwnerSupportAccessRefused(t, f, "grantA", f.grantA, codes.PermissionDenied, call)
	twoOwnerSupportAccessWebEnv(t)
	twoOwnerSupportAccessRefused(t, f, "nonAdmin", f.ownerA, codes.PermissionDenied, call)
	_, err := f.client.EndSupportAccess(f.as(f.admin), &pb.EndSupportAccessRequest{SupportAccessId: 1})
	require.Equal(t, codes.NotFound, status.Code(err))
}

func twoOwnerSupportGetActiveSupportAccess(t *testing.T, f *twoOwnerFixture) {
	call := func(ctx context.Context) error {
		_, err := f.client.GetActiveSupportAccess(ctx, &pb.GetActiveSupportAccessRequest{})
		return err
	}
	twoOwnerSupportAccessRefuseOpaqueCredentials(t, f, call)
	twoOwnerSupportAccessWebEnv(t)
	twoOwnerSupportAccessRefused(t, f, "nonAdmin", f.ownerA, codes.PermissionDenied, call)
	resp, err := f.client.GetActiveSupportAccess(f.as(f.admin), &pb.GetActiveSupportAccessRequest{})
	require.NoError(t, err)
	require.Nil(t, resp.GetSupportAccess())
}

func twoOwnerSupportFindSupportUsers(t *testing.T, f *twoOwnerFixture) {
	call := func(ctx context.Context) error {
		_, err := f.client.FindSupportUsers(ctx, &pb.FindSupportUsersRequest{Query: "two-owner-b-board"})
		return err
	}
	twoOwnerSupportAccessRefuseOpaqueCredentials(t, f, call)
	twoOwnerSupportAccessWebEnv(t)
	twoOwnerSupportAccessRefused(t, f, "nonAdmin", f.ownerA, codes.PermissionDenied, call)
	resp, err := f.client.FindSupportUsers(f.as(f.admin), &pb.FindSupportUsersRequest{Query: "two-owner-b-board"})
	require.NoError(t, err)
	require.Len(t, resp.GetUsers(), 1)
	require.Equal(t, f.ownerBID, resp.GetUsers()[0].GetLeaflabUserId())
}

func twoOwnerSupportListSupportTrail(t *testing.T, f *twoOwnerFixture) {
	call := func(ctx context.Context) error {
		_, err := f.client.ListSupportTrail(ctx, &pb.ListSupportTrailRequest{})
		return err
	}
	twoOwnerSupportAccessRefuseOpaqueCredentials(t, f, call)
	twoOwnerSupportAccessUnimplemented(t, f, "ownerA", f.ownerA, call)
}

func twoOwnerSupportGetSupportNotice(t *testing.T, f *twoOwnerFixture) {
	call := func(ctx context.Context) error {
		_, err := f.client.GetSupportNotice(ctx, &pb.GetSupportNoticeRequest{})
		return err
	}
	twoOwnerSupportAccessRefuseOpaqueCredentials(t, f, call)
	twoOwnerSupportAccessUnimplemented(t, f, "ownerA", f.ownerA, call)
}

func twoOwnerSupportMarkSupportTrailOpened(t *testing.T, f *twoOwnerFixture) {
	call := func(ctx context.Context) error {
		_, err := f.client.MarkSupportTrailOpened(ctx, &pb.MarkSupportTrailOpenedRequest{})
		return err
	}
	twoOwnerSupportAccessRefuseOpaqueCredentials(t, f, call)
	twoOwnerSupportAccessRefused(t, f, "grantA", f.grantA, codes.PermissionDenied, call)
	twoOwnerSupportAccessUnimplemented(t, f, "ownerA", f.ownerA, call)
}
