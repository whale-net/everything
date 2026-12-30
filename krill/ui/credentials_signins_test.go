package main

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/net/html"

	"github.com/whale-net/everything/libs/go/auth"
	"github.com/whale-net/everything/libs/go/auth/authtest"
)

// fakeSignIns is a signInStore holding the sign-ins and access-token ids a test
// sets. Revoke ends a sign-in only for its owner, as the store does.
type fakeSignIns struct {
	listed     []auth.SignIn
	accessIDs  map[uuid.UUID]bool
	revokedIDs []uuid.UUID
}

func (f *fakeSignIns) List(_ context.Context, identity string) ([]auth.SignIn, error) {
	var out []auth.SignIn
	for _, s := range f.listed {
		if s.Identity == identity {
			out = append(out, s)
		}
	}
	return out, nil
}

func (f *fakeSignIns) Revoke(_ context.Context, id uuid.UUID, identity string) error {
	for i, s := range f.listed {
		if s.ID == id && s.Identity == identity {
			f.listed = append(f.listed[:i:i], f.listed[i+1:]...)
			f.revokedIDs = append(f.revokedIDs, id)
			return nil
		}
	}
	return nil
}

func (f *fakeSignIns) AccessTokenIDs(context.Context, string) (map[uuid.UUID]bool, error) {
	return f.accessIDs, nil
}

// newSignInRowsApp is the credentials app over a bound store and a fake
// sign-in store, which the test fills in.
func newSignInRowsApp(t *testing.T, unbound ...auth.Credential) (*http.ServeMux, *fakeSignIns, *authtest.BoundCredentialStore, string) {
	t.Helper()
	app, mux := newCredentialsApp(t, &fakeCredentials{listed: unbound})
	app.now = nil
	bound := authtest.NewBoundCredentialStore()
	app.boundCredentials = bound
	signIns := &fakeSignIns{accessIDs: map[uuid.UUID]bool{}}
	app.signIns = signIns
	return mux, signIns, bound, credentialsCallerIdentity(t, app)
}

// credentialCellsShown is every table row's cell text in column order, so
// tests can read the Expires column (index 3).
func credentialCellsShown(t *testing.T, mux *http.ServeMux) [][]string {
	t.Helper()
	rec := credentialsGet(t, mux, credentialsPath, false)
	require.Equal(t, http.StatusOK, rec.Code)
	var rows [][]string
	for _, tr := range findAll(rec.Body.String(), func(n *html.Node) bool {
		return n.Type == html.ElementNode && attr(n, "data-krill") == "credential-row"
	}) {
		var cells []string
		for c := tr.FirstChild; c != nil; c = c.NextSibling {
			if c.Type == html.ElementNode {
				cells = append(cells, strings.TrimSpace(textContent(c)))
			}
		}
		rows = append(rows, cells)
	}
	return rows
}

// signInLapsing is a sign-in last renewed so that it lapses in days, plus an hour
// so the whole-day count reads as that many days.
func signInLapsing(id uuid.UUID, identity string, days int) auth.SignIn {
	now := time.Now()
	return auth.SignIn{
		ID:            id,
		Identity:      identity,
		Resource:      boundRowURL,
		CreatedAt:     now.Add(-3 * time.Hour),
		LastRenewedAt: now.Add(-time.Hour),
		LapsesAt:      now.Add(time.Duration(days)*24*time.Hour + time.Hour),
	}
}

func TestSignInsPage_OneRowPerLiveSignInWithItsLastUseAndLapse(t *testing.T) {
	mux, signIns, bound, identity := newSignInRowsApp(t)
	si := signInLapsing(uuid.New(), identity, 29)
	lastUsed := time.Now().Add(-6 * time.Minute)
	si.LastUsedAt = &lastUsed
	signIns.listed = []auth.SignIn{si}
	// The sign-in's current access token: a bound row, hidden as the sign-in's own.
	_, access := mintBoundRow(t, bound, identity, boundRowURL)
	signIns.accessIDs[access] = true

	assert.Equal(t, [][2]string{{"Sign-in", boundRowURL}}, credentialRowsShown(t, mux, false))
	cells := credentialCellsShown(t, mux)
	require.Len(t, cells, 1)
	assert.Equal(t, "in 29 days", cells[0][3], "Expires column")
	assert.Equal(t, "6 min ago", cells[0][4], "Last used column")
}

func TestSignInsPage_LeavesOutLapsedRowsAndOtherIdentitiesSignIns(t *testing.T) {
	mux, signIns, bound, identity := newSignInRowsApp(t)
	lapsed := signInLapsing(uuid.New(), identity, 29)
	lapsed.LapsesAt = time.Now().Add(-time.Second)
	foreign := signInLapsing(uuid.New(), "someone else", 29)
	signIns.listed = []auth.SignIn{lapsed, foreign}
	_, access := mintBoundRow(t, bound, identity, boundRowURL)
	signIns.accessIDs[access] = true

	assert.Empty(t, credentialRowsShown(t, mux, false))
}

func TestSignInsPage_TwoSignInsAtOneURLAreTwoRowsRevokedSeparately(t *testing.T) {
	mux, signIns, _, identity := newSignInRowsApp(t)
	first, second := signInLapsing(uuid.New(), identity, 29), signInLapsing(uuid.New(), identity, 29)
	signIns.listed = []auth.SignIn{first, second}

	assert.Equal(t, [][2]string{{"Sign-in", boundRowURL}, {"Sign-in", boundRowURL}}, credentialRowsShown(t, mux, false))

	rec := credentialsRevokeConfirm(t, mux, first.ID.String(), false)
	require.Equal(t, http.StatusSeeOther, rec.Code)
	assert.Equal(t, []uuid.UUID{first.ID}, signIns.revokedIDs)
	assert.Equal(t, [][2]string{{"Sign-in", boundRowURL}}, credentialRowsShown(t, mux, false))
}

func TestRevokeSignIn_AccessTokenAndForeignIDsAreNoOps(t *testing.T) {
	mux, signIns, bound, identity := newSignInRowsApp(t)
	raw, access := mintBoundRow(t, bound, identity, boundRowURL)
	signIns.accessIDs[access] = true
	foreign := signInLapsing(uuid.New(), "someone else", 29)
	signIns.listed = []auth.SignIn{foreign}

	for _, id := range []uuid.UUID{access, foreign.ID, uuid.New()} {
		rec := credentialsRevokeConfirm(t, mux, id.String(), true)
		require.Equal(t, http.StatusOK, rec.Code)
		assert.NotContains(t, rec.Body.String(), "Revoked ")
	}
	assert.Empty(t, signIns.revokedIDs)
	_, _, err := bound.Verify(t.Context(), raw, boundRowURL)
	assert.NoError(t, err, "revoking a sign-in's access token row leaves the token working")
}

func TestRevokeSignIn_EndsTheSignInAtOnce(t *testing.T) {
	mux, signIns, _, identity := newSignInRowsApp(t)
	si := signInLapsing(uuid.New(), identity, 29)
	signIns.listed = []auth.SignIn{si}

	rec := credentialsRevokeConfirm(t, mux, si.ID.String(), true)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "Revoked Sign-in.")
	assert.Equal(t, []uuid.UUID{si.ID}, signIns.revokedIDs)
	assert.Empty(t, credentialRowsShown(t, mux, false))
}

func TestCredentialsPage_ExpiresColumnPerKind(t *testing.T) {
	mux, signIns, bound, identity := newSignInRowsApp(t, auth.Credential{
		ID: uuid.New(), Name: "ci runner", CreatedAt: time.Now().Add(-4 * time.Hour),
	})
	signIns.listed = []auth.SignIn{signInLapsing(uuid.New(), identity, 29)}
	_, handMade := mintBoundRow(t, bound, identity, boundRowFilteredURL)
	expiry := time.Now().Add(10*24*time.Hour + time.Hour)
	require.NoError(t, bound.SetExpiry(handMade, &expiry))
	// No recorded expiry, as a row from before lifetimes existed: /mcp refuses it,
	// so the page must not list it.
	_, _, err := bound.MintBound(auth.WithPersona(t.Context(), "swarm_operator"), identity, boundRowURL)
	require.NoError(t, err)

	// Newest first: the hand-made one, then the sign-in (created 3h ago), then the
	// unbound one (created 4h ago).
	want := [][]string{
		{"Sign-in", boundRowFilteredURL, "in 10 days"},
		{"Sign-in", boundRowURL, "in 29 days"},
		{"ci runner", "Unbound", "Never"},
	}
	cells := credentialCellsShown(t, mux)
	require.Len(t, cells, len(want))
	for i, row := range cells {
		assert.Equal(t, want[i], []string{row[0], row[1], row[3]}, "row %d", i)
	}
}
