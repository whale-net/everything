package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/grpc"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/libs/go/auth"
	"github.com/whale-net/everything/libs/go/logging"
	"github.com/whale-net/everything/libs/go/mcpobs"
)

// Config holds leaflab-mcp configuration loaded from environment variables.
type Config struct {
	Addr          string
	DatabaseURL   string
	APIURL        string
	GRPCAuthMode  string
	PublicURL     string
	AuthServerURL string
	OIDCIssuer    string
	LogLevel      string

	GrantClientID      string
	GrantClientSecret  string
	GrantRedirectURI   string
	GrantEncryptionKey string
	GRPCOIDCClientID   string
	// UIClientID is the web UI's login client, which grants must never use.
	UIClientID string
}

// LeafLabMCPClient is the read-only subset of leaflab-api RPCs used by leaflab-mcp.
type LeafLabMCPClient interface {
	GetRegionTree(ctx context.Context, in *leaflabapipb.GetRegionTreeRequest, opts ...grpc.CallOption) (*leaflabapipb.GetRegionTreeResponse, error)
	ListSensors(ctx context.Context, in *leaflabapipb.ListSensorsRequest, opts ...grpc.CallOption) (*leaflabapipb.ListSensorsResponse, error)
	QueryReadings(ctx context.Context, in *leaflabapipb.QueryReadingsRequest, opts ...grpc.CallOption) (*leaflabapipb.QueryReadingsResponse, error)
	GetUserSettings(ctx context.Context, in *leaflabapipb.GetUserSettingsRequest, opts ...grpc.CallOption) (*leaflabapipb.GetUserSettingsResponse, error)
}

// Implementation identifies leaflab-mcp to MCP clients.
var Implementation = &mcp.Implementation{
	Name:    "leaflab-mcp",
	Version: "0.1.0",
}

// NewMCPHandler builds a stateless streamable-HTTP MCP handler protected by
// AuthMiddleware and instrumented with mcpobs spans and logs.
func NewMCPHandler(cfg Config, client LeafLabMCPClient, verifier TokenVerifier) (http.Handler, error) {
	return NewMCPHandlerWithOptions(cfg, client, verifier, nil)
}

// NewMCPHandlerWithOptions builds the MCP handler with an optional
// TokenExchanger that turns verified sign_in subjects into grant-client JWTs.
func NewMCPHandlerWithOptions(cfg Config, client LeafLabMCPClient, verifier TokenVerifier, exchanger TokenExchanger) (http.Handler, error) {
	if client == nil {
		return nil, errors.New("leaflab-mcp: client is required")
	}
	if verifier == nil {
		return nil, errors.New("leaflab-mcp: verifier is required")
	}

	logger := logging.Get("mcp")

	srv := mcp.NewServer(Implementation, nil)
	registerTools(srv, client)

	// Trace every tools/call (including unknown/refused tool calls) with
	// tool name, caller identity, and outcome.
	srv.AddReceivingMiddleware(toolCallObsMiddleware(logger))

	metaCfg := auth.ProtectedResourceMetadataConfig{
		Resource:            strings.TrimRight(cfg.PublicURL, "/"),
		AuthorizationServer: strings.TrimRight(cfg.AuthServerURL, "/"),
		ResourceName:        "LeafLab MCP",
	}
	var resourceMetadataURL string
	if metaCfg.Enabled() {
		resourceMetadataURL = auth.ProtectedResourceMetadataURL(metaCfg.Resource)
	}

	streamable := mcpobs.NewStreamableHandler(srv)
	authed := AuthMiddlewareWithOptions(verifier, logger, AuthOptions{
		ResourceMetadataURL: resourceMetadataURL,
		Exchanger:           exchanger,
	}, streamable)

	mux := http.NewServeMux()
	// Serve RFC 9728 protected-resource metadata outside bearer auth so MCP clients can discover OAuth.
	auth.MountProtectedResourceMetadata(mux, metaCfg)
	mux.Handle("/", authed)
	return mcpobs.NewHTTPHandler(mux, "leaflab-mcp"), nil
}

func toolCallObsMiddleware(logger *slog.Logger) mcp.Middleware {
	tracer := logging.Tracer("leaflab-mcp")
	callerAttr := func(ctx context.Context) (string, string, bool) {
		caller, ok := CallerFromContext(ctx)
		if !ok || caller.Identity == "" {
			return "", "", false
		}
		return "caller", caller.Identity, true
	}
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method != "tools/call" {
				return next(ctx, method, req)
			}
			name := "unknown"
			if p, ok := req.GetParams().(*mcp.CallToolParamsRaw); ok && p != nil && p.Name != "" {
				name = p.Name
			}
			_, res, err := mcpobs.InstrumentToolCall(ctx, tracer, logger, name, mcpobs.RequestHeader(req), callerAttr,
				func(ctx context.Context) (*mcp.CallToolResult, mcp.Result, error) {
					res, err := next(ctx, method, req)
					return nil, res, err
				})
			return res, err
		}
	}
}
