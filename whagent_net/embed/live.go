package embed

import "net/http"

// mountLiveRoutes registers the live reply route. It is the only route that
// holds a whagent-net stream open, and only while a turn is in flight.
func (a *Assistant) mountLiveRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET "+a.opts.PathPrefix+"/conversation/live", a.handleConversationLive)
}

// handleConversationLive serves the live reply as server-sent events: one
// conversation swap when the turn ends. Not implemented yet.
func (a *Assistant) handleConversationLive(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.admit(r); !ok {
		http.NotFound(w, r)
		return
	}
	http.Error(w, "not implemented", http.StatusNotImplemented)
}
