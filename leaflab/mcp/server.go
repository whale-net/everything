package main

import (
	"context"
	"errors"
	"fmt"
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

	WhagentJWKSURL  string
	WhagentIssuer   string
	WhagentAudience string

	// SetupAgentChangesEnabled offers the approval-gated setup change
	// proposal tools to claim callers. Off by default.
	SetupAgentChangesEnabled bool
}

// LeafLabMCPClient is the subset of leaflab-api RPCs used by leaflab-mcp.
type LeafLabMCPClient interface {
	GetRegionTree(ctx context.Context, in *leaflabapipb.GetRegionTreeRequest, opts ...grpc.CallOption) (*leaflabapipb.GetRegionTreeResponse, error)
	ListSensors(ctx context.Context, in *leaflabapipb.ListSensorsRequest, opts ...grpc.CallOption) (*leaflabapipb.ListSensorsResponse, error)
	QueryReadings(ctx context.Context, in *leaflabapipb.QueryReadingsRequest, opts ...grpc.CallOption) (*leaflabapipb.QueryReadingsResponse, error)
	GetUserSettings(ctx context.Context, in *leaflabapipb.GetUserSettingsRequest, opts ...grpc.CallOption) (*leaflabapipb.GetUserSettingsResponse, error)

	ListBoardsWithState(ctx context.Context, in *leaflabapipb.ListBoardsWithStateRequest, opts ...grpc.CallOption) (*leaflabapipb.ListBoardsWithStateResponse, error)
	GetBoardDetail(ctx context.Context, in *leaflabapipb.GetBoardDetailRequest, opts ...grpc.CallOption) (*leaflabapipb.GetBoardDetailResponse, error)
	GetBoardFirmwareStatus(ctx context.Context, in *leaflabapipb.GetBoardFirmwareStatusRequest, opts ...grpc.CallOption) (*leaflabapipb.GetBoardFirmwareStatusResponse, error)
	ListChipTypes(ctx context.Context, in *leaflabapipb.ListChipTypesRequest, opts ...grpc.CallOption) (*leaflabapipb.ListChipTypesResponse, error)
	ListSensorChanges(ctx context.Context, in *leaflabapipb.ListSensorChangesRequest, opts ...grpc.CallOption) (*leaflabapipb.ListSensorChangesResponse, error)
	GetSensorChange(ctx context.Context, in *leaflabapipb.GetSensorChangeRequest, opts ...grpc.CallOption) (*leaflabapipb.GetSensorChangeResponse, error)
	GetSensorWiringHistory(ctx context.Context, in *leaflabapipb.GetSensorWiringHistoryRequest, opts ...grpc.CallOption) (*leaflabapipb.GetSensorWiringHistoryResponse, error)
	GetEnrolmentCodeStatus(ctx context.Context, in *leaflabapipb.GetEnrolmentCodeStatusRequest, opts ...grpc.CallOption) (*leaflabapipb.GetEnrolmentCodeStatusResponse, error)
	ListShares(ctx context.Context, in *leaflabapipb.ListSharesRequest, opts ...grpc.CallOption) (*leaflabapipb.ListSharesResponse, error)

	PushDeviceConfig(ctx context.Context, in *leaflabapipb.PushDeviceConfigRequest, opts ...grpc.CallOption) (*leaflabapipb.PushDeviceConfigResponse, error)
	AddSensorChip(ctx context.Context, in *leaflabapipb.AddSensorChipRequest, opts ...grpc.CallOption) (*leaflabapipb.AddSensorChipResponse, error)
	RewireChip(ctx context.Context, in *leaflabapipb.RewireChipRequest, opts ...grpc.CallOption) (*leaflabapipb.RewireChipResponse, error)
	RenameBoard(ctx context.Context, in *leaflabapipb.RenameBoardRequest, opts ...grpc.CallOption) (*leaflabapipb.RenameBoardResponse, error)
	RenameSensor(ctx context.Context, in *leaflabapipb.RenameSensorRequest, opts ...grpc.CallOption) (*leaflabapipb.RenameSensorResponse, error)
	RetireSensor(ctx context.Context, in *leaflabapipb.RetireSensorRequest, opts ...grpc.CallOption) (*leaflabapipb.RetireSensorResponse, error)
	PlaceSensor(ctx context.Context, in *leaflabapipb.PlaceSensorRequest, opts ...grpc.CallOption) (*leaflabapipb.PlaceSensorResponse, error)
	SetBoardRegion(ctx context.Context, in *leaflabapipb.SetBoardRegionRequest, opts ...grpc.CallOption) (*leaflabapipb.SetBoardRegionResponse, error)
	CreateRegion(ctx context.Context, in *leaflabapipb.CreateRegionRequest, opts ...grpc.CallOption) (*leaflabapipb.CreateRegionResponse, error)
	RenameRegion(ctx context.Context, in *leaflabapipb.RenameRegionRequest, opts ...grpc.CallOption) (*leaflabapipb.RenameRegionResponse, error)
	ReparentRegion(ctx context.Context, in *leaflabapipb.ReparentRegionRequest, opts ...grpc.CallOption) (*leaflabapipb.ReparentRegionResponse, error)
	CreateEnrolmentCode(ctx context.Context, in *leaflabapipb.CreateEnrolmentCodeRequest, opts ...grpc.CallOption) (*leaflabapipb.CreateEnrolmentCodeResponse, error)
	CreateRepairCode(ctx context.Context, in *leaflabapipb.CreateRepairCodeRequest, opts ...grpc.CallOption) (*leaflabapipb.CreateRepairCodeResponse, error)

	ProposeSetupChange(ctx context.Context, in *leaflabapipb.ProposeSetupChangeRequest, opts ...grpc.CallOption) (*leaflabapipb.ProposeSetupChangeResponse, error)
	GetSetupChangeProposal(ctx context.Context, in *leaflabapipb.GetSetupChangeProposalRequest, opts ...grpc.CallOption) (*leaflabapipb.GetSetupChangeProposalResponse, error)
}

// Implementation identifies leaflab-mcp to MCP clients.
var Implementation = &mcp.Implementation{
	Name:    "leaflab-mcp",
	Version: "0.1.0",
}

// ServerInstructions are the MCP server instructions sent at initialize.
const ServerInstructions = "LeafLab agent tools act only as the credential's own user and their current shares. " +
	"Support access is available in the web UI only: no agent tool offers, starts, ends or uses it, " +
	"and API tokens, agent credentials, notebooks and export credentials never carry it."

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

	srv := mcp.NewServer(Implementation, &mcp.ServerOptions{Instructions: ServerInstructions})
	registerTools(srv, client)
	registerReadBackTools(srv, client)
	registerConfigTools(srv, client)
	registerDiagnoseTools(srv, client)
	registerHelpTools(srv)
	registerMuxPlanTools(srv, client)
	if cfg.SetupAgentChangesEnabled {
		registerSetupChangeTools(srv, client)
	}

	// Trace every tools/call (including unknown/refused tool calls) with
	// tool name, caller identity, and outcome. The claim tool gate runs inside
	// it so refused claim calls are traced as well.
	srv.AddReceivingMiddleware(claimToolGateMiddleware())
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

	claimAuth, err := newWhagentAuth(context.Background(), whagentAuthConfigFromConfig(cfg), logger)
	if err != nil {
		return nil, fmt.Errorf("leaflab-mcp: whagent auth: %w", err)
	}

	streamable := mcpobs.NewStreamableHandler(srv)
	authed := AuthMiddlewareWithOptions(verifier, logger, AuthOptions{
		ResourceMetadataURL: resourceMetadataURL,
		Exchanger:           exchanger,
		Whagent:             claimAuth,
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
