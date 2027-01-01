package main

import (
	"context"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/libs/go/grpcauth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Satisfy userSettingsStore on fakeRepository so existing server_test.go tests compile unchanged.
func (f *fakeRepository) GetUserTimeZone(context.Context, int64) (string, error) {
	return "", nil
}

func (f *fakeRepository) SetUserTimeZone(context.Context, int64, string) error {
	return nil
}

// Satisfy setupAgentSettingsStore on fakeRepository so existing server_test.go tests compile unchanged.
func (f *fakeRepository) GetSetupAgentChangesEnabled(context.Context, int64) (bool, error) {
	return false, nil
}

func (f *fakeRepository) SetSetupAgentChangesEnabled(context.Context, int64, bool) error {
	return nil
}

type userSettingsFakeRepo struct {
	*fakeRepository
	timeZones map[int64]string
}

func newUserSettingsFakeRepo() *userSettingsFakeRepo {
	return &userSettingsFakeRepo{
		fakeRepository: newFakeRepository(),
		timeZones:      make(map[int64]string),
	}
}

func (f *userSettingsFakeRepo) GetUserTimeZone(_ context.Context, userID int64) (string, error) {
	return f.timeZones[userID], nil
}

func (f *userSettingsFakeRepo) SetUserTimeZone(_ context.Context, userID int64, zone string) error {
	if zone == "" {
		delete(f.timeZones, userID)
		return nil
	}
	f.timeZones[userID] = zone
	return nil
}

func TestUserSettings_SetChangeClear(t *testing.T) {
	repo := newUserSettingsFakeRepo()
	repo.users["sub-alice"] = 1
	repo.users["sub-bob"] = 2
	srv := NewLeafLabAPIServer(repo, &fakePublisher{}, slog.Default())

	aliceCtx := grpcauth.ContextWithClaims(context.Background(), &grpcauth.Claims{Subject: "sub-alice"})
	bobCtx := grpcauth.ContextWithClaims(context.Background(), &grpcauth.Claims{Subject: "sub-bob"})

	// Default is empty.
	got, err := srv.GetUserSettings(aliceCtx, &pb.GetUserSettingsRequest{})
	require.NoError(t, err)
	assert.Equal(t, "", got.TimeZone)

	// Set a valid IANA time zone.
	setResp, err := srv.SetUserTimeZone(aliceCtx, &pb.SetUserTimeZoneRequest{TimeZone: "America/New_York"})
	require.NoError(t, err)
	assert.Equal(t, "America/New_York", setResp.TimeZone)

	got, err = srv.GetUserSettings(aliceCtx, &pb.GetUserSettingsRequest{})
	require.NoError(t, err)
	assert.Equal(t, "America/New_York", got.TimeZone)

	// Another user's setting is unaffected.
	bobGot, err := srv.GetUserSettings(bobCtx, &pb.GetUserSettingsRequest{})
	require.NoError(t, err)
	assert.Equal(t, "", bobGot.TimeZone)

	// Change to a different valid zone.
	setResp, err = srv.SetUserTimeZone(aliceCtx, &pb.SetUserTimeZoneRequest{TimeZone: "Europe/London"})
	require.NoError(t, err)
	assert.Equal(t, "Europe/London", setResp.TimeZone)

	got, err = srv.GetUserSettings(aliceCtx, &pb.GetUserSettingsRequest{})
	require.NoError(t, err)
	assert.Equal(t, "Europe/London", got.TimeZone)

	// Clear with empty string.
	setResp, err = srv.SetUserTimeZone(aliceCtx, &pb.SetUserTimeZoneRequest{TimeZone: ""})
	require.NoError(t, err)
	assert.Equal(t, "", setResp.TimeZone)

	got, err = srv.GetUserSettings(aliceCtx, &pb.GetUserSettingsRequest{})
	require.NoError(t, err)
	assert.Equal(t, "", got.TimeZone)
}

func TestUserSettings_InvalidZoneLeavesValueUnchanged(t *testing.T) {
	repo := newUserSettingsFakeRepo()
	repo.users["sub-alice"] = 1
	srv := NewLeafLabAPIServer(repo, &fakePublisher{}, slog.Default())
	ctx := grpcauth.ContextWithClaims(context.Background(), &grpcauth.Claims{Subject: "sub-alice"})

	_, err := srv.SetUserTimeZone(ctx, &pb.SetUserTimeZoneRequest{TimeZone: "America/Chicago"})
	require.NoError(t, err)

	for _, bad := range []string{"Local", "Not/AZone", "UTC+99"} {
		_, err := srv.SetUserTimeZone(ctx, &pb.SetUserTimeZoneRequest{TimeZone: bad})
		require.Error(t, err, "zone %q should be rejected", bad)
		assert.Equal(t, codes.InvalidArgument, status.Code(err), "zone %q", bad)

		got, err := srv.GetUserSettings(ctx, &pb.GetUserSettingsRequest{})
		require.NoError(t, err)
		assert.Equal(t, "America/Chicago", got.TimeZone, "zone %q must not change stored value", bad)
	}
}

func TestUserSettings_NoRowAndUnauthenticated(t *testing.T) {
	repo := newUserSettingsFakeRepo()
	srv := NewLeafLabAPIServer(repo, &fakePublisher{}, slog.Default())

	// Unauthenticated (no claims).
	_, err := srv.GetUserSettings(context.Background(), &pb.GetUserSettingsRequest{})
	assert.Equal(t, codes.Unauthenticated, status.Code(err))
	_, err = srv.SetUserTimeZone(context.Background(), &pb.SetUserTimeZoneRequest{TimeZone: "UTC"})
	assert.Equal(t, codes.Unauthenticated, status.Code(err))

	// Claims present, but no leaflab_user row.
	noRowCtx := grpcauth.ContextWithClaims(context.Background(), &grpcauth.Claims{Subject: "sub-missing"})
	got, err := srv.GetUserSettings(noRowCtx, &pb.GetUserSettingsRequest{})
	require.NoError(t, err)
	assert.Equal(t, "", got.TimeZone)

	_, err = srv.SetUserTimeZone(noRowCtx, &pb.SetUserTimeZoneRequest{TimeZone: "UTC"})
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
}
