package main

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/whale-net/everything/leaflab/ui/components"
	"github.com/whale-net/everything/leaflab/ui/pages"
	"github.com/whale-net/everything/leaflab/ui/setuphelp"
	"github.com/whale-net/everything/libs/go/htmxauth"
)

const (
	setupHelpTitle             = "Setup help · LeafLab"
	setupHelpOffNotice         = "Setup help is switched off."
	setupHelpUnavailableNotice = "Setup help is unavailable right now because the help service cannot be reached. You can try again in a moment."
	setupHelpFailedNotice      = "Your last message did not get an answer. You can retry."
	setupHelpSendFailedNotice  = "Your message could not be answered. You can retry."
	setupHelpEmptyNotice       = "Type a message before sending."
)

// setupHelpBackend is the slice of *setuphelp.Service the handlers use, so
// route tests can inject a fake.
type setupHelpBackend interface {
	Availability(ctx context.Context, user setuphelp.User) (setuphelp.Availability, error)
	Conversation(ctx context.Context, user setuphelp.User) (setuphelp.Conversation, error)
	Send(ctx context.Context, user setuphelp.User, text string) (setuphelp.SendResult, error)
}

// setupHelpOffered reports whether the setup help menu and flash links are
// shown. The feature stays off by default until whagent-net enforces the
// transcript read restriction.
func (app *App) setupHelpOffered() bool {
	return app != nil && app.config != nil && app.config.SetupHelp.Enabled
}

// setupHelpUser maps the signed-in user to the backend's User, resolving the
// local leaflab_user id from the OIDC subject.
func (app *App) setupHelpUser(ctx context.Context, info *htmxauth.UserInfo) setuphelp.User {
	user := setuphelp.User{}
	if app.config != nil {
		user.OIDCIssuer = app.config.OIDCIssuer
	}
	if info != nil {
		user.OIDCSub = info.Sub
	}
	if app.pool != nil && user.OIDCSub != "" {
		_ = app.pool.QueryRow(ctx, `SELECT leaflab_user_id FROM leaflab_user WHERE oidc_sub = $1`, user.OIDCSub).Scan(&user.LeafLabUserID)
	}
	return user
}

func setupHelpLimitNotice(retryAt time.Time) string {
	if retryAt.IsZero() {
		return "You have reached today's setup help limit. You can try again tomorrow (UTC)."
	}
	return "You have reached today's setup help limit. You can try again at " + setupHelpRetryTime(retryAt) + "."
}

func setupHelpRetryTime(retryAt time.Time) string {
	if retryAt.IsZero() {
		return ""
	}
	return retryAt.UTC().Format("15:04 UTC on 2 Jan 2006")
}

func setupHelpMessages(convo setuphelp.Conversation) []pages.SetupHelpMessage {
	messages := make([]pages.SetupHelpMessage, 0, len(convo.Messages))
	for _, message := range convo.Messages {
		role := "user"
		if message.Role == "assistant" {
			role = "assistant"
		}
		messages = append(messages, pages.SetupHelpMessage{Role: role, Text: message.Text})
	}
	return messages
}

func lastSetupHelpUserMessage(convo setuphelp.Conversation) string {
	for i := len(convo.Messages) - 1; i >= 0; i-- {
		if convo.Messages[i].Role == "user" && strings.TrimSpace(convo.Messages[i].Text) != "" {
			return strings.TrimSpace(convo.Messages[i].Text)
		}
	}
	return ""
}

func (app *App) setupHelpBaseData(ctx context.Context, info *htmxauth.UserInfo, input string) pages.SetupHelpPageData {
	return pages.SetupHelpPageData{
		Title: setupHelpTitle,
		User: &components.LayoutData{
			Title:         setupHelpTitle,
			User:          info,
			SetupHelp:     app.setupHelpOffered(),
			SupportNotice: app.supportNotice(ctx),
		},
		Input: input,
	}
}

// loadSetupHelpState builds the page state from availability and the user's
// own conversation. It never takes a conversation or session id from the
// request.
func (app *App) loadSetupHelpState(ctx context.Context, user setuphelp.User, data pages.SetupHelpPageData) pages.SetupHelpPageData {
	if app.setupHelp == nil {
		data.Notice = setupHelpOffNotice
		return data
	}
	availability, err := app.setupHelp.Availability(ctx, user)
	if err != nil {
		app.log().Warn("setup help availability failed", "err", err)
		data.Notice = setupHelpUnavailableNotice
		data.CanRetry = true
		return data
	}
	switch availability.State {
	case setuphelp.AvailabilityOff:
		data.Notice = setupHelpOffNotice
		return data
	case setuphelp.AvailabilityOverLimit:
		data.RetryText = setupHelpRetryTime(availability.RetryAt)
		data.Notice = setupHelpLimitNotice(availability.RetryAt)
		return data
	case setuphelp.AvailabilityUnavailable:
		data.Notice = setupHelpUnavailableNotice
		data.CanRetry = true
		return data
	}

	convo, err := app.setupHelp.Conversation(ctx, user)
	if err != nil {
		app.log().Warn("setup help conversation failed", "err", err)
		data.Notice = setupHelpUnavailableNotice
		data.CanRetry = true
		return data
	}
	data.CanSend = true
	data.Messages = setupHelpMessages(convo)
	switch convo.TurnState {
	case setuphelp.TurnStatePending:
		data.Working = true
	case setuphelp.TurnStateFailed:
		data.Notice = setupHelpFailedNotice
		data.CanRetry = true
		data.RetryLast = true
	}
	return data
}

func (app *App) renderSetupHelpPanel(w http.ResponseWriter, r *http.Request, data pages.SetupHelpPageData) {
	if r.Header.Get("HX-Request") == "true" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if err := pages.SetupHelpPanel(data).Render(r.Context(), w); err != nil {
			app.log().Error("failed to render setup help panel", "err", err)
			http.Error(w, "Internal server error", http.StatusInternalServerError)
		}
		return
	}
	if err := RenderTempl(w, r, data.Title, pages.SetupHelpPage(data)); err != nil {
		app.log().Error("failed to render setup help page", "err", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
}

func (app *App) renderSetupHelpConversation(w http.ResponseWriter, r *http.Request, data pages.SetupHelpPageData) {
	if r.Header.Get("HX-Request") == "true" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if err := pages.SetupHelpConversation(data).Render(r.Context(), w); err != nil {
			app.log().Error("failed to render setup help conversation", "err", err)
			http.Error(w, "Internal server error", http.StatusInternalServerError)
		}
		return
	}
	if err := RenderTempl(w, r, data.Title, pages.SetupHelpPage(data)); err != nil {
		app.log().Error("failed to render setup help page", "err", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
}

// handleSetupHelpPage renders the setup help page (GET /help/setup).
func (app *App) handleSetupHelpPage(w http.ResponseWriter, r *http.Request) {
	info := htmxauth.GetUser(r.Context())
	user := app.setupHelpUser(r.Context(), info)
	data := app.loadSetupHelpState(r.Context(), user, app.setupHelpBaseData(r.Context(), info, ""))
	data.PendingProposals = app.setupHelpPendingProposals(r.Context())
	if err := RenderTempl(w, r, data.Title, pages.SetupHelpPage(data)); err != nil {
		app.log().Error("failed to render setup help page", "err", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
}

// handleSetupHelpSend accepts a user message and starts or continues the
// user's conversation (POST /help/setup/messages).
func (app *App) handleSetupHelpSend(w http.ResponseWriter, r *http.Request) {
	info := htmxauth.GetUser(r.Context())
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	message := strings.TrimSpace(r.FormValue("message"))
	retry := strings.TrimSpace(r.FormValue("retry")) == "1"

	user := app.setupHelpUser(r.Context(), info)
	data := app.setupHelpBaseData(r.Context(), info, message)
	if app.setupHelp == nil {
		data.Notice = setupHelpOffNotice
		app.renderSetupHelpPanel(w, r, data)
		return
	}

	availability, err := app.setupHelp.Availability(r.Context(), user)
	if err != nil {
		app.log().Warn("setup help availability failed", "err", err)
		data.Notice = setupHelpUnavailableNotice
		data.CanSend = true
		data.CanRetry = true
		app.renderSetupHelpPanel(w, r, data)
		return
	}
	switch availability.State {
	case setuphelp.AvailabilityOff:
		data.Input = ""
		data.Notice = setupHelpOffNotice
		app.renderSetupHelpPanel(w, r, data)
		return
	case setuphelp.AvailabilityOverLimit:
		data.Input = ""
		data.RetryText = setupHelpRetryTime(availability.RetryAt)
		data.Notice = setupHelpLimitNotice(availability.RetryAt)
		app.renderSetupHelpPanel(w, r, data)
		return
	case setuphelp.AvailabilityUnavailable:
		data.Notice = setupHelpUnavailableNotice
		data.CanSend = true
		data.CanRetry = true
		app.renderSetupHelpPanel(w, r, data)
		return
	}

	if retry {
		convo, err := app.setupHelp.Conversation(r.Context(), user)
		if err != nil {
			app.log().Warn("setup help conversation failed", "err", err)
			data.Input = ""
			data.Notice = setupHelpUnavailableNotice
			data.CanRetry = true
			app.renderSetupHelpPanel(w, r, data)
			return
		}
		data.CanSend = true
		data.Messages = setupHelpMessages(convo)
		switch convo.TurnState {
		case setuphelp.TurnStatePending:
			data.Input = ""
			data.Working = true
			app.renderSetupHelpPanel(w, r, data)
			return
		case setuphelp.TurnStateFailed:
			last := lastSetupHelpUserMessage(convo)
			if last == "" {
				data.Input = ""
				data.Notice = setupHelpFailedNotice
				data.CanRetry = true
				app.renderSetupHelpPanel(w, r, data)
				return
			}
			message = last
		default:
			data.Input = ""
			app.renderSetupHelpPanel(w, r, data)
			return
		}
	}

	if message == "" {
		convo, err := app.setupHelp.Conversation(r.Context(), user)
		if err != nil {
			app.log().Warn("setup help conversation failed", "err", err)
			data.Notice = setupHelpUnavailableNotice
			data.CanRetry = true
		} else {
			data.CanSend = true
			data.Messages = setupHelpMessages(convo)
			switch convo.TurnState {
			case setuphelp.TurnStatePending:
				data.Working = true
			case setuphelp.TurnStateFailed:
				data.Notice = setupHelpFailedNotice
				data.CanRetry = true
				data.RetryLast = true
			}
		}
		if data.Notice == "" {
			data.Notice = setupHelpEmptyNotice
		}
		app.renderSetupHelpPanel(w, r, data)
		return
	}

	data.Input = message
	result, err := app.setupHelp.Send(r.Context(), user, message)
	if err != nil {
		app.log().Warn("setup help send failed", "err", err)
		data.Notice = setupHelpUnavailableNotice
		data.CanSend = true
		data.CanRetry = true
		app.renderSetupHelpPanel(w, r, data)
		return
	}
	switch result.Outcome {
	case setuphelp.SendOff:
		data.Input = ""
		data.Notice = setupHelpOffNotice
		app.renderSetupHelpPanel(w, r, data)
		return
	case setuphelp.SendOverLimit:
		data.Input = ""
		data.RetryText = setupHelpRetryTime(result.RetryAt)
		data.Notice = setupHelpLimitNotice(result.RetryAt)
		app.renderSetupHelpPanel(w, r, data)
		return
	case setuphelp.SendUnavailable:
		data.Notice = setupHelpUnavailableNotice
		data.CanSend = true
		data.CanRetry = true
		app.renderSetupHelpPanel(w, r, data)
		return
	case setuphelp.SendTurnFailed:
		data.Notice = setupHelpSendFailedNotice
		data.CanSend = true
		data.CanRetry = true
		app.renderSetupHelpPanel(w, r, data)
		return
	}

	data.Input = ""
	convo, err := app.setupHelp.Conversation(r.Context(), user)
	if err != nil {
		app.log().Warn("setup help conversation failed", "err", err)
		data.Notice = setupHelpUnavailableNotice
		data.CanRetry = true
		app.renderSetupHelpPanel(w, r, data)
		return
	}
	data.Messages = setupHelpMessages(convo)
	data.CanSend = true
	switch convo.TurnState {
	case setuphelp.TurnStatePending:
		data.Working = true
	case setuphelp.TurnStateFailed:
		data.Notice = setupHelpFailedNotice
		data.CanRetry = true
		data.RetryLast = true
	}
	app.renderSetupHelpPanel(w, r, data)
}

// handleSetupHelpTurn reports whether the current turn has finished for
// htmx polling (GET /help/setup/turn).
func (app *App) handleSetupHelpTurn(w http.ResponseWriter, r *http.Request) {
	info := htmxauth.GetUser(r.Context())
	user := app.setupHelpUser(r.Context(), info)
	data := app.setupHelpBaseData(r.Context(), info, "")
	if app.setupHelp == nil {
		data.Notice = setupHelpOffNotice
		app.renderSetupHelpConversation(w, r, data)
		return
	}

	convo, err := app.setupHelp.Conversation(r.Context(), user)
	if err != nil {
		app.log().Warn("setup help turn poll failed", "err", err)
		data.Notice = setupHelpUnavailableNotice
		data.CanRetry = true
		app.renderSetupHelpConversation(w, r, data)
		return
	}
	data.Messages = setupHelpMessages(convo)
	switch convo.TurnState {
	case setuphelp.TurnStatePending:
		data.CanSend = true
		data.Working = true
	case setuphelp.TurnStateFailed:
		data.CanSend = true
		data.Notice = setupHelpFailedNotice
		data.CanRetry = true
		data.RetryLast = true
	default:
		data.CanSend = true
		if len(convo.Messages) == 0 {
			if availability, aerr := app.setupHelp.Availability(r.Context(), user); aerr == nil {
				switch availability.State {
				case setuphelp.AvailabilityOff:
					data.Notice = setupHelpOffNotice
				case setuphelp.AvailabilityOverLimit:
					data.RetryText = setupHelpRetryTime(availability.RetryAt)
					data.Notice = setupHelpLimitNotice(availability.RetryAt)
				case setuphelp.AvailabilityUnavailable:
					data.Notice = setupHelpUnavailableNotice
					data.CanRetry = true
				}
			}
		}
	}
	app.renderSetupHelpConversation(w, r, data)
}
