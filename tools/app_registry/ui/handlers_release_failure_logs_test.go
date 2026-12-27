package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
)

const testActionsURL = "https://github.com/whale-net/everything/actions/runs/42"

func serveFailureLogs(t *testing.T, rel *fakeReleaseClient) *httptest.ResponseRecorder {
	t.Helper()
	app := &App{registry: &RegistryClient{Release: rel}}
	req := httptest.NewRequest(http.MethodGet, "/releases/run-9/failure-logs", nil)
	req.SetPathValue("id", "run-9")
	w := httptest.NewRecorder()
	app.handleReleaseFailureLogs(w, req)
	return w
}

func serveReleaseStatus(t *testing.T, rel *fakeReleaseClient) *httptest.ResponseRecorder {
	t.Helper()
	app := &App{registry: &RegistryClient{Release: rel}, sseHub: newReleaseStatusTestHub()}
	req := httptest.NewRequest(http.MethodGet, "/releases/run-9", nil)
	req.SetPathValue("id", "run-9")
	w := httptest.NewRecorder()
	app.handleReleaseStatus(w, req)
	return w
}

func assertContains(t *testing.T, body string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(body, want) {
			t.Errorf("expected body to contain %q; body = %s", want, body)
		}
	}
}

// A failed build with a fetchable log renders job, step, log tail and the
// GitHub Actions link; two targets sharing the build share one block.
func TestHandleReleaseFailureLogs_LogPresent_RendersJobStepTailAndLink(t *testing.T) {
	rel := &fakeReleaseClient{failureLogsResp: &pb.GetReleaseFailureLogsResponse{
		ReleaseRunId: "run-9",
		Failures: []*pb.ReleaseFailureLog{{
			Targets: []*pb.FailureLogTarget{
				{OwnerFullName: "platform-worker", Kind: pb.ArtifactKind_ARTIFACT_KIND_IMAGE},
				{OwnerFullName: "platform-api", Kind: pb.ArtifactKind_ARTIFACT_KIND_IMAGE},
			},
			GithubActionsUrl: testActionsURL,
			FailingJobName:   "build-images",
			FailingStepName:  "bazel build //...",
			LogTail:          "line 1\nERROR: compile failed",
		}},
	}}
	w := serveFailureLogs(t, rel)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	body := w.Body.String()
	assertContains(t, body, "build-images", "bazel build //...", "ERROR: compile failed",
		testActionsURL, "platform-worker", "platform-api", "<details", "<pre")
	if strings.Contains(body, "Logs unavailable") {
		t.Errorf("available log must not render the unavailable notice; body = %s", body)
	}
	if n := strings.Count(body, "data-failure-log"); n != 1 {
		t.Errorf("targets sharing one build must share one block, got %d blocks", n)
	}
	if len(rel.failureLogsCalls) != 1 || rel.failureLogsCalls[0].GetReleaseRunId() != "run-9" {
		t.Errorf("expected one GetReleaseFailureLogs call for run-9, got %v", rel.failureLogsCalls)
	}
}

// Every unavailable reason renders "Logs unavailable", its label and
// detail, and still keeps the GitHub Actions link.
func TestHandleReleaseFailureLogs_UnavailableReasons_RenderReasonAndKeepLink(t *testing.T) {
	cases := []struct {
		reason pb.FailureLogUnavailableReason
		label  string
	}{
		{pb.FailureLogUnavailableReason_FAILURE_LOG_UNAVAILABLE_REASON_LOGS_EXPIRED, "Logs expired"},
		{pb.FailureLogUnavailableReason_FAILURE_LOG_UNAVAILABLE_REASON_BUILD_NEVER_STARTED, "Build never started"},
		{pb.FailureLogUnavailableReason_FAILURE_LOG_UNAVAILABLE_REASON_GITHUB_UNREACHABLE, "GitHub unreachable"},
		{pb.FailureLogUnavailableReason_FAILURE_LOG_UNAVAILABLE_REASON_CREDENTIAL_MISSING_OR_EXPIRED, "GitHub credential missing or expired"},
		{pb.FailureLogUnavailableReason_FAILURE_LOG_UNAVAILABLE_REASON_FAILED_AFTER_BUILD, "Failed after the build"},
	}
	for _, tc := range cases {
		t.Run(tc.reason.String(), func(t *testing.T) {
			rel := &fakeReleaseClient{failureLogsResp: &pb.GetReleaseFailureLogsResponse{
				Failures: []*pb.ReleaseFailureLog{{
					Targets: []*pb.FailureLogTarget{{
						OwnerFullName: "platform-worker",
						ErrorDetail:   "helm push: 403 forbidden",
					}},
					GithubActionsUrl:  testActionsURL,
					UnavailableReason: tc.reason,
					UnavailableDetail: "detail for " + tc.label,
				}},
			}}
			w := serveFailureLogs(t, rel)

			if w.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", w.Code)
			}
			body := w.Body.String()
			assertContains(t, body, "Logs unavailable", tc.label, "detail for "+tc.label, testActionsURL)
			if strings.Contains(body, "<pre") {
				t.Errorf("unavailable log must not render a log tail; body = %s", body)
			}
			postBuild := tc.reason == pb.FailureLogUnavailableReason_FAILURE_LOG_UNAVAILABLE_REASON_FAILED_AFTER_BUILD
			if got := strings.Contains(body, "helm push: 403 forbidden"); got != postBuild {
				t.Errorf("target error detail shown = %v, want %v (only for a post-build failure); body = %s", got, postBuild, body)
			}
		})
	}
}

// A post-build failure with no recorded error detail says so rather than
// rendering an empty pointer.
func TestHandleReleaseFailureLogs_FailedAfterBuild_NoErrorDetail(t *testing.T) {
	rel := &fakeReleaseClient{failureLogsResp: &pb.GetReleaseFailureLogsResponse{
		Failures: []*pb.ReleaseFailureLog{{
			Targets:           []*pb.FailureLogTarget{{OwnerFullName: "platform-worker"}},
			UnavailableReason: pb.FailureLogUnavailableReason_FAILURE_LOG_UNAVAILABLE_REASON_FAILED_AFTER_BUILD,
		}},
	}}
	assertContains(t, serveFailureLogs(t, rel).Body.String(), "No error detail recorded")
}

// An RPC error degrades only the fragment: still 200, with a warning and
// the replaceable block id so the htmx swap succeeds.
func TestHandleReleaseFailureLogs_RPCError_DegradesBlockWith200(t *testing.T) {
	rel := &fakeReleaseClient{failureLogsErr: status.Error(codes.Unavailable, "registry down")}
	w := serveFailureLogs(t, rel)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	assertContains(t, w.Body.String(), `id="release-failure-logs"`, "Failure logs could not be loaded", "registry down")
}

func TestHandleReleaseFailureLogs_NoFailures_RendersEmptyState(t *testing.T) {
	w := serveFailureLogs(t, &fakeReleaseClient{})
	assertContains(t, w.Body.String(), "No failed builds in this run.")
}

// The status page with a failed target renders the lazy loader but never
// calls the failure-logs RPC itself, so a failing read cannot break or
// slow the page.
func TestReleaseStatusPage_FailedTarget_LazyLoaderAndNoInlineRPC(t *testing.T) {
	rel := &fakeReleaseClient{
		getResp: &pb.GetReleaseResponse{
			ReleaseRunId: "run-9",
			Targets: []*pb.ReleaseRunTarget{{
				OwnerFullName: "platform-worker",
				State:         pb.ReleaseRunTargetState_RELEASE_RUN_TARGET_STATE_FAILED,
				ErrorDetail:   "build failed",
			}},
		},
		failureLogsErr: status.Error(codes.Internal, "boom"),
	}
	w := serveReleaseStatus(t, rel)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	body := w.Body.String()
	assertContains(t, body, `hx-get="/releases/run-9/failure-logs"`, `hx-trigger="load"`, "platform-worker", "build failed")
	if len(rel.failureLogsCalls) != 0 {
		t.Errorf("status page must load failure logs lazily, got %d inline RPC calls", len(rel.failureLogsCalls))
	}
}

func TestReleaseStatusPage_NoFailedTarget_NoFailureLogBlock(t *testing.T) {
	rel := &fakeReleaseClient{getResp: &pb.GetReleaseResponse{
		ReleaseRunId: "run-9",
		Targets: []*pb.ReleaseRunTarget{{
			OwnerFullName: "platform-worker",
			State:         pb.ReleaseRunTargetState_RELEASE_RUN_TARGET_STATE_SUCCEEDED,
		}},
	}}
	body := serveReleaseStatus(t, rel).Body.String()
	if strings.Contains(body, "/failure-logs") {
		t.Errorf("a run with no failed target must not load the failure-log block; body = %s", body)
	}
}

// The live trigger fills the empty slot with ?card=1, so the handler wraps
// the block in the same card chrome the first-render loader gets.
func TestHandleReleaseFailureLogs_CardParam_WrapsBlockInCard(t *testing.T) {
	rel := &fakeReleaseClient{failureLogsResp: &pb.GetReleaseFailureLogsResponse{
		ReleaseRunId: "run-9",
		Failures: []*pb.ReleaseFailureLog{{
			FailingJobName:   "build",
			FailingStepName:  "bazel test",
			LogTail:          "boom",
			GithubActionsUrl: testActionsURL,
		}},
	}}
	app := &App{registry: &RegistryClient{Release: rel}}
	req := httptest.NewRequest(http.MethodGet, "/releases/run-9/failure-logs?card=1", nil)
	req.SetPathValue("id", "run-9")
	w := httptest.NewRecorder()
	app.handleReleaseFailureLogs(w, req)

	body := w.Body.String()
	if !strings.HasPrefix(strings.TrimSpace(body), `<div class="mb-4">`) {
		t.Errorf("?card=1 must wrap the block in the mb-4 card wrapper; body = %s", body)
	}
	assertContains(t, body, `class="card bg-base-100`, `id="release-failure-logs"`, "build", "bazel test", "boom")

	plain := serveFailureLogs(t, rel).Body.String()
	if strings.Contains(plain, `class="card bg-base-100`) {
		t.Errorf("without ?card the handler must return the bare block; body = %s", plain)
	}
}
