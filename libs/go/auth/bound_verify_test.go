package auth

import (
	"testing"
	"time"

	sdkauth "github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/libs/go/auth/authtest"
)

func TestBoundTokenVerifier(t *testing.T) {
	const resource = "https://example.test/mcp?mode=readonly"
	store := authtest.NewBoundCredentialStore()
	ctx := WithPersona(t.Context(), "reader")
	token, cred, err := store.MintBound(ctx, "user-1", resource)
	require.NoError(t, err)

	info, err := BoundTokenVerifier(store, resource)(t.Context(), token, nil)
	require.NoError(t, err)
	assert.Equal(t, &sdkauth.TokenInfo{UserID: "user-1", Extra: map[string]any{TokenInfoPersonaKey: "reader"}}, info)

	refused := func(token, resource string) {
		t.Helper()
		info, err := BoundTokenVerifier(store, resource)(t.Context(), token, nil)
		assert.Nil(t, info)
		assert.ErrorIs(t, err, sdkauth.ErrInvalidToken)
		assert.Equal(t, errInvalidToken, err, "every refusal looks the same")
	}
	refused(token, "https://example.test/mcp")
	refused("unknown", resource)

	past := time.Now().Add(-time.Minute)
	require.NoError(t, store.SetExpiry(cred.ID, &past))
	refused(token, resource)
}
