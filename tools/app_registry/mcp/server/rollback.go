package server

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/whale-net/everything/tools/app_registry/mcp/server/confirm"
	pb "github.com/whale-net/everything/tools/app_registry/protos"
)

// RollbackToolName re-promotes the previously current artifact for an app or
// chart in an environment, as the UI's rollback screen does.
const RollbackToolName = "rollback"

type rollbackIn struct {
	ArtifactID        string `json:"artifact_id,omitempty" jsonschema:"artifact_id as get_release returns it; names the app or chart to roll back. Set this or owner_full_name+kind, not both"`
	OwnerFullName     string `json:"owner_full_name,omitempty" jsonschema:"web UI app or chart name, e.g. manmanv2-control-api; requires kind"`
	Kind              string `json:"kind,omitempty" jsonschema:"artifact kind for owner_full_name: image, chart, binary or firmware"`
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

func registerRollback(srv *mcp.Server, reg *RegistryClient, uiBaseURL string, confirmer *confirm.Confirmer) {
	mcp.AddTool(srv, &mcp.Tool{
		Name:        RollbackToolName,
		Annotations: DestructiveAnnotations(),
		Description: "Roll back an app, chart or firmware in an environment to its previous non-retired artifact. Without confirmation_token returns the from/to preview and a token and changes nothing; with it, performs the rollback. Idempotent on idempotency_key.",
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

// resolveRollbackTarget validates in and names the registry target from
// either input form.
// An artifact_id is read back to its owning app or chart, as the registry
// keys Rollback by (owner_full_name, kind) and not by artifact.
func resolveRollbackTarget(ctx context.Context, reg *RegistryClient, in rollbackIn) (rollbackTarget, pb.ArtifactKind, error) {
	if strings.TrimSpace(in.IdempotencyKey) == "" {
		return rollbackTarget{}, 0, errors.New("idempotency_key is required")
	}
	env := strings.TrimSpace(in.Environment)
	if env == "" {
		return rollbackTarget{}, 0, errors.New("environment is required")
	}
	artifactID := strings.TrimSpace(in.ArtifactID)
	owner := strings.TrimSpace(in.OwnerFullName)
	switch {
	case artifactID != "" && (owner != "" || strings.TrimSpace(in.Kind) != ""):
		return rollbackTarget{}, 0, errors.New("set artifact_id or owner_full_name+kind, not both")
	case artifactID != "":
		resp, err := reg.Artifact.GetArtifact(ctx, &pb.GetArtifactRequest{ArtifactId: artifactID})
		if err != nil {
			return rollbackTarget{}, 0, fmt.Errorf("app-registry-api GetArtifact(%q): %w", artifactID, err)
		}
		a := resp.GetArtifact()
		owner, err := artifactOwnerFullName(ctx, reg, a)
		if err != nil {
			return rollbackTarget{}, 0, err
		}
		return rollbackTarget{OwnerFullName: owner, Kind: kindName(a.GetKind()), Environment: env}, a.GetKind(), nil
	case owner != "":
		kind, err := parseRollbackKind(in.Kind)
		if err != nil {
			return rollbackTarget{}, 0, err
		}
		return rollbackTarget{OwnerFullName: owner, Kind: kindName(kind), Environment: env}, kind, nil
	default:
		return rollbackTarget{}, 0, errors.New("artifact_id or owner_full_name+kind is required")
	}
}

// parseRollbackKind accepts the lowercase kind names kindName produces.
func parseRollbackKind(raw string) (pb.ArtifactKind, error) {
	k := strings.ToLower(strings.TrimSpace(raw))
	v, ok := pb.ArtifactKind_value["ARTIFACT_KIND_"+strings.ToUpper(k)]
	if k == "" || !ok || v == int32(pb.ArtifactKind_ARTIFACT_KIND_UNSPECIFIED) {
		return 0, fmt.Errorf("kind %q is not one of image, chart, binary, firmware", raw)
	}
	return pb.ArtifactKind(v), nil
}

// artifactOwnerFullName is the web UI app or chart name owning a.
func artifactOwnerFullName(ctx context.Context, reg *RegistryClient, a *pb.Artifact) (string, error) {
	if a.GetKind() != pb.ArtifactKind_ARTIFACT_KIND_CHART {
		return appFullName(ctx, reg, a.GetAppId())
	}
	name, err := chartFullName(ctx, reg, a.GetChartId())
	if err != nil {
		return "", fmt.Errorf("%w (owning artifact %q)", err, a.GetArtifactId())
	}
	return name, nil
}

// appFullName is the web UI name of app appID.
func appFullName(ctx context.Context, reg *RegistryClient, appID string) (string, error) {
	resp, err := reg.App.GetApp(ctx, &pb.GetAppRequest{AppId: appID})
	if err != nil {
		return "", fmt.Errorf("app-registry-api GetApp(%q): %w", appID, err)
	}
	return resp.GetApp().GetFullName(), nil
}

// chartFullName is the web UI name of chart chartID.
func chartFullName(ctx context.Context, reg *RegistryClient, chartID string) (string, error) {
	// No GetChart RPC: page ListCharts across every status for the chart_id.
	req := &pb.ListChartsRequest{Statuses: []pb.AppStatus{
		pb.AppStatus_APP_STATUS_ACTIVE, pb.AppStatus_APP_STATUS_MISSING, pb.AppStatus_APP_STATUS_ARCHIVED,
	}}
	for {
		resp, err := reg.App.ListCharts(ctx, req)
		if err != nil {
			return "", fmt.Errorf("app-registry-api ListCharts: %w", err)
		}
		for _, c := range resp.GetCharts() {
			if c.GetChartId() == chartID {
				return c.GetFullName(), nil
			}
		}
		next := resp.GetPage().GetNextPageToken()
		if next == "" {
			return "", fmt.Errorf("chart %q not found", chartID)
		}
		req.Page = &pb.PageRequest{PageToken: next}
	}
}

func rollbackRequest(t rollbackTarget, kind pb.ArtifactKind, reason string) *pb.RollbackRequest {
	return &pb.RollbackRequest{
		EnvironmentKey: t.Environment,
		OwnerFullName:  t.OwnerFullName,
		Kind:           kind,
		Reason:         reason,
	}
}

// rollbackError maps the registry's only Rollback FailedPrecondition,
// "no prior promotion", to a plain error; anything else is wrapped as is.
func rollbackError(t rollbackTarget, err error) error {
	if st, ok := status.FromError(err); ok && st.Code() == codes.FailedPrecondition {
		return fmt.Errorf("nothing to roll back for %s %s in %s: %s", t.Kind, t.OwnerFullName, t.Environment, st.Message())
	}
	return fmt.Errorf("app-registry-api Rollback(%s %s in %s): %w", t.Kind, t.OwnerFullName, t.Environment, err)
}

func rollbackSideOf(p *pb.Promotion) rollbackSide {
	return rollbackSide{
		PromotionID: p.GetPromotionId(),
		ArtifactID:  p.GetArtifactId(),
		Version:     p.GetVersion(),
		Digest:      p.GetDigest(),
	}
}

// rollbackStateName is the lowercase promotion state, e.g. "active", "pending_approval".
func rollbackStateName(s pb.PromotionState) string {
	return strings.ToLower(strings.TrimPrefix(s.String(), "PROMOTION_STATE_"))
}

// previewRollback computes the transition with a dry-run Rollback as the
// caller; it never writes. The caller's reason is sent unchanged, so the
// registry's above-dev reason rule surfaces here rather than at confirm.
func previewRollback(ctx context.Context, reg *RegistryClient, in rollbackIn) (rollbackPreview, error) {
	t, kind, err := resolveRollbackTarget(ctx, reg, in)
	if err != nil {
		return rollbackPreview{}, err
	}
	req := rollbackRequest(t, kind, in.Reason)
	req.DryRun = true
	resp, err := reg.Promotion.Rollback(ctx, req)
	if err != nil {
		return rollbackPreview{}, rollbackError(t, err)
	}
	return rollbackPreview{Target: t, From: rollbackSideOf(resp.GetSuperseded()), To: rollbackSideOf(resp.GetPromotion())}, nil
}

// performRollback issues the Rollback RPC with the caller's token and key;
// the registry deduplicates on the key, so a retry returns the original.
func performRollback(ctx context.Context, reg *RegistryClient, uiBaseURL string, in rollbackIn) (rollbackResult, error) {
	t, kind, err := resolveRollbackTarget(ctx, reg, in)
	if err != nil {
		return rollbackResult{}, err
	}
	req := rollbackRequest(t, kind, in.Reason)
	req.IdempotencyKey = in.IdempotencyKey
	resp, err := reg.Promotion.Rollback(ctx, req)
	if err != nil {
		return rollbackResult{}, rollbackError(t, err)
	}
	p := resp.GetPromotion()
	return rollbackResult{
		PromotionID: p.GetPromotionId(),
		URL:         PageURL(uiBaseURL, RefPromotion, p.GetPromotionId()),
		State:       rollbackStateName(p.GetState()),
		Target:      t,
		To:          rollbackSideOf(p),
	}, nil
}
