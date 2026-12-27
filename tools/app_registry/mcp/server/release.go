package server

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
)

// GetReleaseToolName reads one release run, the data the UI's release run
// page (/releases/{id}) shows.
const GetReleaseToolName = "get_release"

type getReleaseIn struct {
	Release string `json:"release" jsonschema:"release run id, or a pasted web UI release run URL (<ui-base>/releases/{release_run_id})"`
}

type releaseOut struct {
	ReleaseRunID   string `json:"release_run_id"`
	URL            string `json:"url,omitempty"`
	TriggeredBy    string `json:"triggered_by"`
	RequestedScope string `json:"requested_scope"`
	// ResolvedPlanJSON is the plan resolved at trigger time, as JSON.
	ResolvedPlanJSON   string `json:"resolved_plan_json,omitempty"`
	TemporalWorkflowID string `json:"temporal_workflow_id"`
	Dev                bool   `json:"dev"`
	// Terminal is true once the run has targets and every one has succeeded
	// or failed.
	Terminal bool            `json:"terminal"`
	Targets  []releaseTarget `json:"targets"`
}

type releaseTarget struct {
	OwnerFullName  string `json:"owner_full_name"`
	Kind           string `json:"kind"`
	State          string `json:"state"`
	StateChangedAt int64  `json:"state_changed_at"`
	ErrorDetail    string `json:"error_detail,omitempty"`
	BuildID        string `json:"build_id,omitempty"`
	BuildURL       string `json:"build_url,omitempty"`
	GitSha         string `json:"git_sha,omitempty"`
	CommitURL      string `json:"commit_url,omitempty"`
	// ArtifactID is the promote tool's artifact_id for what this target
	// published, or for its pinned digest.
	ArtifactID string `json:"artifact_id,omitempty"`
	// NothingNewToPromote marks a succeeded target with no promotable artifact,
	// e.g. a pinned digest the target does not own.
	NothingNewToPromote bool `json:"nothing_new_to_promote,omitempty"`
}

func registerGetRelease(srv *mcp.Server, reg *RegistryClient, uiBaseURL string) {
	mcp.AddTool(srv, &mcp.Tool{
		Name:        GetReleaseToolName,
		Annotations: ReadOnlyAnnotations(),
		Description: "Read a release run by id or pasted web UI URL: per-target state, error detail, build and commit links, promotable artifact_id, and whether the run is terminal (read-only).",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in getReleaseIn) (*mcp.CallToolResult, releaseOut, error) {
		id, err := ResolveRef(in.Release, RefReleaseRun)
		if err != nil {
			return nil, releaseOut{}, err
		}
		callCtx, err := CallerContext(ctx, req)
		if err != nil {
			return nil, releaseOut{}, err
		}
		out, err := readRelease(callCtx, reg, uiBaseURL, id)
		if err != nil {
			return nil, releaseOut{}, err
		}
		return nil, out, nil
	})
}

// readRelease is one GetRelease plus one GetBuild per distinct build_id for
// the commit, the same reads the UI release run page makes.
func readRelease(ctx context.Context, reg *RegistryClient, uiBaseURL, id string) (releaseOut, error) {
	resp, err := reg.Release.GetRelease(ctx, &pb.GetReleaseRequest{ReleaseRunId: id})
	if err != nil {
		return releaseOut{}, fmt.Errorf("app-registry-api GetRelease(%q): %w", id, err)
	}
	out := releaseOut{
		ReleaseRunID:       resp.GetReleaseRunId(),
		TriggeredBy:        resp.GetTriggeredBy(),
		RequestedScope:     resp.GetRequestedScope(),
		ResolvedPlanJSON:   resp.GetResolvedPlanJson(),
		TemporalWorkflowID: resp.GetTemporalWorkflowId(),
		Dev:                resp.GetDev(),
		Targets:            make([]releaseTarget, 0, len(resp.GetTargets())),
	}
	if out.ReleaseRunID == "" {
		out.ReleaseRunID = id
	}
	out.URL = PageURL(uiBaseURL, RefReleaseRun, out.ReleaseRunID)

	builds := map[string]*pb.Build{}
	out.Terminal = len(resp.GetTargets()) > 0
	for _, t := range resp.GetTargets() {
		rt := releaseTarget{
			OwnerFullName:  t.GetOwnerFullName(),
			Kind:           kindName(t.GetKind()),
			State:          targetStateName(t.GetState()),
			StateChangedAt: t.GetStateChangedAt(),
			ErrorDetail:    t.GetErrorDetail(),
			BuildID:        t.GetBuildId(),
			ArtifactID:     t.GetArtifactId(),
		}
		terminal := isTerminalTargetState(t.GetState())
		out.Terminal = out.Terminal && terminal
		if t.GetState() == pb.ReleaseRunTargetState_RELEASE_RUN_TARGET_STATE_SUCCEEDED && rt.ArtifactID == "" {
			rt.NothingNewToPromote = true
		}
		if b := lookupBuild(ctx, reg, builds, t.GetBuildId()); b != nil {
			rt.GitSha = b.GetGitSha()
			if rt.GitSha != "" {
				rt.CommitURL = commitURLPrefix + rt.GitSha
			}
			rt.BuildURL = buildPageURL(uiBaseURL, b.GetWorkflowRunId())
		}
		out.Targets = append(out.Targets, rt)
	}
	return out, nil
}

// lookupBuild memoizes GetBuild per build_id within one call. A failed lookup
// leaves the commit and build links empty, as the UI renders "unknown".
func lookupBuild(ctx context.Context, reg *RegistryClient, cache map[string]*pb.Build, buildID string) *pb.Build {
	if buildID == "" || reg.Artifact == nil {
		return nil
	}
	if b, ok := cache[buildID]; ok {
		return b
	}
	var b *pb.Build
	if resp, err := reg.Artifact.GetBuild(ctx, &pb.GetBuildRequest{BuildId: buildID}); err == nil {
		b = resp.GetBuild()
	}
	cache[buildID] = b
	return b
}

// commitURLPrefix matches the UI's githubCommitURL (ui/handlers_builds.go).
const commitURLPrefix = "https://github.com/whale-net/everything/commit/"

// buildPageURL is the UI build detail page, keyed by workflow run id.
func buildPageURL(uiBaseURL, workflowRunID string) string {
	base := strings.TrimRight(uiBaseURL, "/")
	if base == "" || workflowRunID == "" {
		return ""
	}
	return base + "/builds/" + url.PathEscape(workflowRunID)
}

func isTerminalTargetState(s pb.ReleaseRunTargetState) bool {
	return s == pb.ReleaseRunTargetState_RELEASE_RUN_TARGET_STATE_SUCCEEDED ||
		s == pb.ReleaseRunTargetState_RELEASE_RUN_TARGET_STATE_FAILED
}

// targetStateName is the lowercase state, e.g. "succeeded", "awaiting_approval".
func targetStateName(s pb.ReleaseRunTargetState) string {
	return strings.ToLower(strings.TrimPrefix(s.String(), "RELEASE_RUN_TARGET_STATE_"))
}

// kindName is the lowercase artifact kind, e.g. "image", "chart".
func kindName(k pb.ArtifactKind) string {
	return strings.ToLower(strings.TrimPrefix(k.String(), "ARTIFACT_KIND_"))
}
