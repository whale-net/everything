package embed

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"
)

// Mount registers the orb's routes under opts.PathPrefix on mux and returns
// the Assistant that renders its button. Every route checks the orb applies
// before it does anything else.
func Mount(mux *http.ServeMux, opts Options) (*Assistant, error) {
	if !strings.HasPrefix(opts.PathPrefix, "/") || strings.HasSuffix(opts.PathPrefix, "/") {
		return nil, errors.New("embed: PathPrefix must start with / and not end with /")
	}
	if opts.Conversation == nil {
		return nil, errors.New("embed: Conversation is required")
	}
	if opts.CurrentUser == nil {
		return nil, errors.New("embed: CurrentUser is required")
	}
	if err := validateActions(opts.Actions); err != nil {
		return nil, err
	}
	a := &Assistant{opts: opts}
	mux.HandleFunc("GET "+opts.PathPrefix+"/panel", a.handlePanel)
	mux.HandleFunc("GET "+opts.PathPrefix+"/panel/close", a.handleClose)
	a.mountConversationRoutes(mux)
	a.mountLiveRoutes(mux)
	a.mountActionRoutes(mux)
	return a, nil
}

// handlePanel serves the panel shell. It makes no whagent call.
func (a *Assistant) handlePanel(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.admit(r); !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if err := orbPanel(a.opts.PathPrefix, a.opts.StandingNotice).Render(r.Context(), w); err != nil {
		slog.ErrorContext(r.Context(), "embed: render panel", "err", err)
	}
}

// handleClose empties the panel. It reads nothing, so it makes no whagent call.
func (a *Assistant) handleClose(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.admit(r); !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
}
