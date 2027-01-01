package main

import (
	"net/http"

	"github.com/a-h/templ"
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

// handleGrantAgentChangeAccess lets one of the signed-in user's agents make
// changes. Only this session-authenticated route grants it.
func (app *App) handleGrantAgentChangeAccess(w http.ResponseWriter, r *http.Request) {
	app.setChangeAccess(w, r, true, "/agents", agentCredentialTableRow)
}

// handleWithdrawAgentChangeAccess makes an agent credential read-only again.
func (app *App) handleWithdrawAgentChangeAccess(w http.ResponseWriter, r *http.Request) {
	app.setChangeAccess(w, r, false, "/agents", agentCredentialTableRow)
}

func agentCredentialTableRow(c apitoken.Credential, errMsg string) templ.Component {
	return pages.AgentCredentialTableRow(agentCredentialRow(c, errMsg))
}

func agentCredentialRow(c apitoken.Credential, errMsg string) pages.AgentCredentialRow {
	return pages.AgentCredentialRow{
		ID:              c.ID.String(),
		Name:            c.Name,
		CreatedAt:       formatTokenTime(c.CreatedAt),
		LastUsed:        formatOptionalTokenTime(c.LastUsedAt),
		HasChangeAccess: c.HasChangeAccess,
		Error:           errMsg,
	}
}

// renderAgentCredentials lists only the caller's live sign_in-origin credentials.
// A failed read shows an error rather than an empty list.
func (app *App) renderAgentCredentials(w http.ResponseWriter, r *http.Request, d pages.AgentCredentialsData) {
	user := htmxauth.GetUser(r.Context())
	if identity, ok := apiTokenIdentity(r); ok {
		creds, err := app.changeAccess.ListWithChangeAccess(r.Context(), identity)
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
			d.Rows = append(d.Rows, agentCredentialRow(c, ""))
		}
	}
	d.Unavailable = app.grantsUnavailable
	layout := components.LayoutData{Title: "Agent credentials", User: user, SetupHelp: app.setupHelpOffered(), SupportNotice: app.supportNotice(r.Context())}
	if err := RenderTempl(w, r, "Agent credentials", pages.AgentCredentials(layout, d)); err != nil {
		app.log().Error("failed to render agent credentials page", "err", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
}
