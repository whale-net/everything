// Package server is the app-registry MCP server: tools over app-registry-api
// that act as the calling user. It holds no database, cluster client, or
// event-bus subscription of its own.
package server

import (
	"log/slog"
	"net/http"
	"strings"

	sdkauth "github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"go.opentelemetry.io/otel/trace"

	"github.com/whale-net/everything/libs/go/grpcauth"
	"github.com/whale-net/everything/libs/go/mcpobs"
	"github.com/whale-net/everything/tools/app_registry/mcp/server/confirm"
)

// NewServer builds the MCP server and registers its tools against reg.
// uiBaseURL is the web UI root used for links in tool output; mutating tools
// gate on confirmer. The tool-call observability middleware is added last so
// it runs outermost and also covers refused calls.
func NewServer(reg *RegistryClient, uiBaseURL string, confirmer *confirm.Confirmer, tracer trace.Tracer, logger *slog.Logger) *mcp.Server {
	srv := mcp.NewServer(&mcp.Implementation{Name: "app-registry-mcp", Version: "v0"}, nil)
	registerTools(srv, reg, uiBaseURL, confirmer, logger)
	srv.AddReceivingMiddleware(mcpobs.ToolCallMiddleware(tracer, logger, ToolCallCaller))
	return srv
}

// registerTools adds every tool to srv. Each tool obtains its outbound
// context from CallerContext, so a call without the caller's token is
// refused before any registry RPC is made. Mutating tools wrap their
// registry write in confirm.Gate.
func registerTools(srv *mcp.Server, reg *RegistryClient, uiBaseURL string, confirmer *confirm.Confirmer, logger *slog.Logger) {
	registerWhoami(srv, reg)
	registerGetRelease(srv, reg, uiBaseURL)
	registerTriggerRelease(srv, reg, uiBaseURL, confirmer)
	registerRollback(srv, reg, uiBaseURL, confirmer)
	registerGetReleaseFailureLogs(srv, reg, uiBaseURL)
	registerPromote(srv, reg, uiBaseURL, confirmer, logger)
	registerGetPromotion(srv, reg, uiBaseURL)
	registerGetConsequenceReport(srv, reg, uiBaseURL)
	registerListApps(srv, reg)
	registerListCharts(srv, reg)
	registerListEnvironments(srv, reg)
	registerListFirmwareBuilds(srv, reg)
	registerGetEnvironmentState(srv, reg)
	registerGetPromotionHistory(srv, reg)
}

// NewHandler serves mcpHandler behind HTTPAuth, with /healthz and RFC 9728
// protected-resource metadata outside it. publicURL is the externally
// reachable MCP URL; issuer is the Keycloak realm clients authenticate to.
func NewHandler(mcpHandler http.Handler, v grpcauth.TokenVerifier, issuer, publicURL string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	var metadataURL string
	if resource := strings.TrimRight(publicURL, "/"); resource != "" {
		const wellKnown = "/.well-known/oauth-protected-resource"
		mux.Handle(wellKnown, sdkauth.ProtectedResourceMetadataHandler(&oauthex.ProtectedResourceMetadata{
			Resource:             resource,
			AuthorizationServers: []string{issuer},
			ResourceName:         "app-registry MCP",
		}))
		metadataURL = resource + wellKnown
	}
	mux.Handle("/", HTTPAuth(v, metadataURL)(mcpHandler))
	return mux
}
