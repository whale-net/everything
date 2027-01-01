//go:build integration

package main

// Real-Postgres coverage for the admin support-access start/end/find RPCs
// (M16-03): a deliberate, web-UI-only admin action that lasts 60 minutes,
// ends when asked, and finds one user without exposing their content.

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/apitoken"
	"github.com/whale-net/everything/libs/go/grpcauth"
)

const (
	supportStartTestWebClient   = "support-start-ui"
	supportStartTestGrantClient = "support-start-grant"
)

func supportStartTestEnv(t *testing.T) {
	t.Helper()
	t.Setenv("GRPC_WEB_CLIENT_ID", supportStartTestWebClient)
	t.Setenv("GRPC_GRANT_CLIENT_ID", supportStartTestGrantClient)
}

func supportStartAdminCtx(sub string) context.Context {
	return grpcauth.ContextWithClaims(context.Background(), &grpcauth.Claims{
		Issuer:   "https://issuer.test",
		Subject:  sub,
		ClientID: supportStartTestWebClient,
	})
}

func supportStartNonWebCtx(sub string, claims *grpcauth.Claims) context.Context {
	claims.Subject = sub
	if claims.Issuer == "" {
		claims.Issuer = "https://issuer.test"
	}
	return grpcauth.ContextWithClaims(context.Background(), claims)
}

func supportStartSeed(t *testing.T, pool *pgxpool.Pool, sub, displayName, email string) int64 {
	t.Helper()
	id := seedLeafLabUser(t, pool, sub)
	if displayName != "" || email != "" {
		_, err := pool.Exec(context.Background(), `
			UPDATE leaflab_user
			SET display_name = NULLIF($2, ''), email = NULLIF($3, '')
			WHERE leaflab_user_id = $1
		`, id, displayName, email)
		require.NoError(t, err)
	}
	return id
}

func supportStartNamedBoard(t *testing.T, pool *pgxpool.Pool, deviceID, name string, ownerID int64) int64 {
	t.Helper()
	boardID := seedBoard(t, pool, deviceID)
	openBoardOwnerHistory(t, pool, boardID, ownerID)
	if name != "" {
		_, err := pool.Exec(context.Background(), `UPDATE board SET name = $2 WHERE board_id = $1`, boardID, name)
		require.NoError(t, err)
	}
	return boardID
}

func TestSupportAccessStart_AdminStartsGetsAndEnds(t *testing.T) {
	supportStartTestEnv(t)
	repo, pool := newTestRepository(t)
	srv := NewLeafLabAPIServer(repo, nil, slog.Default())
	ctx := context.Background()

	adminID := seedLeafLabUser(t, pool, "support-start-admin")
	targetID := seedLeafLabUser(t, pool, "support-start-target")
	require.NoError(t, repo.GrantRole(ctx, adminID, adminRole))
	adminCtx := supportStartAdminCtx("support-start-admin")

	started, err := srv.StartSupportAccess(adminCtx, &pb.StartSupportAccessRequest{
		TargetUserId: targetID, Reason: "  diagnose sensor  ",
	})
	require.NoError(t, err)
	access := started.GetSupportAccess()
	require.NotNil(t, access)
	assert.Equal(t, targetID, access.GetTargetUserId())
	assert.Equal(t, adminID, access.GetAdminUserId())
	assert.Equal(t, "diagnose sensor", access.GetReason())
	assert.Equal(t, 60*time.Minute, access.GetExpiresAt().AsTime().Sub(access.GetStartedAt().AsTime()))

	active, err := srv.GetActiveSupportAccess(adminCtx, &pb.GetActiveSupportAccessRequest{})
	require.NoError(t, err)
	require.NotNil(t, active.GetSupportAccess())
	assert.Equal(t, access.GetSupportAccessId(), active.GetSupportAccess().GetSupportAccessId())

	// A second access cannot start while one is active.
	_, err = srv.StartSupportAccess(adminCtx, &pb.StartSupportAccessRequest{
		TargetUserId: targetID, Reason: "another reason",
	})
	assert.Equal(t, codes.FailedPrecondition, status.Code(err))

	_, err = srv.EndSupportAccess(adminCtx, &pb.EndSupportAccessRequest{SupportAccessId: access.GetSupportAccessId()})
	require.NoError(t, err)

	active, err = srv.GetActiveSupportAccess(adminCtx, &pb.GetActiveSupportAccessRequest{})
	require.NoError(t, err)
	assert.Nil(t, active.GetSupportAccess())

	_, err = srv.EndSupportAccess(adminCtx, &pb.EndSupportAccessRequest{SupportAccessId: access.GetSupportAccessId()})
	assert.Equal(t, codes.NotFound, status.Code(err))

	// A new access needs a new reason.
	_, err = srv.StartSupportAccess(adminCtx, &pb.StartSupportAccessRequest{TargetUserId: targetID, Reason: "   "})
	assert.Equal(t, codes.InvalidArgument, status.Code(err))
	active, err = srv.GetActiveSupportAccess(adminCtx, &pb.GetActiveSupportAccessRequest{})
	require.NoError(t, err)
	assert.Nil(t, active.GetSupportAccess(), "a blank reason starts nothing")

	next, err := srv.StartSupportAccess(adminCtx, &pb.StartSupportAccessRequest{
		TargetUserId: targetID, Reason: "second look",
	})
	require.NoError(t, err)
	assert.NotEqual(t, access.GetSupportAccessId(), next.GetSupportAccess().GetSupportAccessId())
	assert.Equal(t, "second look", next.GetSupportAccess().GetReason())
}

func TestSupportAccessStart_AdminRefusesBadInput(t *testing.T) {
	supportStartTestEnv(t)
	repo, pool := newTestRepository(t)
	srv := NewLeafLabAPIServer(repo, nil, slog.Default())
	ctx := context.Background()

	adminID := seedLeafLabUser(t, pool, "support-start-badinput-admin")
	require.NoError(t, repo.GrantRole(ctx, adminID, adminRole))
	adminCtx := supportStartAdminCtx("support-start-badinput-admin")

	_, err := srv.StartSupportAccess(adminCtx, &pb.StartSupportAccessRequest{TargetUserId: 424242, Reason: "why"})
	assert.Equal(t, codes.NotFound, status.Code(err))
	_, err = srv.StartSupportAccess(adminCtx, &pb.StartSupportAccessRequest{Reason: "why"})
	assert.Equal(t, codes.InvalidArgument, status.Code(err))
	_, err = srv.EndSupportAccess(adminCtx, &pb.EndSupportAccessRequest{})
	assert.Equal(t, codes.InvalidArgument, status.Code(err))
	_, err = srv.EndSupportAccess(adminCtx, &pb.EndSupportAccessRequest{SupportAccessId: 999999})
	assert.Equal(t, codes.NotFound, status.Code(err))

	var count int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM support_access`).Scan(&count))
	assert.Zero(t, count, "refused calls start nothing")
}

func TestSupportAccessStart_RefusesNonAdminAndNonWebCredentials(t *testing.T) {
	supportStartTestEnv(t)
	repo, pool := newTestRepository(t)
	srv := NewLeafLabAPIServer(repo, nil, slog.Default())
	ctx := context.Background()

	adminID := seedLeafLabUser(t, pool, "support-start-roles-admin")
	seedLeafLabUser(t, pool, "support-start-roles-regular")
	targetID := seedLeafLabUser(t, pool, "support-start-roles-target")
	require.NoError(t, repo.GrantRole(ctx, adminID, adminRole))

	calls := map[string]func(context.Context) error{
		"Start": func(c context.Context) error {
			_, err := srv.StartSupportAccess(c, &pb.StartSupportAccessRequest{TargetUserId: targetID, Reason: "reason"})
			return err
		},
		"End": func(c context.Context) error {
			_, err := srv.EndSupportAccess(c, &pb.EndSupportAccessRequest{SupportAccessId: 1})
			return err
		},
		"Active": func(c context.Context) error {
			_, err := srv.GetActiveSupportAccess(c, &pb.GetActiveSupportAccessRequest{})
			return err
		},
		"Find": func(c context.Context) error {
			_, err := srv.FindSupportUsers(c, &pb.FindSupportUsersRequest{Query: "support-start"})
			return err
		},
	}

	for callName, call := range calls {
		t.Run(callName+"/non-admin", func(t *testing.T) {
			assert.Equal(t, codes.PermissionDenied, status.Code(call(supportStartAdminCtx("support-start-roles-regular"))))
		})
		t.Run(callName+"/grant-client", func(t *testing.T) {
			assert.Equal(t, codes.PermissionDenied, status.Code(call(supportStartNonWebCtx("support-start-roles-admin", &grpcauth.Claims{ClientID: supportStartTestGrantClient}))))
		})
		t.Run(callName+"/api-token", func(t *testing.T) {
			assert.Equal(t, codes.PermissionDenied, status.Code(call(supportStartNonWebCtx("support-start-roles-admin", &grpcauth.Claims{Issuer: apitoken.Issuer, ClientID: supportStartTestWebClient}))))
		})
		t.Run(callName+"/service-account", func(t *testing.T) {
			assert.Equal(t, codes.PermissionDenied, status.Code(call(supportStartNonWebCtx("support-start-roles-admin", &grpcauth.Claims{ClientID: supportStartTestWebClient, IsServiceAccount: true}))))
		})
		t.Run(callName+"/no-azp", func(t *testing.T) {
			assert.Equal(t, codes.PermissionDenied, status.Code(call(supportStartNonWebCtx("support-start-roles-admin", &grpcauth.Claims{}))))
		})
	}

	var count int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM support_access WHERE target_leaflab_user_id = $1`, targetID).Scan(&count))
	assert.Zero(t, count, "no refused caller starts an access")
}

func TestSupportAccessFindUsers_ExactMatchAndNoBoardLeak(t *testing.T) {
	supportStartTestEnv(t)
	repo, pool := newTestRepository(t)
	srv := NewLeafLabAPIServer(repo, nil, slog.Default())
	ctx := context.Background()

	adminID := seedLeafLabUser(t, pool, "support-find-admin")
	require.NoError(t, repo.GrantRole(ctx, adminID, adminRole))
	adminCtx := supportStartAdminCtx("support-find-admin")

	aliceID := supportStartSeed(t, pool, "support-find-alice", "Alice Smith", "alice@example.test")
	bobID := supportStartSeed(t, pool, "support-find-bob", "Bob Jones", "bob@example.test")

	supportStartNamedBoard(t, pool, "leaflab-aaaa11112222", "Greenhouse", aliceID)
	supportStartNamedBoard(t, pool, "leaflab-bbbb33334444", "Greenhouse Annexe", bobID)
	handed := supportStartNamedBoard(t, pool, "leaflab-cccc55556666", "Handed Garden", aliceID)
	closeBoardOwnerHistory(t, pool, handed)
	openBoardOwnerHistory(t, pool, handed, bobID)

	find := func(query string) []*pb.SupportUser {
		t.Helper()
		resp, err := srv.FindSupportUsers(adminCtx, &pb.FindSupportUsersRequest{Query: query})
		require.NoError(t, err, query)
		return resp.GetUsers()
	}

	cases := []struct {
		query string
		want  []int64
	}{
		{"alice smith", []int64{aliceID}},
		{"ALICE@example.test", []int64{aliceID}},
		{"greenhouse", []int64{aliceID}},
		{"GREENHOUSE ANNEXE", []int64{bobID}},
		{"leaflab-aaaa11112222", []int64{aliceID}},
		{"LEAFLAB-BBBB33334444", []int64{bobID}},
		{"handed garden", []int64{bobID}},
		{"green", nil},
		{"house", nil},
		{"support-find", nil},
		{"", nil},
	}
	for _, tc := range cases {
		users := find(tc.query)
		var got []int64
		for _, u := range users {
			got = append(got, u.GetLeaflabUserId())
			assert.NotContains(t, u.GetDisplayName(), "Greenhouse", "results carry the user only")
			assert.NotContains(t, u.GetEmail(), "leaflab-", "results carry no device id")
		}
		assert.Equalf(t, tc.want, got, "query %q", tc.query)
	}

	users := find("greenhouse")
	require.Len(t, users, 1)
	assert.Equal(t, aliceID, users[0].GetLeaflabUserId())
	assert.Equal(t, "Alice Smith", users[0].GetDisplayName())
	assert.Equal(t, "alice@example.test", users[0].GetEmail())
}
