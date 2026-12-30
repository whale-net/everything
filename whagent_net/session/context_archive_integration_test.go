//go:build integration

// Cold context archive writer and transparent read hydration: verifies exact
// record identity across cache, hot Postgres, and cold S3 after hot trim.
package session_test

import (
	"testing"
)

func TestContextArchive_HydrationIdentity(t *testing.T) {
	t.Skip("scaffold skeleton")
}
