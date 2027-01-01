package main

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/libs/go/auth"
	"github.com/whale-net/everything/libs/go/grpcauth/grantflow"
	"github.com/whale-net/everything/libs/go/htmxauth"
)

// webSharedRule declares how one web UI route treats content another owner
// has shared with the caller. Every route must name one so a route cannot be
// added with no declared shared-content rule.
type webSharedRule string

const (
	webSharedBoardRead   webSharedRule = "active friend sees the view-limited shared board naming its owner; former grantee and unrelated get NotFound"
	webSharedBoardStream webSharedRule = "active friend streams the view-limited shared board; ended access closes the stream"
	webSharedBoardWrite  webSharedRule = "shared content adds no change right; friend, former grantee and unrelated cannot change another owner's item"
	webSharedShares      webSharedRule = "caller's own share records both directions; active friend sees shares with them"
	webSharedExportOptIn webSharedRule = "own-only default with X-Export-Shared-Left-Out; include-shared or a named item adds view-limited shared rows naming the owner"
	webSharedCallerOwn   webSharedRule = "caller's own account or resource only; shared grants add nothing"
	webSharedPublic      webSharedRule = "public or shared catalog; every caller sees the same"
	webSharedAdmin       webSharedRule = "admin only; shared grants add nothing"
	webSharedOwnerOnly   webSharedRule = "owner only; shared grants add nothing"
)

// webAccessRule declares who a web UI route serves, from the access inventory
// (NFR 28336ebb, 7b8eb3b6). Group is "own", "account" or "unchanged"; Shared
// is the declared rule for shared content.
type webAccessRule struct {
	Group  string
	Target string
	Shared webSharedRule
}

// webAccessRules is keyed by the exact pattern passed to HandleFunc.
var webAccessRules = map[string]webAccessRule{
	"/health":                                                   {"unchanged", "health status, public", webSharedPublic},
	"GET /api/v1/export":                                        {"account", "named, tokens-page or notebook credential (agent refused); readings as CSV/Parquet => OWN", webSharedExportOptIn},
	"/auth/login":                                               {"account", "public sign-in => unchanged", webSharedPublic},
	"/auth/callback":                                            {"account", "public sign-in callback => unchanged", webSharedPublic},
	"/auth/logout":                                              {"account", "public sign-out => unchanged", webSharedPublic},
	"/":                                                         {"unchanged", "user, own name and links => unchanged", webSharedBoardRead},
	"/boards":                                                   {"own", "user, every board with owner => OWN", webSharedBoardRead},
	"/boards/{board_id}":                                        {"own", "user, any board => OWN", webSharedBoardRead},
	"GET /sharing":                                              {"account", "ListShares: user, own board shares both directions => unchanged", webSharedShares},
	"POST /boards/{board_id}/share":                             {"account", "ShareBoard: board owner, web sign-in only (no CRED) => unchanged", webSharedShares},
	"POST /shares/{share_id}/withdraw":                          {"account", "EndBoardShare: share's board owner, web sign-in only (no CRED) => unchanged", webSharedShares},
	"POST /shares/{share_id}/remove":                            {"account", "EndBoardShare: share recipient, web sign-in only (no CRED) => unchanged", webSharedShares},
	"GET /boards/{board_id}/events":                             {"own", "user, live HTML for any board => owner only", webSharedBoardStream},
	"GET /boards/{board_id}/dashboard":                          {"own", "user, any board => OWN", webSharedBoardRead},
	"GET /boards/{board_id}/timeline":                           {"own", "user, any board => OWN", webSharedBoardRead},
	"POST /enrolment-codes":                                     {"unchanged", "CreateEnrolmentCode: any user, incl. CRED => unchanged", webSharedCallerOwn},
	"POST /boards/{board_id}/repair-code":                       {"own", "CreateRepairCode: board owner, incl. CRED => unchanged", webSharedBoardWrite},
	"POST /boards/{board_id}/rename":                            {"own", "RenameBoard: board owner, incl. CRED => unchanged", webSharedBoardWrite},
	"POST /boards/{board_id}/release":                           {"own", "ReleaseBoard: board owner; no CRED => unchanged", webSharedBoardWrite},
	"POST /boards/{board_id}/firmware/approve":                  {"own", "ApproveRelease: board owner; no CRED => needs a firmware report from the current ownership", webSharedBoardWrite},
	"POST /boards/{board_id}/region":                            {"own", "SetBoardRegion: owner or admin, any location => owner only, own location", webSharedBoardWrite},
	"POST /boards/{board_id}/chips":                             {"own", "AddSensorChip: board owner, incl. CRED => unchanged", webSharedBoardWrite},
	"POST /sensors/{sensor_id}/rewire":                          {"own", "RewireChip: board owner, incl. CRED => unchanged", webSharedBoardWrite},
	"POST /sensors/{sensor_id}/rename":                          {"own", "RenameSensor: board owner, incl. CRED => unchanged", webSharedBoardWrite},
	"POST /sensors/{sensor_id}/retire":                          {"own", "RetireSensor: board owner, incl. CRED => unchanged", webSharedBoardWrite},
	"POST /sensors/{sensor_id}/place":                           {"own", "PlaceSensor: board owner, incl. CRED => own location only", webSharedBoardWrite},
	"/sensors/{sensor_id}/history":                              {"own", "GetSensorReadingHistory: any sensor => OWN", webSharedBoardRead},
	"/sensors/{sensor_id}/history/data":                         {"own", "GetSensorReadingHistory: any sensor => OWN", webSharedBoardRead},
	"/admin/boards":                                             {"unchanged", "admin, owned boards and users with emails; others 403 => unchanged", webSharedAdmin},
	"POST /admin/boards/{board_id}/reassign":                    {"unchanged", "ReassignBoardOwner: admin; no CRED => also clears the board name", webSharedAdmin},
	"POST /admin/boards/{board_id}/clear":                       {"unchanged", "ClearBoardOwner: admin; no CRED => unchanged", webSharedAdmin},
	"GET /admin/support":                                        {"unchanged", "admin, support access page; non-admin 404 => unchanged", webSharedAdmin},
	"POST /admin/support":                                       {"unchanged", "StartSupportAccess: admin; non-admin 404, no CRED => unchanged", webSharedAdmin},
	"POST /admin/support/{id}/end":                              {"unchanged", "EndSupportAccess: admin; non-admin 404, no CRED => unchanged", webSharedAdmin},
	"GET /support/{access_id}":                                  {"unchanged", "admin web sign-in, active support access; view-only target home; no CRED => unchanged", webSharedAdmin},
	"GET /support/{access_id}/boards":                           {"unchanged", "admin web sign-in, active support access; view-only target boards; no CRED => unchanged", webSharedAdmin},
	"GET /support/{access_id}/boards/{board_id}":                {"unchanged", "admin web sign-in, active support access; view-only target board detail; no CRED => unchanged", webSharedAdmin},
	"GET /support/{access_id}/boards/{board_id}/events":         {"unchanged", "admin web sign-in, active support access; view-only target live stream; no CRED => unchanged", webSharedAdmin},
	"GET /support/{access_id}/boards/{board_id}/dashboard":      {"unchanged", "admin web sign-in, active support access; view-only target board dashboard; no CRED => unchanged", webSharedAdmin},
	"GET /support/{access_id}/boards/{board_id}/timeline":       {"unchanged", "admin web sign-in, active support access; view-only target timeline; no CRED => unchanged", webSharedAdmin},
	"GET /support/{access_id}/sensors/{sensor_id}/history":      {"unchanged", "admin web sign-in, active support access; view-only target sensor history; no CRED => unchanged", webSharedAdmin},
	"GET /support/{access_id}/sensors/{sensor_id}/history/data": {"unchanged", "admin web sign-in, active support access; view-only target sensor history data; no CRED => unchanged", webSharedAdmin},
	"GET /support/{access_id}/regions":                          {"unchanged", "admin web sign-in, active support access; view-only target locations; no CRED => unchanged", webSharedAdmin},
	"GET /support/{access_id}/regions/{region_id}":              {"unchanged", "admin web sign-in, active support access; view-only target location; no CRED => unchanged", webSharedAdmin},
	"GET /support/{access_id}/regions/{region_id}/dashboard":    {"unchanged", "admin web sign-in, active support access; view-only target location dashboard; no CRED => unchanged", webSharedAdmin},
	"GET /support/{access_id}/dashboards/types":                 {"unchanged", "admin web sign-in, active support access; view-only target sensor type picker; no CRED => unchanged", webSharedAdmin},
	"GET /support/{access_id}/dashboards/types/{sensor_type}":   {"unchanged", "admin web sign-in, active support access; view-only target sensor type dashboard; no CRED => unchanged", webSharedAdmin},
	"/tokens":                  {"account", "user, own credentials => unchanged", webSharedCallerOwn},
	"POST /tokens":             {"account", "create token: signed-in user on own credentials => unchanged", webSharedCallerOwn},
	"POST /tokens/{id}/revoke": {"account", "revoke token: signed-in user on own credentials => unchanged", webSharedCallerOwn},
	"POST /tokens/{id}/change-access/withdraw": {"account", "withdraw change access: signed-in user on own credentials => unchanged", webSharedCallerOwn},
	"GET /agents":                              {"account", "user, own credentials => unchanged", webSharedCallerOwn},
	"POST /agents/{id}/revoke":                 {"account", "revoke agent: signed-in user on own credentials => unchanged", webSharedCallerOwn},
	"POST /agents/{id}/change-access/grant":    {"account", "grant change access: signed-in user on own credentials => unchanged", webSharedCallerOwn},
	"POST /agents/{id}/change-access/withdraw": {"account", "withdraw change access: signed-in user on own credentials => unchanged", webSharedCallerOwn},
	"GET /notebooks":                           {"account", "user, own credentials => unchanged", webSharedCallerOwn},
	"POST /notebooks":                          {"account", "create notebook credential: signed-in user on own credentials => unchanged", webSharedCallerOwn},
	"POST /notebooks/{id}/revoke":              {"account", "revoke notebook credential: signed-in user on own credentials => unchanged", webSharedCallerOwn},
	"GET /agents/consent/callback":             {"account", "agent consent callback, public sign-in protocol => unchanged", webSharedPublic},
	"GET /support-trail":                       {"account", "user, own support trail only; web sign-in only; no CRED => unchanged", webSharedCallerOwn},
	"/settings":                                {"account", "user, own zone => unchanged", webSharedCallerOwn},
	"POST /settings/time-zone":                 {"account", "SetUserTimeZone: self; no CRED => unchanged", webSharedCallerOwn},
	"POST /settings/setup-agent-changes":       {"account", "SetSetupAgentChanges: self; no CRED => unchanged", webSharedCallerOwn},
	"/regions":                                 {"own", "user, every location and its sensors => OWN", webSharedOwnerOnly},
	"/regions/{region_id}":                     {"own", "user, every location and its sensors => OWN", webSharedOwnerOnly},
	"GET /regions/{region_id}/dashboard":       {"own", "user, every location and its sensors => OWN", webSharedOwnerOnly},
	"POST /regions/create":                     {"own", "CreateRegion: any user, incl. CRED => under own only", webSharedCallerOwn},
	"POST /regions/{region_id}/rename":         {"own", "RenameRegion: owner or admin, incl. CRED => owner only, own parent", webSharedOwnerOnly},
	"POST /regions/{region_id}/reparent":       {"own", "ReparentRegion: owner or admin, incl. CRED => owner only, own parent", webSharedOwnerOnly},
	"GET /dashboards/types":                    {"own", "user, everyone's sensors => OWN", webSharedBoardRead},
	"GET /dashboards/types/{sensor_type}":      {"own", "user, everyone's sensors => OWN", webSharedBoardRead},
	"GET /flash":                               {"unchanged", "user, shared firmware => unchanged", webSharedPublic},
	"GET /flash/assets/{name}":                 {"unchanged", "user, shared firmware => unchanged", webSharedPublic},
	"GET /models/assets/{version}/{name}":      {"unchanged", "user, shared model assets => unchanged", webSharedPublic},
	"GET /models":                              {"unchanged", "user, shared model catalogue => unchanged", webSharedPublic},
	"GET /models/{id}":                         {"unchanged", "user, shared model catalogue => unchanged", webSharedPublic},
	"GET /models/licences":                     {"unchanged", "user, shared third-party licence texts => unchanged", webSharedPublic},
	"GET /flash/release":                       {"unchanged", "GetBrowserFlashRelease: ANY, shared => unchanged", webSharedPublic},
	"GET /flash/part":                          {"unchanged", "GetBrowserFlashPart: ANY, shared => unchanged", webSharedPublic},
	"GET /flash/board":                         {"own", "CheckBrowserFlashBoard: name only if own => minimal disclosure", webSharedOwnerOnly},
	"GET /flash/checkin":                       {"own", "GetBrowserFlashCheckIn: own only => minimal disclosure", webSharedOwnerOnly},
	"POST /flash/enrolment-code":               {"unchanged", "CreateEnrolmentCode: any user, incl. CRED => unchanged", webSharedCallerOwn},
	"GET /help/setup":                          {"account", "user, own setup help conversation => unchanged", webSharedCallerOwn},
	"POST /help/setup/messages":                {"account", "send: signed-in user's own conversation => unchanged", webSharedCallerOwn},
	"GET /help/setup/turn":                     {"account", "poll: signed-in user's own conversation => unchanged", webSharedCallerOwn},
	"GET /help/setup/changes/{id}":             {"own", "GetSetupChangeProposal: proposing user only; others 404 => OWN", webSharedOwnerOnly},
	"POST /help/setup/changes/{id}/approve":    {"own", "ApproveSetupChange: proposing user only; others 404 => owner only", webSharedOwnerOnly},
	"POST /help/setup/changes/{id}/decline":    {"own", "DeclineSetupChange: proposing user only; others 404 => owner only", webSharedOwnerOnly},
	"/authorize":                               {"unchanged", "public sign-in protocol, no LeafLab data => unchanged", webSharedPublic},
	"/token":                                   {"unchanged", "public sign-in protocol, no LeafLab data => unchanged", webSharedPublic},
	"/register":                                {"unchanged", "public sign-in protocol, no LeafLab data => unchanged", webSharedPublic},
	"GET /authorize":                           {"unchanged", "public sign-in protocol, no LeafLab data => unchanged", webSharedPublic},
	"POST /authorize":                          {"unchanged", "public sign-in protocol, no LeafLab data => unchanged", webSharedPublic},
	"POST /token":                              {"unchanged", "public sign-in protocol, no LeafLab data => unchanged", webSharedPublic},
	"POST /register":                           {"unchanged", "public sign-in protocol, no LeafLab data => unchanged", webSharedPublic},
	"/.well-known/oauth-protected-resource":    {"unchanged", "public discovery document => unchanged", webSharedPublic},
	"/.well-known/oauth-authorization-server":  {"unchanged", "public discovery document => unchanged", webSharedPublic},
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
	sharedRules := map[webSharedRule]bool{
		webSharedBoardRead: true, webSharedBoardStream: true, webSharedBoardWrite: true,
		webSharedShares: true, webSharedExportOptIn: true, webSharedCallerOwn: true,
		webSharedPublic: true, webSharedAdmin: true, webSharedOwnerOnly: true,
	}
	for p, rule := range webAccessRules {
		if !registered[p] {
			t.Errorf("access rule %q matches no registered route", p)
		}
		if rule.Shared == "" {
			t.Errorf("route %q has no declared shared-content rule", p)
		} else if !sharedRules[rule.Shared] {
			t.Errorf("route %q has unknown shared-content rule %q", p, rule.Shared)
		}
	}
}

// exportAccessRule declares who one export path serves and how it treats
// shared content. Every export path/format pair must name one.
type exportAccessRule struct {
	Path       string
	Format     string
	Credential string
	Shared     webSharedRule
}

// exportAccessRules is the export access registry. A new export format or
// path fails TestAccessInventory_EveryExportPathDeclared until it is declared.
var exportAccessRules = map[string]exportAccessRule{
	"GET /api/v1/export?format=csv": {
		Path: "GET /api/v1/export", Format: "csv",
		Credential: "named, tokens-page or self-serve credential; agent sign_in refused",
		Shared:     webSharedExportOptIn,
	},
	"GET /api/v1/export?format=parquet": {
		Path: "GET /api/v1/export", Format: "parquet",
		Credential: "named, tokens-page or self-serve credential; agent sign_in refused",
		Shared:     webSharedExportOptIn,
	},
}

// TestAccessInventory_EveryExportPathDeclared checks every export path and
// format has a declared shared-content rule and credential rule.
func TestAccessInventory_EveryExportPathDeclared(t *testing.T) {
	rule, ok := webAccessRules["GET /api/v1/export"]
	if !ok {
		t.Fatalf("export route has no webAccessRules entry")
	}
	for name, er := range exportAccessRules {
		if er.Path != "GET /api/v1/export" {
			t.Errorf("export path %q names unknown route %q", name, er.Path)
		}
		if er.Format != "csv" && er.Format != "parquet" {
			t.Errorf("export path %q has unknown format %q", name, er.Format)
		}
		if strings.TrimSpace(er.Credential) == "" {
			t.Errorf("export path %q has no credential rule", name)
		}
		if er.Shared == "" {
			t.Errorf("export path %q has no declared shared-content rule", name)
		} else if er.Shared != rule.Shared {
			t.Errorf("export path %q shared rule %q disagrees with route rule %q", name, er.Shared, rule.Shared)
		}
	}
	for _, format := range []string{"csv", "parquet"} {
		if _, ok := exportAccessRules["GET /api/v1/export?format="+format]; !ok {
			t.Errorf("export format %q has no declared access rule", format)
		}
	}
}
