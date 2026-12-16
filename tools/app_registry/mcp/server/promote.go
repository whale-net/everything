package server

import (
	"context"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/whale-net/everything/tools/app_registry/mcp/server/confirm"
)

// PromoteToolName promotes one artifact to one environment, the write the
// UI's promote confirm page (/promote) makes.
const PromoteToolName = "promote"

type promoteIn struct {
	ArtifactID          string `json:"artifact_id" jsonschema:"artifact to promote, exactly as get_release returns it in a target's artifact_id"`
	Environment         string `json:"environment" jsonschema:"environment key to promote into, e.g. dev, staging, prod"`
	Reason              string `json:"reason,omitempty" jsonschema:"why; the registry requires a non-empty reason for environments above dev"`
	IdempotencyKey      string `json:"idempotency_key" jsonschema:"client-generated key; retrying with the same key returns the original promotion"`
	AcknowledgeOverride bool   `json:"acknowledge_override,omitempty" jsonschema:"set true to proceed when the preview says an override is required (image of a chart-deployed app)"`
	ConfirmationToken   string `json:"confirmation_token,omitempty" jsonschema:"token from the preview call; omit to get a preview without changing anything"`
}

// promotePreview is the from/to transition a confirmed call would make.
type promotePreview struct {
	Environment   string        `json:"environment"`
	OwnerFullName string        `json:"owner_full_name"`
	Kind          string        `json:"kind"`
	From          *promotionRef `json:"from,omitempty"`
	To            promotionRef  `json:"to"`
	// AlreadyPromoted is true when the artifact is already current there.
	AlreadyPromoted bool `json:"already_promoted,omitempty"`
	// OverrideRequired means a confirmed call must set acknowledge_override.
	OverrideRequired bool   `json:"override_required,omitempty"`
	OverrideReason   string `json:"override_reason,omitempty"`
}

// promotionRef names one artifact version in a transition.
type promotionRef struct {
	ArtifactID string `json:"artifact_id"`
	Version    string `json:"version,omitempty"`
	Digest     string `json:"digest,omitempty"`
}

// promoteResult reports the promotion as the registry returned it; State is
// never assumed terminal, and "pending_approval" is not terminal.
type promoteResult struct {
	PromotionID string `json:"promotion_id"`
	URL         string `json:"url,omitempty"`
	State       string `json:"state"`
	Terminal    bool   `json:"terminal"`
	// AlreadyPromoted is true when the registry made no new promotion.
	AlreadyPromoted bool `json:"already_promoted,omitempty"`
}

type promoteOut = confirm.Outcome[promotePreview, promoteResult]

// errNotImplemented marks scaffold stubs filled in by the implementation lane.
var errNotImplemented = errors.New("app-registry mcp: promote not implemented")

func registerPromote(srv *mcp.Server, reg *RegistryClient, uiBaseURL string, confirmer *confirm.Confirmer) {
	mcp.AddTool(srv, &mcp.Tool{
		Name:        PromoteToolName,
		Description: "Promote an artifact (artifact_id from get_release) to an environment. Without confirmation_token it changes nothing and returns the from/to preview plus a token; repeat the identical call with that token to promote.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in promoteIn) (*mcp.CallToolResult, promoteOut, error) {
		callCtx, err := CallerContext(ctx, req)
		if err != nil {
			return nil, promoteOut{}, err
		}
		subject, _ := CallerSubject(req)
		out, err := confirm.Gate(callCtx, confirmer,
			confirm.Call{Tool: PromoteToolName, Args: in, Token: in.ConfirmationToken, Subject: subject},
			func(ctx context.Context) (promotePreview, error) { return previewPromote(ctx, reg, in) },
			func(ctx context.Context) (promoteResult, error) { return performPromote(ctx, reg, uiBaseURL, in) },
		)
		if err != nil {
			return nil, promoteOut{}, err
		}
		return nil, out, nil
	})
}

// previewPromote is a dry-run Promote as the caller; it writes nothing.
func previewPromote(_ context.Context, _ *RegistryClient, _ promoteIn) (promotePreview, error) {
	return promotePreview{}, errNotImplemented
}

// performPromote is the confirmed Promote as the caller.
func performPromote(_ context.Context, _ *RegistryClient, _ string, _ promoteIn) (promoteResult, error) {
	return promoteResult{}, errNotImplemented
}
