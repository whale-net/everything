//go:build integration

package main

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/apitoken"
	"github.com/whale-net/everything/libs/go/grpcauth"
)

const (
	sharingIntegOwnerSub     = "sharing-integ-owner"
	sharingIntegFriendSub    = "sharing-integ-friend"
	sharingIntegStrangerSub  = "sharing-integ-stranger"
	sharingIntegAdminSub     = "sharing-integ-admin"
	sharingIntegGrantClient  = "leaflab-mcp-grant"
	sharingIntegWebClient    = "leaflab-ui"
	sharingIntegMethodPrefix = "/leaflab.api.v1.LeafLabAPI/"
)

func sharingIntegSeedUser(t *testing.T, pool *pgxpool.Pool, sub, displayName, email string, verified bool) int64 {
	t.Helper()
	var id int64
	err := pool.QueryRow(context.Background(), `
		INSERT INTO leaflab_user (oidc_sub, display_name, email, email_verified)
		VALUES ($1, $2, $3, $4)
		RETURNING leaflab_user_id
	`, sub, displayName, email, verified).Scan(&id)
	require.NoError(t, err)
	return id
}

func sharingIntegCtx(sub string, roles ...string) context.Context {
	return grpcauth.ContextWithClaims(context.Background(), &grpcauth.Claims{
		Issuer:   "https://keycloak.test/realms/leaflab",
		Subject:  sub,
		ClientID: sharingIntegWebClient,
		Roles:    roles,
	})
}

func sharingIntegBoard(t *testing.T, pool *pgxpool.Pool, deviceID, name string, ownerID int64) int64 {
	t.Helper()
	boardID := seedBoard(t, pool, deviceID)
	_, err := pool.Exec(context.Background(), `UPDATE board SET name = $1 WHERE board_id = $2`, name, boardID)
	require.NoError(t, err)
	openBoardOwnerHistory(t, pool, boardID, ownerID)
	return boardID
}

func sharingIntegCountShares(t *testing.T, pool *pgxpool.Pool) int {
	t.Helper()
	var n int
	require.NoError(t, pool.QueryRow(context.Background(), `SELECT count(*) FROM board_share`).Scan(&n))
	return n
}

func sharingIntegShareValidTo(t *testing.T, pool *pgxpool.Pool, shareID int64) *time.Time {
	t.Helper()
	var validTo *time.Time
	require.NoError(t, pool.QueryRow(context.Background(),
		`SELECT valid_to FROM board_share WHERE board_share_id = $1`, shareID).Scan(&validTo))
	return validTo
}

func sharingIntegShareRow(t *testing.T, pool *pgxpool.Pool, shareID int64) (recipientID, creatorID int64, validTo *time.Time, endedBy *int64) {
	t.Helper()
	require.NoError(t, pool.QueryRow(context.Background(), `
		SELECT recipient_leaflab_user_id, created_by_leaflab_user_id, valid_to, ended_by_leaflab_user_id
		FROM board_share WHERE board_share_id = $1
	`, shareID).Scan(&recipientID, &creatorID, &validTo, &endedBy))
	return recipientID, creatorID, validTo, endedBy
}

// TestSharing_RealDB_ShareListAndEndKeepsHistory exercises the full share
// lifecycle against the real schema: share by exact email, list both
// directions, end by recipient and by owner, and keep every ended row as
// history that never revives.
func TestSharing_RealDB_ShareListAndEndKeepsHistory(t *testing.T) {
	ctx := context.Background()
	repo, pool := newTestRepository(t)
	srv := NewLeafLabAPIServer(repo, nil, slog.Default())

	ownerID := sharingIntegSeedUser(t, pool, sharingIntegOwnerSub, "Alice Owner", "alice@example.com", true)
	friendID := sharingIntegSeedUser(t, pool, sharingIntegFriendSub, "Bob Friend", "bob@example.com", true)
	sharingIntegSeedUser(t, pool, sharingIntegStrangerSub, "Stranger", "stranger@example.com", true)
	adminID := sharingIntegSeedUser(t, pool, sharingIntegAdminSub, "Admin", "admin@example.com", true)
	require.NoError(t, repo.GrantRole(ctx, adminID, adminRole))

	boardID := sharingIntegBoard(t, pool, "sharing-integ-board", "Greenhouse", ownerID)

	alice := sharingIntegCtx(sharingIntegOwnerSub)
	bob := sharingIntegCtx(sharingIntegFriendSub)

	shared, err := srv.ShareBoard(alice, &pb.ShareBoardRequest{
		BoardId: boardID, RecipientEmail: "bob@example.com",
	})
	require.NoError(t, err)
	require.NotZero(t, shared.BoardShareId)
	require.NotNil(t, shared.Since)

	// The grant binds the recipient account, not the email text, under the
	// board's open ownership period.
	recipientID, creatorID, validTo, endedBy := sharingIntegShareRow(t, pool, shared.BoardShareId)
	assert.Equal(t, friendID, recipientID)
	assert.Equal(t, ownerID, creatorID)
	assert.Nil(t, validTo)
	assert.Nil(t, endedBy)
	var ownershipBoundShares int
	require.NoError(t, pool.QueryRow(ctx, `
		SELECT count(*) FROM board_share bs
		JOIN board_owner_history boh USING (board_owner_history_id)
		WHERE bs.board_share_id = $1 AND boh.board_id = $2
		  AND boh.leaflab_user_id = $3 AND boh.valid_to IS NULL
	`, shared.BoardShareId, boardID, ownerID).Scan(&ownershipBoundShares))
	assert.Equal(t, 1, ownershipBoundShares)

	// A second open share for the same board and recipient is refused.
	_, err = srv.ShareBoard(alice, &pb.ShareBoardRequest{BoardId: boardID, RecipientEmail: "bob@example.com"})
	require.Error(t, err)
	assert.Equal(t, codes.AlreadyExists, status.Code(err))

	// Both directions of the list name the board and the other person, view
	// only, with the share's start time.
	bobList, err := srv.ListShares(bob, &pb.ListSharesRequest{})
	require.NoError(t, err)
	require.Len(t, bobList.SharedWithMe, 1)
	assert.Equal(t, shared.BoardShareId, bobList.SharedWithMe[0].BoardShareId)
	assert.Equal(t, boardID, bobList.SharedWithMe[0].BoardId)
	assert.Equal(t, "Greenhouse", bobList.SharedWithMe[0].BoardName)
	assert.Equal(t, "Alice Owner", bobList.SharedWithMe[0].OwnerDisplayName)
	assert.True(t, bobList.SharedWithMe[0].ViewOnly)
	assert.Equal(t, shared.Since.AsTime().Unix(), bobList.SharedWithMe[0].Since.AsTime().Unix())
	assert.Empty(t, bobList.SharedByMe)

	aliceList, err := srv.ListShares(alice, &pb.ListSharesRequest{})
	require.NoError(t, err)
	require.Len(t, aliceList.SharedByMe, 1)
	assert.Equal(t, shared.BoardShareId, aliceList.SharedByMe[0].BoardShareId)
	assert.Equal(t, boardID, aliceList.SharedByMe[0].BoardId)
	assert.Equal(t, "Greenhouse", aliceList.SharedByMe[0].BoardName)
	assert.Equal(t, "Bob Friend", aliceList.SharedByMe[0].RecipientDisplayName)
	assert.True(t, aliceList.SharedByMe[0].ViewOnly)
	assert.Empty(t, aliceList.SharedWithMe)

	// The grant binds to the account: changing the recipient's email keeps
	// the share visible.
	_, err = pool.Exec(ctx, `UPDATE leaflab_user SET email = $1 WHERE leaflab_user_id = $2`, "bob-new@example.com", friendID)
	require.NoError(t, err)
	bobList, err = srv.ListShares(bob, &pb.ListSharesRequest{})
	require.NoError(t, err)
	require.Len(t, bobList.SharedWithMe, 1, "a share stays on the account after an email change")

	// The recipient removes the share: the row is kept, with its end time and
	// ender recorded, and no longer listed.
	_, err = srv.EndBoardShare(bob, &pb.EndBoardShareRequest{BoardShareId: shared.BoardShareId})
	require.NoError(t, err)
	recipientID, _, validTo, endedBy = sharingIntegShareRow(t, pool, shared.BoardShareId)
	assert.Equal(t, friendID, recipientID)
	require.NotNil(t, validTo, "ending a share records its end time")
	require.NotNil(t, endedBy, "ending a share records who ended it")
	assert.Equal(t, friendID, *endedBy)
	firstEndedAt := *validTo

	bobList, err = srv.ListShares(bob, &pb.ListSharesRequest{})
	require.NoError(t, err)
	assert.Empty(t, bobList.SharedWithMe)
	aliceList, err = srv.ListShares(alice, &pb.ListSharesRequest{})
	require.NoError(t, err)
	assert.Empty(t, aliceList.SharedByMe)

	// An ended share never revives and cannot be ended again.
	_, err = srv.EndBoardShare(bob, &pb.EndBoardShareRequest{BoardShareId: shared.BoardShareId})
	require.Error(t, err)
	assert.Equal(t, codes.NotFound, status.Code(err))
	assert.Equal(t, firstEndedAt, *sharingIntegShareValidTo(t, pool, shared.BoardShareId))

	// Re-sharing creates a new row; the old row stays ended with the same end.
	reshared, err := srv.ShareBoard(alice, &pb.ShareBoardRequest{BoardId: boardID, RecipientEmail: "bob-new@example.com"})
	require.NoError(t, err)
	assert.NotEqual(t, shared.BoardShareId, reshared.BoardShareId)
	assert.Equal(t, 2, sharingIntegCountShares(t, pool))
	_, _, validTo, endedBy = sharingIntegShareRow(t, pool, shared.BoardShareId)
	require.NotNil(t, validTo)
	assert.Equal(t, firstEndedAt, *validTo, "the earlier row is history and never reopened")
	require.NotNil(t, endedBy)
	assert.Equal(t, friendID, *endedBy)

	// The board's owner withdraws the new share, recording themselves as ender.
	_, err = srv.EndBoardShare(alice, &pb.EndBoardShareRequest{BoardShareId: reshared.BoardShareId})
	require.NoError(t, err)
	_, _, validTo, endedBy = sharingIntegShareRow(t, pool, reshared.BoardShareId)
	require.NotNil(t, validTo)
	require.NotNil(t, endedBy)
	assert.Equal(t, ownerID, *endedBy)

	// A stranger or an admin who is neither owner nor recipient cannot end a
	// share, and the share stays open. An admin cannot share another user's
	// board either.
	openShare, err := repo.CreateBoardShare(ctx, boardID, friendID, ownerID)
	require.NoError(t, err)

	adminList, err := srv.ListShares(sharingIntegCtx(sharingIntegAdminSub, adminRole), &pb.ListSharesRequest{})
	require.NoError(t, err)
	assert.Empty(t, adminList.SharedWithMe)
	assert.Empty(t, adminList.SharedByMe, "an admin sees none of another user's shares")

	_, err = srv.EndBoardShare(sharingIntegCtx(sharingIntegStrangerSub), &pb.EndBoardShareRequest{BoardShareId: openShare.BoardShareID})
	require.Error(t, err)
	assert.Equal(t, codes.NotFound, status.Code(err))
	_, err = srv.EndBoardShare(sharingIntegCtx(sharingIntegAdminSub, adminRole), &pb.EndBoardShareRequest{BoardShareId: openShare.BoardShareID})
	require.Error(t, err)
	assert.Equal(t, codes.NotFound, status.Code(err))
	assert.Nil(t, sharingIntegShareValidTo(t, pool, openShare.BoardShareID), "a refused end leaves the share open")

	_, err = srv.ShareBoard(sharingIntegCtx(sharingIntegAdminSub, adminRole), &pb.ShareBoardRequest{
		BoardId: boardID, RecipientEmail: "stranger@example.com",
	})
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	assert.Equal(t, 3, sharingIntegCountShares(t, pool), "only the two ended rows and one open row exist")
}

// TestSharing_RealDB_RecipientRefusalCasesReturnSameMessage checks the three
// recipient cases (no account, several accounts, unverified email) all answer
// with the one identical message and write no row.
func TestSharing_RealDB_RecipientRefusalCasesReturnSameMessage(t *testing.T) {
	repo, pool := newTestRepository(t)
	srv := NewLeafLabAPIServer(repo, nil, slog.Default())

	ownerID := sharingIntegSeedUser(t, pool, "sharing-refusal-owner", "Owner", "owner@example.com", true)
	sharingIntegSeedUser(t, pool, "sharing-refusal-verified", "Verified", "verified@example.com", true)
	sharingIntegSeedUser(t, pool, "sharing-refusal-twice-a", "Twice A", "twice@example.com", true)
	sharingIntegSeedUser(t, pool, "sharing-refusal-twice-b", "Twice B", "twice@example.com", true)
	sharingIntegSeedUser(t, pool, "sharing-refusal-unverified", "Unverified", "unverified@example.com", false)
	boardID := sharingIntegBoard(t, pool, "sharing-refusal-board", "Refusal Board", ownerID)

	before := sharingIntegCountShares(t, pool)
	var refusalMessage string
	for _, tc := range []struct {
		name  string
		email string
	}{
		{"no account", "missing@example.com"},
		{"several accounts", "twice@example.com"},
		{"unverified email", "unverified@example.com"},
		{"empty email", ""},
		{"whitespace email", "   "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := srv.ShareBoard(sharingIntegCtx("sharing-refusal-owner"), &pb.ShareBoardRequest{
				BoardId: boardID, RecipientEmail: tc.email,
			})
			require.Error(t, err)
			assert.Equal(t, codes.InvalidArgument, status.Code(err))
			got := status.Convert(err).Message()
			if refusalMessage == "" {
				refusalMessage = got
			}
			assert.Equal(t, refusalMessage, got, "every recipient refusal case must return the identical message")
			assert.Equal(t, before, sharingIntegCountShares(t, pool), "a refused share creates no row")
		})
	}

	shared, err := srv.ShareBoard(sharingIntegCtx("sharing-refusal-owner"), &pb.ShareBoardRequest{
		BoardId: boardID, RecipientEmail: "verified@example.com",
	})
	require.NoError(t, err)
	assert.NotZero(t, shared.BoardShareId)
}

// TestSharing_RealDB_RefusedCallerClasses checks API tokens, agent
// credentials and export/notebook credentials are refused share changes
// through the real credential store, that ListShares stays callable by them,
// and that an agent/export grant sign-in is refused at the handler and
// interceptor layers.
func TestSharing_RealDB_RefusedCallerClasses(t *testing.T) {
	ctx := context.Background()
	repo, pool := newTestRepository(t)
	srv := NewLeafLabAPIServer(repo, nil, slog.Default())

	ownerID := sharingIntegSeedUser(t, pool, "sharing-cred-owner", "Cred Owner", "cred-owner@example.com", true)
	sharingIntegSeedUser(t, pool, "sharing-cred-friend", "Cred Friend", "cred-friend@example.com", true)
	boardID := sharingIntegBoard(t, pool, "sharing-cred-board", "Cred Board", ownerID)

	store, err := apitoken.NewStore(ctx, pool)
	require.NoError(t, err)

	tokensRaw, _, err := store.MintTokensPage(ctx, "sharing-cred-owner", "tokens", true)
	require.NoError(t, err)

	agentRaw, agentCred, err := store.MintNamed(ctx, "sharing-cred-owner", "agent")
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `UPDATE leaflab_api_token SET origin = $1, change_access = TRUE WHERE id = $2`,
		apitoken.OriginSignIn, agentCred.ID)
	require.NoError(t, err)

	notebookRaw, _, err := store.MintNamed(ctx, "sharing-cred-owner", "notebook")
	require.NoError(t, err)

	friendTokensRaw, _, err := store.MintTokensPage(ctx, "sharing-cred-friend", "friend-tokens", true)
	require.NoError(t, err)

	shared, err := srv.ShareBoard(sharingIntegCtx("sharing-cred-owner"), &pb.ShareBoardRequest{
		BoardId: boardID, RecipientEmail: "cred-friend@example.com",
	})
	require.NoError(t, err)

	interceptor := selectiveUnaryInterceptor(nil, store, sharingIntegWebClient)
	invoke := func(raw, method string, call func(context.Context) (any, error)) (bool, error) {
		reached := false
		_, err := interceptor(
			metadata.NewIncomingContext(ctx, metadata.Pairs("authorization", "Bearer "+raw)), nil,
			&grpc.UnaryServerInfo{FullMethod: sharingIntegMethodPrefix + method},
			func(ctx context.Context, _ any) (any, error) {
				reached = true
				return call(ctx)
			})
		return reached, err
	}

	before := sharingIntegCountShares(t, pool)
	for class, raw := range map[string]string{
		"API token":                  tokensRaw,
		"agent credential":           agentRaw,
		"export notebook credential": notebookRaw,
	} {
		t.Run(class, func(t *testing.T) {
			reached, err := invoke(raw, "ShareBoard", func(ctx context.Context) (any, error) {
				return srv.ShareBoard(ctx, &pb.ShareBoardRequest{BoardId: boardID, RecipientEmail: "cred-friend@example.com"})
			})
			require.Error(t, err)
			assert.Equal(t, codes.PermissionDenied, status.Code(err))
			assert.Contains(t, status.Convert(err).Message(), "share a board")
			assert.False(t, reached, "the handler must not run for a credential")
			assert.Equal(t, before, sharingIntegCountShares(t, pool))

			reached, err = invoke(raw, "EndBoardShare", func(ctx context.Context) (any, error) {
				return srv.EndBoardShare(ctx, &pb.EndBoardShareRequest{BoardShareId: shared.BoardShareId})
			})
			require.Error(t, err)
			assert.Equal(t, codes.PermissionDenied, status.Code(err))
			assert.Contains(t, status.Convert(err).Message(), "end a board share")
			assert.False(t, reached)
			assert.Nil(t, sharingIntegShareValidTo(t, pool, shared.BoardShareId), "a refused credential leaves the share open")

			var listResp *pb.ListSharesResponse
			reached, err = invoke(raw, "ListShares", func(ctx context.Context) (any, error) {
				var callErr error
				listResp, callErr = srv.ListShares(ctx, &pb.ListSharesRequest{})
				return listResp, callErr
			})
			require.NoError(t, err)
			assert.True(t, reached, "ListShares is a read credentials may call")
			require.NotNil(t, listResp)
			require.Len(t, listResp.SharedByMe, 1)
			assert.Equal(t, "Cred Board", listResp.SharedByMe[0].BoardName)
		})
	}

	// The recipient's own credential lists what is shared with them.
	var friendList *pb.ListSharesResponse
	reached, err := invoke(friendTokensRaw, "ListShares", func(ctx context.Context) (any, error) {
		var callErr error
		friendList, callErr = srv.ListShares(ctx, &pb.ListSharesRequest{})
		return friendList, callErr
	})
	require.NoError(t, err)
	assert.True(t, reached)
	require.NotNil(t, friendList)
	require.Len(t, friendList.SharedWithMe, 1)
	assert.Equal(t, "Cred Board", friendList.SharedWithMe[0].BoardName)
	assert.Equal(t, "Cred Owner", friendList.SharedWithMe[0].OwnerDisplayName)

	// An agent/export grant sign-in (OIDC client) is refused at the handler
	// even with change access, and the grant-client interceptor refuses the
	// write before the handler is reached.
	grantClaims := grpcauth.ContextWithClaims(ctx, &grpcauth.Claims{
		Issuer:   "https://keycloak.test/realms/leaflab",
		Subject:  "sharing-cred-owner",
		ClientID: sharingIntegGrantClient,
		Roles:    []string{adminRole},
	})
	grantSrv := NewLeafLabAPIServer(repo, nil, slog.Default()).WithGrantClientID(sharingIntegGrantClient)

	for name, call := range map[string]func() error{
		"ShareBoard": func() error {
			_, err := grantSrv.ShareBoard(grantClaims, &pb.ShareBoardRequest{BoardId: boardID, RecipientEmail: "cred-friend@example.com"})
			return err
		},
		"EndBoardShare": func() error {
			_, err := grantSrv.EndBoardShare(grantClaims, &pb.EndBoardShareRequest{BoardShareId: shared.BoardShareId})
			return err
		},
	} {
		t.Run("grant sign-in handler/"+name, func(t *testing.T) {
			err := call()
			require.Error(t, err)
			assert.Equal(t, codes.PermissionDenied, status.Code(err))
			assert.Contains(t, status.Convert(err).Message(), sharingWebOnlyRefusalMessage)
		})
	}

	reached = false
	_, err = grantClientUnaryInterceptor(sharingIntegGrantClient)(grantClaims, nil,
		&grpc.UnaryServerInfo{FullMethod: sharingIntegMethodPrefix + "ShareBoard"},
		func(context.Context, any) (any, error) {
			reached = true
			return grantSrv.ShareBoard(grantClaims, &pb.ShareBoardRequest{BoardId: boardID, RecipientEmail: "cred-friend@example.com"})
		})
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	assert.Contains(t, status.Convert(err).Message(), "agent and export grants cannot write")
	assert.False(t, reached)

	assert.Equal(t, before, sharingIntegCountShares(t, pool), "refused callers changed no share row")
	assert.Nil(t, sharingIntegShareValidTo(t, pool, shared.BoardShareId))
}
