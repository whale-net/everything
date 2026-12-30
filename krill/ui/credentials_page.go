package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/whale-net/everything/krill/mcpurl"
	"github.com/whale-net/everything/krill/ui/pages"
	"github.com/whale-net/everything/libs/go/auth"
)

// credentialsMintPath is the mint POST. All credential routes sit under the
// page's own path, not the self-serve API's "/credentials" prefix.
const credentialsMintPath = credentialsPath

// credentialsNewPath is the create blade's URL; it also serves a full page so
// it can be bookmarked and reloaded.
const credentialsNewPath = credentialsPath + "/new"

// credentialsURLPath answers the create blade's URL preview as the choice changes.
const credentialsURLPath = credentialsNewPath + "/url"

func credentialRevokePath(id string) string {
	return credentialsPath + "/" + id + "/revoke"
}

// credentialRowPath is one credential's URL, answering with the row in its
// default state. It is the confirm-dismiss target.
func credentialRowPath(id string) string {
	return credentialsPath + "/" + id
}

// liveEntry is one table row before it is rendered: a live sign-in, or a live
// hand-made credential, bound or unbound. An unbound one has an empty URL.
type liveEntry struct {
	id         uuid.UUID
	label      string
	url        string
	createdAt  time.Time
	lastUsedAt *time.Time
	// expiresAt is when the row stops working; nil means never.
	expiresAt *time.Time
	signIn    bool
}

// liveCredentials is identity's usable credentials from all three kinds, newest
// first. A sign-in's access tokens are left out: the sign-in is their row.
func (app *App) liveCredentials(ctx context.Context, identity string, now time.Time) ([]liveEntry, error) {
	// Bound rows are read before the access-token ids: a renewal that lands
	// between the two reads then puts its new access token in the id set, so
	// the row it adds is hidden rather than shown as a second sign-in.
	bound, err := app.boundCredentials.List(ctx, identity)
	if err != nil {
		return nil, err
	}
	accessTokens, err := app.signIns.AccessTokenIDs(ctx, identity)
	if err != nil {
		return nil, err
	}
	signIns, err := app.signIns.List(ctx, identity)
	if err != nil {
		return nil, err
	}
	unbound, err := app.credentials.List(ctx, identity)
	if err != nil {
		return nil, err
	}

	var entries []liveEntry
	for _, s := range signIns {
		if !s.LapsesAt.After(now) {
			continue
		}
		lapsesAt := s.LapsesAt
		entries = append(entries, liveEntry{
			id:         s.ID,
			label:      "Sign-in",
			url:        s.Resource,
			createdAt:  s.CreatedAt,
			lastUsedAt: s.LastUsedAt,
			expiresAt:  &lapsesAt,
			signIn:     true,
		})
	}
	for _, c := range bound {
		// Matches /mcp's RequireExpiry: a bound credential with no expiry does not work.
		if c.RevokedAt != nil || accessTokens[c.ID] || c.ExpiresAt == nil || !c.ExpiresAt.After(now) {
			continue
		}
		entries = append(entries, liveEntry{
			id:         c.ID,
			label:      credentialLabel(c),
			url:        c.Resource,
			createdAt:  c.CreatedAt,
			lastUsedAt: c.LastUsedAt,
			expiresAt:  c.ExpiresAt,
		})
	}
	for _, c := range unbound {
		if c.RevokedAt != nil {
			continue
		}
		entries = append(entries, liveEntry{
			id:         c.ID,
			label:      credentialLabel(auth.BoundCredential{Credential: c}),
			createdAt:  c.CreatedAt,
			lastUsedAt: c.LastUsedAt,
		})
	}
	slices.SortStableFunc(entries, func(a, b liveEntry) int {
		return b.createdAt.Compare(a.createdAt)
	})
	return entries, nil
}

// credentialLabel is the name shown for a credential. A nameless one of unknown
// origin predates origin recording, when nearly all came from signing in.
func credentialLabel(c auth.BoundCredential) string {
	switch {
	case c.Name != "":
		return c.Name
	case c.Origin == auth.OriginSignIn, c.Origin == "":
		return "Sign-in"
	default:
		return "Unnamed"
	}
}

// credentialsData lists the caller's live credentials, newest first. Revoked
// and expired ones are dropped because the table has no status column; list
// errors render inline.
func (app *App) credentialsData(r *http.Request) pages.CredentialsData {
	return app.credentialsDataConfirming(r, "")
}

// credentialsDataConfirming is credentialsData with the row whose id is
// confirming in its confirmation state. An id the caller does not hold live
// confirms nothing.
func (app *App) credentialsDataConfirming(r *http.Request, confirming string) pages.CredentialsData {
	now := app.clock()
	d := pages.CredentialsData{
		MintAction:     credentialsMintPath,
		NewHref:        credentialsNewPath,
		URLPreviewHref: credentialsURLPath,
		ListHref:       credentialsPath,
	}
	identity, ok := app.operatorEncodedIdentity(r)
	if !ok {
		d.Error = "Could not resolve your identity; sign in again."
		return d
	}
	creds, err := app.liveCredentials(r.Context(), identity, now)
	if err != nil {
		slog.Error("list credentials failed", "error", err)
		d.Error = "Could not load credentials."
		return d
	}
	for _, c := range creds {
		id := c.id.String()
		row := pages.CredentialRow{
			ID:                id,
			Name:              c.label,
			URL:               c.url,
			CreatedRelative:   relativeTime(c.createdAt, now),
			CreatedExact:      c.createdAt.UTC().Format(time.RFC3339),
			RevokeAction:      credentialRevokePath(id),
			RevokeConfirmHref: credentialRevokePath(id),
			RevokeDismissHref: credentialRowPath(id),
			Confirming:        confirming != "" && confirming == id,
		}
		if c.lastUsedAt != nil {
			row.LastUsedRelative = relativeTime(*c.lastUsedAt, now)
			row.LastUsedExact = c.lastUsedAt.UTC().Format(time.RFC3339)
		}
		if c.expiresAt != nil {
			row.ExpiresRelative = relativeUntil(*c.expiresAt, now)
			row.ExpiresExact = c.expiresAt.UTC().Format(time.RFC3339)
		}
		d.Rows = append(d.Rows, row)
	}
	return d
}

// relativeUntil is the time left until t, or "now" once it has passed.
func relativeUntil(t, now time.Time) string {
	d := t.Sub(now)
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("in %d min", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("in %d h", int(d.Hours()))
	default:
		return fmt.Sprintf("in %d days", int(d.Hours()/24))
	}
}

// renderCredentials answers htmx with the results block and a plain request
// with the full page; both are 200.
func (app *App) renderCredentials(w http.ResponseWriter, r *http.Request, d pages.CredentialsData) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Header.Get("HX-Request") != "" {
		renderFragment(w, r, pages.CredentialsResults(d))
		return
	}
	r, _ = app.rememberUnprefixedProduct(w, r)
	app.renderShell(w, r, "Credentials", credentialsPath, pages.CredentialsPage(d))
}

func (app *App) handleCredentials(w http.ResponseWriter, r *http.Request) {
	app.renderCredentials(w, r, app.credentialsData(r))
}

// handleNewCredentialBlade serves the create blade: a bare fragment for htmx,
// the full page with the blade open otherwise, so links and reloads land on it.
func (app *App) handleNewCredentialBlade(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	d := app.credentialsData(r)
	d.BladeOpen = true
	if r.Header.Get("HX-Request") != "" {
		renderFragment(w, r, pages.CredentialsBladeSlot(d))
		return
	}
	r, _ = app.rememberUnprefixedProduct(w, r)
	app.renderShell(w, r, "Credentials", credentialsPath, pages.CredentialsPage(d))
}

// handleMintCredential mints a hand-made credential bound to the /mcp URL the
// operator's tool choice names, and shows the raw token once. Refusals answer
// 200 with the blade and typed name kept, since htmx does not swap error statuses.
func (app *App) handleMintCredential(w http.ResponseWriter, r *http.Request) {
	// A refusal echoes the raw typed value; the trimmed one is judged and stored.
	typed := r.FormValue("name")
	name := strings.TrimSpace(typed)
	choice := credentialURLChoiceFromForm(r)
	fail := func(msg string) {
		d := app.credentialsData(r)
		d.Error = msg
		d.BladeOpen = true
		d.BladeName = typed
		app.keepURLChoice(&d, choice)
		app.renderCredentials(w, r, d)
	}

	identity, ok := app.operatorEncodedIdentity(r)
	if !ok {
		fail("Could not resolve your identity; sign in again.")
		return
	}
	if name == "" {
		fail("Enter a name for this credential.")
		return
	}
	persona, hasPersona := app.operatorPersona(r)
	if !hasPersona {
		fail("Your account holds no role that may mint a credential.")
		return
	}
	resource, err := app.credentialURL(choice)
	if err != nil {
		fail(err.Error())
		return
	}

	ctx := auth.WithPersona(r.Context(), string(persona))
	expiresAt := app.clock().Add(handMadeCredentialLifetime)
	token, cred, err := app.boundCredentials.MintHandMade(ctx, identity, resource, name, auth.OriginNamed, expiresAt)
	switch {
	case errors.Is(err, auth.ErrCredentialNameTaken):
		fail("A live credential is already named \"" + name + "\". Revoke it first, or pick another name.")
	case err != nil:
		slog.Error("mint hand-made credential failed", "error", err)
		fail("Could not create the credential.")
	default:
		d := app.credentialsData(r)
		d.NewToken = token
		d.NewTokenName = cred.Name
		d.NewTokenURL = cred.Resource
		if cred.ExpiresAt != nil {
			d.NewTokenExpires = formatCredentialExpiry(*cred.ExpiresAt)
		}
		app.renderCredentials(w, r, d)
	}
}

// credentialURLChoice is the create blade's URL choice. tools is "all", "some",
// or "" when the operator has not picked; toolSets applies only to "some".
type credentialURLChoice struct {
	tools    string
	toolSets []string
	readOnly bool
}

// credentialURLChoiceFromForm reads the choice from a form or a query. The
// request's own URL string is never read, so the server alone builds the URL.
func credentialURLChoiceFromForm(r *http.Request) credentialURLChoice {
	_ = r.ParseForm()
	return credentialURLChoice{
		tools:    r.Form.Get("tools"),
		toolSets: r.Form["tool_set"],
		readOnly: r.Form.Get("readonly") != "",
	}
}

// keepURLChoice carries the choice back into the blade so a refusal keeps it,
// and shows the URL it names when it names one.
func (app *App) keepURLChoice(d *pages.CredentialsData, c credentialURLChoice) {
	d.BladeTools = c.tools
	d.BladeToolSets = c.toolSets
	d.BladeReadOnly = c.readOnly
	if url, err := app.credentialURL(c); err == nil {
		d.BladeURL = url
	}
}

// credentialURL is the canonical /mcp URL the choice names. The error is the
// operator-facing reason the choice names no URL.
func (app *App) credentialURL(c credentialURLChoice) (string, error) {
	var personas []string
	switch c.tools {
	case "all":
	case "some":
		if len(c.toolSets) == 0 {
			return "", errors.New("Choose at least one tool set, or All tools.")
		}
		personas = c.toolSets
	default:
		return "", errors.New("Choose which tools this credential can use.")
	}
	f, err := mcpurl.FilterFor(personas, c.readOnly)
	if err != nil {
		return "", errors.New("Choose tool sets from spec, design, work and ops.")
	}
	return app.mcpURLs.Canonical(f), nil
}

// handleCredentialURLPreview shows the URL the create blade's choice names, or
// why it names none. It stores nothing.
func (app *App) handleCredentialURLPreview(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	url, err := app.credentialURL(credentialURLChoiceFromForm(r))
	note := ""
	if err != nil {
		note = err.Error()
	}
	renderFragment(w, r, pages.CredentialURLPreview(url, note))
}

// formatCredentialExpiry is the expiry date shown once at creation.
func formatCredentialExpiry(t time.Time) string {
	return t.UTC().Format("2 Jan 2006 15:04 UTC")
}

// handleRevokeConfirm serves one row's revoke confirmation: the row region
// for htmx, the full page with that row confirming otherwise. The fragment
// must be rooted at the row region's id or later swaps lose their target.
func (app *App) handleRevokeConfirm(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id := r.PathValue("id")
	if !isHtmxRequest(r) {
		app.renderCredentials(w, r, app.credentialsDataConfirming(r, id))
		return
	}
	row, ok := app.credentialRow(r, id)
	if !ok {
		// A row the caller does not hold gets its default state, so this route does
		// not reveal whether someone else's credential exists.
		row = pages.CredentialRow{ID: id}
		app.renderCredentialRow(w, r, row, false)
		return
	}
	app.renderCredentialRow(w, r, row, true)
}

// handleCredentialRow serves a credential's URL with the row in its default
// state; it is the dismiss target.
func (app *App) handleCredentialRow(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id := r.PathValue("id")
	row, ok := app.credentialRow(r, id)
	if !ok {
		row = pages.CredentialRow{ID: id}
	}
	if isHtmxRequest(r) {
		app.renderCredentialRow(w, r, row, false)
		return
	}
	app.renderCredentials(w, r, app.credentialsData(r))
}

// renderCredentialRow writes one row's revoke region, confirming or not.
func (app *App) renderCredentialRow(w http.ResponseWriter, r *http.Request, row pages.CredentialRow, confirming bool) {
	row.Confirming = confirming
	if row.RevokeConfirmHref == "" {
		row.RevokeConfirmHref = credentialRevokePath(row.ID)
	}
	if row.RevokeDismissHref == "" {
		row.RevokeDismissHref = credentialRowPath(row.ID)
	}
	if row.RevokeAction == "" {
		row.RevokeAction = credentialRevokePath(row.ID)
	}
	renderFragment(w, r, pages.CredentialRevokeRegion(row))
}

// credentialRow reads one of the caller's live credentials by id. Revoked and
// foreign ids both miss, so nothing is disclosed about either.
func (app *App) credentialRow(r *http.Request, id string) (pages.CredentialRow, bool) {
	d := app.credentialsData(r)
	for _, row := range d.Rows {
		if row.ID == id {
			return row, true
		}
	}
	return pages.CredentialRow{}, false
}

// handleRevokeCredential revokes one of the caller's credentials. Revoke is
// idempotent and owner-scoped, so a stale or foreign id is a no-op.
func (app *App) handleRevokeCredential(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		app.renderRevokeOutcome(w, r, "Invalid credential id.", "")
		return
	}
	identity, ok := app.operatorEncodedIdentity(r)
	if !ok {
		app.renderRevokeOutcome(w, r, "Could not resolve your identity; sign in again.", "")
		return
	}
	// Read the name before the write removes the row; a foreign or revoked id
	// yields no name and so no confirmation.
	name := app.credentialRowName(r, id.String())
	if err := app.revokeCredential(r.Context(), id, identity); err != nil {
		slog.Error("revoke credential failed", "error", err)
		app.renderRevokeOutcome(w, r, "Could not revoke the credential.", "")
		return
	}
	app.renderRevokeOutcome(w, r, "", name)
}

// revokeCredential revokes id in the store that holds it. A sign-in's access
// token is not a row, so its id is a no-op; every store ignores an id identity
// does not own.
func (app *App) revokeCredential(ctx context.Context, id uuid.UUID, identity string) error {
	accessTokens, err := app.signIns.AccessTokenIDs(ctx, identity)
	if err != nil {
		return err
	}
	if accessTokens[id] {
		return nil
	}
	signIns, err := app.signIns.List(ctx, identity)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(signIns, func(s auth.SignIn) bool { return s.ID == id }) {
		return app.signIns.Revoke(ctx, id, identity)
	}
	bound, err := app.boundCredentials.List(ctx, identity)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(bound, func(c auth.BoundCredential) bool { return c.ID == id }) {
		return app.boundCredentials.Revoke(ctx, id, identity)
	}
	return app.credentials.Revoke(ctx, id, identity)
}

// credentialRowName returns the credential's name if the caller holds it live,
// else "".
func (app *App) credentialRowName(r *http.Request, id string) string {
	row, ok := app.credentialRow(r, id)
	if !ok {
		return ""
	}
	return row.Name
}

// renderRevokeOutcome turns a revoke outcome into a response for both submit
// paths: success as a toast or flash, refusal inline. An empty revoked name
// shows nothing, revealing nothing about a foreign id.
func (app *App) renderRevokeOutcome(w http.ResponseWriter, r *http.Request, reason, revoked string) {
	d := app.credentialsData(r)
	// Only set the reason, never clear it: credentialsData may carry its own read
	// failure, which must not render as an empty list.
	if reason != "" {
		d.Error = reason
	}
	message := ""
	if reason == "" && revoked != "" {
		message = "Revoked " + revoked + "."
	}
	if message == "" {
		app.renderCredentials(w, r, d)
		return
	}
	if isHtmxRequest(r) {
		w.Header().Set("Cache-Control", "no-store")
		renderFragment(w, r, withToast(message, pages.CredentialsResults(d)))
		return
	}
	// A 303 has no body, so the message rides the flash cookie.
	flashSuccess(w, message)
	http.Redirect(w, r, credentialsPath, http.StatusSeeOther)
}
