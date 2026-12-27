package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/whale-net/everything/tools/app_registry/mcp/server/confirm"
	pb "github.com/whale-net/everything/tools/app_registry/protos"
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
	Environment string        `json:"environment"`
	Repository  string        `json:"repository"`
	Kind        string        `json:"kind"`
	From        *promotionRef `json:"from,omitempty"`
	To          promotionRef  `json:"to"`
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

// ErrOverrideNotAcknowledged refuses a confirmed promote that needs an
// override without acknowledge_override; nothing is written.
var ErrOverrideNotAcknowledged = errors.New("app-registry mcp: override required but not acknowledged")

func registerPromote(srv *mcp.Server, reg *RegistryClient, uiBaseURL string, confirmer *confirm.Confirmer, logger *slog.Logger) {
	mcp.AddTool(srv, &mcp.Tool{
		Name:        PromoteToolName,
		Annotations: DestructiveAnnotations(),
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
			func(ctx context.Context) (promoteResult, error) {
				return performPromote(ctx, reg, uiBaseURL, logger, in)
			},
		)
		if err != nil {
			return nil, promoteOut{}, err
		}
		return nil, out, nil
	})
}

// previewPromote is a dry-run Promote as the caller; it writes nothing. An
// image of a chart-deployed app is dry-run with allow_override so the
// preview still shows the transition, flagged as needing acknowledgement.
func previewPromote(ctx context.Context, reg *RegistryClient, in promoteIn) (promotePreview, error) {
	art, err := lookupArtifact(ctx, reg, in.ArtifactID)
	if err != nil {
		return promotePreview{}, err
	}
	overrideReason := overrideRequiredReason(art)
	resp, err := reg.Promotion.Promote(ctx, &pb.PromoteRequest{
		EnvironmentKey: in.Environment,
		ArtifactId:     art.GetArtifactId(),
		Reason:         in.Reason,
		AllowOverride:  overrideReason != "",
		DryRun:         true,
		IdempotencyKey: in.IdempotencyKey,
	})
	if err != nil {
		return promotePreview{}, fmt.Errorf("app-registry-api Promote(dry_run, %q -> %q): %w", in.ArtifactID, in.Environment, err)
	}
	p := promotePreview{
		Environment:      in.Environment,
		Repository:       art.GetRepository(),
		Kind:             kindName(art.GetKind()),
		To:               refOf(resp.GetPromotion()),
		AlreadyPromoted:  resp.GetAlreadyPromoted(),
		OverrideRequired: overrideReason != "",
		OverrideReason:   overrideReason,
	}
	if p.To.ArtifactID == "" {
		p.To = promotionRef{ArtifactID: art.GetArtifactId(), Version: art.GetVersion(), Digest: art.GetDigest()}
	}
	if sup := resp.GetSuperseded(); sup.GetPromotionId() != "" || sup.GetArtifactId() != "" {
		from := refOf(sup)
		p.From = &from
	}
	return p, nil
}

// performPromote is the confirmed Promote as the caller. When an override
// is required but not acknowledged it refuses before any write.
func performPromote(ctx context.Context, reg *RegistryClient, uiBaseURL string, logger *slog.Logger, in promoteIn) (promoteResult, error) {
	if !in.AcknowledgeOverride {
		art, err := lookupArtifact(ctx, reg, in.ArtifactID)
		if err != nil {
			return promoteResult{}, err
		}
		if why := overrideRequiredReason(art); why != "" {
			return promoteResult{}, fmt.Errorf("%w: %s; preview and confirm again with acknowledge_override=true", ErrOverrideNotAcknowledged, why)
		}
	}
	resp, err := reg.Promotion.Promote(ctx, &pb.PromoteRequest{
		EnvironmentKey: in.Environment,
		ArtifactId:     in.ArtifactID,
		Reason:         in.Reason,
		AllowOverride:  in.AcknowledgeOverride,
		IdempotencyKey: in.IdempotencyKey,
	})
	if err != nil {
		return promoteResult{}, fmt.Errorf("app-registry-api Promote(%q -> %q): %w", in.ArtifactID, in.Environment, err)
	}
	prom := resp.GetPromotion()
	state, outcome := promotionTerminalInputs(ctx, reg, logger, prom)
	return promoteResult{
		PromotionID:     prom.GetPromotionId(),
		URL:             PageURL(uiBaseURL, RefPromotion, prom.GetPromotionId()),
		State:           promotionStateName(state),
		Terminal:        isTerminalPromotion(state, outcome),
		AlreadyPromoted: resp.GetAlreadyPromoted(),
	}, nil
}

// promotionTerminalInputs returns the state and sync outcome terminal is
// derived from. Promote carries no sync outcome, so an ACTIVE promotion (which
// may be an idempotent replay whose sync already settled) is read once via
// get_promotion's read; if that read fails, sync is treated as pending and a
// warning is logged.
func promotionTerminalInputs(ctx context.Context, reg *RegistryClient, logger *slog.Logger, prom *pb.Promotion) (pb.PromotionState, pb.PromotionSyncOutcome) {
	pending := pb.PromotionSyncOutcome_PROMOTION_SYNC_OUTCOME_PENDING
	if prom.GetState() != pb.PromotionState_PROMOTION_STATE_ACTIVE || prom.GetPromotionId() == "" {
		return prom.GetState(), pending
	}
	d, err := readPromotionDetails(ctx, reg, prom.GetPromotionId())
	if err == nil && d.GetPromotion() == nil {
		err = errors.New("no promotion returned")
	}
	if err != nil {
		logger.WarnContext(ctx, "promote: promotion details read failed; reporting sync as pending",
			"promotion_id", prom.GetPromotionId(), "error", err)
		return prom.GetState(), pending
	}
	return d.GetPromotion().GetState(), d.GetOutcome()
}

// lookupArtifact reads the artifact by the id get_release returned.
func lookupArtifact(ctx context.Context, reg *RegistryClient, artifactID string) (*pb.Artifact, error) {
	if artifactID == "" {
		return nil, errors.New("artifact_id is required (a target's artifact_id from get_release)")
	}
	resp, err := reg.Artifact.GetArtifact(ctx, &pb.GetArtifactRequest{ArtifactId: artifactID})
	if err != nil {
		return nil, fmt.Errorf("app-registry-api GetArtifact(%q): %w", artifactID, err)
	}
	if resp.GetArtifact() == nil {
		return nil, fmt.Errorf("app-registry-api GetArtifact(%q): no artifact returned", artifactID)
	}
	return resp.GetArtifact(), nil
}

// overrideRequiredReason mirrors the UI promote page's RequireOverride: an
// artifact promotable only via its chart needs an acknowledged override.
// Empty when no override is needed.
func overrideRequiredReason(a *pb.Artifact) string {
	if a.GetPromotability() != pb.Promotability_PROMOTABILITY_VIA_CHART {
		return ""
	}
	return fmt.Sprintf("artifact %s (%s %s) belongs to a chart-deployed app; promoting it directly bypasses its chart and is recorded as an override, reported as drift against the chart's pinned digest",
		a.GetArtifactId(), a.GetRepository(), a.GetVersion())
}

func refOf(p *pb.Promotion) promotionRef {
	return promotionRef{ArtifactID: p.GetArtifactId(), Version: p.GetVersion(), Digest: p.GetDigest()}
}
