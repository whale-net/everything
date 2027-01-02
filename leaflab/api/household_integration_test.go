//go:build integration

package main

import (
	"context"
	"log/slog"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/libs/go/grpcauth"
)

const householdIntegWebClient = "leaflab-ui"

func householdIntegSeedUser(t *testing.T, pool *pgxpool.Pool, sub, displayName, email string, verified bool) int64 {
	t.Helper()
	var id int64
	var emailArg any
	if email != "" {
		emailArg = email
	}
	err := pool.QueryRow(context.Background(), `
		INSERT INTO leaflab_user (oidc_sub, display_name, email, email_verified)
		VALUES ($1, $2, $3, $4)
		RETURNING leaflab_user_id
	`, sub, displayName, emailArg, verified).Scan(&id)
	require.NoError(t, err)
	return id
}

func householdIntegCtx(sub string, roles ...string) context.Context {
	return grpcauth.ContextWithClaims(context.Background(), &grpcauth.Claims{
		Issuer:   "https://keycloak.test/realms/leaflab",
		Subject:  sub,
		ClientID: householdIntegWebClient,
		Roles:    roles,
	})
}

func householdIntegCount(t *testing.T, pool *pgxpool.Pool, query string, args ...any) int {
	t.Helper()
	var n int
	require.NoError(t, pool.QueryRow(context.Background(), query, args...).Scan(&n))
	return n
}

func householdIntegOpenMembership(t *testing.T, pool *pgxpool.Pool, userID int64) (membershipID, householdID int64) {
	t.Helper()
	require.NoError(t, pool.QueryRow(context.Background(), `
		SELECT household_membership_id, household_id FROM household_membership
		WHERE leaflab_user_id = $1 AND valid_to IS NULL
	`, userID).Scan(&membershipID, &householdID))
	return membershipID, householdID
}

// TestHousehold_RealDB_LifecycleKeepsHistoryAndRefusesOutsiders runs a whole
// household against the real schema: invite, decline, re-invite, accept,
// remove, rejoin, dissolve, and every ended row kept.
func TestHousehold_RealDB_LifecycleKeepsHistoryAndRefusesOutsiders(t *testing.T) {
	ctx := context.Background()
	repo, pool := newTestRepository(t)
	srv := NewLeafLabAPIServer(repo, nil, slog.Default())

	aliceID := householdIntegSeedUser(t, pool, "household-integ-alice", "Alice Manager", "alice-hh@example.com", true)
	bobID := householdIntegSeedUser(t, pool, "household-integ-bob", "Bob Invitee", "bob-hh@example.com", true)
	householdIntegSeedUser(t, pool, "household-integ-carol", "Carol Outsider", "carol-hh@example.com", true)

	alice := householdIntegCtx("household-integ-alice")
	bob := householdIntegCtx("household-integ-bob")
	carol := householdIntegCtx("household-integ-carol")

	// Outsiders (and a sign-in with no account row) learn nothing.
	for _, c := range []context.Context{carol, householdIntegCtx("household-integ-no-row")} {
		view, err := srv.GetHousehold(c, &pb.GetHouseholdRequest{})
		require.NoError(t, err)
		assert.False(t, view.GetHasHousehold())
		assert.Empty(t, view.GetMembers())
		assert.Empty(t, view.GetInvitations())
		assert.Nil(t, view.GetOwnInvitation())
	}

	created, err := srv.CreateHousehold(alice, &pb.CreateHouseholdRequest{})
	require.NoError(t, err)
	require.NotZero(t, created.GetHouseholdId())
	require.NotNil(t, created.GetSince())

	_, err = srv.CreateHousehold(alice, &pb.CreateHouseholdRequest{})
	require.Error(t, err)
	assert.Equal(t, codes.AlreadyExists, status.Code(err))
	assert.Equal(t, 1, householdIntegCount(t, pool, `SELECT count(*) FROM household`),
		"the refused second create leaves no household row")

	invited, err := srv.InviteToHousehold(alice, &pb.InviteToHouseholdRequest{RecipientEmail: "bob-hh@example.com"})
	require.NoError(t, err)
	require.NotZero(t, invited.GetHouseholdInvitationId())

	_, err = srv.InviteToHousehold(alice, &pb.InviteToHouseholdRequest{RecipientEmail: "bob-hh@example.com"})
	require.Error(t, err)
	assert.Equal(t, codes.AlreadyExists, status.Code(err))

	// The invitee gains nothing until accepting, and sees only their invitation.
	view, err := srv.GetHousehold(bob, &pb.GetHouseholdRequest{})
	require.NoError(t, err)
	assert.False(t, view.GetHasHousehold())
	assert.Empty(t, view.GetMembers())
	assert.Empty(t, view.GetInvitations())
	require.NotNil(t, view.GetOwnInvitation())
	assert.Equal(t, invited.GetHouseholdInvitationId(), view.GetOwnInvitation().GetHouseholdInvitationId())
	assert.Equal(t, created.GetHouseholdId(), view.GetOwnInvitation().GetHouseholdId())
	assert.Equal(t, "Alice Manager", view.GetOwnInvitation().GetInviterDisplayName())
	assert.Zero(t, householdIntegCount(t, pool,
		`SELECT count(*) FROM household_membership WHERE leaflab_user_id = $1 AND valid_to IS NULL`, bobID),
		"the invitee has no membership before accepting")

	// Outsiders get the same NotFound for an invitation id as for an unknown one.
	_, err = srv.RespondToInvitation(carol, &pb.RespondToInvitationRequest{
		HouseholdInvitationId: invited.GetHouseholdInvitationId(), Accept: true,
	})
	require.Error(t, err)
	outsiderMsg := status.Convert(err).Message()
	assert.Equal(t, codes.NotFound, status.Code(err))
	_, err = srv.RespondToInvitation(carol, &pb.RespondToInvitationRequest{
		HouseholdInvitationId: invited.GetHouseholdInvitationId() + 1000, Accept: true,
	})
	require.Error(t, err)
	assert.Equal(t, codes.NotFound, status.Code(err))
	assert.Equal(t, outsiderMsg, status.Convert(err).Message(), "an outsider's refusal names neither the household nor the invitation")

	_, err = srv.CancelInvitation(carol, &pb.CancelInvitationRequest{HouseholdInvitationId: invited.GetHouseholdInvitationId()})
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	_, err = srv.RemoveMember(carol, &pb.RemoveMemberRequest{LeaflabUserId: bobID})
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	_, err = srv.InviteToHousehold(carol, &pb.InviteToHouseholdRequest{RecipientEmail: "bob-hh@example.com"})
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))

	// The invitee declines; the ended invitation row is kept.
	_, err = srv.RespondToInvitation(bob, &pb.RespondToInvitationRequest{
		HouseholdInvitationId: invited.GetHouseholdInvitationId(), Accept: false,
	})
	require.NoError(t, err)
	var (
		outcome   string
		endedBy   int64
		valdToSet bool
	)
	require.NoError(t, pool.QueryRow(ctx, `
		SELECT outcome, ended_by_leaflab_user_id, valid_to IS NOT NULL
		FROM household_invitation WHERE household_invitation_id = $1
	`, invited.GetHouseholdInvitationId()).Scan(&outcome, &endedBy, &valdToSet))
	assert.Equal(t, "declined", outcome)
	assert.Equal(t, bobID, endedBy)
	assert.True(t, valdToSet)
	view, err = srv.GetHousehold(bob, &pb.GetHouseholdRequest{})
	require.NoError(t, err)
	assert.Nil(t, view.GetOwnInvitation(), "a declined invitation is gone")
	_, err = srv.RespondToInvitation(bob, &pb.RespondToInvitationRequest{
		HouseholdInvitationId: invited.GetHouseholdInvitationId(), Accept: true,
	})
	require.Error(t, err)
	assert.Equal(t, codes.NotFound, status.Code(err))

	// Re-inviting opens a new row; accepting opens a membership.
	reinvited, err := srv.InviteToHousehold(alice, &pb.InviteToHouseholdRequest{RecipientEmail: "bob-hh@example.com"})
	require.NoError(t, err)
	assert.NotEqual(t, invited.GetHouseholdInvitationId(), reinvited.GetHouseholdInvitationId())
	_, err = srv.RespondToInvitation(bob, &pb.RespondToInvitationRequest{
		HouseholdInvitationId: reinvited.GetHouseholdInvitationId(), Accept: true,
	})
	require.NoError(t, err)
	require.NoError(t, pool.QueryRow(ctx, `
		SELECT outcome, ended_by_leaflab_user_id FROM household_invitation
		WHERE household_invitation_id = $1
	`, reinvited.GetHouseholdInvitationId()).Scan(&outcome, &endedBy))
	assert.Equal(t, "accepted", outcome)
	assert.Equal(t, bobID, endedBy)

	// Both members see names and the manager; only the manager sees invitations.
	aliceView, err := srv.GetHousehold(alice, &pb.GetHouseholdRequest{})
	require.NoError(t, err)
	require.True(t, aliceView.GetHasHousehold())
	assert.True(t, aliceView.GetCallerIsManager())
	assert.Equal(t, "Alice Manager", aliceView.GetManagerDisplayName())
	require.Len(t, aliceView.GetMembers(), 2)
	assert.Equal(t, aliceID, aliceView.GetMembers()[0].GetLeaflabUserId())
	assert.True(t, aliceView.GetMembers()[0].GetIsManager())
	assert.Equal(t, bobID, aliceView.GetMembers()[1].GetLeaflabUserId())
	assert.Equal(t, "Bob Invitee", aliceView.GetMembers()[1].GetDisplayName())
	assert.False(t, aliceView.GetMembers()[1].GetIsManager())
	assert.Empty(t, aliceView.GetInvitations())

	bobView, err := srv.GetHousehold(bob, &pb.GetHouseholdRequest{})
	require.NoError(t, err)
	require.True(t, bobView.GetHasHousehold())
	assert.False(t, bobView.GetCallerIsManager())
	assert.Equal(t, "Alice Manager", bobView.GetManagerDisplayName())
	require.Len(t, bobView.GetMembers(), 2)
	assert.Empty(t, bobView.GetInvitations())

	// The manager cannot be removed as a member.
	_, err = srv.RemoveMember(alice, &pb.RemoveMemberRequest{LeaflabUserId: aliceID})
	require.Error(t, err)
	assert.Equal(t, codes.FailedPrecondition, status.Code(err))

	// Removing a member ends their row and keeps it as history.
	removedMembershipID, _ := householdIntegOpenMembership(t, pool, bobID)
	_, err = srv.RemoveMember(alice, &pb.RemoveMemberRequest{LeaflabUserId: bobID})
	require.NoError(t, err)
	require.NoError(t, pool.QueryRow(ctx, `
		SELECT valid_to IS NOT NULL, ended_by_leaflab_user_id
		FROM household_membership WHERE household_membership_id = $1
	`, removedMembershipID).Scan(&valdToSet, &endedBy))
	assert.True(t, valdToSet, "the ended membership row is kept")
	assert.Equal(t, aliceID, endedBy)
	view, err = srv.GetHousehold(bob, &pb.GetHouseholdRequest{})
	require.NoError(t, err)
	assert.False(t, view.GetHasHousehold())

	// A removed member can be invited again: a new membership row is opened.
	rejoined, err := srv.InviteToHousehold(alice, &pb.InviteToHouseholdRequest{RecipientEmail: "bob-hh@example.com"})
	require.NoError(t, err)
	_, err = srv.RespondToInvitation(bob, &pb.RespondToInvitationRequest{
		HouseholdInvitationId: rejoined.GetHouseholdInvitationId(), Accept: true,
	})
	require.NoError(t, err)
	newMembershipID, householdID := householdIntegOpenMembership(t, pool, bobID)
	assert.NotEqual(t, removedMembershipID, newMembershipID)
	assert.Equal(t, created.GetHouseholdId(), householdID)

	// The manager leaving dissolves: every open membership and pending
	// invitation ends in the same transaction, and history stays.
	_, err = srv.InviteToHousehold(alice, &pb.InviteToHouseholdRequest{RecipientEmail: "carol-hh@example.com"})
	require.NoError(t, err)
	_, err = srv.LeaveHousehold(alice, &pb.LeaveHouseholdRequest{})
	require.NoError(t, err)

	require.NoError(t, pool.QueryRow(ctx, `
		SELECT valid_to IS NOT NULL, ended_by_leaflab_user_id FROM household
		WHERE household_id = $1
	`, created.GetHouseholdId()).Scan(&valdToSet, &endedBy))
	assert.True(t, valdToSet)
	assert.Equal(t, aliceID, endedBy)
	assert.Zero(t, householdIntegCount(t, pool, `
		SELECT count(*) FROM household_membership WHERE household_id = $1 AND valid_to IS NULL
	`, created.GetHouseholdId()), "no membership stays open after dissolution")
	assert.Equal(t, 1, householdIntegCount(t, pool, `
		SELECT count(*) FROM household_invitation
		WHERE household_id = $1 AND outcome = 'dissolved' AND valid_to IS NOT NULL
		  AND ended_by_leaflab_user_id = $2
	`, created.GetHouseholdId(), aliceID))
	// Ended rows are kept, never deleted.
	assert.Equal(t, 4, householdIntegCount(t, pool, `SELECT count(*) FROM household_invitation WHERE household_id = $1`, created.GetHouseholdId()))
	assert.Equal(t, 3, householdIntegCount(t, pool, `SELECT count(*) FROM household_membership WHERE household_id = $1`, created.GetHouseholdId()))

	view, err = srv.GetHousehold(bob, &pb.GetHouseholdRequest{})
	require.NoError(t, err)
	assert.False(t, view.GetHasHousehold())
	view, err = srv.GetHousehold(carol, &pb.GetHouseholdRequest{})
	require.NoError(t, err)
	assert.Nil(t, view.GetOwnInvitation(), "dissolution ends the pending invitation")

	// Former members can join a new household afterwards.
	carolHousehold, err := srv.CreateHousehold(carol, &pb.CreateHouseholdRequest{})
	require.NoError(t, err)
	newInvite, err := srv.InviteToHousehold(carol, &pb.InviteToHouseholdRequest{RecipientEmail: "bob-hh@example.com"})
	require.NoError(t, err)
	_, err = srv.RespondToInvitation(bob, &pb.RespondToInvitationRequest{
		HouseholdInvitationId: newInvite.GetHouseholdInvitationId(), Accept: true,
	})
	require.NoError(t, err)
	_, bobHouseholdID := householdIntegOpenMembership(t, pool, bobID)
	assert.Equal(t, carolHousehold.GetHouseholdId(), bobHouseholdID)
}

// TestHousehold_RealDB_InviteRefusalsShareOneMessage checks every refused
// invite recipient case returns the single identical message and creates no
// invitation row, and that inviting someone already in a household is refused.
func TestHousehold_RealDB_InviteRefusalsShareOneMessage(t *testing.T) {
	repo, pool := newTestRepository(t)
	srv := NewLeafLabAPIServer(repo, nil, slog.Default())

	householdIntegSeedUser(t, pool, "household-invite-alice", "Alice Manager", "alice-inv@example.com", true)
	householdIntegSeedUser(t, pool, "household-invite-unverified", "Una Verified", "unverified-inv@example.com", false)
	householdIntegSeedUser(t, pool, "household-invite-dup1", "Dup One", "twice-inv@example.com", true)
	householdIntegSeedUser(t, pool, "household-invite-dup2", "Dup Two", "twice-inv@example.com", true)
	householdIntegSeedUser(t, pool, "household-invite-dave", "Dave Already", "dave-inv@example.com", true)

	alice := householdIntegCtx("household-invite-alice")
	_, err := srv.CreateHousehold(alice, &pb.CreateHouseholdRequest{})
	require.NoError(t, err)

	var refusalMessage string
	for _, email := range []string{
		"nobody-inv@example.com",
		"twice-inv@example.com",
		"unverified-inv@example.com",
		"   ",
	} {
		_, err := srv.InviteToHousehold(alice, &pb.InviteToHouseholdRequest{RecipientEmail: email})
		require.Error(t, err, email)
		assert.Equal(t, codes.InvalidArgument, status.Code(err), email)
		msg := status.Convert(err).Message()
		if refusalMessage == "" {
			refusalMessage = msg
		}
		assert.Equal(t, shareRecipientRefusalMessage, msg, email)
		assert.Equal(t, refusalMessage, msg, "every recipient refusal case must return the identical message")
	}
	assert.Zero(t, householdIntegCount(t, pool, `SELECT count(*) FROM household_invitation`),
		"a refused invitation creates no row")

	// Someone already in a household cannot be invited.
	dave := householdIntegCtx("household-invite-dave")
	_, err = srv.CreateHousehold(dave, &pb.CreateHouseholdRequest{})
	require.NoError(t, err)
	_, err = srv.InviteToHousehold(alice, &pb.InviteToHouseholdRequest{RecipientEmail: "dave-inv@example.com"})
	require.Error(t, err)
	assert.Equal(t, codes.AlreadyExists, status.Code(err))
	assert.Zero(t, householdIntegCount(t, pool, `SELECT count(*) FROM household_invitation`))
	// So cannot the manager invite themselves.
	_, err = srv.InviteToHousehold(alice, &pb.InviteToHouseholdRequest{RecipientEmail: "alice-inv@example.com"})
	require.Error(t, err)
	assert.Equal(t, codes.AlreadyExists, status.Code(err))
}

// TestHousehold_RealDB_OneHouseholdRuleAndConcurrentAccepts checks the
// one-household rule on invite and accept, including two accepts racing for
// the same user and two racing for the same invitation.
func TestHousehold_RealDB_OneHouseholdRuleAndConcurrentAccepts(t *testing.T) {
	_, pool := newTestRepository(t)
	srv := NewLeafLabAPIServer(NewRepository(pool), nil, slog.Default())

	householdIntegSeedUser(t, pool, "household-race-m1", "Manager One", "m1-race@example.com", true)
	householdIntegSeedUser(t, pool, "household-race-m2", "Manager Two", "m2-race@example.com", true)
	daveID := householdIntegSeedUser(t, pool, "household-race-dave", "Dave Joiner", "dave-race@example.com", true)
	frankID := householdIntegSeedUser(t, pool, "household-race-frank", "Frank Joiner", "frank-race@example.com", true)
	graceID := householdIntegSeedUser(t, pool, "household-race-grace", "Grace Joiner", "grace-race@example.com", true)
	henryID := householdIntegSeedUser(t, pool, "household-race-henry", "Henry Creator", "henry-race@example.com", true)

	m1 := householdIntegCtx("household-race-m1")
	m2 := householdIntegCtx("household-race-m2")
	dave := householdIntegCtx("household-race-dave")
	frank := householdIntegCtx("household-race-frank")
	grace := householdIntegCtx("household-race-grace")
	henry := householdIntegCtx("household-race-henry")

	_, err := srv.CreateHousehold(m1, &pb.CreateHouseholdRequest{})
	require.NoError(t, err)
	_, err = srv.CreateHousehold(m2, &pb.CreateHouseholdRequest{})
	require.NoError(t, err)

	// Dave is invited by both households; accepting one refuses the other.
	invM1, err := srv.InviteToHousehold(m1, &pb.InviteToHouseholdRequest{RecipientEmail: "dave-race@example.com"})
	require.NoError(t, err)
	invM2, err := srv.InviteToHousehold(m2, &pb.InviteToHouseholdRequest{RecipientEmail: "dave-race@example.com"})
	require.NoError(t, err)
	_, err = srv.RespondToInvitation(dave, &pb.RespondToInvitationRequest{
		HouseholdInvitationId: invM1.GetHouseholdInvitationId(), Accept: true,
	})
	require.NoError(t, err)
	_, err = srv.RespondToInvitation(dave, &pb.RespondToInvitationRequest{
		HouseholdInvitationId: invM2.GetHouseholdInvitationId(), Accept: true,
	})
	require.Error(t, err)
	assert.Equal(t, codes.AlreadyExists, status.Code(err))
	_, daveHouseholdID := householdIntegOpenMembership(t, pool, daveID)
	var daveMembershipCount int
	require.NoError(t, pool.QueryRow(context.Background(), `
		SELECT count(*) FROM household_membership WHERE leaflab_user_id = $1 AND valid_to IS NULL
	`, daveID).Scan(&daveMembershipCount))
	assert.Equal(t, 1, daveMembershipCount)
	// Inviting Dave again is refused: he is already in a household.
	_, err = srv.InviteToHousehold(m2, &pb.InviteToHouseholdRequest{RecipientEmail: "dave-race@example.com"})
	require.Error(t, err)
	assert.Equal(t, codes.AlreadyExists, status.Code(err))
	// Dave's declined-attempt invitation is still pending; he can decline it.
	_, err = srv.RespondToInvitation(dave, &pb.RespondToInvitationRequest{
		HouseholdInvitationId: invM2.GetHouseholdInvitationId(), Accept: false,
	})
	require.NoError(t, err)

	// Frank is invited by both households and accepts both at the same time.
	invFrankM1, err := srv.InviteToHousehold(m1, &pb.InviteToHouseholdRequest{RecipientEmail: "frank-race@example.com"})
	require.NoError(t, err)
	invFrankM2, err := srv.InviteToHousehold(m2, &pb.InviteToHouseholdRequest{RecipientEmail: "frank-race@example.com"})
	require.NoError(t, err)
	raceErrs := make([]error, 2)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i, invitationID := range []int64{invFrankM1.GetHouseholdInvitationId(), invFrankM2.GetHouseholdInvitationId()} {
		wg.Add(1)
		go func(i int, invitationID int64) {
			defer wg.Done()
			<-start
			_, raceErrs[i] = srv.RespondToInvitation(frank, &pb.RespondToInvitationRequest{
				HouseholdInvitationId: invitationID, Accept: true,
			})
		}(i, invitationID)
	}
	close(start)
	wg.Wait()
	assert.Equal(t, 1, countNilErrors(raceErrs), "exactly one concurrent accept wins: %v", raceErrs)
	for _, err := range raceErrs {
		if err != nil {
			assert.Equal(t, codes.AlreadyExists, status.Code(err))
		}
	}
	require.NoError(t, pool.QueryRow(context.Background(), `
		SELECT count(*) FROM household_membership WHERE leaflab_user_id = $1 AND valid_to IS NULL
	`, frankID).Scan(&daveMembershipCount))
	assert.Equal(t, 1, daveMembershipCount, "a user ends with one open membership after racing accepts")
	assert.Equal(t, 1, householdIntegCount(t, pool, `
		SELECT count(*) FROM household_invitation
		WHERE invitee_leaflab_user_id = $1 AND outcome = 'accepted'
	`, frankID))

	// Grace's one invitation is accepted twice at the same time.
	invGrace, err := srv.InviteToHousehold(m1, &pb.InviteToHouseholdRequest{RecipientEmail: "grace-race@example.com"})
	require.NoError(t, err)
	graceErrs := make([]error, 2)
	startSame := make(chan struct{})
	wg = sync.WaitGroup{}
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-startSame
			_, graceErrs[i] = srv.RespondToInvitation(grace, &pb.RespondToInvitationRequest{
				HouseholdInvitationId: invGrace.GetHouseholdInvitationId(), Accept: true,
			})
		}(i)
	}
	close(startSame)
	wg.Wait()
	assert.Equal(t, 1, countNilErrors(graceErrs), "exactly one of two accepts of the same invitation wins: %v", graceErrs)
	for _, err := range graceErrs {
		if err != nil {
			assert.Contains(t, []codes.Code{codes.NotFound, codes.AlreadyExists}, status.Code(err))
		}
	}
	require.NoError(t, pool.QueryRow(context.Background(), `
		SELECT count(*) FROM household_membership WHERE leaflab_user_id = $1 AND valid_to IS NULL
	`, graceID).Scan(&daveMembershipCount))
	assert.Equal(t, 1, daveMembershipCount)
	assert.Equal(t, 1, householdIntegCount(t, pool, `
		SELECT count(*) FROM household_invitation
		WHERE invitee_leaflab_user_id = $1 AND outcome = 'accepted'
	`, graceID))

	// Henry creates a household twice at the same time: one wins.
	createErrs := make([]error, 2)
	startCreate := make(chan struct{})
	wg = sync.WaitGroup{}
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-startCreate
			_, createErrs[i] = srv.CreateHousehold(henry, &pb.CreateHouseholdRequest{})
		}(i)
	}
	close(startCreate)
	wg.Wait()
	assert.Equal(t, 1, countNilErrors(createErrs), "exactly one concurrent create wins: %v", createErrs)
	for _, err := range createErrs {
		if err != nil {
			assert.Equal(t, codes.AlreadyExists, status.Code(err))
		}
	}
	assert.Equal(t, 1, householdIntegCount(t, pool, `
		SELECT count(*) FROM household_membership WHERE leaflab_user_id = $1 AND valid_to IS NULL
	`, henryID))
	assert.Equal(t, 1, householdIntegCount(t, pool, `
		SELECT count(*) FROM household WHERE created_by_leaflab_user_id = $1
	`, henryID))
	_, daveHousehold := householdIntegOpenMembership(t, pool, daveID)
	assert.Equal(t, daveHousehold, daveHouseholdID)
}

func countNilErrors(errs []error) int {
	n := 0
	for _, err := range errs {
		if err == nil {
			n++
		}
	}
	return n
}
