package server

import (
	"context"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
)

// GetReleaseFailureLogsToolName reads a release run's failed-build log tails,
// the block the UI's release run page shows for a failed run.
const GetReleaseFailureLogsToolName = "get_release_failure_logs"

type getReleaseFailureLogsIn struct {
	Release string `json:"release" jsonschema:"release run id, or a pasted web UI release run URL (<ui-base>/releases/{release_run_id})"`
}

type failureLogsOut struct {
	ReleaseRunID string `json:"release_run_id"`
	URL          string `json:"url,omitempty"`
	// Failures has one entry per failed build; empty when no target failed.
	Failures []failureLog `json:"failures"`
}

// failureLog is one failed build's result, shared by every target listed.
// Either the job/step/log fields are set, or Unavailable is.
type failureLog struct {
	Targets          []failureLogTarget `json:"targets"`
	GitHubActionsURL string             `json:"github_actions_url,omitempty"`
	FailingJobName   string             `json:"failing_job_name,omitempty"`
	FailingStepName  string             `json:"failing_step_name,omitempty"`
	// LogTail is the last 200 lines of the failing step's log.
	LogTail     string                 `json:"log_tail,omitempty"`
	Unavailable *failureLogUnavailable `json:"unavailable,omitempty"`
}

type failureLogTarget struct {
	OwnerFullName string `json:"owner_full_name"`
	Kind          string `json:"kind"`
	ErrorDetail   string `json:"error_detail,omitempty"`
}

// failureLogUnavailable says why no log tail was returned, e.g.
// "logs_expired" or "failed_after_build".
type failureLogUnavailable struct {
	Reason string `json:"reason"`
	Detail string `json:"detail,omitempty"`
}

func registerGetReleaseFailureLogs(srv *mcp.Server, reg *RegistryClient, uiBaseURL string) {
	mcp.AddTool(srv, &mcp.Tool{
		Name:        GetReleaseFailureLogsToolName,
		Annotations: ReadOnlyAnnotations(),
		Description: "Read a release run's failed-build logs by id or pasted web UI URL: per failed build, the failing job and step, the last 200 lines of the step log, the targets sharing it and the GitHub Actions link, or why the log is unavailable (read-only).",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in getReleaseFailureLogsIn) (*mcp.CallToolResult, failureLogsOut, error) {
		id, err := ResolveRef(in.Release, RefReleaseRun)
		if err != nil {
			return nil, failureLogsOut{}, err
		}
		callCtx, err := CallerContext(ctx, req)
		if err != nil {
			return nil, failureLogsOut{}, err
		}
		out, err := readFailureLogs(callCtx, reg, uiBaseURL, id)
		if err != nil {
			return nil, failureLogsOut{}, err
		}
		return nil, out, nil
	})
}

// readFailureLogs is one GetReleaseFailureLogs call; the registry server
// holds the GitHub credential, so every unavailable reason comes from it.
func readFailureLogs(ctx context.Context, reg *RegistryClient, uiBaseURL, id string) (failureLogsOut, error) {
	resp, err := reg.Release.GetReleaseFailureLogs(ctx, &pb.GetReleaseFailureLogsRequest{ReleaseRunId: id})
	if err != nil {
		return failureLogsOut{}, fmt.Errorf("app-registry-api GetReleaseFailureLogs(%q): %w", id, err)
	}
	out := failureLogsOut{
		ReleaseRunID: resp.GetReleaseRunId(),
		Failures:     make([]failureLog, 0, len(resp.GetFailures())),
	}
	if out.ReleaseRunID == "" {
		out.ReleaseRunID = id
	}
	out.URL = PageURL(uiBaseURL, RefReleaseRun, out.ReleaseRunID)
	for _, f := range resp.GetFailures() {
		fl := failureLog{
			Targets:          make([]failureLogTarget, 0, len(f.GetTargets())),
			GitHubActionsURL: f.GetGithubActionsUrl(),
			FailingJobName:   f.GetFailingJobName(),
			FailingStepName:  f.GetFailingStepName(),
			LogTail:          f.GetLogTail(),
		}
		for _, t := range f.GetTargets() {
			fl.Targets = append(fl.Targets, failureLogTarget{
				OwnerFullName: t.GetOwnerFullName(),
				Kind:          kindName(t.GetKind()),
				ErrorDetail:   t.GetErrorDetail(),
			})
		}
		if r := f.GetUnavailableReason(); r != pb.FailureLogUnavailableReason_FAILURE_LOG_UNAVAILABLE_REASON_UNSPECIFIED {
			fl.Unavailable = &failureLogUnavailable{
				Reason: unavailableReasonName(r),
				Detail: f.GetUnavailableDetail(),
			}
		}
		out.Failures = append(out.Failures, fl)
	}
	return out, nil
}

// unavailableReasonName is the lowercase reason, e.g. "logs_expired".
func unavailableReasonName(r pb.FailureLogUnavailableReason) string {
	return strings.ToLower(strings.TrimPrefix(r.String(), "FAILURE_LOG_UNAVAILABLE_REASON_"))
}
