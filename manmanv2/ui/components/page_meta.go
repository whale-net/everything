package components

import "github.com/whale-net/everything/libs/go/htmxauth"

// PageMeta is the per-request chrome data every full page carries: the
// document title and the signed-in user shown in the top bar's user menu.
type PageMeta struct {
	Title string
	User  *htmxauth.UserInfo
}
