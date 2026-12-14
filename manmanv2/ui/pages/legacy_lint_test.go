package pages_lint_test

import "testing"

// templDirs are the operator UI template directories this lint scans,
// relative to the test's runfiles working directory (manmanv2/ui/pages).
var templDirs = []string{".", "../components"}

func TestNoBannedLegacyClasses(t *testing.T) {
	// Implemented in a later phase.
}

func TestNoLegacyLayoutReferences(t *testing.T) {
	// Implemented in a later phase.
}
