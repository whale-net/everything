package main

import (
	"net/http"

	"github.com/google/uuid"

	"github.com/whale-net/everything/leaflab/apitoken"
	"github.com/whale-net/everything/leaflab/ui/components"
	"github.com/whale-net/everything/leaflab/ui/pages"
	"github.com/whale-net/everything/libs/go/htmxauth"
)

// handleAgentCredentials renders the signed-in user's live sign_in agent credentials.
func (app *App) handleAgentCredentials(w http.ResponseWriter, r *http.Request) {
	app.renderAgentCredentials(w, r, pages.AgentCredentialsData{})
}

// handleRevokeAgentCredential revokes one of the signed-in user's agent credentials.
// Revoke is idempotent and owner-scoped, so a foreign or stale id is a no-op.
func (app *App) handleRevokeAgentCredential(w http.ResponseWriter, r *http.Request) {
	identity, ok := apiTokenIdentity(r)
	if !ok {
		app.renderAgentCredentials(w, r, pages.AgentCredentialsData{RevokeError: "Could not resolve your identity; sign in again."})
		return
	}
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if err := app.apiTokens.Revoke(r.Context(), id, identity); err != nil {
		app.log().Error("revoke agent credential failed", "error", err)
		app.renderAgentCredentials(w, r, pages.AgentCredentialsData{RevokeError: "Could not revoke the agent credential."})
		return
	}
	app.log().Info("agent credential revoked", "credential_id", id.String())
	http.Redirect(w, r, "/agents", http.StatusSeeOther)
}

// renderAgentCredentials lists only the caller's live sign_in-origin credentials.
// A failed read shows an error rather than an empty list.
func (app *App) renderAgentCredentials(w http.ResponseWriter, r *http.Request, d pages.AgentCredentialsData) {
	user := htmxauth.GetUser(r.Context())
	if identity, ok := apiTokenIdentity(r); ok {
		creds, err := app.apiTokens.List(r.Context(), identity)
		if err != nil {
			app.log().Error("list agent credentials failed", "error", err)
			if d.Error == "" {
				d.Error = "Could not load your agent credentials."
			}
		}
		for _, c := range creds {
			if c.RevokedAt != nil || c.Origin != apitoken.OriginSignIn {
				continue
			}
			d.Rows = append(d.Rows, pages.AgentCredentialRow{
				ID:        c.ID.String(),
				Name:      c.Name,
				CreatedAt: formatTokenTime(c.CreatedAt),
				LastUsed:  formatOptionalTokenTime(c.LastUsedAt),
			})
		}
	}
	layout := components.LayoutData{Title: "Agent credentials", User: user}
	if err := RenderTempl(w, r, "Agent credentials", pages.AgentCredentials(layout, d)); err != nil {
		app.log().Error("failed to render agent credentials page", "err", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
}
