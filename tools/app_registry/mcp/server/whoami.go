package server

import (
	"context"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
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
		Description: "Report the caller's subject and registry roles, and every environment in rank order (read-only). " +
			"An environment's key is the value promote and rollback take as environment; can_promote says whether the registry would allow a confirmed promote there for this caller.",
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

// readWhoami asks the registry what the caller in ctx may do; the server's
// promote check is authoritative, so no roles are evaluated here.
func readWhoami(ctx context.Context, reg *RegistryClient, subject string) (whoamiOut, error) {
	resp, err := reg.Environment.GetCallerAccess(ctx, &pb.GetCallerAccessRequest{})
	if err != nil {
		return whoamiOut{}, fmt.Errorf("app-registry-api GetCallerAccess: %w", err)
	}
	if subject == "" {
		subject = resp.GetSubject()
	}
	out := whoamiOut{
		Subject:      subject,
		Roles:        append([]string{}, resp.GetRoles()...),
		Environments: make([]whoamiEnvironment, 0, len(resp.GetEnvironments())),
	}
	for _, e := range resp.GetEnvironments() {
		out.Environments = append(out.Environments, whoamiEnvironment{Key: e.GetEnvironmentKey(), CanPromote: e.GetCanPromote()})
	}
	return out, nil
}
