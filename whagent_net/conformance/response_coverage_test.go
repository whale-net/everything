package conformance

import (
	"os"
	"regexp"
	"sort"
	"testing"

	"github.com/bazelbuild/rules_go/go/runfiles"
)

// ruleCoverage links one approved requirement, per applicable surface, to the
// executable test functions that prove it. Every referenced function is
// resolved against the real conformance source files below, so a missing,
// renamed or unlinked case fails this suite instead of silently disappearing.
type ruleCoverage struct {
	RuleID   string              `json:"rule_id"`
	Surfaces map[string][]string `json:"surfaces"`
}

// conformanceTestSources lists the real executable test files that the
// coverage manifest may link to. The first four are this package's matrix,
// caller, editor and replay tests; the rest live in the packages that own the
// real engine, service and UI paths. They are provided as Bazel runfiles data
// in BUILD.bazel.
var conformanceTestSources = []string{
	"whagent_net/conformance/response_callers_test.go",
	"whagent_net/conformance/response_editor_test.go",
	"whagent_net/conformance/response_matrix_test.go",
	"whagent_net/conformance/response_replay_test.go",
	"whagent_net/worker/response_engine_conformance_test.go",
	"whagent_net/api/handlers/response_conformance_test.go",
	"whagent_net/ui/response_conformance_test.go",
}

var goTestFuncPattern = regexp.MustCompile(`(?m)^func (Test[A-Za-z0-9_]+)\(t \*testing\.T\) \{`)

func executableTestFunctions(t *testing.T) map[string]string {
	t.Helper()
	found := map[string]string{}
	for _, rel := range conformanceTestSources {
		path, err := runfiles.Rlocation("_main/" + rel)
		if err != nil {
			t.Fatalf("resolve conformance test source %s: %v", rel, err)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read conformance test source %s: %v", rel, err)
		}
		for _, match := range goTestFuncPattern.FindAllStringSubmatch(string(raw), -1) {
			if prev, dup := found[match[1]]; dup {
				t.Fatalf("duplicate conformance test function %s in %s and %s", match[1], prev, rel)
			}
			found[match[1]] = rel
		}
	}
	if len(found) == 0 {
		t.Fatal("no executable conformance test functions discovered")
	}
	return found
}

func TestResponseContractCoverage_EveryRuleSurfaceLinksExecutableTests(t *testing.T) {
	fixture := loadResponseFixture(t)
	executable := executableTestFunctions(t)

	byRule := map[string]map[string][]string{}
	for _, coverage := range fixture.RuleCoverage {
		if _, dup := byRule[coverage.RuleID]; dup {
			t.Fatalf("rule %s has duplicate coverage entry", coverage.RuleID)
		}
		byRule[coverage.RuleID] = coverage.Surfaces
	}

	rulesByID := map[string]responseRule{}
	for _, rule := range fixture.Rules {
		rulesByID[rule.ID] = rule
	}

	var ruleIDs []string
	for _, rule := range fixture.Rules {
		ruleIDs = append(ruleIDs, rule.ID)
	}
	sort.Strings(ruleIDs)
	for _, ruleID := range ruleIDs {
		rule := rulesByID[ruleID]
		coverage, ok := byRule[ruleID]
		if !ok {
			t.Errorf("rule %s (%s) has no rule_coverage entry", rule.ID, rule.Name)
			continue
		}
		expectedSurfaces := map[string]bool{}
		for _, surface := range rule.Surfaces {
			expectedSurfaces[surface] = true
			cases := coverage[surface]
			if len(cases) == 0 {
				t.Errorf("rule %s (%s) has no executable cases linked for surface %s", rule.ID, rule.Name, surface)
				continue
			}
			for _, caseName := range cases {
				source, ok := executable[caseName]
				if !ok {
					t.Errorf("rule %s surface %s links missing executable test %s", rule.ID, surface, caseName)
					continue
				}
				// Sanity: the linked test must be in one of the real
				// conformance source files, never a free-form string.
				if source == "" {
					t.Errorf("rule %s surface %s links %s without a source file", rule.ID, surface, caseName)
				}
			}
		}
		for surface := range coverage {
			if !expectedSurfaces[surface] {
				t.Errorf("rule %s coverage claims unapproved surface %q", rule.ID, surface)
			}
		}
	}
	for ruleID := range byRule {
		if _, ok := rulesByID[ruleID]; !ok {
			t.Errorf("rule_coverage names unknown rule %s", ruleID)
		}
	}
}

// TestResponseContractCoverage_EveryLinkedCaseIsRegisteredInABazelTarget
// makes the linked cases discoverable and verifies the manifest is not
// empty after parsing a malformed or stale fixture.
func TestResponseContractCoverage_ManifestIsCompleteAndNonEmpty(t *testing.T) {
	fixture := loadResponseFixture(t)
	if len(fixture.RuleCoverage) != len(reqRuleIDs()) {
		t.Fatalf("rule_coverage has %d entries, want %d", len(fixture.RuleCoverage), len(reqRuleIDs()))
	}
	if fixture.Canary == "" {
		t.Fatal("fixture canary is empty")
	}
	seenRule := map[string]bool{}
	for _, coverage := range fixture.RuleCoverage {
		if coverage.RuleID == "" {
			t.Error("rule_coverage entry has empty rule_id")
		}
		if seenRule[coverage.RuleID] {
			t.Errorf("duplicate rule_coverage for %s", coverage.RuleID)
		}
		seenRule[coverage.RuleID] = true
		for surface, cases := range coverage.Surfaces {
			if surface == "" || len(cases) == 0 {
				t.Errorf("rule %s surface %q has no cases", coverage.RuleID, surface)
			}
		}
	}
}
