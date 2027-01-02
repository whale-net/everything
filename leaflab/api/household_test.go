package main

import (
	"bytes"
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/apitoken"
	"github.com/whale-net/everything/libs/go/grpcauth"
	"github.com/whale-net/everything/libs/go/whagent"
)

const (
	householdTestManagerSub = "household-test-manager"
	householdTestManagerID  = int64(11)
	householdTestMemberSub  = "household-test-member"
	householdTestMemberID   = int64(12)
	householdTestAdminSub   = "household-test-admin"
	householdTestAdminID    = int64(13)
	householdTestGrantCli   = "leaflab-mcp-grant"
	householdTestWebClient  = "leaflab-ui"
)

// householdTestRepo is the in-memory repositoryStore and householdStore behind
// the household RPC unit tests.
type householdTestRepo struct {
	*fakeRepository
	recipients      map[string]shareRecipient
	createErr       error
	inviteErr       error
	respondErr      error
	removeErr       error
	cancelErr       error
	leaveErr        error
	createCalls     int
	inviteCalls     int
	respondCalls    int
	removeCalls     int
	cancelCalls     int
	leaveCalls      int
	getView         HouseholdView
	lastCreateID    int64
	lastInviteMg    int64
	lastInviteUser  int64
	lastRespondInv  int64
	lastRespondUser int64
	lastRespondAcc  bool
	lastRemoveMg    int64
	lastRemoveUser  int64
	lastCancelMg    int64
	lastCancelInv   int64
	lastLeaveUser   int64
	lastGetUser     int64
}

func newHouseholdTestRepo() *householdTestRepo {
	fake := newFakeRepository()
	fake.users[householdTestManagerSub] = householdTestManagerID
	fake.users[householdTestMemberSub] = householdTestMemberID
	fake.users[householdTestAdminSub] = householdTestAdminID
	fake.admins[householdTestAdminID] = true
	return &householdTestRepo{fakeRepository: fake, recipients: map[string]shareRecipient{}}
}

func (r *householdTestRepo) FindShareRecipientByEmail(_ context.Context, email string) (shareRecipient, error) {
	return r.recipients[email], nil
}

func (r *householdTestRepo) CreateHousehold(_ context.Context, managerUserID int64) (Household, error) {
	r.createCalls++
	r.lastCreateID = managerUserID
	if r.createErr != nil {
		return Household{}, r.createErr
	}
	return Household{
		HouseholdID:   21,
		ManagerUserID: managerUserID,
		ValidFrom:     time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC),
	}, nil
}

func (r *householdTestRepo) InviteToHousehold(_ context.Context, managerUserID, inviteeUserID int64) (HouseholdInvitationRow, error) {
	r.inviteCalls++
	r.lastInviteMg = managerUserID
	r.lastInviteUser = inviteeUserID
	if r.inviteErr != nil {
		return HouseholdInvitationRow{}, r.inviteErr
	}
	return HouseholdInvitationRow{
		InvitationID:  31,
		HouseholdID:   21,
		InviteeUserID: inviteeUserID,
		ValidFrom:     time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC),
	}, nil
}

func (r *householdTestRepo) RespondToInvitation(_ context.Context, invitationID, inviteeUserID int64, accept bool) error {
	r.respondCalls++
	r.lastRespondInv = invitationID
	r.lastRespondUser = inviteeUserID
	r.lastRespondAcc = accept
	return r.respondErr
}

func (r *householdTestRepo) RemoveMember(_ context.Context, managerUserID, memberUserID int64) error {
	r.removeCalls++
	r.lastRemoveMg = managerUserID
	r.lastRemoveUser = memberUserID
	return r.removeErr
}

func (r *householdTestRepo) CancelInvitation(_ context.Context, managerUserID, invitationID int64) error {
	r.cancelCalls++
	r.lastCancelMg = managerUserID
	r.lastCancelInv = invitationID
	return r.cancelErr
}

func (r *householdTestRepo) LeaveHousehold(_ context.Context, memberUserID int64) error {
	r.leaveCalls++
	r.lastLeaveUser = memberUserID
	return r.leaveErr
}

func (r *householdTestRepo) GetHousehold(_ context.Context, callerUserID int64) (HouseholdView, error) {
	r.lastGetUser = callerUserID
	return r.getView, nil
}

func householdTestWebCtx(subject string, roles ...string) context.Context {
	return grpcauth.ContextWithClaims(context.Background(), &grpcauth.Claims{
		Issuer:   "https://keycloak.test/realms/leaflab",
		Subject:  subject,
		ClientID: householdTestWebClient,
		Roles:    roles,
	})
}

func TestHouseholdInvite_EveryRecipientRefusalCaseReturnsSameMessage(t *testing.T) {
	cases := []struct {
		name      string
		email     string
		recipient shareRecipient
		logReason string
	}{
		{name: "no account", email: "nobody@example.com", recipient: shareRecipient{}, logReason: "no_account"},
		{name: "several accounts", email: "twice@example.com", recipient: shareRecipient{Matches: 2}, logReason: "several_accounts"},
		{
			name:      "unverified email",
			email:     "unverified@example.com",
			recipient: shareRecipient{UserID: 77, DisplayName: "Unverified", Verified: false, Matches: 1},
			logReason: "unverified_email",
		},
		{name: "blank email", email: "   ", recipient: shareRecipient{}, logReason: "no_account"},
	}

	var refusalMessage string
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := newHouseholdTestRepo()
			repo.recipients[tc.email] = tc.recipient
			var logs bytes.Buffer
			srv := NewLeafLabAPIServer(repo, &fakePublisher{}, slog.New(slog.NewTextHandler(&logs, nil)))

			_, err := srv.InviteToHousehold(householdTestWebCtx(householdTestManagerSub), &pb.InviteToHouseholdRequest{
				RecipientEmail: tc.email,
			})
			require.Error(t, err)
			assert.Equal(t, codes.InvalidArgument, status.Code(err))
			msg := status.Convert(err).Message()
			if refusalMessage == "" {
				refusalMessage = msg
			}
			assert.Equal(t, shareRecipientRefusalMessage, msg, "reuses M15-04's one recipient refusal message")
			assert.Equal(t, refusalMessage, msg, "every recipient refusal case must return the identical message")
			assert.NotContains(t, msg, tc.logReason, "the operator reason must never reach the caller")
			assert.Zero(t, repo.inviteCalls, "a refused invitation must create no row")
			assert.Contains(t, logs.String(), "household invitation refused")
			assert.Contains(t, logs.String(), "reason="+tc.logReason, "the operator-visible log names the case")
		})
	}
}

func TestHouseholdRPCs_RefuseNonWebCallerClasses(t *testing.T) {
	callers := []struct {
		name    string
		ctx     context.Context
		code    codes.Code
		message string
	}{
		{
			name: "API token or agent credential",
			ctx: grpcauth.ContextWithClaims(context.Background(), &grpcauth.Claims{
				Issuer: apitoken.Issuer, Subject: householdTestManagerSub, Roles: []string{adminRole},
			}),
			code:    codes.PermissionDenied,
			message: householdWebOnlyRefusalMessage,
		},
		{
			name: "agent or export grant sign-in",
			ctx: grpcauth.ContextWithClaims(context.Background(), &grpcauth.Claims{
				Issuer: "https://keycloak.test/realms/leaflab", Subject: householdTestManagerSub,
				ClientID: householdTestGrantCli, Roles: []string{adminRole},
			}),
			code:    codes.PermissionDenied,
			message: householdWebOnlyRefusalMessage,
		},
		{
			name:    "setup-agent claim caller",
			ctx:     withClaimCaller(householdTestWebCtx(householdTestManagerSub, adminRole), &whagent.Claim{}),
			code:    codes.PermissionDenied,
			message: householdWebOnlyRefusalMessage,
		},
		{
			name:    "unauthenticated",
			ctx:     context.Background(),
			code:    codes.Unauthenticated,
			message: "authentication required",
		},
	}

	type call struct {
		name string
		fn   func(*LeafLabAPIServer, context.Context) error
	}
	calls := []call{
		{"CreateHousehold", func(s *LeafLabAPIServer, ctx context.Context) error {
			_, err := s.CreateHousehold(ctx, &pb.CreateHouseholdRequest{})
			return err
		}},
		{"InviteToHousehold", func(s *LeafLabAPIServer, ctx context.Context) error {
			_, err := s.InviteToHousehold(ctx, &pb.InviteToHouseholdRequest{RecipientEmail: "friend@example.com"})
			return err
		}},
		{"RespondToInvitation", func(s *LeafLabAPIServer, ctx context.Context) error {
			_, err := s.RespondToInvitation(ctx, &pb.RespondToInvitationRequest{HouseholdInvitationId: 31, Accept: true})
			return err
		}},
		{"RemoveMember", func(s *LeafLabAPIServer, ctx context.Context) error {
			_, err := s.RemoveMember(ctx, &pb.RemoveMemberRequest{LeaflabUserId: householdTestMemberID})
			return err
		}},
		{"CancelInvitation", func(s *LeafLabAPIServer, ctx context.Context) error {
			_, err := s.CancelInvitation(ctx, &pb.CancelInvitationRequest{HouseholdInvitationId: 31})
			return err
		}},
		{"LeaveHousehold", func(s *LeafLabAPIServer, ctx context.Context) error {
			_, err := s.LeaveHousehold(ctx, &pb.LeaveHouseholdRequest{})
			return err
		}},
		{"GetHousehold", func(s *LeafLabAPIServer, ctx context.Context) error {
			_, err := s.GetHousehold(ctx, &pb.GetHouseholdRequest{})
			return err
		}},
	}

	for _, caller := range callers {
		for _, c := range calls {
			t.Run(caller.name+"/"+c.name, func(t *testing.T) {
				repo := newHouseholdTestRepo()
				repo.recipients["friend@example.com"] = shareRecipient{UserID: 77, DisplayName: "Friend", Verified: true, Matches: 1}
				srv := NewLeafLabAPIServer(repo, &fakePublisher{}, slog.Default()).
					WithGrantClientID(householdTestGrantCli)

				err := c.fn(srv, caller.ctx)
				require.Error(t, err)
				assert.Equal(t, caller.code, status.Code(err))
				assert.Contains(t, status.Convert(err).Message(), caller.message)
				assert.Zero(t, repo.createCalls+repo.inviteCalls+repo.respondCalls+
					repo.removeCalls+repo.cancelCalls+repo.leaveCalls,
					"a refused caller must change nothing")
				assert.Zero(t, repo.lastGetUser, "a refused caller must not read a household")
			})
		}
	}
}

func TestHouseholdRPCs_AdminGainsNothingForAnotherUser(t *testing.T) {
	repo := newHouseholdTestRepo()
	repo.recipients["friend@example.com"] = shareRecipient{UserID: 77, DisplayName: "Friend", Verified: true, Matches: 1}
	repo.removeErr = ErrHouseholdNotManager
	repo.cancelErr = ErrHouseholdNotManager
	repo.inviteErr = ErrHouseholdNotManager
	repo.leaveErr = ErrNotInHousehold
	repo.respondErr = ErrHouseholdInvitationNotFound
	admin := householdTestWebCtx(householdTestAdminSub, adminRole)
	srv := NewLeafLabAPIServer(repo, &fakePublisher{}, slog.Default())

	_, err := srv.InviteToHousehold(admin, &pb.InviteToHouseholdRequest{RecipientEmail: "friend@example.com"})
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	assert.Equal(t, householdTestAdminID, repo.lastInviteMg, "the caller is the manager the store checks")

	_, err = srv.RemoveMember(admin, &pb.RemoveMemberRequest{LeaflabUserId: householdTestMemberID})
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	assert.Equal(t, householdTestAdminID, repo.lastRemoveMg)

	_, err = srv.CancelInvitation(admin, &pb.CancelInvitationRequest{HouseholdInvitationId: 31})
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	assert.Equal(t, householdTestAdminID, repo.lastCancelMg)

	_, err = srv.LeaveHousehold(admin, &pb.LeaveHouseholdRequest{})
	require.Error(t, err)
	assert.Equal(t, codes.FailedPrecondition, status.Code(err))
	assert.Equal(t, householdTestAdminID, repo.lastLeaveUser)

	_, err = srv.RespondToInvitation(admin, &pb.RespondToInvitationRequest{HouseholdInvitationId: 31, Accept: true})
	require.Error(t, err)
	assert.Equal(t, codes.NotFound, status.Code(err))
	assert.Equal(t, householdTestAdminID, repo.lastRespondUser)

	view, err := srv.GetHousehold(admin, &pb.GetHouseholdRequest{})
	require.NoError(t, err)
	assert.Equal(t, householdTestAdminID, repo.lastGetUser)
	assert.False(t, view.GetHasHousehold())
}

func TestHouseholdRPCs_ErrorMappings(t *testing.T) {
	cases := []struct {
		name string
		set  func(*householdTestRepo)
		call func(*LeafLabAPIServer, context.Context) error
		code codes.Code
		msg  string
	}{
		{
			name: "create while already in a household",
			set:  func(r *householdTestRepo) { r.createErr = ErrHouseholdAlreadyJoined },
			call: func(s *LeafLabAPIServer, ctx context.Context) error {
				_, err := s.CreateHousehold(ctx, &pb.CreateHouseholdRequest{})
				return err
			},
			code: codes.AlreadyExists, msg: "you are already in a household",
		},
		{
			name: "invite from a non-manager",
			set:  func(r *householdTestRepo) { r.inviteErr = ErrHouseholdNotManager },
			call: func(s *LeafLabAPIServer, ctx context.Context) error {
				_, err := s.InviteToHousehold(ctx, &pb.InviteToHouseholdRequest{RecipientEmail: "friend@example.com"})
				return err
			},
			code: codes.PermissionDenied, msg: "only the household manager can invite someone",
		},
		{
			name: "invite someone already in a household",
			set:  func(r *householdTestRepo) { r.inviteErr = ErrHouseholdInviteeInHousehold },
			call: func(s *LeafLabAPIServer, ctx context.Context) error {
				_, err := s.InviteToHousehold(ctx, &pb.InviteToHouseholdRequest{RecipientEmail: "friend@example.com"})
				return err
			},
			code: codes.AlreadyExists, msg: "that person is already in a household",
		},
		{
			name: "invite someone already invited",
			set:  func(r *householdTestRepo) { r.inviteErr = ErrHouseholdInvitationAlreadyOpen },
			call: func(s *LeafLabAPIServer, ctx context.Context) error {
				_, err := s.InviteToHousehold(ctx, &pb.InviteToHouseholdRequest{RecipientEmail: "friend@example.com"})
				return err
			},
			code: codes.AlreadyExists, msg: "that person already has a pending invitation",
		},
		{
			name: "respond to an invitation that is not the caller's",
			set:  func(r *householdTestRepo) { r.respondErr = ErrHouseholdInvitationNotFound },
			call: func(s *LeafLabAPIServer, ctx context.Context) error {
				_, err := s.RespondToInvitation(ctx, &pb.RespondToInvitationRequest{HouseholdInvitationId: 31, Accept: true})
				return err
			},
			code: codes.NotFound, msg: "household invitation not found",
		},
		{
			name: "accept while already in a household",
			set:  func(r *householdTestRepo) { r.respondErr = ErrHouseholdAlreadyJoined },
			call: func(s *LeafLabAPIServer, ctx context.Context) error {
				_, err := s.RespondToInvitation(ctx, &pb.RespondToInvitationRequest{HouseholdInvitationId: 31, Accept: true})
				return err
			},
			code: codes.AlreadyExists, msg: "you are already in a household",
		},
		{
			name: "remove from a non-manager",
			set:  func(r *householdTestRepo) { r.removeErr = ErrHouseholdNotManager },
			call: func(s *LeafLabAPIServer, ctx context.Context) error {
				_, err := s.RemoveMember(ctx, &pb.RemoveMemberRequest{LeaflabUserId: householdTestMemberID})
				return err
			},
			code: codes.PermissionDenied, msg: "only the household manager can remove a member",
		},
		{
			name: "remove a non-member or stranger",
			set:  func(r *householdTestRepo) { r.removeErr = ErrHouseholdMemberNotFound },
			call: func(s *LeafLabAPIServer, ctx context.Context) error {
				_, err := s.RemoveMember(ctx, &pb.RemoveMemberRequest{LeaflabUserId: 999})
				return err
			},
			code: codes.NotFound, msg: "household member not found",
		},
		{
			name: "remove the manager",
			set:  func(r *householdTestRepo) { r.removeErr = ErrHouseholdManagerNotRemovable },
			call: func(s *LeafLabAPIServer, ctx context.Context) error {
				_, err := s.RemoveMember(ctx, &pb.RemoveMemberRequest{LeaflabUserId: householdTestManagerID})
				return err
			},
			code: codes.FailedPrecondition, msg: "the household manager cannot be removed",
		},
		{
			name: "cancel from a non-manager",
			set:  func(r *householdTestRepo) { r.cancelErr = ErrHouseholdNotManager },
			call: func(s *LeafLabAPIServer, ctx context.Context) error {
				_, err := s.CancelInvitation(ctx, &pb.CancelInvitationRequest{HouseholdInvitationId: 31})
				return err
			},
			code: codes.PermissionDenied, msg: "only the household manager can cancel an invitation",
		},
		{
			name: "cancel an unknown or closed invitation",
			set:  func(r *householdTestRepo) { r.cancelErr = ErrHouseholdInvitationNotFound },
			call: func(s *LeafLabAPIServer, ctx context.Context) error {
				_, err := s.CancelInvitation(ctx, &pb.CancelInvitationRequest{HouseholdInvitationId: 31})
				return err
			},
			code: codes.NotFound, msg: "household invitation not found",
		},
		{
			name: "leave while in no household",
			set:  func(r *householdTestRepo) { r.leaveErr = ErrNotInHousehold },
			call: func(s *LeafLabAPIServer, ctx context.Context) error {
				_, err := s.LeaveHousehold(ctx, &pb.LeaveHouseholdRequest{})
				return err
			},
			code: codes.FailedPrecondition, msg: "you are not in a household",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := newHouseholdTestRepo()
			repo.recipients["friend@example.com"] = shareRecipient{UserID: 77, DisplayName: "Friend", Verified: true, Matches: 1}
			tc.set(repo)
			srv := NewLeafLabAPIServer(repo, &fakePublisher{}, slog.Default())

			err := tc.call(srv, householdTestWebCtx(householdTestManagerSub))
			require.Error(t, err)
			assert.Equal(t, tc.code, status.Code(err))
			assert.Contains(t, status.Convert(err).Message(), tc.msg)
		})
	}
}

func TestHousehold_InviteBindsAccountNotEmailText(t *testing.T) {
	repo := newHouseholdTestRepo()
	repo.recipients["friend@example.com"] = shareRecipient{UserID: 77, DisplayName: "Friend", Verified: true, Matches: 1}
	srv := NewLeafLabAPIServer(repo, &fakePublisher{}, slog.Default())

	resp, err := srv.InviteToHousehold(householdTestWebCtx(householdTestManagerSub), &pb.InviteToHouseholdRequest{
		RecipientEmail: "  friend@example.com  ",
	})
	require.NoError(t, err)
	assert.NotZero(t, resp.GetHouseholdInvitationId())
	require.NotNil(t, resp.GetSince())
	assert.Equal(t, householdTestManagerID, repo.lastInviteMg)
	assert.Equal(t, int64(77), repo.lastInviteUser, "the invitation binds the resolved account, not the email text")
}

func TestHousehold_RespondPassesInvitationAndChoice(t *testing.T) {
	repo := newHouseholdTestRepo()
	srv := NewLeafLabAPIServer(repo, &fakePublisher{}, slog.Default())

	_, err := srv.RespondToInvitation(householdTestWebCtx(householdTestMemberSub), &pb.RespondToInvitationRequest{
		HouseholdInvitationId: 31, Accept: false,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(31), repo.lastRespondInv)
	assert.Equal(t, householdTestMemberID, repo.lastRespondUser)
	assert.False(t, repo.lastRespondAcc, "declining passes accept=false")
}

func TestHousehold_GetShowsHouseholdToMembersAndOwnInvitationOnlyToInvitee(t *testing.T) {
	since := time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)
	invitation := &HouseholdInvitationRow{
		InvitationID:       41,
		HouseholdID:        21,
		InviteeUserID:      householdTestMemberID,
		InviteeDisplayName: "Member Name",
		InviterDisplayName: "Manager Name",
		ValidFrom:          since,
	}

	t.Run("manager sees members and pending invitations", func(t *testing.T) {
		repo := newHouseholdTestRepo()
		repo.getView = HouseholdView{
			Household:       Household{HouseholdID: 21, ManagerUserID: householdTestManagerID, ValidFrom: since},
			ManagerName:     "Manager Name",
			CallerIsManager: true,
			Members: []HouseholdMemberRow{
				{MembershipID: 1, HouseholdID: 21, UserID: householdTestManagerID, DisplayName: "Manager Name", IsManager: true, ValidFrom: since},
				{MembershipID: 2, HouseholdID: 21, UserID: householdTestMemberID, DisplayName: "Member Name", IsManager: false, ValidFrom: since},
			},
			Invitations: []HouseholdInvitationRow{*invitation},
		}
		srv := NewLeafLabAPIServer(repo, &fakePublisher{}, slog.Default())

		resp, err := srv.GetHousehold(householdTestWebCtx(householdTestManagerSub), &pb.GetHouseholdRequest{})
		require.NoError(t, err)
		assert.True(t, resp.GetHasHousehold())
		assert.Equal(t, int64(21), resp.GetHouseholdId())
		assert.Equal(t, "Manager Name", resp.GetManagerDisplayName())
		assert.True(t, resp.GetCallerIsManager())
		require.Len(t, resp.GetMembers(), 2)
		assert.Equal(t, "Member Name", resp.GetMembers()[1].GetDisplayName())
		assert.False(t, resp.GetMembers()[1].GetIsManager())
		assert.Equal(t, since.Unix(), resp.GetMembers()[1].GetSince().AsTime().Unix())
		require.Len(t, resp.GetInvitations(), 1)
		assert.Equal(t, int64(41), resp.GetInvitations()[0].GetHouseholdInvitationId())
		assert.Equal(t, "Member Name", resp.GetInvitations()[0].GetInviteeDisplayName())
		assert.Nil(t, resp.GetOwnInvitation())
	})

	t.Run("invitee sees only their own invitation", func(t *testing.T) {
		repo := newHouseholdTestRepo()
		repo.getView = HouseholdView{OwnInvitation: invitation}
		srv := NewLeafLabAPIServer(repo, &fakePublisher{}, slog.Default())

		resp, err := srv.GetHousehold(householdTestWebCtx(householdTestMemberSub), &pb.GetHouseholdRequest{})
		require.NoError(t, err)
		assert.False(t, resp.GetHasHousehold())
		assert.Empty(t, resp.GetMembers())
		assert.Empty(t, resp.GetInvitations())
		require.NotNil(t, resp.GetOwnInvitation())
		assert.Equal(t, int64(41), resp.GetOwnInvitation().GetHouseholdInvitationId())
		assert.Equal(t, "Manager Name", resp.GetOwnInvitation().GetInviterDisplayName())
	})

	t.Run("outsider and missing account see the same empty answer", func(t *testing.T) {
		for _, sub := range []string{householdTestAdminSub, "household-test-no-row"} {
			repo := newHouseholdTestRepo()
			srv := NewLeafLabAPIServer(repo, &fakePublisher{}, slog.Default())

			resp, err := srv.GetHousehold(householdTestWebCtx(sub), &pb.GetHouseholdRequest{})
			require.NoError(t, err)
			assert.False(t, resp.GetHasHousehold())
			assert.Empty(t, resp.GetMembers())
			assert.Empty(t, resp.GetInvitations())
			assert.Nil(t, resp.GetOwnInvitation())
		}
	})
}
