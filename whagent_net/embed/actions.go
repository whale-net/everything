package embed

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/whale-net/everything/whagent_net/conversation"
	"github.com/whale-net/everything/whagent_net/embed/render"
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

// Plain-language lines a server action shows in its place.
const (
	actionDone   = "Done."
	actionNotRun = "That did not run. Try again later."
)

// orbCopyScript runs BrowserCopy. One delegated listener per page reads the
// block's text from its data attribute, so a copy makes no request.
const orbCopyScript = `(function () {
  if (window.waOrbCopy) { return; }
  window.waOrbCopy = true;
  document.addEventListener('click', function (e) {
    var b = e.target.closest && e.target.closest('[data-wa-copy]');
    if (!b) { return; }
    var bytes = Uint8Array.from(atob(b.getAttribute('data-wa-copy')), function (c) { return c.charCodeAt(0); });
    navigator.clipboard.writeText(new TextDecoder().decode(bytes)).then(function () {
      b.textContent = 'Copied';
    }, function () {
      b.textContent = 'Copy failed';
    });
  });
})();`

// validateActions refuses an Action that could never run, or that two offers
// would both claim.
func validateActions(actions []Action) error {
	seen := make(map[string]bool, len(actions))
	for _, a := range actions {
		switch {
		case a.Info == "" || strings.TrimSpace(a.Info) != a.Info:
			return errors.New("embed: Action.Info must be non-empty with no surrounding spaces")
		case seen[a.Info]:
			return fmt.Errorf("embed: duplicate Action for info string %q", a.Info)
		case a.Label == "":
			return fmt.Errorf("embed: Action %q needs a Label", a.Info)
		case (a.Handler == nil) == (a.Browser == ""):
			return fmt.Errorf("embed: Action %q must set exactly one of Handler or Browser", a.Info)
		case a.Browser != "" && a.Browser != BrowserCopy:
			return fmt.Errorf("embed: Action %q has unknown Browser behavior %q", a.Info, a.Browser)
		}
		seen[a.Info] = true
	}
	return nil
}

// walkFences renders text with the render package and calls emit for each
// fenced block whose info string is registered, in document order. emit's
// result is the block's HTML. The panel and the action route both walk this
// way, so the k-th block means the same block on both sides.
func walkFences(text string, actions []Action, emit func(k int, a Action, block string) string) string {
	n := 0
	fences := make(map[string]render.FenceHook, len(actions))
	for _, a := range actions {
		a := a
		fences[a.Info] = func(block string) string {
			k := n
			n++
			return emit(k, a, block)
		}
	}
	return render.Markdown(text, render.Options{Fences: fences})
}

// replyView renders assistant replies for the panel. Its zero value offers
// no actions; replies still render inert.
type replyView struct {
	prefix  string
	actions []Action
}

// html renders reply message msg of the conversation.
func (v replyView) html(msg int, text string) string {
	return walkFences(text, v.actions, func(k int, a Action, block string) string {
		return v.button(msg, k, a, block)
	})
}

// button shows a block's text with its action. The text is escaped, and the
// browser copy carries it base64-encoded so no HTML parse changes its bytes.
func (v replyView) button(msg, k int, a Action, block string) string {
	var b strings.Builder
	b.WriteString(`<div class="wa-orb-action"><pre><code>`)
	b.WriteString(html.EscapeString(block))
	b.WriteString(`</code></pre>`)
	label := html.EscapeString(a.Label)
	if a.Browser == BrowserCopy {
		enc := base64.StdEncoding.EncodeToString([]byte(block))
		fmt.Fprintf(&b, `<button type="button" class="wa-orb-action-btn" data-wa-copy="%s">%s</button>`, enc, label)
	} else {
		id := fmt.Sprintf("wa-orb-act-%d-%d", msg, k)
		fmt.Fprintf(&b, `<button type="button" class="wa-orb-action-btn" hx-post="%s" hx-vals='{"message":%d,"block":%d}' hx-target="#%s" hx-swap="innerHTML">%s</button><span id="%s" class="wa-orb-status" role="status"></span>`,
			html.EscapeString(v.prefix+"/conversation/action"), msg, k, id, label, id)
	}
	b.WriteString(`</div>`)
	return b.String()
}

// mountActionRoutes registers the server action route. It is wrapped in
// SameOrigin, so a cross-origin request reaches no handler.
func (a *Assistant) mountActionRoutes(mux *http.ServeMux) {
	mux.Handle("POST "+a.opts.PathPrefix+"/conversation/action", SameOrigin(http.HandlerFunc(a.handleConversationAction)))
}

// handleConversationAction runs a server action on one block of a reply. The
// browser names the message and block only; the text comes from the transcript.
func (a *Assistant) handleConversationAction(w http.ResponseWriter, r *http.Request) {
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
	msg, errMsg := strconv.Atoi(r.PostForm.Get("message"))
	k, errBlock := strconv.Atoi(r.PostForm.Get("block"))
	if errMsg != nil || errBlock != nil || msg < 0 || k < 0 {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	conv, err := a.opts.Conversation.Read(r.Context(), user)
	if err != nil {
		_, _ = io.WriteString(w, actionNotRun)
		return
	}
	text, act, found := actionBlock(conv.Messages, msg, k, a.opts.Actions)
	if !found || act.Handler == nil {
		http.NotFound(w, r)
		return
	}
	if err := act.Handler(r.Context(), user, text); err != nil {
		slog.ErrorContext(r.Context(), "embed: action failed", "info", act.Info, "err", err)
		_, _ = io.WriteString(w, actionNotRun)
		return
	}
	_, _ = io.WriteString(w, actionDone)
}

// actionBlock returns the text and action of the k-th registered block in
// message msg, found the way the panel rendered it.
func actionBlock(msgs []conversation.Message, msg, k int, actions []Action) (string, Action, bool) {
	if msg < 0 || msg >= len(msgs) || msgs[msg].Role != "assistant" {
		return "", Action{}, false
	}
	var (
		text  string
		act   Action
		found bool
	)
	walkFences(msgs[msg].Text, actions, func(i int, a Action, block string) string {
		if i == k {
			text, act, found = block, a, true
		}
		return ""
	})
	return text, act, found
}
