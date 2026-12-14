package main

import (
	"bytes"
	"context"
	"fmt"
	"html/template"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/whale-net/everything/libs/go/htmxbase"
	"github.com/whale-net/everything/libs/go/htmxui"
)

// Themes captured for every page, applied via <html data-theme>.
var Themes = []string{"light", "night"}

// themePinScript stores the theme under the ThemeSwitcher's key and sets
// data-theme before anything else in <head>, so the page's own theme
// bootstrap and ThemeSwitcher both settle on it.
func themePinScript(theme string) string {
	return fmt.Sprintf(`<script>
try { localStorage.setItem(%q, %q); } catch (e) {}
document.documentElement.setAttribute('data-theme', %q);
</script>`, htmxui.ThemeSwitcherStorageKey, theme, theme)
}

// darkVariantDirective matches manmanv2/ui/templ_render.go: Tailwind's dark:
// keyed off data-theme rather than prefers-color-scheme.
const darkVariantDirective = `@custom-variant dark (&:where([data-theme="night"], [data-theme="oled"], [data-theme="night"] *, [data-theme="oled"] *));`

// buildHead mirrors manmanv2/ui/templ_render.go's buildHead load order:
// Tailwind browser build, daisyUI, then ThemesCSS last so it wins.
func buildHead(theme string) string {
	return themePinScript(theme) + `
<script src="` + htmxbase.TailwindBrowserURL + `"></script>
<style type="text/tailwindcss">
` + darkVariantDirective + `
</style>
<link rel="stylesheet" href="` + htmxbase.DaisyUICSSURL + `">
<style>` + htmxui.ThemesCSS + `</style>
<script src="` + htmxbase.HTMXSSEExtURL + `"></script>`
}

// RenderBuild renders the fixture's page inside the htmxbase layout, as
// RenderTempl does in the live UI.
func RenderBuild(f Fixture, theme string) ([]byte, error) {
	var body bytes.Buffer
	if err := f.Page().Render(context.Background(), &body); err != nil {
		return nil, fmt.Errorf("render %s: %w", f.Key, err)
	}
	var out bytes.Buffer
	err := htmxbase.Render(&out, htmxbase.LayoutData{
		Title:      f.Title,
		Content:    template.HTML(body.String()),    //nolint:gosec // fixture component output
		CustomHead: template.HTML(buildHead(theme)), //nolint:gosec // fixed pinned CDN markup
	})
	if err != nil {
		return nil, err
	}
	return pinThemeAttr(out.Bytes(), theme), nil
}

var htmlOpenTag = regexp.MustCompile(`(?i)<html\b[^>]*>`)

// pinThemeAttr sets data-theme on the opening <html> tag so the first paint
// is already in the requested theme.
func pinThemeAttr(doc []byte, theme string) []byte {
	loc := htmlOpenTag.FindIndex(doc)
	if loc == nil {
		return doc
	}
	tag := string(doc[loc[0]:loc[1]])
	tag = regexp.MustCompile(`\s+data-theme="[^"]*"`).ReplaceAllString(tag, "")
	tag = strings.TrimSuffix(tag, ">") + fmt.Sprintf(` data-theme=%q>`, theme)
	return append(append(append([]byte{}, doc[:loc[0]]...), tag...), doc[loc[1]:]...)
}

var (
	wfMetaRe = regexp.MustCompile(`<!--\s*wf:(.*?)-->`)
	wfAttrRe = regexp.MustCompile(`(\w+)="([^"]*)"`)
)

const wfScreenMarker = "<!-- wf:screen -->"

type wireframeScreen struct {
	Name, Title, Parent, Body string
}

func readScreen(path string) (wireframeScreen, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return wireframeScreen{}, err
	}
	src := string(b)
	m := wfMetaRe.FindStringSubmatch(src)
	if m == nil {
		return wireframeScreen{}, fmt.Errorf("%s: missing <!-- wf: name=... --> metadata", filepath.Base(path))
	}
	s := wireframeScreen{Body: strings.TrimSpace(strings.Replace(src, m[0], "", 1))}
	for _, kv := range wfAttrRe.FindAllStringSubmatch(m[1], -1) {
		switch kv[1] {
		case "name":
			s.Name = kv[2]
		case "title":
			s.Title = kv[2]
		case "parent":
			s.Parent = kv[2]
		}
	}
	return s, nil
}

// RenderWireframe assembles one wireframe screen as tools/wireframe does
// (shell + screen, same pinned CDN head), showing only that screen. A layer
// screen renders as a panel over its parent chain.
func RenderWireframe(dir, file, theme string) ([]byte, error) {
	shell := wfScreenMarker
	if b, err := os.ReadFile(filepath.Join(dir, "_shell.html")); err == nil {
		shell = string(b)
	}
	if !strings.Contains(shell, wfScreenMarker) {
		return nil, fmt.Errorf("_shell.html lacks %s", wfScreenMarker)
	}
	screensDir := filepath.Join(dir, "screens")
	target, err := readScreen(filepath.Join(screensDir, file))
	if err != nil {
		return nil, fmt.Errorf("wireframe %s: %w", file, err)
	}

	// Walk up the parent chain so a layer has its base screen beneath it.
	chain := []wireframeScreen{target}
	if target.Parent != "" {
		byName, err := screensByName(screensDir)
		if err != nil {
			return nil, err
		}
		for cur := target; cur.Parent != ""; {
			p, ok := byName[cur.Parent]
			if !ok {
				return nil, fmt.Errorf("wireframe %s: parent %q not found", file, cur.Parent)
			}
			if len(chain) > len(byName) {
				return nil, fmt.Errorf("wireframe %s: parent cycle", file)
			}
			chain = append([]wireframeScreen{p}, chain...)
			cur = p
		}
	}

	var sections strings.Builder
	for i, s := range chain {
		if s.Parent == "" {
			fmt.Fprintf(&sections, "<section class=\"wf-screen\">\n%s\n</section>\n",
				strings.Replace(shell, wfScreenMarker, s.Body, 1))
			continue
		}
		fmt.Fprintf(&sections, "<section class=\"wf-screen wf-layer\" style=\"--wf-depth: %d\">\n<a class=\"wf-scrim\"></a>\n<div class=\"wf-panel\">\n%s\n</div>\n</section>\n", i, s.Body)
	}

	title := target.Title
	if title == "" {
		title = target.Name
	}
	doc := fmt.Sprintf(`<!doctype html>
<html lang="en" data-theme=%q>
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>%s</title>
<script src="%s"></script>
<style type="text/tailwindcss"></style>
<link rel="stylesheet" href="%s">
<style>%s</style>
</head>
<body class="min-h-screen bg-base-200 text-base-content">
%s</body>
</html>
`, theme, template.HTMLEscapeString(title), htmxbase.TailwindBrowserURL, htmxbase.DaisyUICSSURL, htmxui.ThemesCSS, sections.String())
	return []byte(doc), nil
}

func screensByName(dir string) (map[string]wireframeScreen, error) {
	paths, err := filepath.Glob(filepath.Join(dir, "*.html"))
	if err != nil {
		return nil, err
	}
	out := make(map[string]wireframeScreen, len(paths))
	for _, p := range paths {
		s, err := readScreen(p)
		if err != nil {
			return nil, err
		}
		out[s.Name] = s
	}
	return out, nil
}
