package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/leaflab/apitoken"
)

// uiConfigurationRoutes are the web UI's board, sensor and location
// configuration actions, each with the RPC that does the same through the API.
var uiConfigurationRoutes = map[string]string{
	"POST /enrolment-codes":               "CreateEnrolmentCode",
	"POST /flash/enrolment-code":          "CreateEnrolmentCode",
	"POST /boards/{board_id}/repair-code": "CreateRepairCode",
	"POST /boards/{board_id}/rename":      "RenameBoard",
	"POST /boards/{board_id}/region":      "SetBoardRegion",
	"POST /boards/{board_id}/chips":       "AddSensorChip",
	"POST /sensors/{sensor_id}/rewire":    "RewireChip",
	"POST /sensors/{sensor_id}/rename":    "RenameSensor",
	"POST /sensors/{sensor_id}/place":     "PlaceSensor",
	"POST /sensors/{sensor_id}/retire":    "RetireSensor",
	"POST /regions/create":                "CreateRegion",
	"POST /regions/{region_id}/rename":    "RenameRegion",
	"POST /regions/{region_id}/reparent":  "ReparentRegion",
}

// uiExcludedRoutes change something the API deliberately keeps from
// credentials, or nothing about a board, sensor or location.
var uiExcludedRoutes = map[string]string{
	"POST /boards/{board_id}/release":          "clears the board's owner",
	"POST /admin/boards/{board_id}/reassign":   "reassigns a board's owner",
	"POST /admin/boards/{board_id}/clear":      "clears a board's owner",
	"POST /boards/{board_id}/firmware/approve": "approves firmware",
	"POST /tokens":                                        "credential management",
	"POST /tokens/{id}/revoke":                            "credential management",
	"POST /tokens/{id}/change-access/withdraw":            "credential management",
	"POST /agents/{id}/revoke":                            "credential management",
	"POST /agents/{id}/change-access/grant":               "credential management",
	"POST /agents/{id}/change-access/withdraw":            "credential management",
	"POST /notebooks":                                     "credential management",
	"POST /notebooks/{id}/revoke":                         "credential management",
	"POST /settings/time-zone":                            "a user preference",
	"POST /help/setup/messages":                           "setup help conversation message",
	"POST /help/setup/changes/{id}/approve":               "user approval of a setup agent proposal",
	"POST /help/setup/changes/{id}/decline":               "user declining a setup agent proposal",
	"POST /settings/setup-agent-changes":                  "a user preference",
	"POST /boards/{board_id}/share":                       "board share management (web sign-in only)",
	"POST /shares/{share_id}/withdraw":                    "board share management (web sign-in only)",
	"POST /shares/{share_id}/remove":                      "board share management (web sign-in only)",
	"POST /boards/{board_id}/share/household":             "household share management (web sign-in only)",
	"POST /regions/{region_id}/share/household":           "household share management (web sign-in only)",
	"POST /household-shares/{share_id}/withdraw":          "household share management (web sign-in only)",
	"POST /household/create":                              "household management (web sign-in only)",
	"POST /household/invitations":                         "household management (web sign-in only)",
	"POST /household/invitations/{invitation_id}/accept":  "household management (web sign-in only)",
	"POST /household/invitations/{invitation_id}/decline": "household management (web sign-in only)",
	"POST /household/invitations/{invitation_id}/cancel":  "household management (web sign-in only)",
	"POST /household/members/{user_id}/remove":            "household management (web sign-in only)",
	"POST /household/leave":                               "household management (web sign-in only)",
	"POST /admin/support":                                 "support access management (web sign-in only)",
	"POST /admin/support/{id}/end":                        "support access management (web sign-in only)",
}

// uiExcludedRPCs are the changing RPCs the UI calls that no credential may
// use, or that configure no board, sensor or location.
var uiExcludedRPCs = map[string]string{
	"ReleaseBoard":           "clears the board's owner",
	"ReassignBoardOwner":     "reassigns a board's owner",
	"ClearBoardOwner":        "clears a board's owner",
	"ApproveRelease":         "approves firmware",
	"SetUserTimeZone":        "a user preference",
	"SetSetupAgentChanges":   "a user preference",
	"ApproveSetupChange":     "user approval control for setup agent proposals",
	"DeclineSetupChange":     "user declining setup agent proposals",
	"ShareBoard":             "web sign-in only share management (refused to credentials)",
	"EndBoardShare":          "web sign-in only share management (refused to credentials)",
	"ShareWithHousehold":     "web sign-in only household share management (refused to credentials)",
	"EndHouseholdShare":      "web sign-in only household share management (refused to credentials)",
	"CreateHousehold":        "web sign-in only household management (refused to credentials)",
	"InviteToHousehold":      "web sign-in only household management (refused to credentials)",
	"RespondToInvitation":    "web sign-in only household management (refused to credentials)",
	"RemoveMember":           "web sign-in only household management (refused to credentials)",
	"CancelInvitation":       "web sign-in only household management (refused to credentials)",
	"LeaveHousehold":         "web sign-in only household management (refused to credentials)",
	"MarkSupportTrailOpened": "web sign-in only support trail visit mark (refused to credentials)",
	"StartSupportAccess":     "web sign-in only support access (refused to credentials)",
	"EndSupportAccess":       "web sign-in only support access (refused to credentials)",
}

// uiPageRoutes are registered without a method and change no configuration.
var uiPageRoutes = map[string]bool{
	"/health": true, "/auth/login": true, "/auth/callback": true, "/auth/logout": true,
	"/": true, "/boards": true, "/boards/{board_id}": true,
	"/sensors/{sensor_id}/history": true, "/sensors/{sensor_id}/history/data": true,
	"/admin/boards": true, "/tokens": true, "/settings": true,
	"/regions": true, "/regions/{region_id}": true,
	"/authorize": true, "/token": true, "/register": true,
}

// uiSources returns the web UI's non-test Go files, concatenated.
func uiSources(t *testing.T) string {
	t.Helper()
	files, err := filepath.Glob("../ui/*.go")
	require.NoError(t, err)
	var b strings.Builder
	for _, f := range files {
		src, err := os.ReadFile(f)
		require.NoError(t, err)
		b.Write(src)
	}
	require.NotEmpty(t, b.String(), "web UI sources not found")
	return b.String()
}

func assertCredentialCallable(t *testing.T, rpc, what string) {
	t.Helper()
	method := credentialPolicyPrefix + rpc
	assert.True(t, apitoken.CredentialWrites[method] && apiTokenMethods[method],
		"%s: the API has no %s an API token may call", what, rpc)
}

// Every UI route that can change something is either a configuration action
// with an API equivalent or an explicit exclusion.
func TestUIParity_EveryUIActionHasAnAPIEquivalent(t *testing.T) {
	routes := regexp.MustCompile(`\.HandleFunc\("([^"]+)"`).FindAllStringSubmatch(uiSources(t), -1)
	require.NotEmpty(t, routes)

	seen := map[string]bool{}
	for _, m := range routes {
		route := m[1]
		seen[route] = true
		rpc, configures := uiConfigurationRoutes[route]
		switch {
		case configures:
			assertCredentialCallable(t, rpc, route)
		case uiExcludedRoutes[route] != "", uiPageRoutes[route], strings.HasPrefix(route, "GET "):
		default:
			t.Errorf("UI route %q is unclassified: give it an API equivalent or exclude it", route)
		}
	}
	for route := range uiConfigurationRoutes {
		assert.True(t, seen[route], "UI route %q no longer exists", route)
	}
}

// The same, seen from the RPCs: a change the UI starts making through an
// existing route is caught here.
func TestUIParity_EveryChangingRPCTheUICalls(t *testing.T) {
	calls := regexp.MustCompile(`\.api\.([A-Z][A-Za-z]*)\(ctx, `).FindAllStringSubmatch(uiSources(t), -1)
	require.NotEmpty(t, calls)

	writes := 0
	for _, m := range calls {
		if !isWriteMethod(credentialPolicyPrefix+m[1]) || uiExcludedRPCs[m[1]] != "" {
			continue
		}
		writes++
		assertCredentialCallable(t, m[1], "UI call")
	}
	configurationRPCs := map[string]bool{}
	for _, rpc := range uiConfigurationRoutes {
		configurationRPCs[rpc] = true
	}
	assert.GreaterOrEqual(t, writes, len(configurationRPCs), "UI client calls were not all found")
}
