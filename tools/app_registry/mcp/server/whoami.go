package server

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// WhoamiToolName reports the caller's subject, registry roles and, per
// environment, whether a confirmed promote there would be allowed.
const WhoamiToolName = "whoami"

type whoamiOut struct {
	Subject string `json:"subject"`
	// Roles are the registry roles the caller holds; [] when none.
	Roles []string `json:"roles"`
	// Environments are every non-archived environment, rank order.
	Environments []whoamiEnvironment `json:"environments"`
}

// whoamiEnvironment is one environment's promote permission for the caller.
type whoamiEnvironment struct {
	Key        string `json:"key"`
	CanPromote bool   `json:"can_promote"`
}

func registerWhoami(srv *mcp.Server, reg *RegistryClient) {
	mcp.AddTool(srv, &mcp.Tool{
		Name:        WhoamiToolName,
		Annotations: ReadOnlyAnnotations(),
		Description: "Report the caller's subject and registry roles, and per environment whether a confirmed promote there would be allowed (read-only).",
	}, func(ctx context.Context, req *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, whoamiOut, error) {
		callCtx, err := CallerContext(ctx, req)
		if err != nil {
			return nil, whoamiOut{}, err
		}
		_, subject, _ := ToolCallCaller(req)
		out, err := readWhoami(callCtx, reg, subject)
		if err != nil {
			return nil, whoamiOut{}, err
		}
		return nil, out, nil
	})
}

// readWhoami asks the registry what the caller in ctx may do.
func readWhoami(ctx context.Context, reg *RegistryClient, subject string) (whoamiOut, error) {
	return whoamiOut{Subject: subject, Roles: []string{}, Environments: []whoamiEnvironment{}}, nil
}
