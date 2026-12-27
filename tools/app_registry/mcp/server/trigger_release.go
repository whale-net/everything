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
	"github.com/whale-net/everything/tools/app_registry/releasescope"
)

// TriggerReleaseToolName starts a release of the targets the web UI's
// release-trigger picker resolves for a domain or an app/chart selection.
const TriggerReleaseToolName = "trigger_release"

// triggerReleaseIn selects targets by exactly one of Domain or Apps/Charts.
type triggerReleaseIn struct {
	Domain            string   `json:"domain,omitempty" jsonschema:"release every app and chart in this domain; set this or apps/charts, not both"`
	Apps              []string `json:"apps,omitempty" jsonschema:"app full names to release; combine with charts, not with domain"`
	Charts            []string `json:"charts,omitempty" jsonschema:"chart full names to release; combine with apps, not with domain"`
	IdempotencyKey    string   `json:"idempotency_key" jsonschema:"caller-chosen key; a retry with the same key returns the original release run"`
	ConfirmationToken string   `json:"confirmation_token,omitempty" jsonschema:"omit to get a preview and token; pass the token back with unchanged arguments to trigger"`
}

// triggerReleaseTarget is one resolved target, at the UI's default version
// selection (empty = default patch bump).
type triggerReleaseTarget struct {
	OwnerFullName    string `json:"owner_full_name"`
	Kind             string `json:"kind"`
	VersionSelection string `json:"version_selection"`
}

// triggerReleasePreview is the target list a confirmed call would release.
type triggerReleasePreview struct {
	Targets []triggerReleaseTarget `json:"targets"`
}

// triggerReleaseResult identifies the started (or deduplicated) release run.
type triggerReleaseResult struct {
	ReleaseRunID string `json:"release_run_id"`
	URL          string `json:"url"`
}

type triggerReleaseOut = confirm.Outcome[triggerReleasePreview, triggerReleaseResult]

func registerTriggerRelease(srv *mcp.Server, reg *RegistryClient, uiBaseURL string, confirmer *confirm.Confirmer) {
	mcp.AddTool(srv, &mcp.Tool{
		Name:        TriggerReleaseToolName,
		Annotations: DestructiveAnnotations(),
		Description: "Release a domain, or a list of apps and charts, at the default version bump. " +
			"Without confirmation_token returns the resolved targets and a token; call again with the token and identical arguments to trigger.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in triggerReleaseIn) (*mcp.CallToolResult, triggerReleaseOut, error) {
		return triggerRelease(ctx, req, reg, uiBaseURL, confirmer, in)
	})
}

// ErrReleaseInFlight wraps the registry's refusal when a selected target is
// already being released; nothing was started.
var ErrReleaseInFlight = errors.New("already releasing")

// triggerRelease resolves the selection exactly as the UI picker does, then
// gates the TriggerRelease write behind confirm.Gate.
func triggerRelease(ctx context.Context, req *mcp.CallToolRequest, reg *RegistryClient, uiBaseURL string, confirmer *confirm.Confirmer, in triggerReleaseIn) (*mcp.CallToolResult, triggerReleaseOut, error) {
	selections, scope, err := triggerSelections(in)
	if err != nil {
		return nil, triggerReleaseOut{}, err
	}
	callCtx, err := CallerContext(ctx, req)
	if err != nil {
		return nil, triggerReleaseOut{}, err
	}
	subject, ok := CallerSubject(req)
	if !ok {
		return nil, triggerReleaseOut{}, ErrNoBearerToken
	}

	resolve := func(ctx context.Context) ([]*pb.ReleaseTargetInput, error) {
		return releasescope.ResolveSelections(ctx, reg.App, selections)
	}
	out, err := confirm.Gate(callCtx, confirmer,
		confirm.Call{Tool: TriggerReleaseToolName, Args: in, Token: in.ConfirmationToken, Subject: subject},
		func(ctx context.Context) (triggerReleasePreview, error) {
			targets, err := resolve(ctx)
			if err != nil {
				return triggerReleasePreview{}, err
			}
			return triggerReleasePreview{Targets: previewTargets(targets)}, nil
		},
		func(ctx context.Context) (triggerReleaseResult, error) {
			targets, err := resolve(ctx)
			if err != nil {
				return triggerReleaseResult{}, err
			}
			key := in.IdempotencyKey
			resp, err := reg.Release.TriggerRelease(ctx, &pb.TriggerReleaseRequest{
				RequestedScope: scope,
				Targets:        targets,
				IdempotencyKey: &key,
			})
			if err != nil {
				if status.Code(err) == codes.FailedPrecondition {
					return triggerReleaseResult{}, fmt.Errorf("%w: %s", ErrReleaseInFlight, status.Convert(err).Message())
				}
				return triggerReleaseResult{}, fmt.Errorf("app-registry-api TriggerRelease: %w", err)
			}
			return triggerReleaseResult{
				ReleaseRunID: resp.GetReleaseRunId(),
				URL:          PageURL(uiBaseURL, RefReleaseRun, resp.GetReleaseRunId()),
			}, nil
		},
	)
	if err != nil {
		return nil, triggerReleaseOut{}, err
	}
	return nil, out, nil
}

// triggerSelections validates in and returns the picker tokens it selects
// plus the requested_scope recorded for display and the UI's Retry action.
func triggerSelections(in triggerReleaseIn) ([]string, string, error) {
	if strings.TrimSpace(in.IdempotencyKey) == "" {
		return nil, "", errors.New("idempotency_key is required")
	}
	domain := strings.TrimSpace(in.Domain)
	apps := nonEmpty(in.Apps)
	charts := nonEmpty(in.Charts)
	switch {
	case domain != "" && (len(apps) > 0 || len(charts) > 0):
		return nil, "", errors.New("set either domain or apps/charts, not both")
	case domain != "":
		return []string{releasescope.PickerKindDomain + ":" + domain}, domain, nil
	case len(apps) == 0 && len(charts) == 0:
		return nil, "", errors.New("set domain, or at least one app or chart")
	}
	selections := make([]string, 0, len(apps)+len(charts))
	for _, a := range apps {
		selections = append(selections, releasescope.PickerKindApp+":"+a)
	}
	for _, c := range charts {
		selections = append(selections, releasescope.PickerKindChart+":"+c)
	}
	return selections, strings.Join(append(append([]string{}, apps...), charts...), ","), nil
}

func nonEmpty(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func previewTargets(targets []*pb.ReleaseTargetInput) []triggerReleaseTarget {
	out := make([]triggerReleaseTarget, 0, len(targets))
	for _, t := range targets {
		out = append(out, triggerReleaseTarget{
			OwnerFullName:    t.GetOwnerFullName(),
			Kind:             kindName(t.GetKind()),
			VersionSelection: t.GetVersionSelection(),
		})
	}
	return out
}
