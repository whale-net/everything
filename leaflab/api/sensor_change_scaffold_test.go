package main

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/apitoken"
	"github.com/whale-net/everything/libs/go/auth"
)

// scaffoldSensorChangeCredentialStore is apiTokenFakeStore with a credential id.
type scaffoldSensorChangeCredentialStore struct {
	*apiTokenFakeStore
	id uuid.UUID
}

func (s scaffoldSensorChangeCredentialStore) Verify(ctx context.Context, raw string) (string, auth.Credential, error) {
	subject, cred, err := s.apiTokenFakeStore.Verify(ctx, raw)
	cred.ID = s.id
	return subject, cred, err
}

// A read-only credential can read changes, wiring, chip types and code status,
// but cannot add or rewire.
func TestSensorChangeRPCs_ReadOnlyCredential(t *testing.T) {
	cases := map[string]codes.Code{
		"GetSensorChange":        codes.OK,
		"ListSensorChanges":      codes.OK,
		"ListChipTypes":          codes.OK,
		"GetSensorWiringHistory": codes.OK,
		"GetEnrolmentCodeStatus": codes.OK,
		"AddSensorChip":          codes.PermissionDenied,
		"RewireChip":             codes.PermissionDenied,
	}
	store := &apiTokenFakeStore{origin: apitoken.OriginTokensPage, readOnly: true}
	interceptor := selectiveUnaryInterceptor(jwtFailingAuth(t), store)
	for name, want := range cases {
		handler, reached := reachedHandler()
		_, err := interceptor(apiTokenCtx(apiTokenTestRaw), nil,
			&grpc.UnaryServerInfo{FullMethod: credentialPolicyPrefix + name}, handler)
		assert.Equal(t, want, status.Code(err), name)
		assert.Equal(t, want == codes.OK, *reached, name)
	}
}

// A handler can attribute a call to the credential behind it.
func TestCredentialIDFromContext(t *testing.T) {
	id := uuid.New()
	store := scaffoldSensorChangeCredentialStore{&apiTokenFakeStore{origin: apitoken.OriginTokensPage}, id}
	interceptor := selectiveUnaryInterceptor(jwtFailingAuth(t), store)

	var got uuid.UUID
	var found bool
	_, err := interceptor(apiTokenCtx(apiTokenTestRaw), nil,
		&grpc.UnaryServerInfo{FullMethod: credentialPolicyPrefix + "AddSensorChip"},
		func(ctx context.Context, _ interface{}) (interface{}, error) {
			got, found = credentialIDFromContext(ctx)
			return nil, nil
		})
	assert.NoError(t, err)
	assert.True(t, found)
	assert.Equal(t, id, got)

	_, found = credentialIDFromContext(claimsCtx("ui-user"))
	assert.False(t, found, "a UI call has no credential")
}

// Only the board's owner gets past AddSensorChip and RewireChip, admin or not.
func TestSensorChangeRPCs_NonOwnerRefused(t *testing.T) {
	repo := newFakeRepository()
	repo.users["owner-sub"] = 1
	repo.users["admin-sub"] = 2
	repo.admins[2] = true
	repo.owners[100] = 1
	repo.sensorBoards[10] = 100
	repo.sensorBoards[11] = 101 // board 101 is unowned
	pub := &fakePublisher{}
	srv := newOwnershipTestServer(repo, pub)

	add := func(sub string, boardID int64) codes.Code {
		_, err := srv.AddSensorChip(claimsCtx(sub), &pb.AddSensorChipRequest{BoardId: boardID})
		return status.Code(err)
	}
	rewire := func(sub string, sensorID int64) codes.Code {
		_, err := srv.RewireChip(claimsCtx(sub), &pb.RewireChipRequest{SensorId: sensorID})
		return status.Code(err)
	}
	assert.Equal(t, codes.PermissionDenied, add("admin-sub", 100))
	assert.Equal(t, codes.PermissionDenied, add("owner-sub", 101))
	assert.Equal(t, codes.PermissionDenied, rewire("admin-sub", 10))
	assert.Equal(t, codes.PermissionDenied, rewire("owner-sub", 11))
	assert.Equal(t, codes.NotFound, rewire("owner-sub", 999))
	assert.Empty(t, repo.insertedConfigs)
	assert.Empty(t, pub.published)
}
