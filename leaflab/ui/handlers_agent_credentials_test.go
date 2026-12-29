package main

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/whale-net/everything/leaflab/apitoken"
	"github.com/whale-net/everything/libs/go/auth"
)

// seedWithOrigin inserts a credential with an explicit origin into the fake store.
func (f *apiTokensFakeStore) seedWithOrigin(t *testing.T, identity, name, origin string, revoked bool) *apiTokensFakeRow {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	cred := auth.Credential{
		ID:        uuid.New(),
		Identity:  identity,
		Name:      name,
		Origin:    origin,
		CreatedAt: time.Now(),
	}
	if revoked {
		now := time.Now()
		cred.RevokedAt = &now
	}
	row := &apiTokensFakeRow{
		cred:     cred,
		raw:      "raw-" + uuid.NewString(),
		identity: identity,
	}
	f.rows = append(f.rows, row)
	return row
}

// TestAgentCredentialsPage_ListsOnlyLiveSignInOwned checks that /agents only
// renders the caller's own live sign_in credentials, hiding named, self_serve,
// empty-origin, revoked, and other users' rows.
func TestAgentCredentialsPage_ListsOnlyLiveSignInOwned(t *testing.T) {
	store := &apiTokensFakeStore{}
	mine := store.seedWithOrigin(t, apiTokensDevSub, "my-agent", apitoken.OriginSignIn, false)
	store.seedWithOrigin(t, apiTokensDevSub, "my-named-token", apitoken.OriginNamed, false)
	store.seedWithOrigin(t, apiTokensDevSub, "my-self-serve", apitoken.OriginSelfServe, false)
	store.seedWithOrigin(t, apiTokensDevSub, "my-legacy-null", "", false)
	store.seedWithOrigin(t, apiTokensDevSub, "my-revoked-agent", apitoken.OriginSignIn, true)
	theirs := store.seedWithOrigin(t, "someone-else", "their-agent", apitoken.OriginSignIn, false)
	mux := newAPITokensTestMux(t, store)

	rec := getPage(mux, "/agents")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /agents status = %d; body: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "my-agent") {
		t.Errorf("caller's live sign_in credential missing from /agents")
	}
	for _, hidden := range []string{"my-named-token", "my-self-serve", "my-legacy-null", "my-revoked-agent", "their-agent"} {
		if strings.Contains(body, hidden) {
			t.Errorf("unexpected credential %q appeared on /agents", hidden)
		}
	}
	if strings.Contains(body, mine.raw) || strings.Contains(body, theirs.raw) {
		t.Errorf("raw credential value leaked onto /agents")
	}
}

// TestRevokeAgentCredential_OwnStopsWorking revokes the caller's own sign_in
// credential and verifies it redirects to /agents and no longer verifies.
func TestRevokeAgentCredential_OwnStopsWorking(t *testing.T) {
	store := &apiTokensFakeStore{}
	mine := store.seedWithOrigin(t, apiTokensDevSub, "agent-to-revoke", apitoken.OriginSignIn, false)
	mux := newAPITokensTestMux(t, store)

	rec := postForm(mux, "/agents/"+mine.cred.ID.String()+"/revoke", nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusSeeOther)
	}
	if loc := rec.Header().Get("Location"); loc != "/agents" {
		t.Errorf("Location = %q, want /agents", loc)
	}
	if _, _, err := store.Verify(context.Background(), mine.raw); err == nil {
		t.Errorf("revoked agent credential still verifies")
	}
}

// TestRevokeAgentCredential_CannotRevokeAnotherUsersCredential proves that
// posting another user's credential ID leaves it live.
func TestRevokeAgentCredential_CannotRevokeAnotherUsersCredential(t *testing.T) {
	store := &apiTokensFakeStore{}
	theirs := store.seedWithOrigin(t, "someone-else", "their-agent", apitoken.OriginSignIn, false)
	mux := newAPITokensTestMux(t, store)

	rec := postForm(mux, "/agents/"+theirs.cred.ID.String()+"/revoke", nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusSeeOther)
	}
	if _, _, err := store.Verify(context.Background(), theirs.raw); err != nil {
		t.Fatalf("another user's agent credential was revoked: %v", err)
	}
}

// TestRevokeAgentCredential_MalformedIDIsNotFound rejects non-UUID path IDs.
func TestRevokeAgentCredential_MalformedIDIsNotFound(t *testing.T) {
	mux := newAPITokensTestMux(t, &apiTokensFakeStore{})
	rec := postForm(mux, "/agents/not-a-uuid/revoke", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusNotFound)
	}
}
