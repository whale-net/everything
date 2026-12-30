package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/net/html"

	"github.com/whale-net/everything/krill/mcpurl"
	"github.com/whale-net/everything/libs/go/auth"
	"github.com/whale-net/everything/libs/go/auth/authtest"
)

const (
	boundRowURL         = "https://krill-mcp.test/mcp"
	boundRowFilteredURL = "https://krill-mcp.test/mcp?mode=readonly&personas=design,spec"
)

// mintBoundRow stores a bound credential for identity the way a URL-bound
// sign-in will, with an expiry an hour out: /mcp refuses bound rows with none.
func mintBoundRow(t *testing.T, store *authtest.BoundCredentialStore, identity, resource string) (string, uuid.UUID) {
	t.Helper()
	raw, cred, err := store.MintBound(auth.WithPersona(t.Context(), "swarm_operator"), identity, resource)
	require.NoError(t, err)
	expiry := time.Now().Add(time.Hour)
	require.NoError(t, store.SetExpiry(cred.ID, &expiry))
	return raw, cred.ID
}

func newBoundRowsApp(t *testing.T, unbound ...auth.Credential) (*http.ServeMux, *fakeCredentials, *authtest.BoundCredentialStore, string) {
	t.Helper()
	store := &fakeCredentials{listed: unbound}
	app, mux := newCredentialsApp(t, store)
	app.now = nil
	bound := authtest.NewBoundCredentialStore()
	app.boundCredentials = bound
	app.signIns = &fakeSignIns{accessIDs: map[uuid.UUID]bool{}}
	return mux, store, bound, credentialsCallerIdentity(t, app)
}

// credentialRowsShown is the Name and URL text of each table row, in order.
func credentialRowsShown(t *testing.T, mux *http.ServeMux, hx bool) [][2]string {
	t.Helper()
	rec := credentialsGet(t, mux, credentialsPath, hx)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, !hx, strings.Contains(rec.Body.String(), "<html"))
	var rows [][2]string
	for _, tr := range findAll(rec.Body.String(), func(n *html.Node) bool {
		return n.Type == html.ElementNode && attr(n, "data-krill") == "credential-row"
	}) {
		var cells []string
		for c := tr.FirstChild; c != nil; c = c.NextSibling {
			if c.Type == html.ElementNode {
				cells = append(cells, strings.TrimSpace(textContent(c)))
			}
		}
		require.Len(t, cells, 6)
		rows = append(rows, [2]string{cells[0], cells[1]})
	}
	return rows
}

func TestCredentialsPage_ShowsEachRowsURLAndLabel(t *testing.T) {
	ago := func(d time.Duration) time.Time { return time.Now().Add(-d) }
	mux, _, bound, identity := newBoundRowsApp(t,
		auth.Credential{ID: uuid.New(), Name: "ci runner", Origin: auth.OriginNamed, CreatedAt: ago(4 * time.Hour)},
		auth.Credential{ID: uuid.New(), Origin: auth.OriginSelfServe, CreatedAt: ago(2 * time.Hour)},
		auth.Credential{ID: uuid.New(), Origin: auth.OriginSignIn, CreatedAt: ago(3 * time.Hour)},
		// Predates both the origin column and the name being recorded.
		auth.Credential{ID: uuid.New(), CreatedAt: ago(5 * time.Hour)},
		// Has a name but no recorded origin.
		auth.Credential{ID: uuid.New(), Name: "old laptop", CreatedAt: ago(6 * time.Hour)},
		// Newer than every bound row, so sorting must interleave the stores.
		auth.Credential{ID: uuid.New(), Name: "newest", CreatedAt: time.Now().Add(time.Hour)},
	)
	mintBoundRow(t, bound, identity, boundRowURL)
	mintBoundRow(t, bound, identity, boundRowFilteredURL)

	want := [][2]string{
		{"newest", "Unbound"},
		{"Sign-in", boundRowFilteredURL},
		{"Sign-in", boundRowURL},
		{"Unnamed", "Unbound"},
		{"Sign-in", "Unbound"},
		{"ci runner", "Unbound"},
		{"Sign-in", "Unbound"},
		{"old laptop", "Unbound"},
	}
	assert.Equal(t, want, credentialRowsShown(t, mux, false), "plain request")
	assert.Equal(t, want, credentialRowsShown(t, mux, true), "htmx request")
}

func TestCredentialsPage_LeavesOutExpiredRevokedAndForeignBoundRows(t *testing.T) {
	mux, _, bound, identity := newBoundRowsApp(t)
	past, future := time.Now().Add(-time.Second), time.Now().Add(time.Hour)

	_, expired := mintBoundRow(t, bound, identity, boundRowURL+"?personas=ops")
	require.NoError(t, bound.SetExpiry(expired, &past))
	_, revoked := mintBoundRow(t, bound, identity, boundRowURL+"?personas=work")
	require.NoError(t, bound.Revoke(t.Context(), revoked, identity))
	mintBoundRow(t, bound, "someone else", boundRowURL+"?personas=spec")
	_, unexpired := mintBoundRow(t, bound, identity, boundRowURL)
	require.NoError(t, bound.SetExpiry(unexpired, &future))

	assert.Equal(t, [][2]string{{"Sign-in", boundRowURL}}, credentialRowsShown(t, mux, false))
}

func TestRevokeBoundCredential_TakesEffectAtOnce(t *testing.T) {
	for _, hx := range []bool{true, false} {
		t.Run(map[bool]string{true: "htmx", false: "plain"}[hx], func(t *testing.T) {
			mux, unbound, bound, identity := newBoundRowsApp(t)
			raw, id := mintBoundRow(t, bound, identity, boundRowFilteredURL)

			asked := credentialsRevokeGet(t, mux, credentialRevokePath(id.String()), hx).Body.String()
			assert.Contains(t, asked, "Revoke Sign-in? Clients using it lose access immediately.")
			dismissed := credentialsRevokeGet(t, mux, credentialRowPath(id.String()), hx).Body.String()
			assert.Contains(t, dismissed, `data-krill="credential-revoke"`)
			assert.NotContains(t, dismissed, `data-krill="credential-revoke-form"`)
			_, _, err := bound.Verify(t.Context(), raw, boundRowFilteredURL)
			require.NoError(t, err, "asking and dismissing must not revoke")

			rec := credentialsRevokeConfirm(t, mux, id.String(), hx)
			if hx {
				require.Equal(t, http.StatusOK, rec.Code)
				assert.Contains(t, rec.Body.String(), "Revoked Sign-in.")
				assert.NotContains(t, rec.Body.String(), boundRowURL)
			} else {
				require.Equal(t, http.StatusSeeOther, rec.Code)
			}

			_, _, err = bound.Verify(t.Context(), raw, boundRowFilteredURL)
			assert.ErrorIs(t, err, auth.ErrInvalidCredential)
			assert.Empty(t, credentialRowsShown(t, mux, false))
			assert.Empty(t, unbound.revokedIDs, "a bound row is not revoked in the unbound store")
		})
	}
}

func TestRevokeBoundCredential_AnotherUsersRowIsUntouchedAndUndisclosed(t *testing.T) {
	mux, _, bound, _ := newBoundRowsApp(t)
	raw, id := mintBoundRow(t, bound, "someone else", boundRowFilteredURL)
	idStr := id.String()

	for _, hx := range []bool{true, false} {
		for name, rec := range map[string]*httptest.ResponseRecorder{
			"confirm": credentialsRevokeGet(t, mux, credentialRevokePath(idStr), hx),
			"dismiss": credentialsRevokeGet(t, mux, credentialRowPath(idStr), hx),
			"revoke":  credentialsRevokeConfirm(t, mux, idStr, hx),
		} {
			assert.Equal(t, http.StatusOK, rec.Code, name)
			assert.NotContains(t, rec.Body.String(), boundRowURL, name)
			assert.NotContains(t, rec.Body.String(), "Revoked ", name)
			assert.NotContains(t, rec.Body.String(), `data-krill="credential-revoke-form"`, name)
		}
	}
	_, _, err := bound.Verify(t.Context(), raw, boundRowFilteredURL)
	assert.NoError(t, err)
}

func TestRevokeUnboundCredential_LeavesBoundRowsAlone(t *testing.T) {
	id := uuid.New()
	mux, unbound, bound, identity := newBoundRowsApp(t, auth.Credential{ID: id, Name: "ci runner"})
	mintBoundRow(t, bound, identity, boundRowURL)

	require.Equal(t, http.StatusOK, credentialsRevokeConfirm(t, mux, id.String(), true).Code)

	assert.Equal(t, []uuid.UUID{id}, unbound.revokedIDs)
	assert.Equal(t, [][2]string{{"Sign-in", boundRowURL}}, credentialRowsShown(t, mux, false))
}

type failingBoundCredentials struct{ boundCredentials }

func (failingBoundCredentials) List(context.Context, string) ([]auth.BoundCredential, error) {
	return nil, errors.New("bound list unavailable")
}

// A partial list would hide credentials the caller can still use, so a failed
// read of either store is an error, and a revoke that cannot tell which store
// holds the row says it did not happen.
func TestCredentialsPage_BoundReadFailureIsNeverSilent(t *testing.T) {
	id := uuid.New()
	store := &fakeCredentials{listed: []auth.Credential{{ID: id, Name: "ci runner"}}}
	app, mux := newCredentialsApp(t, store)
	app.boundCredentials = failingBoundCredentials{}

	page := credentialsGet(t, mux, credentialsPath, false)
	require.Equal(t, http.StatusOK, page.Code)
	assert.Contains(t, page.Body.String(), "Could not load credentials.")
	assert.NotContains(t, page.Body.String(), "bound list unavailable")

	revoke := credentialsRevokeConfirm(t, mux, id.String(), true).Body.String()
	assert.Contains(t, revoke, "Could not revoke the credential.")
	assert.Empty(t, store.revokedIDs)
}

func TestCredentialsBlade_SaysTheCredentialDoesNotWorkAtMCP(t *testing.T) {
	_, mux := newCredentialsApp(t, &fakeCredentials{})
	body := credentialsGet(t, mux, credentialsNewPath, true).Body.String()
	assert.Contains(t, body, "Works only at the URL shown above, for 30 days.")
	assert.Contains(t, body, "It cannot be renewed")
	assert.Contains(t, body, "no other address accepts it")
}

// The sign-in rows are read before the access-token ids. A renewal between the
// two reads then cannot show its new access token as a second sign-in row.
func TestLiveCredentials_ReadsBoundRowsBeforeAccessTokens(t *testing.T) {
	app, _ := newCredentialsApp(t, &fakeCredentials{})
	var reads []string
	app.boundCredentials = orderedBoundReads{boundCredentials: app.boundCredentials, reads: &reads}
	app.signIns = orderedSignInReads{signInStore: app.signIns, reads: &reads}

	_, err := app.liveCredentials(t.Context(), credentialsCallerIdentity(t, app), credentialsNow)
	require.NoError(t, err)
	assert.Equal(t, []string{"bound", "access"}, reads[:2])
}

// orderedBoundReads and orderedSignInReads record the order of the two reads.
type orderedBoundReads struct {
	boundCredentials
	reads *[]string
}

func (o orderedBoundReads) List(ctx context.Context, identity string) ([]auth.BoundCredential, error) {
	*o.reads = append(*o.reads, "bound")
	return o.boundCredentials.List(ctx, identity)
}

type orderedSignInReads struct {
	signInStore
	reads *[]string
}

func (o orderedSignInReads) AccessTokenIDs(ctx context.Context, identity string) (map[uuid.UUID]bool, error) {
	*o.reads = append(*o.reads, "access")
	return o.signInStore.AccessTokenIDs(ctx, identity)
}

// Sign-in classifies each requested resource: a /mcp URL is bound, the base
// address is unbound, and anything else, including the removed original
// mounts, is refused.
func TestMCPURLBinding_ClassifiesByRequestedResource(t *testing.T) {
	urls, err := mcpurl.New("https://krill-mcp.test")
	require.NoError(t, err)
	classify := mcpURLBinding(t.Context(), nil, urls).Classify

	kind, canonical := classify("https://krill-mcp.test/mcp?personas=spec,work")
	assert.Equal(t, auth.ResourceBound, kind)
	reordered, reorderedCanonical := classify("https://krill-mcp.test/mcp?personas=work,spec")
	assert.Equal(t, auth.ResourceBound, reordered)
	assert.Equal(t, canonical, reorderedCanonical, "the same URL has one canonical spelling")

	for _, resource := range []string{"https://krill-mcp.test", "https://krill-mcp.test/"} {
		kind, canonical := classify(resource)
		assert.Equal(t, auth.ResourceUnbound, kind, resource)
		assert.Empty(t, canonical, resource)
	}
	for _, resource := range []string{
		"https://other.test/mcp",
		"https://krill-mcp.test/mcp?mode=bogus",
		"https://krill-mcp.test/unserved",
		"https://krill-mcp.test/mcp/spec",
	} {
		kind, _ := classify(resource)
		assert.Equal(t, auth.ResourceInvalid, kind, resource)
	}
}
