package embed

import (
	"context"
	"net/http"
	"time"
)

// liveFollowWait bounds one live request. A turn still pending at the bound
// gets its body back still pending, and the panel asks again. Tests shorten it.
var liveFollowWait = 25 * time.Second

// liveWriteSlack is the room past liveFollowWait the response write needs.
const liveWriteSlack = 5 * time.Second

// mountLiveRoutes registers the live reply route. It is the only route that
// holds a whagent-net stream open, and only while a turn is in flight.
func (a *Assistant) mountLiveRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET "+a.opts.PathPrefix+"/conversation/live", a.handleConversationLive)
}

// handleConversationLive holds the request while the signed-in user's turn is
// in flight, then returns the conversation body with the reply. An idle
// conversation returns at once and opens no stream. A browser that leaves
// cancels the request, which closes the stream.
func (a *Assistant) handleConversationLive(w http.ResponseWriter, r *http.Request) {
	user, ok := a.admit(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	// Extend the host's write deadline past the wait, so a short server
	// WriteTimeout does not cut the reply off. Writers without deadlines ignore it.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(liveFollowWait + liveWriteSlack))
	ctx, cancel := context.WithTimeout(r.Context(), liveFollowWait)
	defer cancel()
	if _, err := a.opts.Conversation.Follow(ctx, user); err != nil && r.Context().Err() != nil {
		// The browser left; nothing is waiting for the body.
		return
	}
	a.writeConversation(w, r, a.readConversation(r, user), false)
}
