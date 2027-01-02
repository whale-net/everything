package embed

import (
	"net/http"

	"github.com/whale-net/everything/whagent_net/conversation"
)

// conversationView is what the panel's conversation body shows.
type conversationView struct {
	Messages []conversation.Message
	Turn     conversation.TurnState
	Replaced bool
}

// mountConversationRoutes registers the conversation fragment and send routes.
// The send route is wrapped in SameOrigin, so a cross-origin request reaches
// no hook and no whagent call.
func (a *Assistant) mountConversationRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET "+a.opts.PathPrefix+"/conversation", a.handleConversation)
	mux.Handle("POST "+a.opts.PathPrefix+"/conversation/send", SameOrigin(http.HandlerFunc(a.handleConversationSend)))
}

// handleConversation serves the conversation fragment. It makes no send.
func (a *Assistant) handleConversation(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.admit(r); !ok {
		http.NotFound(w, r)
		return
	}
	http.Error(w, "not implemented", http.StatusNotImplemented)
}

// handleConversationSend takes one user message and sends it as a turn.
func (a *Assistant) handleConversationSend(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.admit(r); !ok {
		http.NotFound(w, r)
		return
	}
	http.Error(w, "not implemented", http.StatusNotImplemented)
}
