//go:build integration

package main

// Two-owner cases for the support-access RPCs added as Unimplemented stubs in
// M16-02 and the owner support trail RPCs; every credential class is refused
// at the auth layer and a signed-in web caller reaches its own trail only.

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

func twoOwnerSupportWebEnv(t *testing.T) {
	t.Helper()
	t.Setenv("GRPC_WEB_CLIENT_ID", twoOwnerUIClient)
	t.Setenv("GRPC_GRANT_CLIENT_ID", twoOwnerGrantClient)
}

func twoOwnerSupportSeedTrail(t *testing.T, f *twoOwnerFixture, targetUserID int64,
	reason string, kind SupportViewKind, itemID int64, name string) SupportAccess {
	t.Helper()
	access, err := f.repo.Create(f.ctx, f.adminID, targetUserID, reason)
	require.NoError(t, err)
	require.NoError(t, f.repo.RecordView(f.ctx, access.SupportAccessID, kind, itemID, name))
	return access
}

func twoOwnerSupportListSupportTrail(t *testing.T, f *twoOwnerFixture) {
	twoOwnerSupportWebEnv(t)
	call := func(ctx context.Context) error {
		_, err := f.client.ListSupportTrail(ctx, &pb.ListSupportTrailRequest{})
		return err
	}
	own := twoOwnerSupportSeedTrail(t, f, f.ownerAID, "diagnose sensor",
		SupportViewBoard, f.boardA, "two-owner-a-board")
	other := twoOwnerSupportSeedTrail(t, f, f.ownerBID, "review reading",
		SupportViewBoard, f.boardB, "two-owner-b-board")
	twoOwnerSupportAccessRefuseOpaqueCredentials(t, f, call)

	resp, err := f.client.ListSupportTrail(f.as(f.ownerA), &pb.ListSupportTrailRequest{})
	require.NoError(t, err)
	require.Len(t, resp.GetEntries(), 1)
	entry := resp.GetEntries()[0]
	require.Equal(t, own.SupportAccessID, entry.GetSupportAccess().GetSupportAccessId())
	require.Equal(t, f.ownerAID, entry.GetSupportAccess().GetTargetUserId())
	require.NotEqual(t, other.SupportAccessID, entry.GetSupportAccess().GetSupportAccessId())
	require.Len(t, entry.GetViews(), 1)
}

func twoOwnerSupportGetSupportNotice(t *testing.T, f *twoOwnerFixture) {
	twoOwnerSupportWebEnv(t)
	call := func(ctx context.Context) error {
		_, err := f.client.GetSupportNotice(ctx, &pb.GetSupportNoticeRequest{})
		return err
	}
	own := twoOwnerSupportSeedTrail(t, f, f.ownerAID, "diagnose sensor",
		SupportViewSensor, f.sensorA, "a-probe")
	other := twoOwnerSupportSeedTrail(t, f, f.ownerBID, "review reading",
		SupportViewBoard, f.boardB, "two-owner-b-board")
	twoOwnerSupportAccessRefuseOpaqueCredentials(t, f, call)

	resp, err := f.client.GetSupportNotice(f.as(f.ownerA), &pb.GetSupportNoticeRequest{})
	require.NoError(t, err)
	require.True(t, resp.GetHasNotice())
	require.Len(t, resp.GetEntries(), 1)
	entry := resp.GetEntries()[0]
	require.Equal(t, own.SupportAccessID, entry.GetSupportAccess().GetSupportAccessId())
	require.NotEqual(t, other.SupportAccessID, entry.GetSupportAccess().GetSupportAccessId())
}

func twoOwnerSupportMarkSupportTrailOpened(t *testing.T, f *twoOwnerFixture) {
	twoOwnerSupportWebEnv(t)
	twoOwnerSupportSeedTrail(t, f, f.ownerAID, "diagnose sensor",
		SupportViewBoard, f.boardA, "two-owner-a-board")
	twoOwnerSupportSeedTrail(t, f, f.ownerBID, "review reading",
		SupportViewBoard, f.boardB, "two-owner-b-board")
	call := func(ctx context.Context) error {
		_, err := f.client.MarkSupportTrailOpened(ctx, &pb.MarkSupportTrailOpenedRequest{})
		return err
	}
	twoOwnerSupportAccessRefuseOpaqueCredentials(t, f, call)
	twoOwnerSupportAccessRefused(t, f, "grantA", f.grantA, codes.PermissionDenied, call)

	beforeB, err := f.repo.ListTrail(f.ctx, f.ownerBID)
	require.NoError(t, err)
	noticeBeforeB, err := f.client.GetSupportNotice(f.as(f.ownerB), &pb.GetSupportNoticeRequest{})
	require.NoError(t, err)
	_, foundA, err := f.repo.LastOpened(f.ctx, f.ownerAID)
	require.NoError(t, err)
	require.False(t, foundA)

	resp, err := f.client.MarkSupportTrailOpened(f.as(f.ownerA), &pb.MarkSupportTrailOpenedRequest{})
	require.NoError(t, err)
	require.NotNil(t, resp.GetOpenedAt())

	_, foundA, err = f.repo.LastOpened(f.ctx, f.ownerAID)
	require.NoError(t, err)
	require.True(t, foundA)
	_, foundB, err := f.repo.LastOpened(f.ctx, f.ownerBID)
	require.NoError(t, err)
	require.False(t, foundB, "ownerA opening does not mark ownerB")
	afterB, err := f.repo.ListTrail(f.ctx, f.ownerBID)
	require.NoError(t, err)
	require.Equal(t, beforeB, afterB, "ownerA opening leaves ownerB trail unchanged")
	noticeAfterB, err := f.client.GetSupportNotice(f.as(f.ownerB), &pb.GetSupportNoticeRequest{})
	require.NoError(t, err)
	require.Equal(t, noticeBeforeB.GetHasNotice(), noticeAfterB.GetHasNotice())
	require.Len(t, noticeAfterB.GetEntries(), len(noticeBeforeB.GetEntries()))
}
