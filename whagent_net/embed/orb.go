package embed

import (
	"net/http"

	"github.com/a-h/templ"
)

// Orb renders the floating button for a host layout. It renders nothing when
// the orb does not apply to r, so a signed-out visitor gets no orb.
func (a *Assistant) Orb(r *http.Request) templ.Component {
	if _, ok := a.admit(r); !ok {
		return templ.NopComponent
	}
	return orbButton(a.opts.PathPrefix)
}
