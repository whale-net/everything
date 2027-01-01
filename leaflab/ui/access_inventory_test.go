package main

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/libs/go/auth"
	"github.com/whale-net/everything/libs/go/grpcauth/grantflow"
	"github.com/whale-net/everything/libs/go/htmxauth"
)

// webAccessRule declares who a web UI route serves, from the access inventory
// (NFR 28336ebb, 7b8eb3b6). Group is "own", "account" or "unchanged".
type webAccessRule struct {
	Group  string
	Target string
}

// webAccessRules is keyed by the exact pattern passed to HandleFunc.
var webAccessRules = map[string]webAccessRule{
	"/health":                                                   {"unchanged", "health status, public"},
	"GET /api/v1/export":                                        {"account", "named, tokens-page or notebook credential (agent refused); readings as CSV/Parquet => OWN"},
	"/auth/login":                                               {"account", "public sign-in => unchanged"},
	"/auth/callback":                                            {"account", "public sign-in callback => unchanged"},
	"/auth/logout":                                              {"account", "public sign-out => unchanged"},
	"/":                                                         {"unchanged", "user, own name and links => unchanged"},
	"/boards":                                                   {"own", "user, every board with owner => OWN"},
	"/boards/{board_id}":                                        {"own", "user, any board => OWN"},
	"GET /sharing":                                              {"account", "ListShares: user, own board shares both directions => unchanged"},
	"POST /boards/{board_id}/share":                             {"account", "ShareBoard: board owner, web sign-in only (no CRED) => unchanged"},
	"POST /shares/{share_id}/withdraw":                          {"account", "EndBoardShare: share's board owner, web sign-in only (no CRED) => unchanged"},
	"POST /shares/{share_id}/remove":                            {"account", "EndBoardShare: share recipient, web sign-in only (no CRED) => unchanged"},
	"GET /boards/{board_id}/events":                             {"own", "user, live HTML for any board => owner only"},
	"GET /boards/{board_id}/dashboard":                          {"own", "user, any board => OWN"},
	"GET /boards/{board_id}/timeline":                           {"own", "user, any board => OWN"},
	"POST /enrolment-codes":                                     {"unchanged", "CreateEnrolmentCode: any user, incl. CRED => unchanged"},
	"POST /boards/{board_id}/repair-code":                       {"own", "CreateRepairCode: board owner, incl. CRED => unchanged"},
	"POST /boards/{board_id}/rename":                            {"own", "RenameBoard: board owner, incl. CRED => unchanged"},
	"POST /boards/{board_id}/release":                           {"own", "ReleaseBoard: board owner; no CRED => unchanged"},
	"POST /boards/{board_id}/firmware/approve":                  {"own", "ApproveRelease: board owner; no CRED => needs a firmware report from the current ownership"},
	"POST /boards/{board_id}/region":                            {"own", "SetBoardRegion: owner or admin, any location => owner only, own location"},
	"POST /boards/{board_id}/chips":                             {"own", "AddSensorChip: board owner, incl. CRED => unchanged"},
	"POST /sensors/{sensor_id}/rewire":                          {"own", "RewireChip: board owner, incl. CRED => unchanged"},
	"POST /sensors/{sensor_id}/rename":                          {"own", "RenameSensor: board owner, incl. CRED => unchanged"},
	"POST /sensors/{sensor_id}/retire":                          {"own", "RetireSensor: board owner, incl. CRED => unchanged"},
	"POST /sensors/{sensor_id}/place":                           {"own", "PlaceSensor: board owner, incl. CRED => own location only"},
	"/sensors/{sensor_id}/history":                              {"own", "GetSensorReadingHistory: any sensor => OWN"},
	"/sensors/{sensor_id}/history/data":                         {"own", "GetSensorReadingHistory: any sensor => OWN"},
	"/admin/boards":                                             {"unchanged", "admin, owned boards and users with emails; others 403 => unchanged"},
	"POST /admin/boards/{board_id}/reassign":                    {"unchanged", "ReassignBoardOwner: admin; no CRED => also clears the board name"},
	"POST /admin/boards/{board_id}/clear":                       {"unchanged", "ClearBoardOwner: admin; no CRED => unchanged"},
	"GET /admin/support":                                        {"unchanged", "admin, support access page; non-admin 404 => unchanged"},
	"POST /admin/support":                                       {"unchanged", "StartSupportAccess: admin; non-admin 404, no CRED => unchanged"},
	"POST /admin/support/{id}/end":                              {"unchanged", "EndSupportAccess: admin; non-admin 404, no CRED => unchanged"},
	"GET /support/{access_id}":                                  {"unchanged", "admin web sign-in, active support access; view-only target home; no CRED => unchanged"},
	"GET /support/{access_id}/boards":                           {"unchanged", "admin web sign-in, active support access; view-only target boards; no CRED => unchanged"},
	"GET /support/{access_id}/boards/{board_id}":                {"unchanged", "admin web sign-in, active support access; view-only target board detail; no CRED => unchanged"},
	"GET /support/{access_id}/boards/{board_id}/events":         {"unchanged", "admin web sign-in, active support access; view-only target live stream; no CRED => unchanged"},
	"GET /support/{access_id}/boards/{board_id}/dashboard":      {"unchanged", "admin web sign-in, active support access; view-only target board dashboard; no CRED => unchanged"},
	"GET /support/{access_id}/boards/{board_id}/timeline":       {"unchanged", "admin web sign-in, active support access; view-only target timeline; no CRED => unchanged"},
	"GET /support/{access_id}/sensors/{sensor_id}/history":      {"unchanged", "admin web sign-in, active support access; view-only target sensor history; no CRED => unchanged"},
	"GET /support/{access_id}/sensors/{sensor_id}/history/data": {"unchanged", "admin web sign-in, active support access; view-only target sensor history data; no CRED => unchanged"},
	"GET /support/{access_id}/regions":                          {"unchanged", "admin web sign-in, active support access; view-only target locations; no CRED => unchanged"},
	"GET /support/{access_id}/regions/{region_id}":              {"unchanged", "admin web sign-in, active support access; view-only target location; no CRED => unchanged"},
	"GET /support/{access_id}/regions/{region_id}/dashboard":    {"unchanged", "admin web sign-in, active support access; view-only target location dashboard; no CRED => unchanged"},
	"GET /support/{access_id}/dashboards/types":                 {"unchanged", "admin web sign-in, active support access; view-only target sensor type picker; no CRED => unchanged"},
	"GET /support/{access_id}/dashboards/types/{sensor_type}":   {"unchanged", "admin web sign-in, active support access; view-only target sensor type dashboard; no CRED => unchanged"},
	"/tokens":                  {"account", "user, own credentials => unchanged"},
	"POST /tokens":             {"account", "create token: signed-in user on own credentials => unchanged"},
	"POST /tokens/{id}/revoke": {"account", "revoke token: signed-in user on own credentials => unchanged"},
	"POST /tokens/{id}/change-access/withdraw": {"account", "withdraw change access: signed-in user on own credentials => unchanged"},
	"GET /agents":                              {"account", "user, own credentials => unchanged"},
	"POST /agents/{id}/revoke":                 {"account", "revoke agent: signed-in user on own credentials => unchanged"},
	"POST /agents/{id}/change-access/grant":    {"account", "grant change access: signed-in user on own credentials => unchanged"},
	"POST /agents/{id}/change-access/withdraw": {"account", "withdraw change access: signed-in user on own credentials => unchanged"},
	"GET /notebooks":                           {"account", "user, own credentials => unchanged"},
	"POST /notebooks":                          {"account", "create notebook credential: signed-in user on own credentials => unchanged"},
	"POST /notebooks/{id}/revoke":              {"account", "revoke notebook credential: signed-in user on own credentials => unchanged"},
	"GET /agents/consent/callback":             {"account", "agent consent callback, public sign-in protocol => unchanged"},
	"GET /support-trail":                       {"account", "user, own support trail only; web sign-in only; no CRED => unchanged"},
	"/settings":                                {"account", "user, own zone => unchanged"},
	"POST /settings/time-zone":                 {"account", "SetUserTimeZone: self; no CRED => unchanged"},
	"POST /settings/setup-agent-changes":       {"account", "SetSetupAgentChanges: self; no CRED => unchanged"},
	"/regions":                                 {"own", "user, every location and its sensors => OWN"},
	"/regions/{region_id}":                     {"own", "user, every location and its sensors => OWN"},
	"GET /regions/{region_id}/dashboard":       {"own", "user, every location and its sensors => OWN"},
	"POST /regions/create":                     {"own", "CreateRegion: any user, incl. CRED => under own only"},
	"POST /regions/{region_id}/rename":         {"own", "RenameRegion: owner or admin, incl. CRED => owner only, own parent"},
	"POST /regions/{region_id}/reparent":       {"own", "ReparentRegion: owner or admin, incl. CRED => owner only, own parent"},
	"GET /dashboards/types":                    {"own", "user, everyone's sensors => OWN"},
	"GET /dashboards/types/{sensor_type}":      {"own", "user, everyone's sensors => OWN"},
	"GET /flash":                               {"unchanged", "user, shared firmware => unchanged"},
	"GET /flash/assets/{name}":                 {"unchanged", "user, shared firmware => unchanged"},
	"GET /models/assets/{version}/{name}":      {"unchanged", "user, shared model assets => unchanged"},
	"GET /models":                              {"unchanged", "user, shared model catalogue => unchanged"},
	"GET /models/{id}":                         {"unchanged", "user, shared model catalogue => unchanged"},
	"GET /models/licences":                     {"unchanged", "user, shared third-party licence texts => unchanged"},
	"GET /flash/release":                       {"unchanged", "GetBrowserFlashRelease: ANY, shared => unchanged"},
	"GET /flash/part":                          {"unchanged", "GetBrowserFlashPart: ANY, shared => unchanged"},
	"GET /flash/board":                         {"own", "CheckBrowserFlashBoard: name only if own => minimal disclosure"},
	"GET /flash/checkin":                       {"own", "GetBrowserFlashCheckIn: own only => minimal disclosure"},
	"POST /flash/enrolment-code":               {"unchanged", "CreateEnrolmentCode: any user, incl. CRED => unchanged"},
	"GET /help/setup":                          {"account", "user, own setup help conversation => unchanged"},
	"POST /help/setup/messages":                {"account", "send: signed-in user's own conversation => unchanged"},
	"GET /help/setup/turn":                     {"account", "poll: signed-in user's own conversation => unchanged"},
	"GET /help/setup/changes/{id}":             {"own", "GetSetupChangeProposal: proposing user only; others 404 => OWN"},
	"POST /help/setup/changes/{id}/approve":    {"own", "ApproveSetupChange: proposing user only; others 404 => owner only"},
	"POST /help/setup/changes/{id}/decline":    {"own", "DeclineSetupChange: proposing user only; others 404 => owner only"},
	"/authorize":                               {"unchanged", "public sign-in protocol, no LeafLab data => unchanged"},
	"/token":                                   {"unchanged", "public sign-in protocol, no LeafLab data => unchanged"},
	"/register":                                {"unchanged", "public sign-in protocol, no LeafLab data => unchanged"},
	"GET /authorize":                           {"unchanged", "public sign-in protocol, no LeafLab data => unchanged"},
	"POST /authorize":                          {"unchanged", "public sign-in protocol, no LeafLab data => unchanged"},
	"POST /token":                              {"unchanged", "public sign-in protocol, no LeafLab data => unchanged"},
	"POST /register":                           {"unchanged", "public sign-in protocol, no LeafLab data => unchanged"},
	"/.well-known/oauth-protected-resource":    {"unchanged", "public discovery document => unchanged"},
	"/.well-known/oauth-authorization-server":  {"unchanged", "public discovery document => unchanged"},
}

// routePatternRecorder is a routeRegistrar that records each pattern.
type routePatternRecorder struct {
	patterns []string
}

func (r *routePatternRecorder) Handle(pattern string, _ http.Handler) {
	r.patterns = append(r.patterns, pattern)
}

func (r *routePatternRecorder) HandleFunc(pattern string, _ func(http.ResponseWriter, *http.Request)) {
	r.patterns = append(r.patterns, pattern)
}

// inventoryCredentialStub satisfies auth.CredentialStore without a database;
// NewProvider only needs a non-nil store, and Mount never calls it.
type inventoryCredentialStub struct{}

func (inventoryCredentialStub) Mint(context.Context, string) (string, auth.Credential, error) {
	return "", auth.Credential{}, errors.New("access inventory stub: Mint not used")
}

func (inventoryCredentialStub) Verify(context.Context, string) (string, auth.Credential, error) {
	return "", auth.Credential{}, errors.New("access inventory stub: Verify not used")
}

func (inventoryCredentialStub) Revoke(context.Context, uuid.UUID, string) error { return nil }

func (inventoryCredentialStub) List(context.Context, string) ([]auth.Credential, error) {
	return nil, nil
}

// inventoryMCPProvider builds the real MCP auth provider, which registers the
// OAuth2 endpoints and metadata routes in Mount, without a live Postgres.
func inventoryMCPProvider(t *testing.T) *auth.Provider {
	t.Helper()
	p, err := auth.NewProvider(auth.ProviderConfig{
		Issuer:       "https://leaflab.example.test",
		Resource:     "https://leaflab.example.test/mcp",
		ResourceName: "LeafLab MCP",
		SignInURL:    "/auth/login",
		Resolver: auth.CallerResolverFunc(func(*http.Request) (string, bool) {
			return "", false
		}),
		Credentials: inventoryCredentialStub{},
	})
	require.NoError(t, err)
	return p
}

// accessInventoryApp builds an App with an authenticator, enough for setupRoutes.
func accessInventoryApp(t *testing.T) *App {
	t.Helper()
	auth, err := htmxauth.NewAuthenticator(context.Background(), htmxauth.Config{
		Mode: htmxauth.AuthModeNone, SessionSecret: "access-inventory-test-secret", SessionName: "leaflab-ui-access-inventory",
	})
	require.NoError(t, err)
	return &App{config: &Config{AuthMode: "none"}, auth: auth}
}

func TestAccessInventory_EveryRouteDeclared(t *testing.T) {
	registered := map[string]bool{}
	configs := map[string]func(*App){
		"grant consent configured": func(a *App) {
			a.grantConsent = &grantflow.Consent{CallbackPath: "/agents/consent/callback"}
			a.mcpProvider = inventoryMCPProvider(t)
		},
		"grant consent not configured": func(a *App) {
			a.mcpProvider = inventoryMCPProvider(t)
		},
		"grants unavailable": func(a *App) { a.grantsUnavailable = true },
	}
	for name, configure := range configs {
		app := accessInventoryApp(t)
		configure(app)
		rec := &routePatternRecorder{}
		app.setupRoutes(rec)
		for _, p := range rec.patterns {
			registered[p] = true
		}
		t.Logf("%s: %d routes recorded", name, len(rec.patterns))
	}

	for p := range registered {
		if _, ok := webAccessRules[p]; !ok {
			t.Errorf("route %q has no access rule in webAccessRules", p)
		}
	}
	for p := range webAccessRules {
		if !registered[p] {
			t.Errorf("access rule %q matches no registered route", p)
		}
	}
}
