package main

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/leaflab/apitoken"
	"github.com/whale-net/everything/libs/go/auth"
)

type changeAccessCredStore struct {
	fakeCredStore
	allowed bool
	err     error
}

func (s *changeAccessCredStore) HasChangeAccess(context.Context, uuid.UUID) (bool, error) {
	return s.allowed, s.err
}

func TestStoreTokenVerifier_ChangeAccess(t *testing.T) {
	agent := fakeCredStore{identity: "owner", cred: auth.Credential{ID: uuid.New(), Origin: apitoken.OriginSignIn}}
	verify := func(store auth.CredentialStore) (CallerIdentity, error) {
		return NewStoreTokenVerifier(store).Verify(context.Background(), "tok")
	}

	for _, allowed := range []bool{true, false} {
		caller, err := verify(&changeAccessCredStore{fakeCredStore: agent, allowed: allowed})
		require.NoError(t, err)
		assert.Equal(t, allowed, caller.HasChangeAccess)
	}

	caller, err := verify(&agent)
	require.NoError(t, err)
	assert.False(t, caller.HasChangeAccess, "a store that cannot report change access is read-only")

	failure := errors.New("database down")
	_, err = verify(&changeAccessCredStore{fakeCredStore: agent, allowed: true, err: failure})
	assert.ErrorIs(t, err, failure)
}
