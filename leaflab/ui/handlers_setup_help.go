package main

import (
	"context"
	"net/http"

	"github.com/whale-net/everything/leaflab/ui/components"
	"github.com/whale-net/everything/leaflab/ui/pages"
	"github.com/whale-net/everything/leaflab/ui/setuphelp"
	"github.com/whale-net/everything/libs/go/htmxauth"
)

// setupHelpBackend is the slice of *setuphelp.Service the handlers use, so
// route tests can inject a fake.
type setupHelpBackend interface {
	Availability(ctx context.Context, user setuphelp.User) (setuphelp.Availability, error)
	Conversation(ctx context.Context, user setuphelp.User) (setuphelp.Conversation, error)
	Send(ctx context.Context, user setuphelp.User, text string) (setuphelp.SendResult, error)
}

// setupHelpUser maps the signed-in user to the backend's User, resolving the
// local leaflab_user id from the OIDC subject.
func (app *App) setupHelpUser(ctx context.Context, info *htmxauth.UserInfo) setuphelp.User {
	user := setuphelp.User{OIDCIssuer: app.config.OIDCIssuer}
	if info != nil {
		user.OIDCSub = info.Sub
	}
	if app.pool != nil && user.OIDCSub != "" {
		_ = app.pool.QueryRow(ctx, `SELECT leaflab_user_id FROM leaflab_user WHERE oidc_sub = $1`, user.OIDCSub).Scan(&user.LeafLabUserID)
	}
	return user
}

// handleSetupHelpPage renders the setup help page (GET /help/setup).
func (app *App) handleSetupHelpPage(w http.ResponseWriter, r *http.Request) {
	info := htmxauth.GetUser(r.Context())
	data := pages.SetupHelpPageData{
		Title: "Setup help · LeafLab",
		User: &components.LayoutData{
			Title: "Setup help · LeafLab",
			User:  info,
		},
	}
	if err := RenderTempl(w, r, data.Title, pages.SetupHelpPage(data)); err != nil {
		app.log().Error("failed to render setup help page", "err", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
}

// handleSetupHelpSend accepts a user message and starts or continues the
// user's conversation (POST /help/setup/messages).
func (app *App) handleSetupHelpSend(w http.ResponseWriter, r *http.Request) {
	http.Error(w, "not implemented", http.StatusNotImplemented)
}

// handleSetupHelpTurn reports whether the current turn has finished for
// htmx polling (GET /help/setup/turn).
func (app *App) handleSetupHelpTurn(w http.ResponseWriter, r *http.Request) {
	http.Error(w, "not implemented", http.StatusNotImplemented)
}
