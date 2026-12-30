package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/whale-net/everything/leaflab/apitoken"
	"github.com/whale-net/everything/libs/go/auth"
	"github.com/whale-net/everything/libs/go/htmxauth"
)

// apiTokensDevSub is the identity htmxauth gives every request in none-auth
// mode; the tests below sign in as it.
const apiTokensDevSub = "dev-user"

// apiTokensFakeRow is one token held by the fake store. raw is kept only in
// the fake so tests can present it; the handlers never see it except on mint.
type apiTokensFakeRow struct {
	cred     auth.Credential
	raw      string
	identity string
}

// apiTokensFakeStore is an in-memory auth.NamedCredentialStore. Like the
// Postgres store, Revoke only closes a live credential owned by the identity
// passed in, and MintNamed refuses a name already live for that identity.
type apiTokensFakeStore struct {
	mu   sync.Mutex
	rows []*apiTokensFakeRow
	// changeAccess holds the ids of credentials that may make changes.
	changeAccess map[uuid.UUID]bool
}

var _ auth.NamedCredentialStore = (*apiTokensFakeStore)(nil)

func (f *apiTokensFakeStore) Mint(context.Context, string) (string, auth.Credential, error) {
	return "", auth.Credential{}, auth.ErrCredentialNameRequired
}

func (f *apiTokensFakeStore) MintNamed(_ context.Context, identity, name string) (string, auth.Credential, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	name = strings.TrimSpace(name)
	if name == "" {
		return "", auth.Credential{}, auth.ErrCredentialNameRequired
	}
	for _, r := range f.rows {
		if r.identity == identity && r.cred.RevokedAt == nil && r.cred.Name == name {
			return "", auth.Credential{}, auth.ErrCredentialNameTaken
		}
	}
	raw := "raw-" + uuid.NewString()
	row := &apiTokensFakeRow{
		cred:     auth.Credential{ID: uuid.New(), Identity: identity, Name: name, CreatedAt: time.Now()},
		raw:      raw,
		identity: identity,
	}
	f.rows = append(f.rows, row)
	return raw, row.cred, nil
}

func (f *apiTokensFakeStore) ListWithChangeAccess(ctx context.Context, identity string) ([]apitoken.Credential, error) {
	creds, err := f.List(ctx, identity)
	if err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []apitoken.Credential
	for _, c := range creds {
		out = append(out, apitoken.Credential{Credential: c, HasChangeAccess: f.changeAccess[c.ID]})
	}
	return out, nil
}

func (f *apiTokensFakeStore) GrantChangeAccess(_ context.Context, id uuid.UUID, identity string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.rows {
		if r.cred.ID == id && r.identity == identity && r.cred.RevokedAt == nil && r.cred.Origin == apitoken.OriginSignIn {
			f.setChangeAccess(id, true)
			return nil
		}
	}
	return apitoken.ErrChangeAccessNotGrantable
}

func (f *apiTokensFakeStore) WithdrawChangeAccess(_ context.Context, id uuid.UUID, identity string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.rows {
		if r.cred.ID == id && r.identity == identity {
			f.setChangeAccess(id, false)
		}
	}
	return nil
}

// setChangeAccess requires f.mu.
func (f *apiTokensFakeStore) setChangeAccess(id uuid.UUID, allowed bool) {
	if f.changeAccess == nil {
		f.changeAccess = map[uuid.UUID]bool{}
	}
	f.changeAccess[id] = allowed
}

func (f *apiTokensFakeStore) MintTokensPage(ctx context.Context, identity, name string, changeAccess bool) (string, auth.Credential, error) {
	raw, cred, err := f.MintNamed(ctx, identity, name)
	if err != nil {
		return "", auth.Credential{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rows[len(f.rows)-1].cred.Origin = apitoken.OriginTokensPage
	f.setChangeAccess(cred.ID, changeAccess)
	cred.Origin = apitoken.OriginTokensPage
	return raw, cred, nil
}

func (f *apiTokensFakeStore) Verify(_ context.Context, raw string) (string, auth.Credential, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.rows {
		if r.raw == raw && r.cred.RevokedAt == nil {
			return r.identity, r.cred, nil
		}
	}
	return "", auth.Credential{}, auth.ErrInvalidCredential
}

func (f *apiTokensFakeStore) Revoke(_ context.Context, id uuid.UUID, identity string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.rows {
		if r.cred.ID == id && r.identity == identity && r.cred.RevokedAt == nil {
			now := time.Now()
			r.cred.RevokedAt = &now
		}
	}
	return nil
}

func (f *apiTokensFakeStore) List(_ context.Context, identity string) ([]auth.Credential, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []auth.Credential
	for i := len(f.rows) - 1; i >= 0; i-- {
		if f.rows[i].identity == identity {
			out = append(out, f.rows[i].cred)
		}
	}
	return out, nil
}

// seed mints a token for identity without going through the handler and
// returns the row, whose raw field holds the presentable token value.
func (f *apiTokensFakeStore) seed(t *testing.T, identity, name string) *apiTokensFakeRow {
	t.Helper()
	if _, _, err := f.MintNamed(context.Background(), identity, name); err != nil {
		t.Fatalf("seed %s/%s: %v", identity, name, err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.rows[len(f.rows)-1]
}

// newAPITokensTestMux wires the real routes against the fake store, signed in as the dev user.
func newAPITokensTestMux(t *testing.T, store interface {
	auth.NamedCredentialStore
	changeAccessStore
}) *http.ServeMux {
	t.Helper()
	authn, err := htmxauth.NewAuthenticator(context.Background(), htmxauth.Config{
		Mode:          htmxauth.AuthModeNone,
		SessionSecret: "test-secret",
		SessionName:   "leaflab-ui-apitokens-test",
	})
	if err != nil {
		t.Fatalf("htmxauth.NewAuthenticator() error = %v", err)
	}
	app := &App{config: &Config{AuthMode: "none"}, auth: authn, apiTokens: store, changeAccess: store}
	mux := http.NewServeMux()
	app.setupRoutes(mux)
	return mux
}

func postForm(mux http.Handler, target string, form url.Values) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func getPage(mux http.Handler, target string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
	return rec
}

// TestAPITokensPage_ListsOnlyTheSignedInUsersTokens checks the list is scoped
// to the caller and never shows another user's token name or value.
func TestAPITokensPage_ListsOnlyTheSignedInUsersTokens(t *testing.T) {
	store := &apiTokensFakeStore{}
	mine := store.seed(t, apiTokensDevSub, "my-laptop")
	theirs := store.seed(t, "someone-else", "their-ci-box")
	mux := newAPITokensTestMux(t, store)

	rec := getPage(mux, "/tokens")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /tokens status = %d; body: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "my-laptop") {
		t.Errorf("caller's token name missing from list")
	}
	if strings.Contains(body, "their-ci-box") {
		t.Errorf("another user's token name leaked into the list")
	}
	if strings.Contains(body, mine.raw) || strings.Contains(body, theirs.raw) {
		t.Errorf("a raw token value appeared on a later page render")
	}
}

// TestCreateAPIToken_ShownOnceNeverCached mints a token and checks the raw
// value appears in the mint response, is marked no-store, and is absent
// from every page render afterwards.
func TestCreateAPIToken_ShownOnceNeverCached(t *testing.T) {
	store := &apiTokensFakeStore{}
	mux := newAPITokensTestMux(t, store)

	rec := postForm(mux, "/tokens", url.Values{"name": {"workstation"}})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /tokens status = %d; body: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
	store.mu.Lock()
	raw := store.rows[0].raw
	store.mu.Unlock()
	if !strings.Contains(rec.Body.String(), raw) {
		t.Fatalf("mint response does not show the raw token once")
	}

	later := getPage(mux, "/tokens")
	if strings.Contains(later.Body.String(), raw) {
		t.Errorf("raw token shown again on a later page render")
	}
	if !strings.Contains(later.Body.String(), "workstation") {
		t.Errorf("minted token missing from the list")
	}
}

// TestCreateAPIToken_RefusesBadNames covers an empty name, an over-long
// name and a name already live for the caller. None of them mints a token.
func TestCreateAPIToken_RefusesBadNames(t *testing.T) {
	store := &apiTokensFakeStore{}
	store.seed(t, apiTokensDevSub, "taken")
	mux := newAPITokensTestMux(t, store)

	cases := map[string]string{
		"empty":     "   ",
		"too long":  strings.Repeat("x", apiTokenNameMax+1),
		"duplicate": "taken",
	}
	for name, input := range cases {
		t.Run(name, func(t *testing.T) {
			rec := postForm(mux, "/tokens", url.Values{"name": {input}})
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200 with an error message", rec.Code)
			}
			if !strings.Contains(rec.Body.String(), "alert-error") {
				t.Errorf("no error message shown")
			}
		})
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if len(store.rows) != 1 {
		t.Errorf("rows = %d after refused mints, want 1", len(store.rows))
	}
}

// TestRevokeAPIToken_OwnTokenStopsWorking revokes the caller's own token and
// checks the redirect back to the list and that the token no longer verifies.
func TestRevokeAPIToken_OwnTokenStopsWorking(t *testing.T) {
	store := &apiTokensFakeStore{}
	mine := store.seed(t, apiTokensDevSub, "to-revoke")
	mux := newAPITokensTestMux(t, store)

	rec := postForm(mux, "/tokens/"+store.rows[0].cred.ID.String()+"/revoke", nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusSeeOther)
	}
	if loc := rec.Header().Get("Location"); loc != "/tokens" {
		t.Errorf("Location = %q, want /tokens", loc)
	}
	if _, _, err := store.Verify(context.Background(), mine.raw); err == nil {
		t.Errorf("revoked token still verifies")
	}
}

// TestRevokeAPIToken_CannotRevokeAnotherUsersToken proves a signed-in user
// posting another user's token id leaves that token live. The store's
// owner scope is what enforces this; the handler must pass the caller's sub.
func TestRevokeAPIToken_CannotRevokeAnotherUsersToken(t *testing.T) {
	store := &apiTokensFakeStore{}
	theirs := store.seed(t, "someone-else", "their-ci-box")
	mux := newAPITokensTestMux(t, store)

	rec := postForm(mux, "/tokens/"+store.rows[0].cred.ID.String()+"/revoke", nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want %d (same response as an own-token revoke)", rec.Code, http.StatusSeeOther)
	}
	if _, _, err := store.Verify(context.Background(), theirs.raw); err != nil {
		t.Fatalf("another user's token was revoked by the caller: %v", err)
	}
}

// TestRevokeAPIToken_MalformedIDIsNotFound refuses a path id that is not a UUID.
func TestRevokeAPIToken_MalformedIDIsNotFound(t *testing.T) {
	mux := newAPITokensTestMux(t, &apiTokensFakeStore{})
	rec := postForm(mux, "/tokens/not-a-uuid/revoke", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusNotFound)
	}
}
