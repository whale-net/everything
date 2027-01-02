package embed

import (
	"net/http"

	"github.com/a-h/templ"
)

// Orb renders the floating button and the panel slot for a host layout. It
// renders nothing when the orb does not apply to r, so a signed-out visitor
// gets no orb. Render it once per page; the host layout must load htmx.
func (a *Assistant) Orb(r *http.Request) templ.Component {
	if _, ok := a.admit(r); !ok {
		return templ.NopComponent
	}
	return orbButton(a.OpenAttrs())
}

// OpenAttrs opens the panel from any host element, such as a nav link:
// <a { attrs... }>. It needs the Orb on the same page for the panel slot.
func (a *Assistant) OpenAttrs() templ.Attributes {
	return templ.Attributes{
		"hx-get":    a.opts.PathPrefix + "/panel",
		"hx-target": "#wa-orb-panel",
		"hx-swap":   "innerHTML",
	}
}
