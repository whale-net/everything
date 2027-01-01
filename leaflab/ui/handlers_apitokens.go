package main

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/a-h/templ"
	"github.com/google/uuid"

	"github.com/whale-net/everything/leaflab/apitoken"
	"github.com/whale-net/everything/leaflab/ui/components"
	"github.com/whale-net/everything/leaflab/ui/pages"
	"github.com/whale-net/everything/libs/go/auth"
	"github.com/whale-net/everything/libs/go/htmxauth"
)

// apiTokenNameMax matches the input's maxlength on the tokens page.
const apiTokenNameMax = 64

// changeAccessStore is satisfied by *apitoken.Store. Its writes are reachable
// only from these session-authenticated pages.
type changeAccessStore interface {
	MintTokensPage(ctx context.Context, identity, name string, changeAccess bool) (string, auth.Credential, error)
	ListWithChangeAccess(ctx context.Context, identity string) ([]apitoken.Credential, error)
	GrantChangeAccess(ctx context.Context, id uuid.UUID, identity string) error
	WithdrawChangeAccess(ctx context.Context, id uuid.UUID, identity string) error
}

// handleAPITokens renders the signed-in user's live API tokens.
func (app *App) handleAPITokens(w http.ResponseWriter, r *http.Request) {
	app.renderAPITokens(w, r, pages.APITokensData{})
}

// handleCreateAPIToken mints a named token for the signed-in user and shows
// the raw value in this response only. The response is never cached.
func (app *App) handleCreateAPIToken(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	name := strings.TrimSpace(r.FormValue("name"))
	identity, ok := apiTokenIdentity(r)
	if !ok {
		app.renderAPITokens(w, r, pages.APITokensData{Error: "Could not resolve your identity; sign in again."})
		return
	}
	if name == "" || len(name) > apiTokenNameMax {
		app.renderAPITokens(w, r, pages.APITokensData{Error: "Enter a name of up to 64 characters."})
		return
	}

	changeAccess := r.FormValue("change_access") != ""
	token, cred, err := app.changeAccess.MintTokensPage(r.Context(), identity, name, changeAccess)
	switch {
	case errors.Is(err, auth.ErrCredentialNameTaken):
		app.renderAPITokens(w, r, pages.APITokensData{Error: "A live token is already named \"" + name + "\". Revoke it first, or pick another name."})
		return
	case err != nil:
		app.log().Error("mint api token failed", "error", err)
		app.renderAPITokens(w, r, pages.APITokensData{Error: "Could not create the token."})
		return
	}
	app.log().Info("api token minted", "credential_id", cred.ID.String(), "change_access", changeAccess)
	app.renderAPITokens(w, r, pages.APITokensData{NewToken: token, NewTokenName: cred.Name})
}

// handleRevokeAPIToken revokes one of the signed-in user's tokens. Revoke is
// idempotent and owner-scoped, so a foreign or stale id is a no-op.
func (app *App) handleRevokeAPIToken(w http.ResponseWriter, r *http.Request) {
	identity, ok := apiTokenIdentity(r)
	if !ok {
		app.renderAPITokens(w, r, pages.APITokensData{RevokeError: "Could not resolve your identity; sign in again."})
		return
	}
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if err := app.apiTokens.Revoke(r.Context(), id, identity); err != nil {
		app.log().Error("revoke api token failed", "error", err)
		app.renderAPITokens(w, r, pages.APITokensData{RevokeError: "Could not revoke the token."})
		return
	}
	app.log().Info("api token revoked", "credential_id", id.String())
	http.Redirect(w, r, "/tokens", http.StatusSeeOther)
}

// handleWithdrawAPITokenChangeAccess makes one of the signed-in user's tokens
// read-only.
func (app *App) handleWithdrawAPITokenChangeAccess(w http.ResponseWriter, r *http.Request) {
	app.setChangeAccess(w, r, false, "/tokens", func(c apitoken.Credential, errMsg string) templ.Component {
		return pages.APITokenTableRow(apiTokenRow(c, errMsg))
	})
}

// setChangeAccess grants or withdraws change access on the {id} credential. An
// htmx request gets the credential's row back; a plain one is redirected to page.
func (app *App) setChangeAccess(w http.ResponseWriter, r *http.Request, grant bool, page string, row func(apitoken.Credential, string) templ.Component) {
	identity, ok := apiTokenIdentity(r)
	if !ok {
		http.Error(w, "sign in again", http.StatusUnauthorized)
		return
	}
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if grant {
		err = app.changeAccess.GrantChangeAccess(r.Context(), id, identity)
	} else {
		err = app.changeAccess.WithdrawChangeAccess(r.Context(), id, identity)
	}
	var errMsg string
	switch {
	case errors.Is(err, apitoken.ErrChangeAccessNotGrantable):
		// Revoked or not the caller's: reloading the list shows what is there.
	case err != nil:
		app.log().Error("set change access failed", "credential_id", id.String(), "grant", grant, "error", err)
		errMsg = "Could not update change access. Try again."
	default:
		app.log().Info("change access set", "credential_id", id.String(), "grant", grant)
	}

	if r.Header.Get("HX-Request") != "true" {
		if errMsg != "" {
			http.Error(w, errMsg, http.StatusInternalServerError)
			return
		}
		http.Redirect(w, r, page, http.StatusSeeOther)
		return
	}
	creds, err := app.changeAccess.ListWithChangeAccess(r.Context(), identity)
	if err != nil {
		app.log().Error("list credentials failed", "error", err)
		w.Header().Set("HX-Redirect", page)
		return
	}
	for _, c := range creds {
		if c.ID == id && c.RevokedAt == nil {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			if err := row(c, errMsg).Render(r.Context(), w); err != nil {
				app.log().Error("failed to render credential row", "error", err)
			}
			return
		}
	}
	w.Header().Set("HX-Redirect", page)
}

func apiTokenRow(c apitoken.Credential, errMsg string) pages.APITokenRow {
	return pages.APITokenRow{
		ID:              c.ID.String(),
		Name:            c.Name,
		CreatedAt:       formatTokenTime(c.CreatedAt),
		LastUsed:        formatOptionalTokenTime(c.LastUsedAt),
		HasChangeAccess: c.HasChangeAccess,
		Error:           errMsg,
	}
}

// renderAPITokens lists the caller's live tokens and renders d with them.
// A failed read shows an error rather than an empty list.
func (app *App) renderAPITokens(w http.ResponseWriter, r *http.Request, d pages.APITokensData) {
	user := htmxauth.GetUser(r.Context())
	if identity, ok := apiTokenIdentity(r); ok {
		creds, err := app.changeAccess.ListWithChangeAccess(r.Context(), identity)
		if err != nil {
			app.log().Error("list api tokens failed", "error", err)
			if d.Error == "" {
				d.Error = "Could not load your API tokens."
			}
		}
		for _, c := range creds {
			if c.RevokedAt != nil {
				continue
			}
			d.Rows = append(d.Rows, apiTokenRow(c, ""))
		}
	}
	layout := components.LayoutData{Title: "API tokens", User: user, SetupHelp: app.setupHelpOffered(), SupportNotice: app.supportNotice(r.Context())}
	if err := RenderTempl(w, r, "API tokens", pages.APITokens(layout, d)); err != nil {
		app.log().Error("failed to render api tokens page", "err", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
}

// apiTokenIdentity is the signed-in user's OIDC sub, the identity tokens are
// minted and listed under.
func apiTokenIdentity(r *http.Request) (string, bool) {
	user := htmxauth.GetUser(r.Context())
	if user == nil || user.Sub == "" {
		return "", false
	}
	return user.Sub, true
}

func formatTokenTime(t time.Time) string {
	return t.UTC().Format("2006-01-02 15:04 UTC")
}

func formatOptionalTokenTime(t *time.Time) string {
	if t == nil {
		return "Never"
	}
	return formatTokenTime(*t)
}
