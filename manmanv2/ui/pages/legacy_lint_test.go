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
// manmanv2/ui/components for legacy markup the M11 UI foundation retires:
//
//   - Check A: banned daisyUI-4-era classes and uppercase eyebrow labels.
//   - Check B: references to the legacy components.Layout page shell or
//     components.HeroHeader.
//
// Both allowlists are SHRINK-ONLY: entries may only be removed, never added.
// An allowlisted file that no longer violates (or no longer exists) fails
// the test until its entry is deleted. Both lists must be empty when M11
// closes. Entries are grouped by owning task, groups separated by two blank
// lines so parallel removals never conflict; keep that spacing when editing.

// templDirs maps the repo-relative prefix used in allowlist keys to the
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
// components package). `templ Layout(` / `templ HeroHeader(` definitions and
// LayoutData do not match.
var legacyLayoutRef = regexp.MustCompile(`(?:@|components\.)(?:Layout|HeroHeader)\b`)

// allowlistA: files still carrying banned classes (Check A).
var allowlistA = map[string]bool{
	// MP1 fields
	"components/ui.templ": true,


	// MP1 deployment header/rail
	"components/connect_address.templ": true,


	// Games tree rows/filter bar
	"pages/games.templ": true,


	// Quick-look panes
	"pages/games_tree.templ": true,


	// Game page
	"pages/game_page.templ": true,
	"pages/game_form.templ": true,


	// Config page
	"pages/config_page.templ":   true,
	"pages/config_form.templ":   true,
	"pages/config_editor.templ": true,


	// Actions editor
	"pages/actions_editor.templ": true,


	// Volumes editor
	"pages/config_volumes_editor.templ": true,


	// Patches editors
	"pages/patches_editor.templ": true,


	// Deployment Sessions tab
	"pages/deployment_page.templ": true,


	// Activity page
	"pages/activity.templ": true,


	// Session page
	"pages/session_detail.templ":     true,
	"components/log_histogram.templ": true,


	// Servers page
	"pages/server_port_ranges.templ": true,


	// Backup schedules tab
	"pages/backups.templ":           true,
	"pages/backups_workspace.templ": true,


	// Workshop Libraries tab
	"pages/workshop.templ":                true,
	"pages/workshop_panel.templ":          true,
	"pages/workshop_library_detail.templ": true,
	"pages/workshop_addon_detail.templ":   true,
	"pages/workshop_search.templ":         true,
	"pages/workshop_batch_status.templ":   true,


	// Workshop Installs tab
	"pages/workshop_installations.templ": true,


	// Workshop Cache tab
	"pages/workshop_cache.templ":     true,
	"pages/workshop_workspace.templ": true,


	// Close-out (legacy layout retirement)
	"pages/game_detail.templ":       true,
	"pages/backup_run_detail.templ": true,
}

// allowlistB: files still referencing components.Layout or HeroHeader (Check B).
var allowlistB = map[string]bool{
	// Games tree rows/filter bar
	"pages/games.templ": true,


	// Game page
	"pages/game_form.templ": true,


	// Config page
	"pages/config_form.templ": true,


	// Actions editor
	"pages/actions_editor.templ": true,


	// Workshop Libraries tab
	"pages/workshop_library_detail.templ":    true,
	"pages/workshop_library_conflicts.templ": true,
	"pages/workshop_addon_detail.templ":      true,
	"pages/workshop_search.templ":            true,
	"pages/workshop_batch_status.templ":      true,


	// Workshop Installs tab
	"pages/workshop_installations.templ": true,


	// Workshop Cache tab
	"pages/workshop_cache.templ": true,


	// Close-out (legacy layout retirement)
	"pages/config_strategies_docs.templ": true,
	"pages/whagent_link.templ":           true,
}

// loadTemplates returns every scanned .templ keyed by its allowlist key.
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

// checkWithAllowlist enforces a lint over every template plus shrink-only
// semantics on its allowlist.
func checkWithAllowlist(t *testing.T, name string, allow map[string]bool, hitsFn func(string) []string) {
	t.Helper()
	files := loadTemplates(t)
	keys := make([]string, 0, len(files))
	for k := range files {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, k := range keys {
		hits := hitsFn(files[k])
		switch {
		case len(hits) > 0 && !allow[k]:
			t.Errorf("%s: %s uses %s; migrate it (allowlist entries may only be removed, never added)",
				name, k, strings.Join(hits, ", "))
		case len(hits) == 0 && allow[k]:
			t.Errorf("%s: %s is clean but still allowlisted; delete its entry", name, k)
		}
	}

	allowKeys := make([]string, 0, len(allow))
	for k := range allow {
		allowKeys = append(allowKeys, k)
	}
	sort.Strings(allowKeys)
	for _, k := range allowKeys {
		if _, ok := files[k]; !ok {
			t.Errorf("%s: allowlisted %s does not exist; delete its entry", name, k)
		}
	}
}

func TestNoBannedLegacyClasses(t *testing.T) {
	checkWithAllowlist(t, "banned classes", allowlistA, bannedClassHits)
}

func TestNoLegacyLayoutReferences(t *testing.T) {
	checkWithAllowlist(t, "legacy layout", allowlistB, legacyLayoutHits)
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
		{`Layout components.LayoutData`, false},
		{`@components.WorkspaceLayout(data)`, false},
	}
	for _, c := range cases {
		if got := len(legacyLayoutHits(c.src)) > 0; got != c.want {
			t.Errorf("legacyLayoutHits(%q) hit=%v, want %v", c.src, got, c.want)
		}
	}
}
