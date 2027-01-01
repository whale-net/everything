package pages

import (
	"context"
	"html"
	"regexp"
	"strings"
	"testing"

	"github.com/whale-net/everything/leaflab/ui/modelassets"
	"github.com/whale-net/everything/libs/go/htmxui"
)

func renderModelLicencesPageForTest(t *testing.T, data ModelLicencesPageData) string {
	t.Helper()
	var buf strings.Builder
	if err := ModelLicencesPage(data).Render(context.Background(), &buf); err != nil {
		t.Fatalf("render ModelLicencesPage: %v", err)
	}
	return buf.String()
}

func testModelLicencesForPages() []ModelLicence {
	var licences []ModelLicence
	for _, component := range modelassets.Components() {
		licences = append(licences, ModelLicence{
			ID:               component.ID,
			Name:             component.Name,
			Version:          component.Version,
			Copyright:        component.Copyright,
			LicenceName:      component.LicenceName,
			LicenceText:      component.LicenceText,
			VersionBestKnown: component.VersionBestKnown,
			SHA256:           component.SHA256,
			SHA256Subject:    component.SHA256Subject,
			ServedWASMSHA256: component.ServedWASMSHA256,
		})
	}
	return licences
}

func TestModelLicencesPageRendersManifest(t *testing.T) {
	body := renderModelLicencesPageForTest(t, ModelLicencesPageData{
		Title:    "Third-party licences",
		Username: "alice",
		Themes:   htmxui.Themes,
		Licences: testModelLicencesForPages(),
	})

	for _, component := range modelassets.Components() {
		for _, want := range []string{
			`id="licence-` + component.ID + `"`,
			component.Name,
			"Version " + component.Version,
			component.LicenceName,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("page missing %q for component %s", want, component.ID)
			}
		}
		// The full licence text must appear in the <pre> block.
		if !strings.Contains(body, html.EscapeString(firstLicenceLine(component.LicenceText))) {
			t.Errorf("page missing licence text for component %s", component.ID)
		}
	}

	if !strings.Contains(body, `href="/models/licences"`) {
		t.Errorf("page missing footer link to /models/licences")
	}
	for _, forbidden := range []string{"javascript:"} {
		if strings.Contains(body, forbidden) {
			t.Errorf("page contains forbidden %q", forbidden)
		}
	}
	for _, inline := range []*regexp.Regexp{
		regexp.MustCompile(`(?i)<style\b`),
		regexp.MustCompile(`(?i)\sstyle\s*=`),
		regexp.MustCompile(`(?i)\son[a-z]+\s*=`),
	} {
		if match := inline.FindString(body); match != "" {
			t.Errorf("page contains inline markup %q", match)
		}
	}
}

func TestModelLicencesPageEmptyState(t *testing.T) {
	body := renderModelLicencesPageForTest(t, ModelLicencesPageData{
		Title:    "Third-party licences",
		Username: "alice",
		Themes:   htmxui.Themes,
	})
	if !strings.Contains(body, "No third-party components listed.") {
		t.Errorf("empty licences page missing empty state")
	}
}

func firstLicenceLine(text string) string {
	for _, line := range strings.Split(text, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func TestModelLicencesPageLabelsBestKnownVersionsBesideVersion(t *testing.T) {
	bestKnown := renderModelLicencesPageForTest(t, ModelLicencesPageData{
		Title: "Third-party licences",
		Licences: []ModelLicence{{
			ID:               "cairo",
			Name:             "Cairo",
			Version:          "1.18.4",
			VersionBestKnown: true,
			LicenceName:      "LGPL-2.1-or-later or MPL-1.1",
		}},
	})
	if !regexp.MustCompile(`Version 1\.18\.4\s*<span[^>]*>best-known</span>`).MatchString(bestKnown) {
		t.Errorf("best-known label is not rendered beside the version: %s", bestKnown)
	}

	pinned := renderModelLicencesPageForTest(t, ModelLicencesPageData{
		Title: "Third-party licences",
		Licences: []ModelLicence{{
			ID:          "boost",
			Name:        "Boost",
			Version:     "1.87.0",
			LicenceName: "Boost Software License 1.0",
		}},
	})
	if strings.Contains(pinned, "best-known") {
		t.Errorf("pinned version must not carry the best-known label")
	}
}

func TestModelLicencesPageEngineNoticeNamesHashSubjects(t *testing.T) {
	body := renderModelLicencesPageForTest(t, ModelLicencesPageData{
		Title:    "Third-party licences",
		Username: "alice",
		Themes:   htmxui.Themes,
		Licences: testModelLicencesForPages(),
	})

	var engine modelassets.Component
	for _, component := range modelassets.Components() {
		if component.ID == "openscad-engine" {
			engine = component
		}
	}
	if engine.ID == "" {
		t.Fatal("modelassets missing openscad-engine")
	}
	if !strings.Contains(body, engine.SHA256Subject) {
		t.Errorf("engine sha256 does not name the artefact it hashes (%q)", engine.SHA256Subject)
	}
	if !strings.Contains(body, "served openscad.wasm sha256 "+engine.ServedWASMSHA256) {
		t.Errorf("page missing served openscad.wasm sha256 %q", engine.ServedWASMSHA256)
	}
	if strings.Contains(body, "openscad-source.tar.gz") {
		t.Errorf("rendered licences page still claims openscad-source.tar.gz")
	}
}
