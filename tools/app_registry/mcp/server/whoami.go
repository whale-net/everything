package server

import (
	"context"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
)

// WhoamiToolName is the passthrough check: it reports the caller's subject
// and proves the registry accepts their forwarded token with a cheap read.
const WhoamiToolName = "whoami"

type whoamiOut struct {
	Subject string `json:"subject"`
	// EnvironmentCount is how many environments the registry returned to
	// the caller; a value here means the caller's token was accepted.
	EnvironmentCount int `json:"environment_count"`
}

func registerWhoami(srv *mcp.Server, reg *RegistryClient) {
	mcp.AddTool(srv, &mcp.Tool{
		Name:        WhoamiToolName,
		Annotations: ReadOnlyAnnotations(),
		Description: "Report the caller's subject and confirm app-registry-api accepts their token (read-only).",
	}, func(ctx context.Context, req *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, whoamiOut, error) {
		callCtx, err := CallerContext(ctx, req)
		if err != nil {
			return nil, whoamiOut{}, err
		}
		resp, err := reg.Environment.ListEnvironments(callCtx, &pb.ListEnvironmentsRequest{})
		if err != nil {
			return nil, whoamiOut{}, fmt.Errorf("app-registry-api ListEnvironments: %w", err)
		}
		out := whoamiOut{EnvironmentCount: len(resp.GetEnvironments())}
		if _, subject, ok := ToolCallCaller(req); ok {
			out.Subject = subject
		}
		return nil, out, nil
	})
}
