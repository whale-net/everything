package pages

import (
	"context"
	"html"
	"regexp"
	"strings"
	"testing"

	"github.com/a-h/templ"

	"github.com/whale-net/everything/leaflab/ui/components"
	"github.com/whale-net/everything/leaflab/ui/modelassets"
	"github.com/whale-net/everything/libs/go/htmxauth"
	"github.com/whale-net/everything/libs/go/htmxui"
)

// modelsLayoutForTest is a signed-in user's page chrome.
func modelsLayoutForTest(title string) components.LayoutData {
	return components.LayoutData{Title: title, User: &htmxauth.UserInfo{PreferredUsername: "alice"}}
}

func renderModelsLayoutForTest(t *testing.T, data components.LayoutData) string {
	t.Helper()
	var buf strings.Builder
	ctx := templ.WithChildren(context.Background(), templ.Raw("<p>model page body</p>"))
	if err := ModelsLayout(data).Render(ctx, &buf); err != nil {
		t.Fatalf("render ModelsLayout: %v", err)
	}
	return buf.String()
}

func TestModelsLayoutLoadsOnlyVersionedSelfHostedAssets(t *testing.T) {
	body := renderModelsLayoutForTest(t, modelsLayoutForTest("Models"))

	for _, want := range []string{
		modelassets.URL("daisyui.css"),
		modelassets.URL("tailwind.css"),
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
	body := renderModelsLayoutForTest(t, modelsLayoutForTest("Models"))
	for _, want := range []string{
		`data-theme="light"`,
		`data-htmxui-theme-storage-key="` + htmxui.ThemeSwitcherStorageKey + `"`,
		`data-htmxui-theme-switcher`,
		`href="/"`,
		`>LeafLab<`,
		`href="/boards"`,
		`href="/regions"`,
		`href="/sharing"`,
		`href="/household"`,
		`href="/auth/logout"`,
		`href="/dashboards/types"`,
		`href="/settings"`,
		`href="/flash"`,
		`aria-label="Account menu"`,
		`alice`,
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
}

// daisyUI 5 inputs are bordered by default, so it defines no such class.
var modelsClassesWithoutCSS = map[string]bool{"input-bordered": true}

// The pages have no Tailwind runtime, so a class missing from the served
// stylesheets silently renders unstyled.
func TestModelsPagesUseOnlyClassesTheServedStylesheetsDefine(t *testing.T) {
	var css strings.Builder
	for _, name := range []string{"daisyui.css", "tailwind.css", "themes.css"} {
		asset, ok := modelassets.Lookup(modelassets.Version(), name)
		if !ok {
			t.Fatalf("stylesheet %q not served", name)
		}
		css.Write(asset.Data)
	}
	// CSS escapes a leading digit as its code point, so "2xl" is "\32 xl".
	sheet := strings.ReplaceAll(css.String(), `\32 `, "2")
	defined := map[string]bool{}
	for _, match := range regexp.MustCompile(`\.((?:\\.|[\w-])+)`).FindAllStringSubmatch(sheet, -1) {
		defined[strings.ReplaceAll(match[1], `\`, "")] = true
	}

	part := ModelPagePart{ID: "part", Name: "Part", Family: "Family", Alternative: true, Reference: true, QuantityNote: "note", Hardware: []string{"screw"}}
	enclosures := []ModelPageEnclosure{
		{ID: "a", Name: "A", Holds: "boards", Models: []ModelPagePart{part}},
		{ID: "b", Name: "B", Holds: "boards", Models: []ModelPagePart{part}},
	}
	layout := modelsLayoutForTest("Models")
	layout.SupportNotice = &components.SupportNotice{}
	pages := map[string]templ.Component{
		"list":       ModelsPage(ModelsPageData{Layout: layout, Enclosures: enclosures}),
		"empty list": ModelsPage(ModelsPageData{Layout: layout}),
		"not found":  ModelNotFoundPage(ModelsPageData{Layout: layout}),
		"detail": ModelDetailPage(ModelDetailPageData{
			Layout: layout, Model: part, Siblings: []ModelPagePart{part}, EnclosureName: "A", EnclosureHolds: "boards",
			NoParametersNote: "note", FixedNote: "note",
			Parameters: []ModelParameterView{{Name: "p", Label: "P", Mates: []string{"Part"}}},
		}),
		"licences": ModelLicencesPage(ModelLicencesPageData{Layout: layout, Licences: []ModelLicence{{
			ID: "x", Name: "X", Version: "1", Copyright: "c", LicenceName: "MIT", LicenceText: "text", VersionBestKnown: true,
			SHA256: "a", SHA256Subject: "b", ServedWASMSHA256: "c", SourceLinks: []ModelLicenceLink{{Label: "l", URL: "u"}},
		}}}),
	}
	for name, page := range pages {
		var buf strings.Builder
		if err := page.Render(context.Background(), &buf); err != nil {
			t.Fatalf("render %s: %v", name, err)
		}
		for _, match := range regexp.MustCompile(`class="([^"]*)"`).FindAllStringSubmatch(buf.String(), -1) {
			for _, class := range strings.Fields(html.UnescapeString(match[1])) {
				if !defined[class] && !modelsClassesWithoutCSS[class] {
					t.Errorf("%s page: no served stylesheet defines class %q", name, class)
				}
			}
		}
	}
}
