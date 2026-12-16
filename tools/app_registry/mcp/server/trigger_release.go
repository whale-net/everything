package server

import (
	"context"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/whale-net/everything/tools/app_registry/mcp/server/confirm"
)

// TriggerReleaseToolName starts a release of the targets the web UI's
// release-trigger picker resolves for a domain or an app/chart selection.
const TriggerReleaseToolName = "trigger_release"

// errTriggerReleaseNotImplemented is returned until the tool's handler lands.
var errTriggerReleaseNotImplemented = errors.New("trigger_release: not implemented")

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

func registerTriggerRelease(srv *mcp.Server, reg *RegistryClient, confirmer *confirm.Confirmer) {
	mcp.AddTool(srv, &mcp.Tool{
		Name: TriggerReleaseToolName,
		Description: "Release a domain, or a list of apps and charts, at the default version bump. " +
			"Without confirmation_token returns the resolved targets and a token; call again with the token and identical arguments to trigger.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in triggerReleaseIn) (*mcp.CallToolResult, triggerReleaseOut, error) {
		return triggerRelease(ctx, req, reg, confirmer, in)
	})
}

func triggerRelease(_ context.Context, _ *mcp.CallToolRequest, _ *RegistryClient, _ *confirm.Confirmer, _ triggerReleaseIn) (*mcp.CallToolResult, triggerReleaseOut, error) {
	return nil, triggerReleaseOut{}, errTriggerReleaseNotImplemented
}
