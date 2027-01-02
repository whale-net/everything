// Package render turns an agent reply into HTML that is inert until the user
// acts: no script, no load or send on the reply's account, and only http,
// https and host-relative addresses as followable links.
package render

import "html"

// Options configures Markdown.
type Options struct {
	// Fences maps a fenced-block info string to the hook that renders its
	// block. A nil map renders every fence as plain code.
	Fences map[string]FenceHook
}

// FenceHook renders the text of one fenced block. Its return value is
// inserted as HTML, so the hook must escape any text it does not own.
type FenceHook func(text string) string

// Markdown renders source as safe HTML for a chat bubble.
//
// Scaffold stub: escapes the whole source until the renderer lands.
func Markdown(source string, opts Options) string {
	_ = opts
	return html.EscapeString(source)
}
