package embed

import (
	"log/slog"
	"net/http"
	"strings"

	"github.com/a-h/templ"

	"github.com/whale-net/everything/whagent_net/conversation"
)

// maxSendBytes caps one send form. A turn is short text; the host context
// is not sent from the browser.
const maxSendBytes = 16 << 10

// Plain-language lines for the minimal error state. Distinct notices come later.
const (
	conversationLoadFailed = "The conversation could not be loaded. Try again later."
	conversationSendFailed = "Your message was not sent. Try again later."
	conversationTurnFailed = "Your last message got no reply."
)

// conversationView is what the panel's conversation body shows.
type conversationView struct {
	Messages []conversation.Message
	Turn     conversation.TurnState
	Replaced bool
	// Error is a plain-language line, or empty.
	Error string
	// Live is the route that holds the body until the pending turn ends, or
	// empty when no turn is pending.
	Live string
	// reply renders assistant messages with the host's actions.
	reply replyView
}

// liveAttrs makes a pending body ask for its reply as soon as it is shown.
// The answer replaces the whole body, so the request re-arms while pending.
func (v conversationView) liveAttrs() templ.Attributes {
	if v.Live == "" {
		return templ.Attributes{}
	}
	return templ.Attributes{"hx-get": v.Live, "hx-trigger": "load", "hx-swap": "outerHTML"}
}

// pending reports whether the latest turn is waiting for a reply.
//
// Known gap, accepted: a reload before the transcript holds the user's message
// shows pending with no user bubble. The requirement (4169908b) asks for the
// unanswered turn as pending, which holds; it does not ask for the message.
func (v conversationView) pending() bool {
	return v.Turn == conversation.TurnPending
}

// withSentTurn shows the message just accepted. The transcript may not hold it
// yet, so it is added unless a user message for turn is already there.
func (v *conversationView) withSentTurn(text string, turn int32) {
	for _, m := range v.Messages {
		if m.Turn == turn && m.Role == "user" {
			return
		}
	}
	v.Messages = append(v.Messages, conversation.Message{Turn: turn, Role: "user", Text: text})
}

// mountConversationRoutes registers the conversation fragment and send routes.
// The send route is wrapped in SameOrigin, so a cross-origin request reaches
// no hook and no whagent call.
func (a *Assistant) mountConversationRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET "+a.opts.PathPrefix+"/conversation", a.handleConversation)
	mux.Handle("POST "+a.opts.PathPrefix+"/conversation/send", SameOrigin(http.HandlerFunc(a.handleConversationSend)))
}

// handleConversation serves the conversation body. It reads only and sends nothing.
func (a *Assistant) handleConversation(w http.ResponseWriter, r *http.Request) {
	user, ok := a.admit(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	a.writeConversation(w, r, a.readConversation(r, user), false)
}

// handleConversationSend takes one user message and sends it as a turn. The
// browser supplies the text only; the session comes from the user's record.
func (a *Assistant) handleConversationSend(w http.ResponseWriter, r *http.Request) {
	user, ok := a.admit(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	r.Body = http.MaxBytesReader(w, r.Body, maxSendBytes)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	text := strings.TrimSpace(r.PostForm.Get("text"))
	if text == "" {
		a.writeConversation(w, r, a.readConversation(r, user), false)
		return
	}
	res := a.opts.Conversation.Send(r.Context(), user, conversation.Input{Text: text})
	view := a.readConversation(r, user)
	if res.Outcome != conversation.OutcomeAccepted {
		// Not accepted: keep the text in the box for another try.
		view.Error = conversationSendFailed
		a.writeConversation(w, r, view, false)
		return
	}
	view.withSentTurn(text, res.Turn)
	a.writeConversation(w, r, view, true)
}

// readConversation reads user's conversation for the panel. A failed read
// shows the load line, never an empty conversation.
func (a *Assistant) readConversation(r *http.Request, user conversation.User) conversationView {
	conv, err := a.opts.Conversation.Read(r.Context(), user)
	if err != nil {
		return conversationView{Error: conversationLoadFailed}
	}
	view := conversationView{Messages: conv.Messages, Turn: conv.Turn, Replaced: conv.Replaced}
	if view.Turn == conversation.TurnFailed {
		view.Error = conversationTurnFailed
	}
	if view.pending() {
		view.Live = a.opts.PathPrefix + "/conversation/live"
	}
	return view
}

// writeConversation renders the conversation body. An accepted send also
// clears the message box out of band; a refused one leaves the text in it.
func (a *Assistant) writeConversation(w http.ResponseWriter, r *http.Request, view conversationView, cleared bool) {
	view.reply = replyView{prefix: a.opts.PathPrefix, actions: a.opts.Actions}
	if err := conversationFragment(view).Render(r.Context(), w); err != nil {
		slog.ErrorContext(r.Context(), "embed: render conversation", "err", err)
		return
	}
	if cleared {
		if err := conversationInputReset().Render(r.Context(), w); err != nil {
			slog.ErrorContext(r.Context(), "embed: render conversation input", "err", err)
		}
	}
}
