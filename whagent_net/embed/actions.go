package embed

import (
	"context"

	"github.com/whale-net/everything/whagent_net/conversation"
)

// ActionHandler runs a host action on the server. text is the block's exact
// text, read from the transcript by the server; the browser sends only the
// block's position. The action's route is wrapped in SameOrigin.
type ActionHandler func(ctx context.Context, user conversation.User, text string) error

// BrowserBehavior names a built-in action the page runs on the block's text.
// It makes no request, so SameOrigin does not apply to it.
type BrowserBehavior string

// BrowserCopy copies the block's text to the clipboard.
const BrowserCopy BrowserBehavior = "copy"

// Action offers a labelled button on reply fenced blocks whose info string is
// Info. Set exactly one of Handler (runs on the server) or Browser (runs in
// the page). The button runs only when the user activates it.
type Action struct {
	Info  string
	Label string
	// Handler runs on the server with the block's exact text.
	Handler ActionHandler
	// Browser runs in the page with the block's exact text.
	Browser BrowserBehavior
}
