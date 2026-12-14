package components

import (
	"github.com/whale-net/everything/libs/go/htmxauth"
	"github.com/whale-net/everything/libs/go/htmxui"
)

// PageMeta is the per-request chrome data every full page carries: the
// document title and the signed-in user shown in the top bar's user menu.
type PageMeta struct {
	Title string
	User  *htmxauth.UserInfo
}

// manmanThemes is the theme list for the shared htmxui.ThemeSwitcher.
var manmanThemes = htmxui.Themes

// userIdentityLabel is the user menu's display name; "" without a user
// (e.g. AUTH_MODE=none).
func userIdentityLabel(user *htmxauth.UserInfo) string {
	if user == nil {
		return ""
	}
	return user.Name
}
