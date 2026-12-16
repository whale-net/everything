package handlers

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strconv"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
	"github.com/whale-net/everything/tools/app_registry/server/githubactions"
	"github.com/whale-net/everything/tools/app_registry/server/repository"
)

// GitHubActionsReader is the read-only GitHub Actions surface the failure-log
// read needs; *githubactions.Client satisfies it, tests supply a fake.
type GitHubActionsReader interface {
	RunJobs(ctx context.Context, runID int64) ([]githubactions.Job, error)
	JobLog(ctx context.Context, jobID int64) (string, error)
}

var _ GitHubActionsReader = (*githubactions.Client)(nil)

// ReleaseServerOption configures optional ReleaseServer dependencies.
type ReleaseServerOption func(*ReleaseServer)

// WithGitHubActions sets the client GetReleaseFailureLogs reads runs and logs
// through. Without it every failed build reports the credential as missing.
func WithGitHubActions(gh GitHubActionsReader) ReleaseServerOption {
	return func(s *ReleaseServer) { s.github = gh }
}

// failureLogTailLines is how many trailing lines of the failing step's log
// are returned.
const failureLogTailLines = 200

// GetReleaseFailureLogs returns, per failed build of a release run, the
// failing job, step and log tail, or the reason the log is unavailable.
// Failed targets whose build is the same GitHub job share one entry. GitHub
// errors never fail the RPC; they become unavailable reasons. Unauthenticated,
// same as GetRelease.
func (s *ReleaseServer) GetReleaseFailureLogs(ctx context.Context, req *pb.GetReleaseFailureLogsRequest) (*pb.GetReleaseFailureLogsResponse, error) {
	if req.GetReleaseRunId() == "" {
		return nil, status.Error(codes.InvalidArgument, "release_run_id is required")
	}
	run, targets, err := s.repo.ReleaseRuns().GetReleaseRun(ctx, req.GetReleaseRunId())
	if err != nil {
		return nil, mapRepoErr(err)
	}
	resp := &pb.GetReleaseFailureLogsResponse{ReleaseRunId: run.ReleaseRunID}

	var failed []repository.ReleaseRunTarget
	for _, t := range targets {
		if t.State == repository.ReleaseRunTargetStateFailed {
			failed = append(failed, t)
		}
	}
	if len(failed) == 0 {
		return resp, nil
	}

	whole := func(reason pb.FailureLogUnavailableReason, detail string) *pb.GetReleaseFailureLogsResponse {
		resp.Failures = []*pb.ReleaseFailureLog{{
			Targets:           failureLogTargets(failed),
			GithubActionsUrl:  run.BuildRefRunURL,
			UnavailableReason: reason,
			UnavailableDetail: detail,
		}}
		return resp
	}

	if run.BuildRefRunID == "" {
		return whole(pb.FailureLogUnavailableReason_FAILURE_LOG_UNAVAILABLE_REASON_BUILD_NEVER_STARTED,
			"no GitHub Actions run was recorded for this release run"), nil
	}
	runID, perr := strconv.ParseInt(run.BuildRefRunID, 10, 64)
	if perr != nil {
		return whole(pb.FailureLogUnavailableReason_FAILURE_LOG_UNAVAILABLE_REASON_BUILD_NEVER_STARTED,
			fmt.Sprintf("recorded GitHub Actions run id %q is not numeric", run.BuildRefRunID)), nil
	}
	if s.github == nil {
		return whole(pb.FailureLogUnavailableReason_FAILURE_LOG_UNAVAILABLE_REASON_CREDENTIAL_MISSING_OR_EXPIRED,
			"no GitHub Actions credential is configured on the registry server"), nil
	}

	jobs, err := s.github.RunJobs(ctx, runID)
	if err != nil {
		reason, detail := unavailableFromGitHubErr(err)
		logFailureLogErr(ctx, run.ReleaseRunID, err)
		return whole(reason, detail), nil
	}
	if len(jobs) == 0 {
		return whole(pb.FailureLogUnavailableReason_FAILURE_LOG_UNAVAILABLE_REASON_BUILD_NEVER_STARTED,
			"the GitHub Actions run recorded no jobs"), nil
	}

	failedJobs := failingJobs(jobs)
	if len(failedJobs) == 0 {
		return whole(pb.FailureLogUnavailableReason_FAILURE_LOG_UNAVAILABLE_REASON_FAILED_AFTER_BUILD,
			"the GitHub Actions build did not fail; see each target's error_detail"), nil
	}

	// Group failed targets by the job that built them, in failing-job order.
	byJob := make(map[int64][]repository.ReleaseRunTarget)
	for _, t := range failed {
		j := jobForTarget(failedJobs, t.OwnerFullName)
		byJob[j.ID] = append(byJob[j.ID], t)
	}
	for _, j := range failedJobs {
		ts, ok := byJob[j.ID]
		if !ok {
			continue
		}
		entry := &pb.ReleaseFailureLog{
			Targets:          failureLogTargets(ts),
			GithubActionsUrl: run.BuildRefRunURL,
			FailingJobName:   j.Name,
			FailingStepName:  failingStepName(j),
		}
		raw, lerr := s.github.JobLog(ctx, j.ID)
		if lerr != nil {
			entry.UnavailableReason, entry.UnavailableDetail = unavailableFromGitHubErr(lerr)
			logFailureLogErr(ctx, run.ReleaseRunID, lerr)
		} else {
			entry.LogTail = tailLines(failingStepSection(raw), failureLogTailLines)
		}
		resp.Failures = append(resp.Failures, entry)
	}
	return resp, nil
}

func failureLogTargets(ts []repository.ReleaseRunTarget) []*pb.FailureLogTarget {
	out := make([]*pb.FailureLogTarget, 0, len(ts))
	for _, t := range ts {
		out = append(out, &pb.FailureLogTarget{
			OwnerFullName: t.OwnerFullName,
			Kind:          artifactKindToPB(t.Kind),
			ErrorDetail:   t.ErrorDetail,
		})
	}
	return out
}

// unavailableFromGitHubErr maps a githubactions typed error to a reason.
func unavailableFromGitHubErr(err error) (pb.FailureLogUnavailableReason, string) {
	switch {
	case errors.Is(err, githubactions.ErrCredentialMissing):
		return pb.FailureLogUnavailableReason_FAILURE_LOG_UNAVAILABLE_REASON_CREDENTIAL_MISSING_OR_EXPIRED,
			"no GitHub Actions credential is configured on the registry server"
	case errors.Is(err, githubactions.ErrCredentialInvalid):
		return pb.FailureLogUnavailableReason_FAILURE_LOG_UNAVAILABLE_REASON_CREDENTIAL_MISSING_OR_EXPIRED,
			"the registry server's GitHub Actions credential is invalid or expired"
	case errors.Is(err, githubactions.ErrLogsExpired):
		return pb.FailureLogUnavailableReason_FAILURE_LOG_UNAVAILABLE_REASON_LOGS_EXPIRED,
			"GitHub no longer holds this run's logs"
	case errors.Is(err, githubactions.ErrRateLimited):
		return pb.FailureLogUnavailableReason_FAILURE_LOG_UNAVAILABLE_REASON_GITHUB_UNREACHABLE, "rate limited"
	default:
		return pb.FailureLogUnavailableReason_FAILURE_LOG_UNAVAILABLE_REASON_GITHUB_UNREACHABLE, "GitHub could not be reached"
	}
}

// logFailureLogErr records a GitHub read failure the RPC turned into an
// unavailable reason; the read still completes, so WARNING.
func logFailureLogErr(ctx context.Context, releaseRunID string, err error) {
	releaseLog.WarnContext(ctx, "failure-log read could not fetch from GitHub",
		slog.String("release_run_id", releaseRunID),
		slog.String("error", err.Error()))
}

// failingJobs returns the run's failed jobs: failures and timeouts first,
// then cancellations, each in GitHub's order.
func failingJobs(jobs []githubactions.Job) []githubactions.Job {
	var hard, cancelled []githubactions.Job
	for _, j := range jobs {
		switch j.Conclusion {
		case "failure", "timed_out":
			hard = append(hard, j)
		case "cancelled":
			cancelled = append(cancelled, j)
		}
	}
	return append(hard, cancelled...)
}

// jobForTarget picks the failed job that built ownerFullName: a matrix job
// naming the target (e.g. "Build Firmware (<target>)"), else the first
// failed job, which the batch's shared targets all point at.
func jobForTarget(failedJobs []githubactions.Job, ownerFullName string) githubactions.Job {
	if ownerFullName != "" {
		for _, j := range failedJobs {
			if strings.Contains(j.Name, "("+ownerFullName+")") {
				return j
			}
		}
	}
	for _, j := range failedJobs {
		if !isTargetMatrixJob(j.Name) {
			return j
		}
	}
	return failedJobs[0]
}

// isTargetMatrixJob reports whether a job name carries a matrix suffix,
// i.e. builds one specific target rather than the batch.
func isTargetMatrixJob(name string) bool {
	return strings.HasSuffix(name, ")") && strings.Contains(name, " (")
}

// failingStepName is the name of the job's first failed step, if any.
func failingStepName(j githubactions.Job) string {
	for _, conclusion := range []string{"failure", "timed_out", "cancelled"} {
		for _, st := range j.Steps {
			if st.Conclusion == conclusion {
				return st.Name
			}
		}
	}
	return ""
}

// logTimestamp matches the ISO timestamp GitHub prefixes every log line with.
var logTimestamp = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?Z `)

// failingStepSection narrows a job log to the failing step: from the last
// "##[group]Run" step header before the last "##[error]" line, through that
// error. Without an error marker the whole log is returned. Line timestamps
// are stripped.
func failingStepSection(raw string) string {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	for i, l := range lines {
		lines[i] = logTimestamp.ReplaceAllString(l, "")
	}
	end := -1
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.HasPrefix(lines[i], "##[error]") {
			end = i
			break
		}
	}
	if end < 0 {
		return strings.Join(lines, "\n")
	}
	start := 0
	for i := end; i >= 0; i-- {
		if strings.HasPrefix(lines[i], "##[group]Run ") {
			start = i
			break
		}
	}
	return strings.Join(lines[start:end+1], "\n")
}

// tailLines returns the last n lines of s (all of it if shorter), without a
// trailing newline.
func tailLines(s string, n int) string {
	s = strings.TrimRight(s, "\n")
	if s == "" {
		return ""
	}
	lines := strings.Split(s, "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}
