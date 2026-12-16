package handlers

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
	"github.com/whale-net/everything/tools/app_registry/server/githubactions"
	"github.com/whale-net/everything/tools/app_registry/server/repository"
	"github.com/whale-net/everything/tools/app_registry/server/repository/fake"
	"google.golang.org/grpc/codes"
)

const (
	testRunID  = "4242"
	testRunURL = "https://github.com/whale-net/everything/actions/runs/4242"
)

// fakeActions is a GitHubActionsReader serving canned jobs and per-job logs.
type fakeActions struct {
	jobs    []githubactions.Job
	jobsErr error
	logs    map[int64]string
	logErrs map[int64]error

	runJobsCalls []int64
	jobLogCalls  []int64
}

func (f *fakeActions) RunJobs(_ context.Context, runID int64) ([]githubactions.Job, error) {
	f.runJobsCalls = append(f.runJobsCalls, runID)
	return f.jobs, f.jobsErr
}

func (f *fakeActions) JobLog(_ context.Context, jobID int64) (string, error) {
	f.jobLogCalls = append(f.jobLogCalls, jobID)
	if err := f.logErrs[jobID]; err != nil {
		return "", err
	}
	return f.logs[jobID], nil
}

// failedRun triggers a release of owners, records runID as its GitHub run
// (when non-empty) and moves the first nFailed targets to failed.
func failedRun(t *testing.T, srv *ReleaseServer, repo repository.Registry, runID string, nFailed int, owners ...string) string {
	t.Helper()
	ctx := context.Background()
	var inputs []*pb.ReleaseTargetInput
	for _, o := range owners {
		inputs = append(inputs, target(o, pb.ArtifactKind_ARTIFACT_KIND_IMAGE, ""))
	}
	created, err := srv.TriggerRelease(authedCtx(), triggerReq("demo", inputs...))
	if err != nil {
		t.Fatalf("TriggerRelease: %v", err)
	}
	if runID != "" {
		if err := repo.ReleaseRuns().SetBuildRef(ctx, created.ReleaseRunId, runID, testRunURL); err != nil {
			t.Fatalf("SetBuildRef: %v", err)
		}
	}
	_, targets, err := repo.ReleaseRuns().GetReleaseRun(ctx, created.ReleaseRunId)
	if err != nil {
		t.Fatalf("GetReleaseRun: %v", err)
	}
	byOwner := map[string]repository.ReleaseRunTarget{}
	for _, tg := range targets {
		byOwner[tg.OwnerFullName] = tg
	}
	for _, o := range owners[:nFailed] {
		id := byOwner[o].ReleaseRunTargetID
		if err := repo.ReleaseRuns().UpdateTargetState(ctx, id, repository.ReleaseRunTargetStateBuilding, "", ""); err != nil {
			t.Fatalf("UpdateTargetState(building): %v", err)
		}
		if err := repo.ReleaseRuns().UpdateTargetState(ctx, id, repository.ReleaseRunTargetStateFailed, "", "detail for "+o); err != nil {
			t.Fatalf("UpdateTargetState(failed): %v", err)
		}
	}
	return created.ReleaseRunId
}

func getFailureLogs(t *testing.T, srv *ReleaseServer, id string) *pb.GetReleaseFailureLogsResponse {
	t.Helper()
	resp, err := srv.GetReleaseFailureLogs(context.Background(), &pb.GetReleaseFailureLogsRequest{ReleaseRunId: id})
	if err != nil {
		t.Fatalf("GetReleaseFailureLogs: %v", err)
	}
	if resp.ReleaseRunId != id {
		t.Fatalf("release_run_id = %q, want %q", resp.ReleaseRunId, id)
	}
	return resp
}

func onlyFailure(t *testing.T, resp *pb.GetReleaseFailureLogsResponse) *pb.ReleaseFailureLog {
	t.Helper()
	if len(resp.Failures) != 1 {
		t.Fatalf("expected 1 failure entry, got %d: %v", len(resp.Failures), resp.Failures)
	}
	return resp.Failures[0]
}

func targetOwners(f *pb.ReleaseFailureLog) []string {
	var out []string
	for _, tg := range f.Targets {
		out = append(out, tg.OwnerFullName)
	}
	return out
}

func buildJob(id int64, name, conclusion string, steps ...githubactions.Step) githubactions.Job {
	return githubactions.Job{ID: id, Name: name, Status: "completed", Conclusion: conclusion, Steps: steps}
}

func ghStep(n int, name, conclusion string) githubactions.Step {
	return githubactions.Step{Number: n, Name: name, Status: "completed", Conclusion: conclusion}
}

// stepLog builds a GitHub job log: a passing setup step, then a failing
// "Run bazel" step with n numbered lines and an error marker.
func stepLog(n int) string {
	var b strings.Builder
	b.WriteString("2026-12-15T10:00:00.0000000Z ##[group]Run actions/checkout@v4\n")
	b.WriteString("2026-12-15T10:00:01.0000000Z checkout ok\n")
	b.WriteString("2026-12-15T10:00:02.0000000Z ##[endgroup]\n")
	b.WriteString("2026-12-15T10:00:03.0000000Z ##[group]Run bazel build //...\n")
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "2026-12-15T10:00:04.0000000Z line %d\n", i)
	}
	b.WriteString("2026-12-15T10:00:05.0000000Z ##[error]Process completed with exit code 1.\n")
	b.WriteString("2026-12-15T10:00:06.0000000Z Post job cleanup.\n")
	return b.String()
}

func TestGetReleaseFailureLogs_InvalidArgumentAndNotFound(t *testing.T) {
	srv, _ := newReleaseFixture()
	_, err := srv.GetReleaseFailureLogs(context.Background(), &pb.GetReleaseFailureLogsRequest{})
	requireCode(t, err, codes.InvalidArgument, "GetReleaseFailureLogs (empty id)")
	_, err = srv.GetReleaseFailureLogs(context.Background(), &pb.GetReleaseFailureLogsRequest{ReleaseRunId: "does-not-exist"})
	requireCode(t, err, codes.NotFound, "GetReleaseFailureLogs (missing)")
}

func TestGetReleaseFailureLogs_NoFailedTargets(t *testing.T) {
	gh := &fakeActions{}
	repo := fake.New()
	srv := NewReleaseServer(repo, nil, nil, WithGitHubActions(gh))
	id := failedRun(t, srv, repo, testRunID, 0, "demo-svc")

	resp := getFailureLogs(t, srv, id)
	if len(resp.Failures) != 0 {
		t.Fatalf("expected no failures, got %v", resp.Failures)
	}
	if len(gh.runJobsCalls) != 0 {
		t.Fatalf("expected no GitHub calls, got %v", gh.runJobsCalls)
	}
}

func TestGetReleaseFailureLogs_BuildNeverStarted(t *testing.T) {
	gh := &fakeActions{}
	repo := fake.New()
	srv := NewReleaseServer(repo, nil, nil, WithGitHubActions(gh))
	id := failedRun(t, srv, repo, "", 1, "demo-svc")

	f := onlyFailure(t, getFailureLogs(t, srv, id))
	if f.UnavailableReason != pb.FailureLogUnavailableReason_FAILURE_LOG_UNAVAILABLE_REASON_BUILD_NEVER_STARTED {
		t.Fatalf("reason = %v, want BUILD_NEVER_STARTED", f.UnavailableReason)
	}
	if f.LogTail != "" || f.FailingJobName != "" {
		t.Fatalf("expected no job/log, got %q/%q", f.FailingJobName, f.LogTail)
	}
	if got := targetOwners(f); len(got) != 1 || got[0] != "demo-svc" {
		t.Fatalf("targets = %v", got)
	}
	if len(gh.runJobsCalls) != 0 {
		t.Fatalf("expected no GitHub calls, got %v", gh.runJobsCalls)
	}
}

func TestGetReleaseFailureLogs_RunWithNoJobsIsBuildNeverStarted(t *testing.T) {
	repo := fake.New()
	srv := NewReleaseServer(repo, nil, nil, WithGitHubActions(&fakeActions{}))
	id := failedRun(t, srv, repo, testRunID, 1, "demo-svc")

	f := onlyFailure(t, getFailureLogs(t, srv, id))
	if f.UnavailableReason != pb.FailureLogUnavailableReason_FAILURE_LOG_UNAVAILABLE_REASON_BUILD_NEVER_STARTED {
		t.Fatalf("reason = %v, want BUILD_NEVER_STARTED", f.UnavailableReason)
	}
	if f.GithubActionsUrl != testRunURL {
		t.Fatalf("github_actions_url = %q, want %q", f.GithubActionsUrl, testRunURL)
	}
}

// TestGetReleaseFailureLogs_CredentialUnset covers a server started with no
// GitHub Actions credential: the read still succeeds with a reason and link.
func TestGetReleaseFailureLogs_CredentialUnset(t *testing.T) {
	srv, repo := newReleaseFixture()
	id := failedRun(t, srv, repo, testRunID, 1, "demo-svc")

	f := onlyFailure(t, getFailureLogs(t, srv, id))
	if f.UnavailableReason != pb.FailureLogUnavailableReason_FAILURE_LOG_UNAVAILABLE_REASON_CREDENTIAL_MISSING_OR_EXPIRED {
		t.Fatalf("reason = %v, want CREDENTIAL_MISSING_OR_EXPIRED", f.UnavailableReason)
	}
	if f.GithubActionsUrl != testRunURL {
		t.Fatalf("github_actions_url = %q, want %q", f.GithubActionsUrl, testRunURL)
	}
	if f.UnavailableDetail == "" {
		t.Fatalf("expected an unavailable_detail")
	}
}

func TestGetReleaseFailureLogs_GitHubErrorsBecomeReasons(t *testing.T) {
	tests := []struct {
		name       string
		err        error
		want       pb.FailureLogUnavailableReason
		wantDetail string
	}{
		{"credential missing", fmt.Errorf("mint: %w", githubactions.ErrCredentialMissing), pb.FailureLogUnavailableReason_FAILURE_LOG_UNAVAILABLE_REASON_CREDENTIAL_MISSING_OR_EXPIRED, ""},
		{"credential invalid", fmt.Errorf("mint: %w", githubactions.ErrCredentialInvalid), pb.FailureLogUnavailableReason_FAILURE_LOG_UNAVAILABLE_REASON_CREDENTIAL_MISSING_OR_EXPIRED, ""},
		{"logs expired", fmt.Errorf("jobs: %w", githubactions.ErrLogsExpired), pb.FailureLogUnavailableReason_FAILURE_LOG_UNAVAILABLE_REASON_LOGS_EXPIRED, ""},
		{"unreachable", fmt.Errorf("jobs: %w", githubactions.ErrUnreachable), pb.FailureLogUnavailableReason_FAILURE_LOG_UNAVAILABLE_REASON_GITHUB_UNREACHABLE, ""},
		{"rate limited", fmt.Errorf("jobs: %w", githubactions.ErrRateLimited), pb.FailureLogUnavailableReason_FAILURE_LOG_UNAVAILABLE_REASON_GITHUB_UNREACHABLE, "rate limited"},
		{"untyped", errors.New("dial tcp: connection refused"), pb.FailureLogUnavailableReason_FAILURE_LOG_UNAVAILABLE_REASON_GITHUB_UNREACHABLE, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := fake.New()
			srv := NewReleaseServer(repo, nil, nil, WithGitHubActions(&fakeActions{jobsErr: tt.err}))
			id := failedRun(t, srv, repo, testRunID, 1, "demo-svc")

			f := onlyFailure(t, getFailureLogs(t, srv, id))
			if f.UnavailableReason != tt.want {
				t.Fatalf("reason = %v, want %v", f.UnavailableReason, tt.want)
			}
			if tt.wantDetail != "" && f.UnavailableDetail != tt.wantDetail {
				t.Fatalf("detail = %q, want %q", f.UnavailableDetail, tt.wantDetail)
			}
			if f.GithubActionsUrl != testRunURL {
				t.Fatalf("github_actions_url = %q, want %q", f.GithubActionsUrl, testRunURL)
			}
		})
	}
}

// TestGetReleaseFailureLogs_FailedAfterBuild covers a target that failed
// after a successful GitHub build: the reason points at error_detail.
func TestGetReleaseFailureLogs_FailedAfterBuild(t *testing.T) {
	gh := &fakeActions{jobs: []githubactions.Job{
		buildJob(1, "Build", "success", ghStep(1, "Run bazel", "success")),
	}}
	repo := fake.New()
	srv := NewReleaseServer(repo, nil, nil, WithGitHubActions(gh))
	id := failedRun(t, srv, repo, testRunID, 1, "demo-svc")

	f := onlyFailure(t, getFailureLogs(t, srv, id))
	if f.UnavailableReason != pb.FailureLogUnavailableReason_FAILURE_LOG_UNAVAILABLE_REASON_FAILED_AFTER_BUILD {
		t.Fatalf("reason = %v, want FAILED_AFTER_BUILD", f.UnavailableReason)
	}
	if !strings.Contains(f.UnavailableDetail, "error_detail") {
		t.Fatalf("detail %q should point to error_detail", f.UnavailableDetail)
	}
	if len(f.Targets) != 1 || f.Targets[0].ErrorDetail != "detail for demo-svc" {
		t.Fatalf("targets = %v, want error_detail carried through", f.Targets)
	}
	if len(gh.jobLogCalls) != 0 {
		t.Fatalf("expected no job log fetch, got %v", gh.jobLogCalls)
	}
}

func TestGetReleaseFailureLogs_JobLogErrorKeepsJobAndStep(t *testing.T) {
	gh := &fakeActions{
		jobs: []githubactions.Job{
			buildJob(7, "Build", "failure", ghStep(1, "Checkout", "success"), ghStep(2, "Run bazel", "failure")),
		},
		logErrs: map[int64]error{7: fmt.Errorf("log: %w", githubactions.ErrLogsExpired)},
	}
	repo := fake.New()
	srv := NewReleaseServer(repo, nil, nil, WithGitHubActions(gh))
	id := failedRun(t, srv, repo, testRunID, 1, "demo-svc")

	f := onlyFailure(t, getFailureLogs(t, srv, id))
	if f.UnavailableReason != pb.FailureLogUnavailableReason_FAILURE_LOG_UNAVAILABLE_REASON_LOGS_EXPIRED {
		t.Fatalf("reason = %v, want LOGS_EXPIRED", f.UnavailableReason)
	}
	if f.FailingJobName != "Build" || f.FailingStepName != "Run bazel" {
		t.Fatalf("job/step = %q/%q, want Build/Run bazel", f.FailingJobName, f.FailingStepName)
	}
	if f.LogTail != "" {
		t.Fatalf("expected empty log_tail, got %q", f.LogTail)
	}
}

func TestGetReleaseFailureLogs_LogTail(t *testing.T) {
	tests := []struct {
		name      string
		lines     int
		wantLines int
		wantFirst string
	}{
		// The step header, numbered lines and error line make the section.
		{"shorter than tail", 10, 12, "##[group]Run bazel build //..."},
		{"longer than tail", 500, failureLogTailLines, "line 302"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gh := &fakeActions{
				jobs: []githubactions.Job{
					buildJob(1, "Setup", "success"),
					buildJob(7, "Build", "failure", ghStep(1, "Checkout", "success"), ghStep(2, "Run bazel", "failure"), ghStep(3, "Post", "skipped")),
				},
				logs: map[int64]string{7: stepLog(tt.lines)},
			}
			repo := fake.New()
			srv := NewReleaseServer(repo, nil, nil, WithGitHubActions(gh))
			id := failedRun(t, srv, repo, testRunID, 1, "demo-svc")

			f := onlyFailure(t, getFailureLogs(t, srv, id))
			if f.UnavailableReason != pb.FailureLogUnavailableReason_FAILURE_LOG_UNAVAILABLE_REASON_UNSPECIFIED {
				t.Fatalf("reason = %v, want unset", f.UnavailableReason)
			}
			if f.FailingJobName != "Build" || f.FailingStepName != "Run bazel" {
				t.Fatalf("job/step = %q/%q, want Build/Run bazel", f.FailingJobName, f.FailingStepName)
			}
			if f.GithubActionsUrl != testRunURL {
				t.Fatalf("github_actions_url = %q", f.GithubActionsUrl)
			}
			lines := strings.Split(f.LogTail, "\n")
			if len(lines) != tt.wantLines {
				t.Fatalf("log_tail has %d lines, want %d", len(lines), tt.wantLines)
			}
			if lines[0] != tt.wantFirst {
				t.Fatalf("first line = %q, want %q", lines[0], tt.wantFirst)
			}
			if last := lines[len(lines)-1]; last != "##[error]Process completed with exit code 1." {
				t.Fatalf("last line = %q, want the error marker", last)
			}
			if strings.Contains(f.LogTail, "checkout ok") || strings.Contains(f.LogTail, "Post job cleanup") {
				t.Fatalf("log_tail leaked lines outside the failing step: %q", f.LogTail)
			}
			if strings.Contains(f.LogTail, "2026-12-15T") {
				t.Fatalf("log_tail kept timestamps: %q", f.LogTail)
			}
			if len(gh.runJobsCalls) != 1 || gh.runJobsCalls[0] != 4242 {
				t.Fatalf("RunJobs calls = %v, want [4242]", gh.runJobsCalls)
			}
		})
	}
}

// TestGetReleaseFailureLogs_SharedBuild covers failed targets built by one
// failing job: they share one entry and one log fetch.
func TestGetReleaseFailureLogs_SharedBuild(t *testing.T) {
	gh := &fakeActions{
		jobs: []githubactions.Job{
			buildJob(7, "Build", "failure", ghStep(1, "Run bazel", "failure")),
		},
		logs: map[int64]string{7: stepLog(3)},
	}
	repo := fake.New()
	srv := NewReleaseServer(repo, nil, nil, WithGitHubActions(gh))
	id := failedRun(t, srv, repo, testRunID, 2, "svc-a", "svc-b", "svc-ok")

	f := onlyFailure(t, getFailureLogs(t, srv, id))
	owners := targetOwners(f)
	if len(owners) != 2 || !contains(owners, "svc-a") || !contains(owners, "svc-b") {
		t.Fatalf("targets = %v, want svc-a and svc-b only", owners)
	}
	if len(gh.jobLogCalls) != 1 {
		t.Fatalf("expected one shared log fetch, got %v", gh.jobLogCalls)
	}
	if !strings.Contains(f.LogTail, "line 3") {
		t.Fatalf("log_tail = %q", f.LogTail)
	}
}

// TestGetReleaseFailureLogs_MatrixJobsPerTarget covers per-target matrix
// jobs: each failed target gets the entry of the job naming it.
func TestGetReleaseFailureLogs_MatrixJobsPerTarget(t *testing.T) {
	gh := &fakeActions{
		jobs: []githubactions.Job{
			buildJob(7, "Build Firmware (svc-a)", "failure", ghStep(1, "Compile a", "failure")),
			buildJob(8, "Build Firmware (svc-b)", "timed_out", ghStep(1, "Compile b", "timed_out")),
		},
		logs: map[int64]string{7: stepLog(1), 8: stepLog(2)},
	}
	repo := fake.New()
	srv := NewReleaseServer(repo, nil, nil, WithGitHubActions(gh))
	id := failedRun(t, srv, repo, testRunID, 2, "svc-b", "svc-a")

	resp := getFailureLogs(t, srv, id)
	if len(resp.Failures) != 2 {
		t.Fatalf("expected 2 failure entries, got %d", len(resp.Failures))
	}
	want := []struct{ job, step, owner string }{
		{"Build Firmware (svc-a)", "Compile a", "svc-a"},
		{"Build Firmware (svc-b)", "Compile b", "svc-b"},
	}
	for i, w := range want {
		f := resp.Failures[i]
		if f.FailingJobName != w.job || f.FailingStepName != w.step {
			t.Fatalf("entry %d job/step = %q/%q, want %q/%q", i, f.FailingJobName, f.FailingStepName, w.job, w.step)
		}
		if owners := targetOwners(f); len(owners) != 1 || owners[0] != w.owner {
			t.Fatalf("entry %d targets = %v, want [%s]", i, owners, w.owner)
		}
	}
}

// TestGetReleaseFailureLogs_UnnamedTargetUsesBatchJob covers a failed target
// no matrix job names: it maps to the failing batch job, not a matrix job.
func TestGetReleaseFailureLogs_UnnamedTargetUsesBatchJob(t *testing.T) {
	gh := &fakeActions{
		jobs: []githubactions.Job{
			buildJob(7, "Build Firmware (svc-a)", "failure", ghStep(1, "Compile a", "failure")),
			buildJob(8, "Build Images", "failure", ghStep(1, "Push", "failure")),
		},
		logs: map[int64]string{7: stepLog(1), 8: stepLog(2)},
	}
	repo := fake.New()
	srv := NewReleaseServer(repo, nil, nil, WithGitHubActions(gh))
	id := failedRun(t, srv, repo, testRunID, 2, "svc-a", "svc-img")

	resp := getFailureLogs(t, srv, id)
	if len(resp.Failures) != 2 {
		t.Fatalf("expected 2 failure entries, got %d", len(resp.Failures))
	}
	if owners := targetOwners(resp.Failures[0]); resp.Failures[0].FailingJobName != "Build Firmware (svc-a)" || len(owners) != 1 || owners[0] != "svc-a" {
		t.Fatalf("entry 0 = %q %v, want matrix job for svc-a", resp.Failures[0].FailingJobName, owners)
	}
	if owners := targetOwners(resp.Failures[1]); resp.Failures[1].FailingJobName != "Build Images" || len(owners) != 1 || owners[0] != "svc-img" {
		t.Fatalf("entry 1 = %q %v, want batch job for svc-img", resp.Failures[1].FailingJobName, owners)
	}
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}
