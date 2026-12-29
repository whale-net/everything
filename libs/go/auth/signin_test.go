package auth

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/whale-net/everything/libs/go/auth/authtest"
)

var _ SignInStore = (*authtest.SignInStore)(nil)

func TestPostgresSignInStore_RejectsBadConfig(t *testing.T) {
	_, err := NewPostgresSignInStore(t.Context(), SignInStoreConfig{})
	assert.ErrorContains(t, err, "Pool")
}
