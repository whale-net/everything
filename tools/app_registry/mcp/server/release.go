package server

import (
	"context"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// GetReleaseToolName reads one release run, the data the UI's release run
// page (/releases/{id}) shows.
const GetReleaseToolName = "get_release"

type getReleaseIn struct {
	Release string `json:"release" jsonschema:"release run id, or a pasted web UI release run URL (<ui-base>/releases/{release_run_id})"`
}

type releaseOut struct {
	ReleaseRunID       string `json:"release_run_id"`
	URL                string `json:"url,omitempty"`
	TriggeredBy        string `json:"triggered_by"`
	RequestedScope     string `json:"requested_scope"`
	TemporalWorkflowID string `json:"temporal_workflow_id"`
	Dev                bool   `json:"dev"`
	// Terminal is true once every target has succeeded or failed.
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
	// NothingNewToPromote marks a succeeded target with no promotable artifact.
	NothingNewToPromote bool `json:"nothing_new_to_promote,omitempty"`
}

var errNotImplemented = errors.New("get_release: not implemented")

func registerGetRelease(srv *mcp.Server, reg *RegistryClient, uiBaseURL string) {
	mcp.AddTool(srv, &mcp.Tool{
		Name:        GetReleaseToolName,
		Description: "Read a release run by id or pasted web UI URL: per-target state, error detail, build and commit links, promotable artifact_id, and whether the run is terminal (read-only).",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in getReleaseIn) (*mcp.CallToolResult, releaseOut, error) {
		return nil, releaseOut{}, errNotImplemented
	})
}
