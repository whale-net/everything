//go:build integration

// End-to-end URL-bound sign-in over real Postgres: the real krill/ui provider
// and krill/mcp handler, and the API's auth middleware. Runs as
// //krill/ui:mcp_url_sign_in_integration_test (needs Docker).
package main

import "testing"

// TestItURLBoundSignInScaffold is a placeholder until the Testing lane.
func TestItURLBoundSignInScaffold(t *testing.T) {
	t.Skip("scaffold: end-to-end URL-bound sign-in test is written in the Testing lane")
}
