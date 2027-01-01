package main

import (
	"errors"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"github.com/whale-net/everything/leaflab/apitoken"
	"github.com/whale-net/everything/leaflab/ui/components"
	"github.com/whale-net/everything/leaflab/ui/pages"
	"github.com/whale-net/everything/libs/go/auth"
	"github.com/whale-net/everything/libs/go/htmxauth"
)

// notebookCredentialNameMax matches the input's maxlength on the notebooks page.
const notebookCredentialNameMax = 64

// handleNotebookCredentials renders the signed-in user's live named notebook credentials.
func (app *App) handleNotebookCredentials(w http.ResponseWriter, r *http.Request) {
	app.renderNotebookCredentials(w, r, pages.NotebookCredentialsData{})
}

// handleCreateNotebookCredential mints a named credential (origin = named) for
// the signed-in user and shows the raw value in this response only. The response
// is never cached.
func (app *App) handleCreateNotebookCredential(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	name := strings.TrimSpace(r.FormValue("name"))
	identity, ok := apiTokenIdentity(r)
	if !ok {
		app.renderNotebookCredentials(w, r, pages.NotebookCredentialsData{Error: "Could not resolve your identity; sign in again."})
		return
	}
	if name == "" || len(name) > notebookCredentialNameMax {
		app.renderNotebookCredentials(w, r, pages.NotebookCredentialsData{Error: "Enter a name of up to 64 characters."})
		return
	}

	token, cred, err := app.apiTokens.MintNamed(r.Context(), identity, name)
	switch {
	case errors.Is(err, auth.ErrCredentialNameTaken):
		app.renderNotebookCredentials(w, r, pages.NotebookCredentialsData{Error: "A live credential is already named \"" + name + "\". Revoke it first, or pick another name."})
		return
	case err != nil:
		app.log().Error("mint notebook credential failed", "error", err)
		app.renderNotebookCredentials(w, r, pages.NotebookCredentialsData{Error: "Could not create the credential."})
		return
	}
	app.log().Info("notebook credential minted", "credential_id", cred.ID.String())
	app.renderNotebookCredentials(w, r, pages.NotebookCredentialsData{NewToken: token, NewTokenName: cred.Name})
}

// handleRevokeNotebookCredential revokes one of the signed-in user's notebook
// credentials. Revoke is idempotent and owner-scoped, so a foreign or stale id
// is a no-op.
func (app *App) handleRevokeNotebookCredential(w http.ResponseWriter, r *http.Request) {
	identity, ok := apiTokenIdentity(r)
	if !ok {
		app.renderNotebookCredentials(w, r, pages.NotebookCredentialsData{RevokeError: "Could not resolve your identity; sign in again."})
		return
	}
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if err := app.apiTokens.Revoke(r.Context(), id, identity); err != nil {
		app.log().Error("revoke notebook credential failed", "error", err)
		app.renderNotebookCredentials(w, r, pages.NotebookCredentialsData{RevokeError: "Could not revoke the credential."})
		return
	}
	app.log().Info("notebook credential revoked", "credential_id", id.String())
	http.Redirect(w, r, "/notebooks", http.StatusSeeOther)
}

// renderNotebookCredentials lists only the caller's live named-origin credentials.
// A failed read shows an error rather than an empty list.
func (app *App) renderNotebookCredentials(w http.ResponseWriter, r *http.Request, d pages.NotebookCredentialsData) {
	user := htmxauth.GetUser(r.Context())
	if identity, ok := apiTokenIdentity(r); ok {
		creds, err := app.apiTokens.List(r.Context(), identity)
		if err != nil {
			app.log().Error("list notebook credentials failed", "error", err)
			if d.Error == "" {
				d.Error = "Could not load your notebook credentials."
			}
		}
		for _, c := range creds {
			if c.RevokedAt != nil || c.Origin != apitoken.OriginNamed {
				continue
			}
			d.Rows = append(d.Rows, pages.NotebookCredentialRow{
				ID:        c.ID.String(),
				Name:      c.Name,
				CreatedAt: formatTokenTime(c.CreatedAt),
				LastUsed:  formatOptionalTokenTime(c.LastUsedAt),
			})
		}
	}
	d.Unavailable = app.grantsUnavailable
	layout := components.LayoutData{Title: "Notebook credentials", User: user, SetupHelp: app.setupHelpOffered(), SupportNotice: app.supportNotice(r.Context())}
	if err := RenderTempl(w, r, "Notebook credentials", pages.NotebookCredentials(layout, d)); err != nil {
		app.log().Error("failed to render notebook credentials page", "err", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
}
