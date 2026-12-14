package pages_lint_test

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// Lints every operator UI .templ under manmanv2/ui/pages and
// manmanv2/ui/components: no file may use a banned daisyUI-4-era class or an
// uppercase eyebrow label, and no file may reference the retired
// components.Layout page shell or components.HeroHeader.

// templDirs maps the repo-relative prefix used in reported keys to the
// directory holding those templates, relative to the test's runfiles
// working directory (manmanv2/ui/pages).
var templDirs = map[string]string{
	"pages":      ".",
	"components": "../components",
}

// bannedClasses are matched as whole class tokens (bounded by anything other
// than a letter, digit, '_' or '-'). `uppercase` covers eyebrow labels.
var bannedClasses = []string{
	"form-control",
	"label-text",
	"label-text-alt",
	"input-bordered",
	"select-bordered",
	"btn-xs",
	"input-xs",
	"uppercase",
}

// legacyLayoutRef matches a call or reference to components.Layout /
// components.HeroHeader (or the bare @Layout / @HeroHeader form inside the
// components package). `templ Layout(` / `templ HeroHeader(` definitions do
// not match.
var legacyLayoutRef = regexp.MustCompile(`(?:@|components\.)(?:Layout|HeroHeader)\b`)

// loadTemplates returns every scanned .templ keyed by "<dir>/<file>".
func loadTemplates(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	for prefix, dir := range templDirs {
		matches, err := filepath.Glob(filepath.Join(dir, "*.templ"))
		if err != nil {
			t.Fatalf("glob %s: %v", dir, err)
		}
		if len(matches) == 0 {
			t.Fatalf("no .templ files found under %s; is the BUILD data wiring intact?", dir)
		}
		for _, m := range matches {
			b, err := os.ReadFile(m)
			if err != nil {
				t.Fatalf("read %s: %v", m, err)
			}
			out[prefix+"/"+filepath.Base(m)] = string(b)
		}
	}
	return out
}

// bannedClassHits returns the banned class tokens found in src.
func bannedClassHits(src string) []string {
	var hits []string
	for _, c := range bannedClasses {
		re := regexp.MustCompile(`(?:^|[^A-Za-z0-9_-])` + regexp.QuoteMeta(c) + `(?:[^A-Za-z0-9_-]|$)`)
		if re.MatchString(src) {
			hits = append(hits, c)
		}
	}
	return hits
}

// legacyLayoutHits returns the distinct legacy layout references in src.
func legacyLayoutHits(src string) []string {
	seen := map[string]bool{}
	var hits []string
	for _, m := range legacyLayoutRef.FindAllString(src, -1) {
		if !seen[m] {
			seen[m] = true
			hits = append(hits, m)
		}
	}
	return hits
}

// checkNoViolations fails for every template hitsFn flags.
func checkNoViolations(t *testing.T, name string, hitsFn func(string) []string) {
	t.Helper()
	files := loadTemplates(t)
	keys := make([]string, 0, len(files))
	for k := range files {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if hits := hitsFn(files[k]); len(hits) > 0 {
			t.Errorf("%s: %s uses %s; migrate it", name, k, strings.Join(hits, ", "))
		}
	}
}

func TestNoBannedLegacyClasses(t *testing.T) {
	checkNoViolations(t, "banned classes", bannedClassHits)
}

func TestNoLegacyLayoutReferences(t *testing.T) {
	checkNoViolations(t, "legacy layout", legacyLayoutHits)
}

func TestBannedClassHits_Matcher(t *testing.T) {
	cases := []struct {
		src  string
		want []string
	}{
		{`<input class="input input-bordered w-full">`, []string{"input-bordered"}},
		{`<span class="label-text-alt">x</span>`, []string{"label-text-alt"}},
		{`<button class={ "btn btn-xs " + v }>`, []string{"btn-xs"}},
		{`<p class="text-xs uppercase">Config</p>`, []string{"uppercase"}},
		{`<input class="input input-sm">`, nil},
		{`<button class="btn btn-xs-custom">`, nil},
		{`<div class="form-control-wrapper">`, nil},
	}
	for _, c := range cases {
		got := bannedClassHits(c.src)
		if strings.Join(got, ",") != strings.Join(c.want, ",") {
			t.Errorf("bannedClassHits(%q) = %v, want %v", c.src, got, c.want)
		}
	}
}

func TestLegacyLayoutHits_Matcher(t *testing.T) {
	cases := []struct {
		src  string
		want bool
	}{
		{`@components.Layout(data.Layout) {`, true},
		{`@components.HeroHeader("Games", "sub")`, true},
		{`@Layout(data) {`, true},
		{`templ Layout(data LayoutData) {`, false},
		{`templ HeroHeader(title, subtitle string) {`, false},
		{`Layout components.PageMeta`, false},
		{`@components.WorkspaceLayout(data)`, false},
	}
	for _, c := range cases {
		if got := len(legacyLayoutHits(c.src)) > 0; got != c.want {
			t.Errorf("legacyLayoutHits(%q) hit=%v, want %v", c.src, got, c.want)
		}
	}
}
