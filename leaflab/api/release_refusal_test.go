package main

import (
	"context"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/apitoken"
	"github.com/whale-net/everything/libs/go/grpcauth"
)

const releaseRefusalFullMethod = "/leaflab.api.v1.LeafLabAPI/ReleaseBoard"

// releaseRefusalRepo counts repository releases, so a refused ReleaseBoard is
// shown to write nothing, not merely to return an error.
type releaseRefusalRepo struct {
	*fakeRepository
	releases int
}

func (r *releaseRefusalRepo) ReleaseBoard(ctx context.Context, boardID, ownerUserID int64) error {
	r.releases++
	return r.fakeRepository.ReleaseBoard(ctx, boardID, ownerUserID)
}

// releaseRefusalFixture makes the token's subject the current owner of board
// 100, so every refusal below is for the owner's own board.
func releaseRefusalFixture(t *testing.T) (*releaseRefusalRepo, *LeafLabAPIServer) {
	t.Helper()
	fake := newFakeRepository()
	fake.users[apiTokenTestSub] = 1
	fake.owners[100] = 1
	fake.boardIdentity[100] = BoardIdentity{DeviceID: "device-release"}
	repo := &releaseRefusalRepo{fakeRepository: fake}
	return repo, NewLeafLabAPIServer(repo, &fakePublisher{}, slog.Default())
}

// releaseRefusalHandler runs the real ReleaseBoard handler and records that
// it was reached.
func releaseRefusalHandler(srv *LeafLabAPIServer, reached *bool) grpc.UnaryHandler {
	return func(ctx context.Context, req interface{}) (interface{}, error) {
		*reached = true
		return srv.ReleaseBoard(ctx, req.(*pb.ReleaseBoardRequest))
	}
}

// Every API token and agent credential is refused ReleaseBoard before it is
// verified, even when it is the board's owner and holds change access.
func TestReleaseBoard_CredentialsRefused_NothingReleased(t *testing.T) {
	cases := []struct {
		name  string
		store *apiTokenFakeStore
	}{
		{"token with change access", &apiTokenFakeStore{origin: apitoken.OriginTokensPage}},
		{"token without change access", &apiTokenFakeStore{origin: apitoken.OriginTokensPage, readOnly: true}},
		{"agent credential", &apiTokenFakeStore{origin: apitoken.OriginNamed}},
		{"notebook credential", &apiTokenFakeStore{origin: apitoken.OriginSelfServe}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo, srv := releaseRefusalFixture(t)
			interceptor := selectiveUnaryInterceptor(jwtFailingAuth(t), tc.store)
			var reached bool
			_, err := interceptor(apiTokenCtx(apiTokenTestRaw), &pb.ReleaseBoardRequest{BoardId: 100},
				&grpc.UnaryServerInfo{FullMethod: releaseRefusalFullMethod}, releaseRefusalHandler(srv, &reached))
			require.Error(t, err)
			assert.Equal(t, codes.PermissionDenied, status.Code(err))
			assert.Contains(t, status.Convert(err).Message(), "release a board")
			assert.False(t, reached, "handler reached for a credential")
			assert.Equal(t, 0, tc.store.Verified(), "credential verified on a refused method")
			assert.Equal(t, 0, repo.releases, "repository release called for a credential")
			assert.Equal(t, int64(1), repo.owners[100], "board ownership changed")
		})
	}
}

// A sign-in obtained through a grant client, whose azp is not on the
// write-client list, is refused ReleaseBoard even when it carries the admin
// role, and nothing is released.
func TestReleaseBoard_OIDCGrantSignInRefused_NothingReleased(t *testing.T) {
	repo, srv := releaseRefusalFixture(t)
	oidc, priv := newFakeOIDCServer(t)
	unaryAuth, _, err := grpcauth.NewServerInterceptors(context.Background(), grpcauth.ServerConfig{
		Mode:      grpcauth.AuthModeOIDC,
		IssuerURL: oidc.URL,
		ClientID:  "leaflab-api",
	})
	require.NoError(t, err)
	interceptor := selectiveUnaryInterceptor(unaryAuth, nil, "leaflab-ui")

	grantToken := signTokenWithAzp(t, priv, oidc.URL, "leaflab-api", apiTokenTestSub, "agent-grant-client", []string{"admin"})
	var reached bool
	_, err = interceptor(apiTokenCtx(grantToken), &pb.ReleaseBoardRequest{BoardId: 100},
		&grpc.UnaryServerInfo{FullMethod: releaseRefusalFullMethod}, releaseRefusalHandler(srv, &reached))
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	assert.False(t, reached, "handler reached for a grant sign-in")
	assert.Equal(t, 0, repo.releases, "repository release called for a grant sign-in")
	assert.Equal(t, int64(1), repo.owners[100], "board ownership changed")
}

// The owner's own UI sign-in (azp on the write-client list) still releases,
// so the refusal above is about the credential, not the board.
func TestReleaseBoard_OwnerUISignIn_Releases(t *testing.T) {
	repo, srv := releaseRefusalFixture(t)
	oidc, priv := newFakeOIDCServer(t)
	unaryAuth, _, err := grpcauth.NewServerInterceptors(context.Background(), grpcauth.ServerConfig{
		Mode:      grpcauth.AuthModeOIDC,
		IssuerURL: oidc.URL,
		ClientID:  "leaflab-api",
	})
	require.NoError(t, err)
	interceptor := selectiveUnaryInterceptor(unaryAuth, nil, "leaflab-ui")

	uiToken := signTokenWithAzp(t, priv, oidc.URL, "leaflab-api", apiTokenTestSub, "leaflab-ui", nil)
	var reached bool
	_, err = interceptor(apiTokenCtx(uiToken), &pb.ReleaseBoardRequest{BoardId: 100},
		&grpc.UnaryServerInfo{FullMethod: releaseRefusalFullMethod}, releaseRefusalHandler(srv, &reached))
	require.NoError(t, err)
	assert.True(t, reached)
	assert.Equal(t, 1, repo.releases)
}
