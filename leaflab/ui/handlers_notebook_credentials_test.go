package main

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/whale-net/everything/leaflab/apitoken"
	"github.com/whale-net/everything/libs/go/auth"
)

// notebookCredsFakeStore wraps apiTokensFakeStore so MintNamed stamps
// OriginNamed just like the real libs/go/auth Postgres store.
type notebookCredsFakeStore struct {
	apiTokensFakeStore
}

var _ auth.NamedCredentialStore = (*notebookCredsFakeStore)(nil)

func (f *notebookCredsFakeStore) MintNamed(ctx context.Context, identity, name string) (string, auth.Credential, error) {
	raw, cred, err := f.apiTokensFakeStore.MintNamed(ctx, identity, name)
	if err != nil {
		return "", auth.Credential{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.rows {
		if r.cred.ID == cred.ID {
			r.cred.Origin = apitoken.OriginNamed
			cred.Origin = apitoken.OriginNamed
			break
		}
	}
	return raw, cred, nil
}

// TestNotebookCredentialsPage_ListsOnlyLiveNamedOwned checks that /notebooks
// renders only the caller's own live named credentials, hiding sign_in,
// self_serve, empty-origin, revoked, and other users' rows.
func TestNotebookCredentialsPage_ListsOnlyLiveNamedOwned(t *testing.T) {
	store := &notebookCredsFakeStore{}
	mine := store.seedWithOrigin(t, apiTokensDevSub, "my-notebook", apitoken.OriginNamed, false)
	store.seedWithOrigin(t, apiTokensDevSub, "my-agent", apitoken.OriginSignIn, false)
	store.seedWithOrigin(t, apiTokensDevSub, "my-self-serve", apitoken.OriginSelfServe, false)
	store.seedWithOrigin(t, apiTokensDevSub, "my-legacy-null", "", false)
	store.seedWithOrigin(t, apiTokensDevSub, "my-revoked-notebook", apitoken.OriginNamed, true)
	theirs := store.seedWithOrigin(t, "someone-else", "their-notebook", apitoken.OriginNamed, false)
	mux := newAPITokensTestMux(t, store)

	rec := getPage(mux, "/notebooks")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /notebooks status = %d; body: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "my-notebook") {
		t.Errorf("caller's live named credential missing from /notebooks")
	}
	for _, hidden := range []string{"my-agent", "my-self-serve", "my-legacy-null", "my-revoked-notebook", "their-notebook"} {
		if strings.Contains(body, hidden) {
			t.Errorf("unexpected credential %q appeared on /notebooks", hidden)
		}
	}
	if strings.Contains(body, mine.raw) || strings.Contains(body, theirs.raw) {
		t.Errorf("raw credential value leaked onto /notebooks")
	}
}

// TestCreateNotebookCredential_ShownOnceNeverCachedWithOriginNamed mints a
// notebook credential for a user with no agent sign_in credentials, checks the
// raw value is shown once with Cache-Control: no-store, verifies origin is
// apitoken.OriginNamed and immediately usable via VerifyWithOrigin, and ensures
// later renders omit the raw value.
func TestCreateNotebookCredential_ShownOnceNeverCachedWithOriginNamed(t *testing.T) {
	store := &notebookCredsFakeStore{}
	mux := newAPITokensTestMux(t, store)

	rec := postForm(mux, "/notebooks", url.Values{"name": {"lab-notebook"}})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /notebooks status = %d; body: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
	store.mu.Lock()
	if len(store.rows) != 1 {
		store.mu.Unlock()
		t.Fatalf("rows = %d, want 1", len(store.rows))
	}
	raw := store.rows[0].raw
	origin := store.rows[0].cred.Origin
	store.mu.Unlock()

	if origin != apitoken.OriginNamed {
		t.Errorf("origin = %q, want %q", origin, apitoken.OriginNamed)
	}
	if !strings.Contains(rec.Body.String(), raw) {
		t.Fatalf("mint response does not show the raw credential once")
	}

	identity, cred, err := apitoken.VerifyWithOrigin(context.Background(), store, raw, []string{apitoken.OriginNamed})
	if err != nil {
		t.Fatalf("VerifyWithOrigin on first use failed: %v", err)
	}
	if identity != apiTokensDevSub {
		t.Errorf("verified identity = %q, want %q", identity, apiTokensDevSub)
	}
	if cred.Origin != apitoken.OriginNamed {
		t.Errorf("verified origin = %q, want %q", cred.Origin, apitoken.OriginNamed)
	}

	later := getPage(mux, "/notebooks")
	if strings.Contains(later.Body.String(), raw) {
		t.Errorf("raw credential shown again on a later page render")
	}
	if !strings.Contains(later.Body.String(), "lab-notebook") {
		t.Errorf("minted notebook credential missing from the list")
	}
}

// TestCreateNotebookCredential_RefusesBadNames rejects empty, over-long, and
// duplicate live names without minting extra rows.
func TestCreateNotebookCredential_RefusesBadNames(t *testing.T) {
	store := &notebookCredsFakeStore{}
	store.seedWithOrigin(t, apiTokensDevSub, "taken", apitoken.OriginNamed, false)
	mux := newAPITokensTestMux(t, store)

	cases := map[string]string{
		"empty":     "   ",
		"too long":  strings.Repeat("x", notebookCredentialNameMax+1),
		"duplicate": "taken",
	}
	for name, input := range cases {
		t.Run(name, func(t *testing.T) {
			rec := postForm(mux, "/notebooks", url.Values{"name": {input}})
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

// TestRevokeNotebookCredential_OwnStopsWorkingOthersIntact revokes one
// credential, confirms it is rejected on next use while another keeps working,
// and verifies revoking again is idempotent.
func TestRevokeNotebookCredential_OwnStopsWorkingOthersIntact(t *testing.T) {
	store := &notebookCredsFakeStore{}
	revoked := store.seedWithOrigin(t, apiTokensDevSub, "to-revoke", apitoken.OriginNamed, false)
	kept := store.seedWithOrigin(t, apiTokensDevSub, "keep-me", apitoken.OriginNamed, false)
	mux := newAPITokensTestMux(t, store)

	rec := postForm(mux, "/notebooks/"+revoked.cred.ID.String()+"/revoke", nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusSeeOther)
	}
	if loc := rec.Header().Get("Location"); loc != "/notebooks" {
		t.Errorf("Location = %q, want /notebooks", loc)
	}
	if _, _, err := apitoken.VerifyWithOrigin(context.Background(), store, revoked.raw, []string{apitoken.OriginNamed}); err == nil {
		t.Errorf("revoked notebook credential still verifies")
	}
	if _, _, err := apitoken.VerifyWithOrigin(context.Background(), store, kept.raw, []string{apitoken.OriginNamed}); err != nil {
		t.Fatalf("unrelated notebook credential stopped working: %v", err)
	}

	// Repeating revoke is idempotent and leaves other credentials intact.
	again := postForm(mux, "/notebooks/"+revoked.cred.ID.String()+"/revoke", nil)
	if again.Code != http.StatusSeeOther {
		t.Fatalf("second revoke status = %d, want %d", again.Code, http.StatusSeeOther)
	}
	if _, _, err := apitoken.VerifyWithOrigin(context.Background(), store, kept.raw, []string{apitoken.OriginNamed}); err != nil {
		t.Fatalf("unrelated notebook credential stopped working after idempotent revoke: %v", err)
	}
}

// TestRevokeNotebookCredential_CannotRevokeAnotherUsersCredential proves that
// posting another user's credential ID leaves it live.
func TestRevokeNotebookCredential_CannotRevokeAnotherUsersCredential(t *testing.T) {
	store := &notebookCredsFakeStore{}
	theirs := store.seedWithOrigin(t, "someone-else", "their-notebook", apitoken.OriginNamed, false)
	mux := newAPITokensTestMux(t, store)

	rec := postForm(mux, "/notebooks/"+theirs.cred.ID.String()+"/revoke", nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusSeeOther)
	}
	if _, _, err := apitoken.VerifyWithOrigin(context.Background(), store, theirs.raw, []string{apitoken.OriginNamed}); err != nil {
		t.Fatalf("another user's notebook credential was revoked: %v", err)
	}
}

// TestRevokeNotebookCredential_MalformedIDIsNotFound rejects non-UUID path IDs.
func TestRevokeNotebookCredential_MalformedIDIsNotFound(t *testing.T) {
	mux := newAPITokensTestMux(t, &notebookCredsFakeStore{})
	rec := postForm(mux, "/notebooks/not-a-uuid/revoke", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusNotFound)
	}
}
