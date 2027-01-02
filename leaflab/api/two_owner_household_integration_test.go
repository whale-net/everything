//go:build integration

package main

// Two-owner cases for the household RPCs (M17-02): every credential class is
// refused, an admin gains nothing for another user, and a signed-in web caller
// sees only their own household or their own invitation.

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whale-net/everything/leaflab/api/proto"
)

func init() {
	twoOwnerCases["CreateHousehold"] = twoOwnerHouseholdCreateHousehold
	twoOwnerCases["InviteToHousehold"] = twoOwnerHouseholdInviteToHousehold
	twoOwnerCases["RespondToInvitation"] = twoOwnerHouseholdRespondToInvitation
	twoOwnerCases["RemoveMember"] = twoOwnerHouseholdRemoveMember
	twoOwnerCases["CancelInvitation"] = twoOwnerHouseholdCancelInvitation
	twoOwnerCases["LeaveHousehold"] = twoOwnerHouseholdLeaveHousehold
	twoOwnerCases["GetHousehold"] = twoOwnerHouseholdGetHousehold
}

// twoOwnerHouseholdSeedHousehold opens a household managed by managerID.
func twoOwnerHouseholdSeedHousehold(t *testing.T, f *twoOwnerFixture, managerID int64) int64 {
	t.Helper()
	var id int64
	require.NoError(t, f.pool.QueryRow(f.ctx, `
		INSERT INTO household (created_by_leaflab_user_id) VALUES ($1)
		RETURNING household_id
	`, managerID).Scan(&id))
	_, err := f.pool.Exec(f.ctx, `
		INSERT INTO household_membership
			(household_id, leaflab_user_id, is_manager, created_by_leaflab_user_id)
		VALUES ($1, $2, TRUE, $2)
	`, id, managerID)
	require.NoError(t, err)
	return id
}

// twoOwnerHouseholdSeedMember opens one non-manager membership.
func twoOwnerHouseholdSeedMember(t *testing.T, f *twoOwnerFixture, householdID, memberID, inviterID int64) int64 {
	t.Helper()
	var id int64
	require.NoError(t, f.pool.QueryRow(f.ctx, `
		INSERT INTO household_membership
			(household_id, leaflab_user_id, is_manager, created_by_leaflab_user_id)
		VALUES ($1, $2, FALSE, $3)
		RETURNING household_membership_id
	`, householdID, memberID, inviterID).Scan(&id))
	return id
}

// twoOwnerHouseholdSeedInvitation opens one pending invitation.
func twoOwnerHouseholdSeedInvitation(t *testing.T, f *twoOwnerFixture, householdID, inviteeID, inviterID int64) int64 {
	t.Helper()
	var id int64
	require.NoError(t, f.pool.QueryRow(f.ctx, `
		INSERT INTO household_invitation
			(household_id, invitee_leaflab_user_id, created_by_leaflab_user_id)
		VALUES ($1, $2, $3)
		RETURNING household_invitation_id
	`, householdID, inviteeID, inviterID).Scan(&id))
	return id
}

// twoOwnerHouseholdSeedEmail sets one user's sign-in email and verification.
func twoOwnerHouseholdSeedEmail(t *testing.T, f *twoOwnerFixture, userID int64, email string, verified bool) {
	t.Helper()
	_, err := f.pool.Exec(f.ctx, `
		UPDATE leaflab_user SET email = $2, email_verified = $3
		WHERE leaflab_user_id = $1
	`, userID, email, verified)
	require.NoError(t, err)
}

// twoOwnerHouseholdWebEnv turns on the web UI sign-in and the agent/export
// grant client for the case, as the deployed API has them.
func twoOwnerHouseholdWebEnv(t *testing.T, f *twoOwnerFixture) {
	t.Helper()
	t.Setenv("GRPC_WEB_CLIENT_ID", twoOwnerUIClient)
	t.Setenv("GRPC_GRANT_CLIENT_ID", twoOwnerGrantClient)
	f.server.WithGrantClientID(twoOwnerGrantClient)
}

// twoOwnerHouseholdRefuseOpaqueCredentials checks every opaque credential
// transport: token-page read and change, agent, and notebook credentials.
func twoOwnerHouseholdRefuseOpaqueCredentials(t *testing.T, f *twoOwnerFixture, call func(context.Context) error) {
	t.Helper()
	for _, try := range []twoOwnerBoardWriteTry{
		{"tokenRead", f.tokenReadA, codes.PermissionDenied},
		{"tokenChange", f.tokenChangeA, codes.PermissionDenied},
		{"agent", f.agentA, codes.PermissionDenied},
		{"notebook", f.notebookA, codes.PermissionDenied},
	} {
		twoOwnerSupportAccessRefused(t, f, try.who, try.c, try.code, call)
	}
}

func twoOwnerHouseholdCreateHousehold(t *testing.T, f *twoOwnerFixture) {
	call := func(ctx context.Context) error {
		_, err := f.client.CreateHousehold(ctx, &pb.CreateHouseholdRequest{})
		return err
	}
	twoOwnerHouseholdRefuseOpaqueCredentials(t, f, call)
	twoOwnerHouseholdWebEnv(t, f)
	twoOwnerSupportAccessRefused(t, f, "grantA", f.grantA, codes.PermissionDenied, call)

	resp, err := f.client.CreateHousehold(f.as(f.ownerA), &pb.CreateHouseholdRequest{})
	require.NoError(t, err)
	require.NotZero(t, resp.GetHouseholdId())
	require.NotNil(t, resp.GetSince())

	_, err = f.client.CreateHousehold(f.as(f.ownerA), &pb.CreateHouseholdRequest{})
	require.Equal(t, codes.AlreadyExists, status.Code(err))
}

func twoOwnerHouseholdInviteToHousehold(t *testing.T, f *twoOwnerFixture) {
	twoOwnerHouseholdSeedHousehold(t, f, f.ownerAID)
	twoOwnerHouseholdSeedEmail(t, f, f.ownerBID, "two-owner-b@example.com", true)
	call := func(ctx context.Context) error {
		_, err := f.client.InviteToHousehold(ctx, &pb.InviteToHouseholdRequest{RecipientEmail: "two-owner-b@example.com"})
		return err
	}
	twoOwnerHouseholdRefuseOpaqueCredentials(t, f, call)
	twoOwnerHouseholdWebEnv(t, f)
	twoOwnerSupportAccessRefused(t, f, "grantA", f.grantA, codes.PermissionDenied, call)

	// An admin who is not the manager cannot invite anyone.
	_, err := f.client.InviteToHousehold(f.as(f.admin), &pb.InviteToHouseholdRequest{RecipientEmail: "two-owner-b@example.com"})
	require.Equal(t, codes.PermissionDenied, status.Code(err))

	// Unknown email gets the single recipient refusal message.
	_, err = f.client.InviteToHousehold(f.as(f.ownerA), &pb.InviteToHouseholdRequest{RecipientEmail: "nobody@example.com"})
	require.Equal(t, codes.InvalidArgument, status.Code(err))
	require.Equal(t, shareRecipientRefusalMessage, status.Convert(err).Message())

	resp, err := f.client.InviteToHousehold(f.as(f.ownerA), &pb.InviteToHouseholdRequest{RecipientEmail: "two-owner-b@example.com"})
	require.NoError(t, err)
	require.NotZero(t, resp.GetHouseholdInvitationId())
	require.NotNil(t, resp.GetSince())

	// One open invitation per household and invitee.
	_, err = f.client.InviteToHousehold(f.as(f.ownerA), &pb.InviteToHouseholdRequest{RecipientEmail: "two-owner-b@example.com"})
	require.Equal(t, codes.AlreadyExists, status.Code(err))

	// The invitee joins only by accepting; then they are in a household.
	_, err = f.client.RespondToInvitation(f.as(f.ownerB), &pb.RespondToInvitationRequest{
		HouseholdInvitationId: resp.GetHouseholdInvitationId(), Accept: true,
	})
	require.NoError(t, err)
	_, err = f.client.InviteToHousehold(f.as(f.ownerA), &pb.InviteToHouseholdRequest{RecipientEmail: "two-owner-b@example.com"})
	require.Equal(t, codes.AlreadyExists, status.Code(err))
}

func twoOwnerHouseholdRespondToInvitation(t *testing.T, f *twoOwnerFixture) {
	householdID := twoOwnerHouseholdSeedHousehold(t, f, f.ownerAID)
	invitationID := twoOwnerHouseholdSeedInvitation(t, f, householdID, f.ownerBID, f.ownerAID)
	call := func(ctx context.Context) error {
		_, err := f.client.RespondToInvitation(ctx, &pb.RespondToInvitationRequest{
			HouseholdInvitationId: invitationID, Accept: true,
		})
		return err
	}
	twoOwnerHouseholdRefuseOpaqueCredentials(t, f, call)
	twoOwnerHouseholdWebEnv(t, f)
	twoOwnerSupportAccessRefused(t, f, "grantA", f.grantA, codes.PermissionDenied, call)

	// Another user's invitation is the same NotFound as an unknown id.
	_, err := f.client.RespondToInvitation(f.as(f.admin), &pb.RespondToInvitationRequest{
		HouseholdInvitationId: invitationID, Accept: true,
	})
	require.Equal(t, codes.NotFound, status.Code(err))
	_, err = f.client.RespondToInvitation(f.as(f.admin), &pb.RespondToInvitationRequest{
		HouseholdInvitationId: invitationID + 1000, Accept: true,
	})
	require.Equal(t, codes.NotFound, status.Code(err))

	_, err = f.client.RespondToInvitation(f.as(f.ownerB), &pb.RespondToInvitationRequest{
		HouseholdInvitationId: invitationID, Accept: true,
	})
	require.NoError(t, err)

	// Accepting another household's invitation is refused while in one.
	otherHousehold := twoOwnerHouseholdSeedHousehold(t, f, f.adminID)
	second := twoOwnerHouseholdSeedInvitation(t, f, otherHousehold, f.ownerBID, f.adminID)
	_, err = f.client.RespondToInvitation(f.as(f.ownerB), &pb.RespondToInvitationRequest{
		HouseholdInvitationId: second, Accept: true,
	})
	require.Equal(t, codes.AlreadyExists, status.Code(err))
}

func twoOwnerHouseholdRemoveMember(t *testing.T, f *twoOwnerFixture) {
	householdID := twoOwnerHouseholdSeedHousehold(t, f, f.ownerAID)
	twoOwnerHouseholdSeedMember(t, f, householdID, f.ownerBID, f.ownerAID)
	call := func(ctx context.Context) error {
		_, err := f.client.RemoveMember(ctx, &pb.RemoveMemberRequest{LeaflabUserId: f.ownerBID})
		return err
	}
	twoOwnerHouseholdRefuseOpaqueCredentials(t, f, call)
	twoOwnerHouseholdWebEnv(t, f)
	twoOwnerSupportAccessRefused(t, f, "grantA", f.grantA, codes.PermissionDenied, call)

	// An admin who is not the manager cannot remove anyone.
	_, err := f.client.RemoveMember(f.as(f.admin), &pb.RemoveMemberRequest{LeaflabUserId: f.ownerBID})
	require.Equal(t, codes.PermissionDenied, status.Code(err))
	// The manager cannot be removed as a member.
	_, err = f.client.RemoveMember(f.as(f.ownerA), &pb.RemoveMemberRequest{LeaflabUserId: f.ownerAID})
	require.Equal(t, codes.FailedPrecondition, status.Code(err))
	// A user who is not a member looks like one that does not exist.
	_, err = f.client.RemoveMember(f.as(f.ownerA), &pb.RemoveMemberRequest{LeaflabUserId: f.friendID})
	require.Equal(t, codes.NotFound, status.Code(err))

	_, err = f.client.RemoveMember(f.as(f.ownerA), &pb.RemoveMemberRequest{LeaflabUserId: f.ownerBID})
	require.NoError(t, err)
}

func twoOwnerHouseholdCancelInvitation(t *testing.T, f *twoOwnerFixture) {
	householdID := twoOwnerHouseholdSeedHousehold(t, f, f.ownerAID)
	invitationID := twoOwnerHouseholdSeedInvitation(t, f, householdID, f.ownerBID, f.ownerAID)
	call := func(ctx context.Context) error {
		_, err := f.client.CancelInvitation(ctx, &pb.CancelInvitationRequest{HouseholdInvitationId: invitationID})
		return err
	}
	twoOwnerHouseholdRefuseOpaqueCredentials(t, f, call)
	twoOwnerHouseholdWebEnv(t, f)
	twoOwnerSupportAccessRefused(t, f, "grantA", f.grantA, codes.PermissionDenied, call)

	_, err := f.client.CancelInvitation(f.as(f.admin), &pb.CancelInvitationRequest{HouseholdInvitationId: invitationID})
	require.Equal(t, codes.PermissionDenied, status.Code(err))
	_, err = f.client.CancelInvitation(f.as(f.ownerA), &pb.CancelInvitationRequest{HouseholdInvitationId: invitationID})
	require.NoError(t, err)
	// A cancelled invitation is closed, and an unknown id looks the same.
	_, err = f.client.CancelInvitation(f.as(f.ownerA), &pb.CancelInvitationRequest{HouseholdInvitationId: invitationID})
	require.Equal(t, codes.NotFound, status.Code(err))
	_, err = f.client.CancelInvitation(f.as(f.ownerA), &pb.CancelInvitationRequest{HouseholdInvitationId: invitationID + 1000})
	require.Equal(t, codes.NotFound, status.Code(err))
}

func twoOwnerHouseholdLeaveHousehold(t *testing.T, f *twoOwnerFixture) {
	householdID := twoOwnerHouseholdSeedHousehold(t, f, f.ownerAID)
	twoOwnerHouseholdSeedMember(t, f, householdID, f.ownerBID, f.ownerAID)
	call := func(ctx context.Context) error {
		_, err := f.client.LeaveHousehold(ctx, &pb.LeaveHouseholdRequest{})
		return err
	}
	twoOwnerHouseholdRefuseOpaqueCredentials(t, f, call)
	twoOwnerHouseholdWebEnv(t, f)
	twoOwnerSupportAccessRefused(t, f, "grantA", f.grantA, codes.PermissionDenied, call)

	// A user in no household cannot leave one.
	_, err := f.client.LeaveHousehold(f.as(f.friend), &pb.LeaveHouseholdRequest{})
	require.Equal(t, codes.FailedPrecondition, status.Code(err))
	// A member leaves; the household stays for the manager.
	_, err = f.client.LeaveHousehold(f.as(f.ownerB), &pb.LeaveHouseholdRequest{})
	require.NoError(t, err)
	// The manager leaving dissolves the household.
	_, err = f.client.LeaveHousehold(f.as(f.ownerA), &pb.LeaveHouseholdRequest{})
	require.NoError(t, err)
	view, err := f.client.GetHousehold(f.as(f.ownerA), &pb.GetHouseholdRequest{})
	require.NoError(t, err)
	require.False(t, view.GetHasHousehold())
}

func twoOwnerHouseholdGetHousehold(t *testing.T, f *twoOwnerFixture) {
	twoOwnerHouseholdSeedEmail(t, f, f.ownerBID, "two-owner-b@example.com", true)
	call := func(ctx context.Context) error {
		_, err := f.client.GetHousehold(ctx, &pb.GetHouseholdRequest{})
		return err
	}
	twoOwnerHouseholdRefuseOpaqueCredentials(t, f, call)
	twoOwnerHouseholdWebEnv(t, f)
	// The agent/export grant sign-in is refused too.
	_, err := f.client.GetHousehold(f.as(f.grantA), &pb.GetHouseholdRequest{})
	require.Equal(t, codes.PermissionDenied, status.Code(err))

	// Outsiders and an admin learn nothing: the same empty answer.
	for _, c := range []twoOwnerCaller{f.ownerB, f.admin, f.noRow} {
		view, err := f.client.GetHousehold(f.as(c), &pb.GetHouseholdRequest{})
		require.NoError(t, err)
		require.False(t, view.GetHasHousehold())
		require.Empty(t, view.GetMembers())
		require.Empty(t, view.GetInvitations())
		require.Nil(t, view.GetOwnInvitation())
	}

	created, err := f.client.CreateHousehold(f.as(f.ownerA), &pb.CreateHouseholdRequest{})
	require.NoError(t, err)
	invited, err := f.client.InviteToHousehold(f.as(f.ownerA), &pb.InviteToHouseholdRequest{RecipientEmail: "two-owner-b@example.com"})
	require.NoError(t, err)

	managerView, err := f.client.GetHousehold(f.as(f.ownerA), &pb.GetHouseholdRequest{})
	require.NoError(t, err)
	require.True(t, managerView.GetHasHousehold())
	require.Equal(t, created.GetHouseholdId(), managerView.GetHouseholdId())
	require.Equal(t, "Two Owner A", managerView.GetManagerDisplayName())
	require.True(t, managerView.GetCallerIsManager())
	require.Len(t, managerView.GetMembers(), 1)
	require.Equal(t, f.ownerAID, managerView.GetMembers()[0].GetLeaflabUserId())
	require.Equal(t, "Two Owner A", managerView.GetMembers()[0].GetDisplayName())
	require.True(t, managerView.GetMembers()[0].GetIsManager())
	require.Len(t, managerView.GetInvitations(), 1)
	require.Equal(t, invited.GetHouseholdInvitationId(), managerView.GetInvitations()[0].GetHouseholdInvitationId())
	require.Equal(t, "Two Owner B", managerView.GetInvitations()[0].GetInviteeDisplayName())
	require.Nil(t, managerView.GetOwnInvitation())

	// The invitee gains nothing until accepting and sees only their invitation.
	inviteeView, err := f.client.GetHousehold(f.as(f.ownerB), &pb.GetHouseholdRequest{})
	require.NoError(t, err)
	require.False(t, inviteeView.GetHasHousehold())
	require.Empty(t, inviteeView.GetMembers())
	require.Empty(t, inviteeView.GetInvitations())
	require.NotNil(t, inviteeView.GetOwnInvitation())
	require.Equal(t, invited.GetHouseholdInvitationId(), inviteeView.GetOwnInvitation().GetHouseholdInvitationId())
	require.Equal(t, "Two Owner A", inviteeView.GetOwnInvitation().GetInviterDisplayName())

	_, err = f.client.RespondToInvitation(f.as(f.ownerB), &pb.RespondToInvitationRequest{
		HouseholdInvitationId: invited.GetHouseholdInvitationId(), Accept: true,
	})
	require.NoError(t, err)

	memberView, err := f.client.GetHousehold(f.as(f.ownerB), &pb.GetHouseholdRequest{})
	require.NoError(t, err)
	require.True(t, memberView.GetHasHousehold())
	require.Equal(t, created.GetHouseholdId(), memberView.GetHouseholdId())
	require.False(t, memberView.GetCallerIsManager())
	require.Equal(t, "Two Owner A", memberView.GetManagerDisplayName())
	require.Len(t, memberView.GetMembers(), 2)
	require.Empty(t, memberView.GetInvitations())
	require.Nil(t, memberView.GetOwnInvitation())
}
