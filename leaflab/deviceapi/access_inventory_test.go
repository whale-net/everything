package main

import (
	"net/http"
	"sort"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// accessRouteRecorder records the patterns registerRoutes declares.
type accessRouteRecorder struct{ patterns []string }

func (r *accessRouteRecorder) HandleFunc(pattern string, _ func(http.ResponseWriter, *http.Request)) {
	r.patterns = append(r.patterns, pattern)
}

// deviceAccessInventory declares who may reach each device-facing route
// (NFR 00220133 device-side changes and NFR 54209eca agent and non-user paths).
// None of these routes uses a user sign-in.
var deviceAccessInventory = map[string]string{
	"POST /v1/enrol":              "one-time enrolment code holder; claims unowned or own boards only",
	"POST /v1/token":              "board's current or pending credential; returns only that board's broker login and offer",
	"POST /v1/credential/replace": "board's current credential; stores a pending replacement",
	"GET /.well-known/jwks.json":  "public signing keys",
	"GET /healthz":                "public health check",
}

// Not reachable as device routes, so not in the route table; the inventory
// records them for review: firmware upload and download links (any holder
// until expiry), the message broker (each board its own topics, LeafLab
// services all topics, shared login operator-held), reading ingest and the
// database upgrade job (no user-facing read), the release job (release
// identity only), direct database access and service logs (operators only),
// and export audit records (no read route).

func TestDeviceRoutesMatchAccessInventory(t *testing.T) {
	rec := &accessRouteRecorder{}
	NewServer(nil, nil, TokenConfig{}).registerRoutes(rec)

	registered := map[string]int{}
	for _, p := range rec.patterns {
		registered[p]++
	}
	var undeclared, missing []string
	for p := range registered {
		if _, ok := deviceAccessInventory[p]; !ok {
			undeclared = append(undeclared, p)
		}
	}
	for p := range deviceAccessInventory {
		if registered[p] == 0 {
			missing = append(missing, p)
		}
	}
	sort.Strings(undeclared)
	sort.Strings(missing)
	assert.Empty(t, undeclared, "device routes with no access rule")
	assert.Empty(t, missing, "access rules for routes that are not registered")
	for p, n := range registered {
		assert.Equal(t, 1, n, "route %s registered more than once", p)
	}
}

func TestDeviceAccessInventoryRulesAreStated(t *testing.T) {
	require.NotEmpty(t, deviceAccessInventory)
	for p, rule := range deviceAccessInventory {
		assert.NotEmpty(t, rule, "route %s has no rule text", p)
	}
}
