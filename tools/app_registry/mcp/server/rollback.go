package server

import (
	"context"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/whale-net/everything/tools/app_registry/mcp/server/confirm"
)

// RollbackToolName re-promotes the previously current artifact for an app or
// chart in an environment, as the UI's rollback screen does.
const RollbackToolName = "rollback"

type rollbackIn struct {
	ArtifactID        string `json:"artifact_id,omitempty" jsonschema:"artifact_id as get_release returns it; names the app or chart to roll back. Set this or owner_full_name+kind, not both"`
	OwnerFullName     string `json:"owner_full_name,omitempty" jsonschema:"web UI app or chart name, e.g. manmanv2-control-api; requires kind"`
	Kind              string `json:"kind,omitempty" jsonschema:"artifact kind for owner_full_name: image, chart or binary"`
	Environment       string `json:"environment" jsonschema:"environment key to roll back in, e.g. staging"`
	Reason            string `json:"reason,omitempty" jsonschema:"audit reason; the registry requires it above dev"`
	IdempotencyKey    string `json:"idempotency_key" jsonschema:"client-generated key; a retry with the same key returns the original rollback"`
	ConfirmationToken string `json:"confirmation_token,omitempty" jsonschema:"token from this tool's preview; omit to get a preview and token without changing anything"`
}

// rollbackTarget is the registry's identity for what is rolled back.
type rollbackTarget struct {
	OwnerFullName string `json:"owner_full_name"`
	Kind          string `json:"kind"`
	Environment   string `json:"environment"`
}

// rollbackSide is one end of the from/to transition.
type rollbackSide struct {
	PromotionID string `json:"promotion_id,omitempty"`
	ArtifactID  string `json:"artifact_id,omitempty"`
	Version     string `json:"version,omitempty"`
	Digest      string `json:"digest,omitempty"`
}

// rollbackPreview is the from (current) / to (previously current) transition.
type rollbackPreview struct {
	Target rollbackTarget `json:"target"`
	From   rollbackSide   `json:"from"`
	To     rollbackSide   `json:"to"`
}

// rollbackResult is the new promotion the confirmed rollback created.
type rollbackResult struct {
	PromotionID string         `json:"promotion_id"`
	URL         string         `json:"url,omitempty"`
	State       string         `json:"state"`
	Target      rollbackTarget `json:"target"`
	To          rollbackSide   `json:"to"`
}

type rollbackOut = confirm.Outcome[rollbackPreview, rollbackResult]

var errRollbackNotImplemented = errors.New("rollback: not implemented")

func registerRollback(srv *mcp.Server, reg *RegistryClient, uiBaseURL string, confirmer *confirm.Confirmer) {
	mcp.AddTool(srv, &mcp.Tool{
		Name:        RollbackToolName,
		Description: "Roll back an app or chart in an environment to its previously current artifact. Without confirmation_token returns the from/to preview and a token and changes nothing; with it, performs the rollback. Idempotent on idempotency_key.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in rollbackIn) (*mcp.CallToolResult, rollbackOut, error) {
		callCtx, err := CallerContext(ctx, req)
		if err != nil {
			return nil, rollbackOut{}, err
		}
		subject, _ := CallerSubject(req)
		out, err := confirm.Gate(callCtx, confirmer,
			confirm.Call{Tool: RollbackToolName, Args: in, Token: in.ConfirmationToken, Subject: subject},
			func(ctx context.Context) (rollbackPreview, error) { return previewRollback(ctx, reg, in) },
			func(ctx context.Context) (rollbackResult, error) { return performRollback(ctx, reg, uiBaseURL, in) },
		)
		if err != nil {
			return nil, rollbackOut{}, err
		}
		return nil, out, nil
	})
}

// previewRollback computes the transition with a dry-run Rollback; it never writes.
func previewRollback(_ context.Context, _ *RegistryClient, _ rollbackIn) (rollbackPreview, error) {
	return rollbackPreview{}, errRollbackNotImplemented
}

// performRollback issues the Rollback RPC with the caller's token and key.
func performRollback(_ context.Context, _ *RegistryClient, _ string, _ rollbackIn) (rollbackResult, error) {
	return rollbackResult{}, errRollbackNotImplemented
}
