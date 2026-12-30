package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/libs/go/auth/authtest"
)

var _ BoundCredentialStore = (*authtest.BoundCredentialStore)(nil)

func TestBoundCredentialFake_Contract(t *testing.T) {
	store := authtest.NewBoundCredentialStore()
	testBoundCredentialContract(t, store, store.SetExpiry)
}

func TestMemoryBoundAuthCodeStore_Contract(t *testing.T) {
	testBoundAuthCodeContract(t, NewMemoryBoundAuthCodeStore())
}

func TestBoundStores_RejectBadConfig(t *testing.T) {
	_, err := NewBoundCredentialStore(t.Context(), BoundStoreConfig{})
	assert.ErrorContains(t, err, "Pool")
	_, err = NewPostgresBoundAuthCodeStore(t.Context(), BoundAuthCodeStoreConfig{})
	assert.ErrorContains(t, err, "Pool")
}

// ── opt-in origin column ─────────────────────────────────────────────────

func TestOriginColumn_UnsetLeavesSQLUnchanged(t *testing.T) {
	s := &pgxCredentialStore{cfg: StoreConfig{
		TableName: "mcp_credential", IdentityColumn: "identity",
		PersonaColumn: "persona", NameColumn: "name",
	}}
	assert.Equal(t, `
		INSERT INTO mcp_credential (identity, token_hash, persona, name)
		VALUES ($1, $2, $3, $4)
		RETURNING id, identity, token_hash, created_at, last_used_at, revoked_at, persona, name
	`, s.insertQuery(true))
	assert.NotContains(t, s.mintQuery(), "origin")
}

func TestOriginColumn_SetIsTheLastColumnAndParameter(t *testing.T) {
	s := &pgxCredentialStore{cfg: StoreConfig{
		TableName: "mcp_credential", IdentityColumn: "identity",
		PersonaColumn: "persona", NameColumn: "name", OriginColumn: "origin",
	}}
	assert.Equal(t, `
		INSERT INTO mcp_credential (identity, token_hash, persona, origin)
		VALUES ($1, $2, $3, $4)
		RETURNING id, identity, token_hash, created_at, last_used_at, revoked_at, persona, name, origin
	`, s.mintQuery())
	assert.Equal(t, `
		INSERT INTO mcp_credential (identity, token_hash, persona, name, origin)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING id, identity, token_hash, created_at, last_used_at, revoked_at, persona, name, origin
	`, s.insertQuery(true))
}

// originRecorder notes the origin each Mint would write.
type originRecorder struct {
	CredentialStore
	origins []*string
}

func (r *originRecorder) Mint(ctx context.Context, identity string) (string, Credential, error) {
	r.origins = append(r.origins, originArg(ctx))
	return r.CredentialStore.Mint(ctx, identity)
}

func TestOrigin_TokenEndpointIsSignIn(t *testing.T) {
	var rec *originRecorder
	ts := newAuthTestServer(t, func(cfg *ProviderConfig) {
		rec = &originRecorder{CredentialStore: cfg.Credentials}
		cfg.Credentials = rec
	})
	code, verifier, clientID, redirectURI := ts.completeAuthorize(t, "person-1", "")
	resp := ts.doToken(t, url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"code_verifier": {verifier},
		"client_id":     {clientID},
		"redirect_uri":  {redirectURI},
	})
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Len(t, rec.origins, 1)
	require.NotNil(t, rec.origins[0])
	assert.Equal(t, "sign_in", *rec.origins[0])
}

func TestOrigin_SelfServeEndpointIsSelfServe(t *testing.T) {
	rec := &originRecorder{CredentialStore: newSelfServeFakeStore()}
	p, err := NewProvider(ProviderConfig{
		Issuer:      "https://auth.example.com",
		Resource:    "https://mcp.example.com",
		Resolver:    &stubResolver{identity: "person-1", ok: true},
		Credentials: rec,
	})
	require.NoError(t, err)
	mux := http.NewServeMux()
	require.NoError(t, p.MountSelfServe(mux))

	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/credentials", nil))
	require.Equal(t, http.StatusCreated, w.Code)
	require.Len(t, rec.origins, 1)
	require.NotNil(t, rec.origins[0])
	assert.Equal(t, "self_serve", *rec.origins[0])
}
