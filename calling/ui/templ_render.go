package ui

import (
	"bytes"
	"fmt"
	"html/template"
	"net/http"

	"github.com/a-h/templ"

	"github.com/whale-net/everything/libs/go/htmxbase"
	"github.com/whale-net/everything/libs/go/htmxui"
)

// renderTempl renders component inside the shared htmxbase layout with the
// pinned Tailwind and daisyUI builds, then htmxui.ThemesCSS, in that order:
// themes.css must load after daisyui.css or it loses to daisyUI's palette.
func renderTempl(w http.ResponseWriter, r *http.Request, title string, component templ.Component) error {
	var buf bytes.Buffer
	if err := component.Render(r.Context(), &buf); err != nil {
		return err
	}
	data := htmxbase.LayoutData{
		Title:      title,
		Content:    template.HTML(buf.String()), //nolint:gosec // component output, not user input
		CustomHead: template.HTML(buildHead()),  //nolint:gosec // fixed pinned CDN markup and embedded CSS
	}
	return htmxbase.Render(w, data)
}

func buildHead() string {
	return fmt.Sprintf(`<script src="`+htmxbase.HTMXSSEExtURL+`"></script>
<script src="`+htmxbase.TailwindBrowserURL+`"></script>
<style type="text/tailwindcss">
</style>
<link rel="stylesheet" href="`+htmxbase.DaisyUICSSURL+`">
<style>%s</style>`, htmxui.ThemesCSS)
}
