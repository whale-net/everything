package pages

import (
	"context"
	"regexp"
	"strings"
	"testing"

	"github.com/a-h/templ"

	"github.com/whale-net/everything/leaflab/ui/modelassets"
	"github.com/whale-net/everything/libs/go/htmxui"
)

func renderModelsLayoutForTest(t *testing.T, data ModelsLayoutData) string {
	t.Helper()
	var buf strings.Builder
	ctx := templ.WithChildren(context.Background(), templ.Raw("<p>model page body</p>"))
	if err := ModelsLayout(data).Render(ctx, &buf); err != nil {
		t.Fatalf("render ModelsLayout: %v", err)
	}
	return buf.String()
}

func TestModelsLayoutLoadsOnlyVersionedSelfHostedAssets(t *testing.T) {
	body := renderModelsLayoutForTest(t, ModelsLayoutData{
		Title:    "Models",
		Username: "alice",
		Themes:   htmxui.Themes,
	})

	for _, want := range []string{
		modelassets.URL("daisyui.css"),
		modelassets.URL("themes.css"),
		modelassets.URL("theme.js"),
		"<p>model page body</p>",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("layout missing %q: %s", want, body)
		}
	}

	daisy := strings.Index(body, modelassets.URL("daisyui.css"))
	themes := strings.Index(body, modelassets.URL("themes.css"))
	if daisy < 0 || themes < 0 || daisy > themes {
		t.Errorf("daisyui.css must load before themes.css (daisy=%d themes=%d)", daisy, themes)
	}

	for _, forbidden := range []string{"http://", "https://", "javascript:"} {
		if strings.Contains(body, forbidden) {
			t.Errorf("layout contains forbidden %q: %s", forbidden, body)
		}
	}
	for _, inline := range []*regexp.Regexp{
		regexp.MustCompile(`(?i)<style\b`),
		regexp.MustCompile(`(?i)\sstyle\s*=`),
		regexp.MustCompile(`(?i)\son[a-z]+\s*=`),
	} {
		if match := inline.FindString(body); match != "" {
			t.Errorf("layout contains inline markup %q: %s", match, body)
		}
	}

	for _, url := range regexp.MustCompile(`(?:href|src)="([^"]+)"`).FindAllStringSubmatch(body, -1) {
		value := url[1]
		if !strings.HasPrefix(value, "/models/assets/") {
			continue
		}
		version := modelassets.Version()
		prefix := "/models/assets/" + version + "/"
		if !strings.HasPrefix(value, prefix) {
			t.Errorf("layout asset URL %q is not under current version %q", value, version)
			continue
		}
		if _, ok := modelassets.Lookup(version, strings.TrimPrefix(value, prefix)); !ok {
			t.Errorf("layout asset URL %q does not resolve in registry", value)
		}
	}

	scripts := regexp.MustCompile(`<script\b[^>]*>`).FindAllString(body, -1)
	if len(scripts) == 0 {
		t.Fatalf("layout loads no script: %s", body)
	}
	for _, tag := range scripts {
		if !strings.Contains(tag, `src="`+modelassets.URL("theme.js")+`"`) {
			t.Errorf("layout script tag is not a versioned self-hosted source: %s", tag)
		}
	}
	if strings.Contains(body, "</script>") {
		inline := strings.SplitN(body, "</script>", 2)[0]
		if !strings.HasSuffix(inline, `src="`+modelassets.URL("theme.js")+`">`) {
			t.Errorf("layout has an inline script: %s", body)
		}
	}
}

func TestModelsLayoutChromeAndThemeChoice(t *testing.T) {
	body := renderModelsLayoutForTest(t, ModelsLayoutData{
		Title:    "Models",
		Username: "alice",
		Themes:   htmxui.Themes,
	})
	for _, want := range []string{
		`data-theme="light"`,
		`data-htmxui-theme-storage-key="` + htmxui.ThemeSwitcherStorageKey + `"`,
		`data-htmxui-theme-switcher`,
		`href="/"`,
		`>LeafLab<`,
		`href="/boards"`,
		`href="/regions"`,
		`href="/dashboards/types"`,
		`href="/settings"`,
		`href="/flash"`,
		`>alice<`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("layout missing %q: %s", want, body)
		}
	}
	for _, theme := range htmxui.Themes {
		if !strings.Contains(body, `data-htmxui-theme-value="`+theme.Value+`"`) {
			t.Errorf("layout missing theme choice %q", theme.Value)
		}
	}

	preferred := renderModelsLayoutForTest(t, ModelsLayoutData{Title: "Models", Theme: "night"})
	if !strings.Contains(preferred, `data-theme="night"`) {
		t.Errorf("layout ignored explicit theme: %s", preferred)
	}
}
