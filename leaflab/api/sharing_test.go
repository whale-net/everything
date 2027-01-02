package main

import (
	"bytes"
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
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
	sharingTestOwnerSub    = "sharing-test-owner"
	sharingTestOwnerID     = int64(1)
	sharingTestRecipientID = int64(2)
	sharingTestBoardID     = int64(10)
	sharingTestGrantClient = "leaflab-mcp-grant"
	sharingTestWebClient   = "leaflab-ui"
)

// sharingTestRepo is the in-memory repositoryStore and sharingStore behind the
// share management unit tests.
type sharingTestRepo struct {
	*fakeRepository
	recipients     map[string]shareRecipient
	shares         []BoardShare
	nextShareID    int64
	endErr         error
	withMe         []SharedWithMeRow
	byMe           []SharedByMeRow
	withMeUserID   int64
	byMeUserID     int64
	createCalls    int
	endCalls       int
	createShareErr error
}

func newSharingTestRepo() *sharingTestRepo {
	fake := newFakeRepository()
	fake.users[sharingTestOwnerSub] = sharingTestOwnerID
	fake.boardIdentity[sharingTestBoardID] = BoardIdentity{DeviceID: "sharing-test-dev"}
	fake.owners[sharingTestBoardID] = sharingTestOwnerID
	return &sharingTestRepo{
		fakeRepository: fake,
		recipients:     map[string]shareRecipient{},
	}
}

func (r *sharingTestRepo) FindShareRecipientByEmail(_ context.Context, email string) (shareRecipient, error) {
	return r.recipients[email], nil
}

func (r *sharingTestRepo) CreateBoardShare(_ context.Context, boardID, recipientUserID, ownerUserID int64) (BoardShare, error) {
	r.createCalls++
	if r.createShareErr != nil {
		return BoardShare{}, r.createShareErr
	}
	if r.owners[boardID] != ownerUserID {
		return BoardShare{}, ErrNotBoardOwner
	}
	for _, s := range r.shares {
		if s.BoardID == boardID && s.RecipientUserID == recipientUserID && s.ValidTo == nil {
			return BoardShare{}, ErrBoardShareAlreadyOpen
		}
	}
	r.nextShareID++
	share := BoardShare{
		BoardShareID:    r.nextShareID,
		BoardID:         boardID,
		RecipientUserID: recipientUserID,
		ValidFrom:       time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC),
		CreatedByUserID: ownerUserID,
	}
	r.shares = append(r.shares, share)
	return share, nil
}

func (r *sharingTestRepo) EndBoardShare(_ context.Context, shareID, enderUserID int64) error {
	r.endCalls++
	if r.endErr != nil {
		return r.endErr
	}
	for i := range r.shares {
		s := &r.shares[i]
		if s.BoardShareID == shareID && s.ValidTo == nil {
			endedAt := time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC)
			s.ValidTo = &endedAt
			s.EndedByUserID = &enderUserID
			return nil
		}
	}
	return ErrBoardShareNotFound
}

func (r *sharingTestRepo) BoardShareBoardID(_ context.Context, shareID int64) (int64, error) {
	for _, s := range r.shares {
		if s.BoardShareID == shareID && s.ValidTo == nil {
			return s.BoardID, nil
		}
	}
	return 0, pgx.ErrNoRows
}

func (r *sharingTestRepo) ListSharesWithRecipient(_ context.Context, recipientUserID int64) ([]SharedWithMeRow, error) {
	r.withMeUserID = recipientUserID
	return r.withMe, nil
}

func (r *sharingTestRepo) ListSharesByOwner(_ context.Context, ownerUserID int64) ([]SharedByMeRow, error) {
	r.byMeUserID = ownerUserID
	return r.byMe, nil
}

func sharingTestWebCtx(subject string, roles ...string) context.Context {
	return grpcauth.ContextWithClaims(context.Background(), &grpcauth.Claims{
		Issuer:   "https://keycloak.test/realms/leaflab",
		Subject:  subject,
		ClientID: sharingTestWebClient,
		Roles:    roles,
	})
}

func TestShareBoard_EveryRecipientRefusalCaseReturnsSameMessage(t *testing.T) {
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
			recipient: shareRecipient{UserID: sharingTestRecipientID, DisplayName: "Unverified", Verified: false, Matches: 1},
			logReason: "unverified_email",
		},
		{name: "empty email", email: "   ", recipient: shareRecipient{}, logReason: "no_account"},
	}

	var refusalMessage string
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := newSharingTestRepo()
			repo.recipients[tc.email] = tc.recipient
			var logs bytes.Buffer
			srv := NewLeafLabAPIServer(repo, &fakePublisher{}, slog.New(slog.NewTextHandler(&logs, nil)))

			_, err := srv.ShareBoard(sharingTestWebCtx(sharingTestOwnerSub), &pb.ShareBoardRequest{
				BoardId:        sharingTestBoardID,
				RecipientEmail: tc.email,
			})
			require.Error(t, err)
			assert.Equal(t, codes.InvalidArgument, status.Code(err))
			msg := status.Convert(err).Message()
			if refusalMessage == "" {
				refusalMessage = msg
			}
			assert.Equal(t, refusalMessage, msg, "every recipient refusal case must return the identical message")
			assert.NotContains(t, msg, tc.logReason, "the operator reason must never reach the caller")
			assert.Zero(t, repo.createCalls, "a refused share must create no row")
			assert.Contains(t, logs.String(), "board share refused")
			assert.Contains(t, logs.String(), "reason="+tc.logReason, "the operator-visible log names the case")
		})
	}
}

func TestShareBoardAndEndBoardShare_RefuseNonWebCallerClasses(t *testing.T) {
	callers := []struct {
		name    string
		ctx     context.Context
		code    codes.Code
		message string
	}{
		{
			name: "API token or agent credential",
			ctx: grpcauth.ContextWithClaims(context.Background(), &grpcauth.Claims{
				Issuer: apitoken.Issuer, Subject: sharingTestOwnerSub, Roles: []string{adminRole},
			}),
			code:    codes.PermissionDenied,
			message: sharingWebOnlyRefusalMessage,
		},
		{
			name: "agent or export grant sign-in",
			ctx: grpcauth.ContextWithClaims(context.Background(), &grpcauth.Claims{
				Issuer: "https://keycloak.test/realms/leaflab", Subject: sharingTestOwnerSub,
				ClientID: sharingTestGrantClient, Roles: []string{adminRole},
			}),
			code:    codes.PermissionDenied,
			message: sharingWebOnlyRefusalMessage,
		},
		{
			name:    "setup-agent claim caller",
			ctx:     withClaimCaller(sharingTestWebCtx(sharingTestOwnerSub, adminRole), &whagent.Claim{}),
			code:    codes.PermissionDenied,
			message: sharingWebOnlyRefusalMessage,
		},
		{
			name:    "unauthenticated",
			ctx:     context.Background(),
			code:    codes.Unauthenticated,
			message: "authentication required",
		},
	}

	for _, caller := range callers {
		t.Run(caller.name, func(t *testing.T) {
			repo := newSharingTestRepo()
			repo.recipients["friend@example.com"] = shareRecipient{UserID: sharingTestRecipientID, DisplayName: "Friend", Verified: true, Matches: 1}
			srv := NewLeafLabAPIServer(repo, &fakePublisher{}, slog.Default()).
				WithGrantClientID(sharingTestGrantClient)

			_, err := srv.ShareBoard(caller.ctx, &pb.ShareBoardRequest{
				BoardId:        sharingTestBoardID,
				RecipientEmail: "friend@example.com",
			})
			require.Error(t, err)
			assert.Equal(t, caller.code, status.Code(err))
			assert.Contains(t, status.Convert(err).Message(), caller.message)
			assert.Zero(t, repo.createCalls, "a refused caller must not create a share")

			_, err = srv.EndBoardShare(caller.ctx, &pb.EndBoardShareRequest{BoardShareId: 1})
			require.Error(t, err)
			assert.Equal(t, caller.code, status.Code(err))
			assert.Contains(t, status.Convert(err).Message(), caller.message)
			assert.Zero(t, repo.endCalls, "a refused caller must not end a share")
		})
	}
}

func TestShareBoard_RefusesNonOwnerIncludingAdminForAnotherUser(t *testing.T) {
	repo := newSharingTestRepo()
	repo.users["sharing-test-admin"] = int64(99)
	repo.admins[99] = true
	repo.users["sharing-test-stranger"] = int64(98)
	repo.recipients["friend@example.com"] = shareRecipient{UserID: sharingTestRecipientID, DisplayName: "Friend", Verified: true, Matches: 1}
	srv := NewLeafLabAPIServer(repo, &fakePublisher{}, slog.Default())

	for name, ctx := range map[string]context.Context{
		"admin not the owner":  sharingTestWebCtx("sharing-test-admin", adminRole),
		"unrelated signed-in":  sharingTestWebCtx("sharing-test-stranger"),
		"unknown leaflab_user": sharingTestWebCtx("sharing-test-missing"),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := srv.ShareBoard(ctx, &pb.ShareBoardRequest{
				BoardId:        sharingTestBoardID,
				RecipientEmail: "friend@example.com",
			})
			require.Error(t, err)
			assert.Equal(t, codes.PermissionDenied, status.Code(err))
			assert.Zero(t, repo.createCalls)
		})
	}
}

func TestShareBoard_OwnerSharesViewOnlyRecipientAccount(t *testing.T) {
	repo := newSharingTestRepo()
	repo.recipients["friend@example.com"] = shareRecipient{UserID: sharingTestRecipientID, DisplayName: "Friend", Verified: true, Matches: 1}
	srv := NewLeafLabAPIServer(repo, &fakePublisher{}, slog.Default())

	resp, err := srv.ShareBoard(sharingTestWebCtx(sharingTestOwnerSub), &pb.ShareBoardRequest{
		BoardId:        sharingTestBoardID,
		RecipientEmail: "friend@example.com",
	})
	require.NoError(t, err)
	assert.NotZero(t, resp.BoardShareId)
	require.NotNil(t, resp.Since)
	require.Len(t, repo.shares, 1)
	assert.Equal(t, sharingTestRecipientID, repo.shares[0].RecipientUserID, "the grant binds the recipient account, not the email text")
	assert.Equal(t, sharingTestOwnerID, repo.shares[0].CreatedByUserID)

	_, err = srv.ShareBoard(sharingTestWebCtx(sharingTestOwnerSub), &pb.ShareBoardRequest{
		BoardId:        sharingTestBoardID,
		RecipientEmail: "friend@example.com",
	})
	require.Error(t, err)
	assert.Equal(t, codes.AlreadyExists, status.Code(err))
}

func TestListShares_ReturnsBothDirectionsForCaller(t *testing.T) {
	repo := newSharingTestRepo()
	since := time.Date(2027, 1, 3, 4, 5, 6, 0, time.UTC)
	repo.withMe = []SharedWithMeRow{{
		BoardShareID: 11, BoardID: 21, BoardName: "Shared Board",
		OwnerDisplayName: "Owner Name", ViewOnly: true, Since: since,
	}}
	repo.byMe = []SharedByMeRow{{
		BoardShareID: 12, BoardID: sharingTestBoardID, BoardName: "My Board",
		RecipientDisplayName: "Recipient Name", ViewOnly: true, Since: since,
	}}
	srv := NewLeafLabAPIServer(repo, &fakePublisher{}, slog.Default())

	resp, err := srv.ListShares(sharingTestWebCtx(sharingTestOwnerSub), &pb.ListSharesRequest{})
	require.NoError(t, err)
	assert.Equal(t, sharingTestOwnerID, repo.withMeUserID)
	assert.Equal(t, sharingTestOwnerID, repo.byMeUserID)

	require.Len(t, resp.SharedWithMe, 1)
	assert.Equal(t, int64(11), resp.SharedWithMe[0].BoardShareId)
	assert.Equal(t, int64(21), resp.SharedWithMe[0].BoardId)
	assert.Equal(t, "Shared Board", resp.SharedWithMe[0].BoardName)
	assert.Equal(t, "Owner Name", resp.SharedWithMe[0].OwnerDisplayName)
	assert.True(t, resp.SharedWithMe[0].ViewOnly)
	assert.Equal(t, since.Unix(), resp.SharedWithMe[0].Since.AsTime().Unix())

	require.Len(t, resp.SharedByMe, 1)
	assert.Equal(t, int64(12), resp.SharedByMe[0].BoardShareId)
	assert.Equal(t, "My Board", resp.SharedByMe[0].BoardName)
	assert.Equal(t, "Recipient Name", resp.SharedByMe[0].RecipientDisplayName)
	assert.True(t, resp.SharedByMe[0].ViewOnly)
	assert.Equal(t, since.Unix(), resp.SharedByMe[0].Since.AsTime().Unix())
}

func TestListShares_UnauthenticatedRefused(t *testing.T) {
	srv := NewLeafLabAPIServer(newSharingTestRepo(), &fakePublisher{}, slog.Default())
	_, err := srv.ListShares(context.Background(), &pb.ListSharesRequest{})
	require.Error(t, err)
	assert.Equal(t, codes.Unauthenticated, status.Code(err))
}

func TestEndBoardShare_NotFoundMapsToGRPCNotFound(t *testing.T) {
	repo := newSharingTestRepo()
	repo.endErr = ErrBoardShareNotFound
	srv := NewLeafLabAPIServer(repo, &fakePublisher{}, slog.Default())

	_, err := srv.EndBoardShare(sharingTestWebCtx(sharingTestOwnerSub), &pb.EndBoardShareRequest{BoardShareId: 404})
	require.Error(t, err)
	assert.Equal(t, codes.NotFound, status.Code(err))
}
