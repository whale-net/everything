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
			ID:          component.ID,
			Name:        component.Name,
			Version:     component.Version,
			Copyright:   component.Copyright,
			LicenceName: component.LicenceName,
			LicenceText: component.LicenceText,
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
