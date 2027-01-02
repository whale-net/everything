// Package embed is the assistant orb a Go web app adds to its own pages: a
// floating button and a chat panel under the host's sign-in. The panel loads
// on first click, so rendering a host page makes no whagent call.
package embed

import (
	"net/http"

	"github.com/whale-net/everything/whagent_net/conversation"
)

// Options configures Mount. The host owns sign-in, page selection and
// conversation storage; the orb never takes a session id from the browser.
type Options struct {
	// PathPrefix is the host-chosen route prefix, for example "/assistant".
	// It starts with "/" and does not end with one.
	PathPrefix string
	// Conversation sends and reads the signed-in user's turns.
	Conversation *conversation.Client
	// CurrentUser returns the signed-in user; ok is false when signed out.
	CurrentUser func(r *http.Request) (user conversation.User, ok bool)
	// Include reports whether the orb applies to r: the page being rendered
	// for Orb, or the request for the orb's routes. Nil includes every page.
	Include func(r *http.Request) bool
	// StandingNotice stays visible in the open panel when non-empty.
	StandingNotice string
	// Actions are the host's offers on marked reply blocks. Nil offers none.
	Actions []Action
}

// Assistant is a mounted orb. Host layouts render its button with Orb.
type Assistant struct {
	opts Options
}

// admit returns the signed-in user when the orb applies to r.
func (a *Assistant) admit(r *http.Request) (conversation.User, bool) {
	if a.opts.Include != nil && !a.opts.Include(r) {
		return conversation.User{}, false
	}
	return a.opts.CurrentUser(r)
}
