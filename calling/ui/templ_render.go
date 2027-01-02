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
// The page is built in memory first, so a render failure is still a 500.
func renderTempl(w http.ResponseWriter, r *http.Request, title string, component templ.Component) error {
	var page, out bytes.Buffer
	if err := component.Render(r.Context(), &page); err != nil {
		return err
	}
	data := htmxbase.LayoutData{
		Title:      title,
		Content:    template.HTML(page.String()), //nolint:gosec // component output, not user input
		CustomHead: template.HTML(buildHead()),   //nolint:gosec // fixed pinned CDN markup and embedded CSS
	}
	if err := htmxbase.Render(&out, data); err != nil {
		return err
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(out.Bytes())
	return nil
}

// renderFragment writes component on its own, the shape an htmx swap puts
// into the page, without the layout around it.
func renderFragment(w http.ResponseWriter, r *http.Request, component templ.Component) {
	var buf bytes.Buffer
	if err := component.Render(r.Context(), &buf); err != nil {
		http.Error(w, "The page could not be rendered.", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(buf.Bytes())
}

func buildHead() string {
	return fmt.Sprintf(`<script src="`+htmxbase.HTMXSSEExtURL+`"></script>
<script src="`+htmxbase.TailwindBrowserURL+`"></script>
<style type="text/tailwindcss">
</style>
<link rel="stylesheet" href="`+htmxbase.DaisyUICSSURL+`">
<style>%s</style>`, htmxui.ThemesCSS)
}
