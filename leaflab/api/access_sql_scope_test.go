package main

// No API, web UI or agent surface filters shared content for itself: access
// grants are read only by the one access rule in access.go, with share
// management and ownership history maintenance as the two administrative
// exceptions. A surface that learns to query board_share or
// board_owner_history directly fails this test.

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var grantTableSQL = regexp.MustCompile(`(?i)\b(from|join|into|update)\s+(board_(share|owner_history)|household_(share|membership|invitation))\b`)

// grantSQLExempt are the only API files allowed to name the grant tables in
// SQL: the rule itself, sharing management, ownership history writes and
// household membership management.
var grantSQLExempt = map[string]bool{
	"access.go":     true,
	"household.go":  true,
	"sharing.go":    true,
	"repository.go": true,
}

func stripGoComments(src string) string {
	block := regexp.MustCompile(`(?s)/\*.*?\*/`)
	line := regexp.MustCompile(`(?m)//.*$`)
	return line.ReplaceAllString(block.ReplaceAllString(src, ""), "")
}

func TestAccessScope_NoSurfaceFiltersForItself(t *testing.T) {
	// API non-test sources: only the exempt files may query the grant tables.
	apiFiles, err := filepath.Glob("*.go")
	require.NoError(t, err)
	require.NotEmpty(t, apiFiles, "api Go sources not found in runfiles")
	for _, f := range apiFiles {
		if strings.HasSuffix(f, "_test.go") || grantSQLExempt[f] {
			continue
		}
		src, err := os.ReadFile(f)
		require.NoError(t, err)
		assert.Falsef(t, grantTableSQL.MatchString(stripGoComments(string(src))),
			"API surface %s queries a grant table instead of using the access rule", f)
	}

	// UI and MCP surfaces have no board SQL at all; they forward the caller's
	// credential and use the API's answer.
	for _, glob := range []string{"../ui/*.go", "../mcp/*.go"} {
		files, err := filepath.Glob(glob)
		require.NoError(t, err)
		require.NotEmptyf(t, files, "sources for %s not found in runfiles", glob)
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			src, err := os.ReadFile(f)
			require.NoError(t, err)
			body := stripGoComments(string(src))
			for _, table := range []string{"board_share", "board_owner_history", "sensor_retirement_history", "household_share", "household_membership", "household_invitation"} {
				re := regexp.MustCompile(`(?i)\b(from|join|into|update)\s+` + table + `\b`)
				assert.Falsef(t, re.MatchString(body),
					"surface %s filters on %s instead of using the access rule", f, table)
			}
		}
	}
}
