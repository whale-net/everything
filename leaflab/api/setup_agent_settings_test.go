package main

import (
	"context"
	"errors"
	"log/slog"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/apitoken"
	"github.com/whale-net/everything/libs/go/grpcauth"
	"github.com/whale-net/everything/libs/go/whagent"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type setupAgentSettingsFakeRepo struct {
	*fakeRepository
	settings map[int64]bool
	getCalls int
	setCalls int
	getErr   error
	setErr   error
}

func newSetupAgentSettingsFakeRepo() *setupAgentSettingsFakeRepo {
	return &setupAgentSettingsFakeRepo{
		fakeRepository: newFakeRepository(),
		settings:       map[int64]bool{},
	}
}

func (f *setupAgentSettingsFakeRepo) hasSetupAgentSettingsUserID(id int64) bool {
	for _, got := range f.users {
		if got == id {
			return true
		}
	}
	return false
}

func (f *setupAgentSettingsFakeRepo) GetSetupAgentChangesEnabled(_ context.Context, userID int64) (bool, error) {
	f.getCalls++
	if f.getErr != nil {
		return false, f.getErr
	}
	if !f.hasSetupAgentSettingsUserID(userID) {
		return false, nil
	}
	return f.settings[userID], nil
}

func (f *setupAgentSettingsFakeRepo) SetSetupAgentChangesEnabled(_ context.Context, userID int64, enabled bool) error {
	f.setCalls++
	if f.setErr != nil {
		return f.setErr
	}
	if !f.hasSetupAgentSettingsUserID(userID) {
		return pgx.ErrNoRows
	}
	f.settings[userID] = enabled
	return nil
}

func setupAgentSettingsClaimsCtx(subject string, roles ...string) context.Context {
	return grpcauth.ContextWithClaims(context.Background(), &grpcauth.Claims{
		Issuer:  "https://keycloak.test/realms/leaflab",
		Subject: subject,
		Roles:   roles,
	})
}

func TestSetupAgentSettings_DefaultOffPerUserAndReadEveryCall(t *testing.T) {
	repo := newSetupAgentSettingsFakeRepo()
	repo.users["setup-alice"] = 1
	repo.users["setup-bob"] = 2
	repo.users["setup-admin"] = 3
	repo.admins[3] = true
	srv := NewLeafLabAPIServer(repo, &fakePublisher{}, slog.Default())

	alice := setupAgentSettingsClaimsCtx("setup-alice")
	bob := setupAgentSettingsClaimsCtx("setup-bob")
	admin := setupAgentSettingsClaimsCtx("setup-admin", adminRole)

	got, err := srv.GetSetupAgentSettings(alice, &pb.GetSetupAgentSettingsRequest{})
	require.NoError(t, err)
	assert.False(t, got.GetSetupAgentChangesEnabled(), "default must be off")
	assert.Equal(t, 1, repo.getCalls)
	assert.False(t, repo.settings[1])

	setResp, err := srv.SetSetupAgentChanges(alice, &pb.SetSetupAgentChangesRequest{Enabled: true})
	require.NoError(t, err)
	assert.True(t, setResp.GetSetupAgentChangesEnabled())
	assert.True(t, repo.settings[1])
	assert.False(t, repo.settings[2])
	assert.False(t, repo.settings[3])

	got, err = srv.GetSetupAgentSettings(alice, &pb.GetSetupAgentSettingsRequest{})
	require.NoError(t, err)
	assert.True(t, got.GetSetupAgentChangesEnabled())
	assert.Equal(t, 2, repo.getCalls)

	got, err = srv.GetSetupAgentSettings(bob, &pb.GetSetupAgentSettingsRequest{})
	require.NoError(t, err)
	assert.False(t, got.GetSetupAgentChangesEnabled(), "another user's setting must be unaffected")

	_, err = srv.SetSetupAgentChanges(admin, &pb.SetSetupAgentChangesRequest{Enabled: false})
	require.NoError(t, err)
	assert.True(t, repo.settings[1], "an admin setting their own value must not touch another user")
	assert.False(t, repo.settings[3])
	adminGot, err := srv.GetSetupAgentSettings(admin, &pb.GetSetupAgentSettingsRequest{})
	require.NoError(t, err)
	assert.False(t, adminGot.GetSetupAgentChangesEnabled(), "an admin reads only their own setting")
	assert.True(t, repo.admins[3])

	before := repo.getCalls
	allowed, err := srv.setupAgentChangesAllowed(alice, 1)
	require.NoError(t, err)
	assert.True(t, allowed)
	assert.Equal(t, before+1, repo.getCalls)

	_, err = srv.SetSetupAgentChanges(alice, &pb.SetSetupAgentChangesRequest{Enabled: false})
	require.NoError(t, err)
	allowed, err = srv.setupAgentChangesAllowed(alice, 1)
	require.NoError(t, err)
	assert.False(t, allowed, "the helper must read the current database value on every call")
	assert.Equal(t, before+2, repo.getCalls)
	assert.False(t, repo.settings[1])
}

func TestSetupAgentSettings_RefusedToClaimsTokensAndAgentCredentials(t *testing.T) {
	repo := newSetupAgentSettingsFakeRepo()
	repo.users["setup-alice"] = 1
	repo.admins[1] = true
	srv := NewLeafLabAPIServer(repo, &fakePublisher{}, slog.Default())

	claimCtx := withClaimCaller(setupAgentSettingsClaimsCtx("setup-alice", adminRole), &whagent.Claim{})
	credentialCtx := grpcauth.ContextWithClaims(context.Background(), &grpcauth.Claims{
		Issuer:  apitoken.Issuer,
		Subject: "setup-alice",
		Roles:   []string{adminRole},
	})

	for name, ctx := range map[string]context.Context{
		"whagent claim":                 claimCtx,
		"API token or agent credential": credentialCtx,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := srv.GetSetupAgentSettings(ctx, &pb.GetSetupAgentSettingsRequest{})
			assert.Equal(t, codes.PermissionDenied, status.Code(err))
			_, err = srv.SetSetupAgentChanges(ctx, &pb.SetSetupAgentChangesRequest{Enabled: true})
			assert.Equal(t, codes.PermissionDenied, status.Code(err))
		})
	}
	assert.Zero(t, repo.getCalls, "refused callers must not read the setting")
	assert.Zero(t, repo.setCalls, "refused callers must not write the setting")
	assert.False(t, repo.settings[1])
}

func TestSetupAgentSettings_CredentialsRefusedByInterceptor(t *testing.T) {
	for _, origin := range []string{apitoken.OriginTokensPage, apitoken.OriginNamed} {
		for _, method := range []string{
			claimMethodPrefix + "GetSetupAgentSettings",
			claimMethodPrefix + "SetSetupAgentChanges",
		} {
			t.Run(origin+" "+method, func(t *testing.T) {
				store := &apiTokenFakeStore{origin: origin}
				interceptor := selectiveUnaryInterceptor(jwtFailingAuth(t), store)
				handler, reached := reachedHandler()
				_, err := interceptor(apiTokenCtx(apiTokenTestRaw), nil,
					&grpc.UnaryServerInfo{FullMethod: method}, handler)
				assert.Equal(t, codes.PermissionDenied, status.Code(err))
				assert.False(t, *reached, "handler must not be reached")
				assert.Zero(t, store.Verified(), "a refused method must not verify the credential")
			})
		}
	}
}

func TestSetupAgentSettings_UnauthenticatedNoRowAndStoreErrors(t *testing.T) {
	repo := newSetupAgentSettingsFakeRepo()
	repo.users["setup-alice"] = 1
	srv := NewLeafLabAPIServer(repo, &fakePublisher{}, slog.Default())

	_, err := srv.GetSetupAgentSettings(context.Background(), &pb.GetSetupAgentSettingsRequest{})
	assert.Equal(t, codes.Unauthenticated, status.Code(err))
	_, err = srv.SetSetupAgentChanges(context.Background(), &pb.SetSetupAgentChangesRequest{Enabled: true})
	assert.Equal(t, codes.Unauthenticated, status.Code(err))

	noRow := setupAgentSettingsClaimsCtx("setup-missing")
	got, err := srv.GetSetupAgentSettings(noRow, &pb.GetSetupAgentSettingsRequest{})
	require.NoError(t, err)
	assert.False(t, got.GetSetupAgentChangesEnabled())
	_, err = srv.SetSetupAgentChanges(noRow, &pb.SetSetupAgentChangesRequest{Enabled: true})
	assert.Equal(t, codes.PermissionDenied, status.Code(err))

	alice := setupAgentSettingsClaimsCtx("setup-alice")
	_, err = srv.SetSetupAgentChanges(alice, nil)
	assert.Equal(t, codes.InvalidArgument, status.Code(err))

	repo.getErr = errors.New("boom")
	_, err = srv.GetSetupAgentSettings(alice, &pb.GetSetupAgentSettingsRequest{})
	assert.Equal(t, codes.Internal, status.Code(err))
	_, err = srv.setupAgentChangesAllowed(alice, 1)
	assert.Equal(t, codes.Internal, status.Code(err))
	repo.getErr = nil

	repo.setErr = errors.New("boom")
	_, err = srv.SetSetupAgentChanges(alice, &pb.SetSetupAgentChangesRequest{Enabled: true})
	assert.Equal(t, codes.Internal, status.Code(err))
	repo.setErr = nil
}
