package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"

	temporallib "github.com/whale-net/everything/libs/go/temporal"
	pb "github.com/whale-net/everything/tools/app_registry/protos"
)

// archiveQueueFakeArtifactClient is a minimal stand-in for the archive
// queue's ArtifactRegistryClient calls (ListArchivePlans, GetArchivePlan,
// PreserveArtifacts, UnpreserveArtifact, ExecuteArchivePlan). Every method
// this queue does not call nil-panics via the embedded interface.
type archiveQueueFakeArtifactClient struct {
	pb.ArtifactRegistryClient

	plans            []*pb.ArchivePlan
	candidatesByPlan map[string][]*pb.ArchiveCandidate
	listPlansErr     error
	getPlanErr       error

	preserveCalls   []*pb.PreserveArtifactsRequest
	preserveErr     error
	unpreserveCalls []*pb.UnpreserveArtifactRequest
	unpreserveErr   error
	executeCalls    []*pb.ExecuteArchivePlanRequest
	executeErr      error
}

func (f *archiveQueueFakeArtifactClient) ListArchivePlans(ctx context.Context, in *pb.ListArchivePlansRequest, opts ...grpc.CallOption) (*pb.ListArchivePlansResponse, error) {
	if f.listPlansErr != nil {
		return nil, f.listPlansErr
	}
	return &pb.ListArchivePlansResponse{Plans: f.plans}, nil
}

func (f *archiveQueueFakeArtifactClient) GetArchivePlan(ctx context.Context, in *pb.GetArchivePlanRequest, opts ...grpc.CallOption) (*pb.GetArchivePlanResponse, error) {
	if f.getPlanErr != nil {
		return nil, f.getPlanErr
	}
	var plan *pb.ArchivePlan
	for _, p := range f.plans {
		if p.GetArchivePlanId() == in.GetArchivePlanId() {
			plan = p
			break
		}
	}
	return &pb.GetArchivePlanResponse{
		Plan:       plan,
		Candidates: f.candidatesByPlan[in.GetArchivePlanId()],
	}, nil
}

func (f *archiveQueueFakeArtifactClient) PreserveArtifacts(ctx context.Context, in *pb.PreserveArtifactsRequest, opts ...grpc.CallOption) (*pb.PreserveArtifactsResponse, error) {
	f.preserveCalls = append(f.preserveCalls, in)
	if f.preserveErr != nil {
		return nil, f.preserveErr
	}
	return &pb.PreserveArtifactsResponse{}, nil
}

func (f *archiveQueueFakeArtifactClient) UnpreserveArtifact(ctx context.Context, in *pb.UnpreserveArtifactRequest, opts ...grpc.CallOption) (*pb.UnpreserveArtifactResponse, error) {
	f.unpreserveCalls = append(f.unpreserveCalls, in)
	if f.unpreserveErr != nil {
		return nil, f.unpreserveErr
	}
	return &pb.UnpreserveArtifactResponse{}, nil
}

func (f *archiveQueueFakeArtifactClient) ExecuteArchivePlan(ctx context.Context, in *pb.ExecuteArchivePlanRequest, opts ...grpc.CallOption) (*pb.ExecuteArchivePlanResponse, error) {
	f.executeCalls = append(f.executeCalls, in)
	if f.executeErr != nil {
		return nil, f.executeErr
	}
	return &pb.ExecuteArchivePlanResponse{TemporalWorkflowId: "archive-wf-1"}, nil
}

// archiveQueueFixture builds two accumulated plans plus one completed plan
// and a mix of preserved/archivable candidates across them.
func archiveQueueFixture() *archiveQueueFakeArtifactClient {
	plans := []*pb.ArchivePlan{
		{ArchivePlanId: "plan-1", CreatedAt: 1700000000, TriggerKind: "scheduled", TriggeredBy: "system", Status: "accumulated"},
		{ArchivePlanId: "plan-2", CreatedAt: 1700003600, TriggerKind: "scheduled", TriggeredBy: "system", Status: "accumulated"},
		{ArchivePlanId: "plan-done", CreatedAt: 1699990000, TriggerKind: "scheduled", TriggeredBy: "system", Status: "completed"},
	}
	candidates := map[string][]*pb.ArchiveCandidate{
		"plan-1": {
			{
				ArchiveCandidateId: "cand-1", ArchivePlanId: "plan-1", ArtifactId: "art-1",
				OwnerId: "app-1", OwnerFullName: "platform-worker", Kind: pb.ArtifactKind_ARTIFACT_KIND_IMAGE,
				Version: "v1.0.0", StorageBackend: "ghcr",
				TargetReference: "ghcr.io/whale-net/platform-worker:v1.0.0",
				Reason:          "retention window elapsed",
			},
			{
				ArchiveCandidateId: "cand-2", ArchivePlanId: "plan-1", ArtifactId: "art-2",
				OwnerId: "app-2", OwnerFullName: "kept-service", Kind: pb.ArtifactKind_ARTIFACT_KIND_IMAGE,
				Version: "v2.0.0", StorageBackend: "ghcr",
				TargetReference: "ghcr.io/whale-net/kept-service:v2.0.0",
				Reason:          "retention window elapsed", Preserved: true,
			},
			{
				ArchiveCandidateId: "cand-3", ArchivePlanId: "plan-1", ArtifactId: "art-3",
				OwnerId: "app-3", OwnerFullName: "worker-cli", Kind: pb.ArtifactKind_ARTIFACT_KIND_BINARY,
				Version: "v3.1.0", StorageBackend: "s3",
				TargetReference: "s3://artifacts/worker-cli/v3.1.0",
				Reason:          "superseded by newer release",
			},
		},
		"plan-2": {
			{
				ArchiveCandidateId: "cand-4", ArchivePlanId: "plan-2", ArtifactId: "art-4",
				OwnerId: "app-4", OwnerFullName: "chart-pack", Kind: pb.ArtifactKind_ARTIFACT_KIND_CHART,
				Version: "v4.0.0", StorageBackend: "chartmuseum",
				TargetReference: "chart-pack-4.0.0",
				Reason:          "retention window elapsed",
			},
		},
		"plan-done": {
			{
				ArchiveCandidateId: "cand-5", ArchivePlanId: "plan-done", ArtifactId: "art-5",
				OwnerId: "app-5", OwnerFullName: "old-app",
				Version: "v0.1.0", Reason: "completed plan candidate",
			},
		},
	}
	return &archiveQueueFakeArtifactClient{plans: plans, candidatesByPlan: candidates}
}

func newArchiveQueueTestApp(artifact *archiveQueueFakeArtifactClient, runCheck archiveRunCheckFunc) *App {
	return &App{
		registry:        &RegistryClient{Artifact: artifact},
		archiveRunCheck: runCheck,
	}
}

func archiveQueueRunChecker(status temporallib.ActiveRunStatus, err error) archiveRunCheckFunc {
	return func(ctx context.Context) (temporallib.ActiveRunStatus, error) {
		return status, err
	}
}

func archiveQueueGoodRequest(method, target string, form url.Values) *http.Request {
	var req *http.Request
	if method == http.MethodGet {
		req = httptest.NewRequest(method, target, nil)
	} else {
		req = httptest.NewRequest(method, target, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	return req
}

// archiveQueueAdminDo runs h through the AuthModeNone dev user (all roles,
// so app-registry-admin is present).
func archiveQueueAdminDo(t *testing.T, h http.HandlerFunc, method, target string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	devUserAuth(t).RequireAuthFunc(h)(w, archiveQueueGoodRequest(method, target, form))
	return w
}

// archiveQueueAnonymousDo invokes h with a bare context (htmxauth.GetUser
// returns nil, which components.Gate treats as holding no roles) so the
// read-only / admin-gated render path can be exercised.
func archiveQueueAnonymousDo(t *testing.T, h http.HandlerFunc, method, target string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	h(w, archiveQueueGoodRequest(method, target, form))
	return w
}

// archiveQueueInputTag returns the opening <input ...> tag that contains
// needle, for asserting checked/disabled attributes on a specific control.
func archiveQueueInputTag(t *testing.T, body, needle string) string {
	t.Helper()
	idx := strings.Index(body, needle)
	if idx == -1 {
		t.Fatalf("markup missing %q", needle)
	}
	start := strings.LastIndex(body[:idx], "<")
	if start == -1 {
		t.Fatalf("could not find opening tag for %q", needle)
	}
	end := strings.Index(body[idx:], ">")
	if end == -1 {
		t.Fatalf("could not find tag end for %q", needle)
	}
	return body[start : idx+end+1]
}

// archiveQueueButtonContaining returns the opening <button ...> tag
// immediately preceding the first occurrence of label.
func archiveQueueButtonContaining(t *testing.T, body, label string) string {
	t.Helper()
	idx := strings.Index(body, label)
	if idx == -1 {
		t.Fatalf("markup missing button label %q", label)
	}
	start := strings.LastIndex(body[:idx], "<button")
	if start == -1 {
		t.Fatalf("could not find <button for %q", label)
	}
	end := strings.Index(body[idx:], ">")
	if end == -1 {
		t.Fatalf("could not find button tag end for %q", label)
	}
	return body[start : idx+end+1]
}

// --- Default filter: preserved releases hidden unless toggled -------------

func TestArchiveQueue_DefaultFilter_HidesPreservedAndToggleOff(t *testing.T) {
	app := newArchiveQueueTestApp(archiveQueueFixture(), archiveQueueRunChecker(temporallib.ActiveRunStatus{}, nil))

	w := archiveQueueAdminDo(t, app.handleArchiveQueue, http.MethodGet, "/archive-queue", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	body := w.Body.String()

	if !strings.Contains(body, `data-archive-candidate-id="cand-1"`) {
		t.Errorf("default filter must include archivable candidate cand-1")
	}
	if !strings.Contains(body, `data-archive-candidate-id="cand-3"`) {
		t.Errorf("default filter must include archivable candidate cand-3")
	}
	if strings.Contains(body, `data-archive-candidate-id="cand-2"`) {
		t.Errorf("default filter must hide preserved candidate cand-2")
	}
	if strings.Contains(body, `data-archive-candidate-id="cand-5"`) {
		t.Errorf("completed plan candidate cand-5 must not appear in the accumulated queue")
	}
	toggle := archiveQueueInputTag(t, body, `name="include_preserved"`)
	if strings.Contains(toggle, "checked") {
		t.Errorf("include_preserved toggle must default OFF; tag = %s", toggle)
	}
}

func TestArchiveQueue_IncludePreservedToggle_ShowsPreservedWhenChecked(t *testing.T) {
	app := newArchiveQueueTestApp(archiveQueueFixture(), archiveQueueRunChecker(temporallib.ActiveRunStatus{}, nil))

	w := archiveQueueAdminDo(t, app.handleArchiveQueue, http.MethodGet, "/archive-queue?include_preserved=true", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	body := w.Body.String()

	if !strings.Contains(body, `data-archive-candidate-id="cand-2"`) {
		t.Errorf("include_preserved=true must show preserved candidate cand-2")
	}
	toggle := archiveQueueInputTag(t, body, `name="include_preserved"`)
	if !strings.Contains(toggle, "checked") {
		t.Errorf("include_preserved toggle must render checked when on; tag = %s", toggle)
	}
}

// --- Search and filter matching -------------------------------------------

func TestArchiveQueue_SearchMatchesOwnerVersionTargetReason(t *testing.T) {
	app := newArchiveQueueTestApp(archiveQueueFixture(), archiveQueueRunChecker(temporallib.ActiveRunStatus{}, nil))

	cases := []struct {
		name    string
		query   string
		want    []string
		wantNot []string
	}{
		{"owner", "platform-worker", []string{"cand-1"}, []string{"cand-3", "cand-4"}},
		{"version", "v3.1.0", []string{"cand-3"}, []string{"cand-1"}},
		{"target reference", "chart-pack-4.0.0", []string{"cand-4"}, []string{"cand-1"}},
		{"reason", "superseded by newer release", []string{"cand-3"}, []string{"cand-1"}},
		{"no match", "no-such-candidate-anywhere", nil, []string{"cand-1", "cand-3", "cand-4"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := archiveQueueAdminDo(t, app.handleArchiveQueue, http.MethodGet, "/archive-queue?q="+url.QueryEscape(tc.query), nil)
			if w.Code != http.StatusOK {
				t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
			}
			body := w.Body.String()
			for _, id := range tc.want {
				if !strings.Contains(body, `data-archive-candidate-id="`+id+`"`) {
					t.Errorf("search %q must match %s", tc.query, id)
				}
			}
			for _, id := range tc.wantNot {
				if strings.Contains(body, `data-archive-candidate-id="`+id+`"`) {
					t.Errorf("search %q must not match %s", tc.query, id)
				}
			}
		})
	}
}

func TestArchiveQueue_PlanFilterScopesRowsAndSkipsCompletedPlans(t *testing.T) {
	app := newArchiveQueueTestApp(archiveQueueFixture(), archiveQueueRunChecker(temporallib.ActiveRunStatus{}, nil))

	w := archiveQueueAdminDo(t, app.handleArchiveQueue, http.MethodGet, "/archive-queue?plan_id=plan-2", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if !strings.Contains(body, `data-archive-candidate-id="cand-4"`) {
		t.Errorf("plan_id=plan-2 must show cand-4")
	}
	if strings.Contains(body, `data-archive-candidate-id="cand-1"`) || strings.Contains(body, `data-archive-candidate-id="cand-3"`) {
		t.Errorf("plan_id=plan-2 must exclude plan-1 candidates")
	}
	if strings.Contains(body, `value="plan-done"`) {
		t.Errorf("completed plan-done must not appear in the plan filter dropdown")
	}
}

// --- Bulk preserve payloads: individual, many, select-all -----------------

func TestArchiveQueuePreserve_IndividualPayload(t *testing.T) {
	artifact := archiveQueueFixture()
	app := newArchiveQueueTestApp(artifact, archiveQueueRunChecker(temporallib.ActiveRunStatus{}, nil))

	w := archiveQueueAdminDo(t, app.handleArchiveQueuePreserve, http.MethodPost, "/archive-queue/preserve", url.Values{
		"candidate_id": {"cand-1"},
		"reason":       {"keep for rollback"},
	})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	if got := w.Header().Get("Location"); got != "/archive-queue" {
		t.Errorf("Location = %q, want /archive-queue", got)
	}
	if len(artifact.preserveCalls) != 1 {
		t.Fatalf("PreserveArtifacts calls = %d, want 1", len(artifact.preserveCalls))
	}
	call := artifact.preserveCalls[0]
	if got, want := call.GetArtifactIds(), []string{"art-1"}; !equalStrings(got, want) {
		t.Errorf("ArtifactIds = %v, want %v", got, want)
	}
	if call.GetReason() != "keep for rollback" {
		t.Errorf("Reason = %q, want keep for rollback", call.GetReason())
	}
}

func TestArchiveQueuePreserve_ManyPayload(t *testing.T) {
	artifact := archiveQueueFixture()
	app := newArchiveQueueTestApp(artifact, archiveQueueRunChecker(temporallib.ActiveRunStatus{}, nil))

	w := archiveQueueAdminDo(t, app.handleArchiveQueuePreserve, http.MethodPost, "/archive-queue/preserve", url.Values{
		"candidate_id": {"cand-1", "cand-3"},
		"reason":       {"bulk keep"},
	})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	if len(artifact.preserveCalls) != 1 {
		t.Fatalf("PreserveArtifacts calls = %d, want 1", len(artifact.preserveCalls))
	}
	if got, want := artifact.preserveCalls[0].GetArtifactIds(), []string{"art-1", "art-3"}; !equalStrings(got, want) {
		t.Errorf("ArtifactIds = %v, want %v", got, want)
	}
}

func TestArchiveQueuePreserve_SelectAllMatchesCurrentFilter(t *testing.T) {
	artifact := archiveQueueFixture()
	app := newArchiveQueueTestApp(artifact, archiveQueueRunChecker(temporallib.ActiveRunStatus{}, nil))

	// No filter: select-all picks the two default-visible archivable
	// candidates, not the preserved one.
	w := archiveQueueAdminDo(t, app.handleArchiveQueuePreserve, http.MethodPost, "/archive-queue/preserve", url.Values{
		"select_all": {"true"},
		"reason":     {"select all keep"},
	})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	if len(artifact.preserveCalls) != 1 {
		t.Fatalf("PreserveArtifacts calls = %d, want 1", len(artifact.preserveCalls))
	}
	if got, want := artifact.preserveCalls[0].GetArtifactIds(), []string{"art-1", "art-3", "art-4"}; !equalStrings(got, want) {
		t.Errorf("ArtifactIds = %v, want %v", got, want)
	}

	// With a search filter + preserved toggled on: select-all picks only
	// candidates matching the current filter.
	artifact.preserveCalls = nil
	w = archiveQueueAdminDo(t, app.handleArchiveQueuePreserve, http.MethodPost, "/archive-queue/preserve", url.Values{
		"select_all":        {"true"},
		"q":                 {"platform-worker"},
		"include_preserved": {"true"},
		"reason":            {"filtered keep"},
	})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	if len(artifact.preserveCalls) != 1 {
		t.Fatalf("PreserveArtifacts calls = %d, want 1", len(artifact.preserveCalls))
	}
	if got, want := artifact.preserveCalls[0].GetArtifactIds(), []string{"art-1"}; !equalStrings(got, want) {
		t.Errorf("filtered select-all ArtifactIds = %v, want %v", got, want)
	}
}

// --- Bulk approve-deletion payloads: individual, many, select-all ---------

func TestArchiveQueueExecute_IndividualPayload(t *testing.T) {
	artifact := archiveQueueFixture()
	app := newArchiveQueueTestApp(artifact, archiveQueueRunChecker(temporallib.ActiveRunStatus{}, nil))

	w := archiveQueueAdminDo(t, app.handleArchiveQueueExecute, http.MethodPost, "/archive-queue/execute", url.Values{
		"candidate_id": {"cand-1"},
	})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	if len(artifact.executeCalls) != 1 {
		t.Fatalf("ExecuteArchivePlan calls = %d, want 1", len(artifact.executeCalls))
	}
	call := artifact.executeCalls[0]
	if call.GetArchivePlanId() != "plan-1" {
		t.Errorf("ArchivePlanId = %q, want plan-1", call.GetArchivePlanId())
	}
	if got, want := call.GetArchiveCandidateIds(), []string{"cand-1"}; !equalStrings(got, want) {
		t.Errorf("ArchiveCandidateIds = %v, want %v", got, want)
	}
}

func TestArchiveQueueExecute_ManyPayload(t *testing.T) {
	artifact := archiveQueueFixture()
	app := newArchiveQueueTestApp(artifact, archiveQueueRunChecker(temporallib.ActiveRunStatus{}, nil))

	w := archiveQueueAdminDo(t, app.handleArchiveQueueExecute, http.MethodPost, "/archive-queue/execute", url.Values{
		"candidate_id": {"cand-1", "cand-3"},
	})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	if len(artifact.executeCalls) != 1 {
		t.Fatalf("ExecuteArchivePlan calls = %d, want 1", len(artifact.executeCalls))
	}
	call := artifact.executeCalls[0]
	if call.GetArchivePlanId() != "plan-1" {
		t.Errorf("ArchivePlanId = %q, want plan-1", call.GetArchivePlanId())
	}
	if got, want := call.GetArchiveCandidateIds(), []string{"cand-1", "cand-3"}; !equalStrings(got, want) {
		t.Errorf("ArchiveCandidateIds = %v, want %v", got, want)
	}
}

func TestArchiveQueueExecute_SelectAllMatchesCurrentFilter(t *testing.T) {
	artifact := archiveQueueFixture()
	app := newArchiveQueueTestApp(artifact, archiveQueueRunChecker(temporallib.ActiveRunStatus{}, nil))

	w := archiveQueueAdminDo(t, app.handleArchiveQueueExecute, http.MethodPost, "/archive-queue/execute", url.Values{
		"select_all": {"true"},
		"plan_id":    {"plan-1"},
		"q":          {"worker-cli"},
	})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	if len(artifact.executeCalls) != 1 {
		t.Fatalf("ExecuteArchivePlan calls = %d, want 1", len(artifact.executeCalls))
	}
	call := artifact.executeCalls[0]
	if call.GetArchivePlanId() != "plan-1" {
		t.Errorf("ArchivePlanId = %q, want plan-1", call.GetArchivePlanId())
	}
	if got, want := call.GetArchiveCandidateIds(), []string{"cand-3"}; !equalStrings(got, want) {
		t.Errorf("filtered select-all ArchiveCandidateIds = %v, want %v", got, want)
	}

	// Unfiltered select-all over plan-2 picks only its candidate.
	artifact.executeCalls = nil
	w = archiveQueueAdminDo(t, app.handleArchiveQueueExecute, http.MethodPost, "/archive-queue/execute", url.Values{
		"select_all": {"true"},
		"plan_id":    {"plan-2"},
	})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	if len(artifact.executeCalls) != 1 {
		t.Fatalf("ExecuteArchivePlan calls = %d, want 1", len(artifact.executeCalls))
	}
	if got, want := artifact.executeCalls[0].GetArchiveCandidateIds(), []string{"cand-4"}; !equalStrings(got, want) {
		t.Errorf("plan-2 select-all ArchiveCandidateIds = %v, want %v", got, want)
	}
}

// --- List-identity predicate must also work (sanity for select-all) -------

func TestArchiveQueueListPlansExcludesCompletedPlanFromRowsAndDropdown(t *testing.T) {
	app := newArchiveQueueTestApp(archiveQueueFixture(), archiveQueueRunChecker(temporallib.ActiveRunStatus{}, nil))
	w := archiveQueueAdminDo(t, app.handleArchiveQueue, http.MethodGet, "/archive-queue", nil)
	body := w.Body.String()
	if strings.Contains(body, `data-archive-candidate-id="cand-5"`) {
		t.Errorf("completed plan candidates must not render in the queue")
	}
	if strings.Contains(body, `value="plan-done"`) {
		t.Errorf("completed plan must not render in the plan dropdown")
	}
	if !strings.Contains(body, `value="plan-1"`) || !strings.Contains(body, `value="plan-2"`) {
		t.Errorf("accumulated plans must render in the plan dropdown")
	}
}

// --- Danger-zone unpreserve: confirmation modal + required reason ----------

func TestArchiveQueueUnpreserve_GetOpensDangerZoneConfirmationModal(t *testing.T) {
	artifact := archiveQueueFixture()
	app := newArchiveQueueTestApp(artifact, archiveQueueRunChecker(temporallib.ActiveRunStatus{}, nil))

	w := archiveQueueAdminDo(t, app.handleArchiveQueueUnpreserve, http.MethodGet, "/archive-queue/unpreserve?candidate_id=cand-2", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if !strings.Contains(body, `id="unpreserve-confirm-title"`) {
		t.Errorf("expected danger-zone confirmation modal")
	}
	if !strings.Contains(body, "Danger Zone") {
		t.Errorf("expected danger-zone heading")
	}
	confirm := archiveQueueInputTag(t, body, `name="confirm"`)
	if !strings.Contains(confirm, "required") {
		t.Errorf("confirm checkbox must be required; tag = %s", confirm)
	}
	if !strings.Contains(body, `name="reason"`) {
		t.Errorf("unpreserve modal must require a reason for the audit trail")
	}
	if !strings.Contains(body, `action="/archive-queue/unpreserve"`) {
		t.Errorf("unpreserve modal must post to /archive-queue/unpreserve")
	}
	if len(artifact.unpreserveCalls) != 0 {
		t.Errorf("merely opening the modal must not call UnpreserveArtifact; calls = %d", len(artifact.unpreserveCalls))
	}
}

func TestArchiveQueueUnpreserve_PostWithoutConfirmationIsRejected(t *testing.T) {
	artifact := archiveQueueFixture()
	app := newArchiveQueueTestApp(artifact, archiveQueueRunChecker(temporallib.ActiveRunStatus{}, nil))

	w := archiveQueueAdminDo(t, app.handleArchiveQueueUnpreserve, http.MethodPost, "/archive-queue/unpreserve", url.Values{
		"candidate_id": {"cand-2"},
		"artifact_id":  {"art-2"},
		"reason":       {"no longer needed"},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 re-render, body = %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if !strings.Contains(body, "Unpreserve requires explicit confirmation") {
		t.Errorf("expected explicit-confirmation error; body = %s", body)
	}
	if len(artifact.unpreserveCalls) != 0 {
		t.Errorf("unconfirmed unpreserve must not call UnpreserveArtifact; calls = %d", len(artifact.unpreserveCalls))
	}
}

func TestArchiveQueueUnpreserve_PostWithoutReasonIsRejected(t *testing.T) {
	artifact := archiveQueueFixture()
	app := newArchiveQueueTestApp(artifact, archiveQueueRunChecker(temporallib.ActiveRunStatus{}, nil))

	w := archiveQueueAdminDo(t, app.handleArchiveQueueUnpreserve, http.MethodPost, "/archive-queue/unpreserve", url.Values{
		"candidate_id": {"cand-2"},
		"artifact_id":  {"art-2"},
		"confirm":      {"true"},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 re-render, body = %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "A reason is required for the unpreserve audit trail") {
		t.Errorf("expected required-reason error; body = %s", w.Body.String())
	}
	if len(artifact.unpreserveCalls) != 0 {
		t.Errorf("reasonless unpreserve must not call UnpreserveArtifact; calls = %d", len(artifact.unpreserveCalls))
	}
}

func TestArchiveQueueUnpreserve_ConfirmedPostCallsRPCAndRedirects(t *testing.T) {
	artifact := archiveQueueFixture()
	app := newArchiveQueueTestApp(artifact, archiveQueueRunChecker(temporallib.ActiveRunStatus{}, nil))

	w := archiveQueueAdminDo(t, app.handleArchiveQueueUnpreserve, http.MethodPost, "/archive-queue/unpreserve", url.Values{
		"candidate_id": {"cand-2"},
		"confirm":      {"true"},
		"reason":       {"no longer protected"},
	})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	if got := w.Header().Get("Location"); got != "/archive-queue" {
		t.Errorf("Location = %q, want /archive-queue", got)
	}
	if len(artifact.unpreserveCalls) != 1 {
		t.Fatalf("UnpreserveArtifact calls = %d, want 1", len(artifact.unpreserveCalls))
	}
	call := artifact.unpreserveCalls[0]
	if call.GetArtifactId() != "art-2" {
		t.Errorf("ArtifactId = %q, want art-2 (resolved from candidate cand-2)", call.GetArtifactId())
	}
	if call.GetReason() != "no longer protected" {
		t.Errorf("Reason = %q, want no longer protected", call.GetReason())
	}
}

// --- app-registry-admin presentation gating (LB4) -------------------------

func TestArchiveQueue_AdminSeesLiveMutatingControls(t *testing.T) {
	app := newArchiveQueueTestApp(archiveQueueFixture(), archiveQueueRunChecker(temporallib.ActiveRunStatus{}, nil))

	w := archiveQueueAdminDo(t, app.handleArchiveQueue, http.MethodGet, "/archive-queue", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if strings.Contains(body, "Read-only.") {
		t.Errorf("admin must not see the read-only warning banner")
	}
	if strings.Contains(body, `title="Requires role: app-registry-admin"`) {
		t.Errorf("admin must not see missing-role titles")
	}
	rowCheckbox := archiveQueueInputTag(t, body, `value="cand-1"`)
	if strings.Contains(rowCheckbox, "disabled") {
		t.Errorf("admin's per-row selection checkbox must be enabled; tag = %s", rowCheckbox)
	}
	approve := archiveQueueButtonContaining(t, body, "Approve deletion")
	if strings.Contains(approve, "disabled") {
		t.Errorf("admin's Approve deletion control must be enabled; tag = %s", approve)
	}
	preserve := archiveQueueButtonContaining(t, body, "Preserve selected")
	if strings.Contains(preserve, "disabled") {
		t.Errorf("admin's Preserve selected control must be enabled; tag = %s", preserve)
	}
}

func TestArchiveQueue_NonAdminSeesReadOnlyGatedControls(t *testing.T) {
	app := newArchiveQueueTestApp(archiveQueueFixture(), archiveQueueRunChecker(temporallib.ActiveRunStatus{}, nil))

	w := archiveQueueAnonymousDo(t, app.handleArchiveQueue, http.MethodGet, "/archive-queue", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if !strings.Contains(body, "Read-only.") {
		t.Errorf("non-admin must see the read-only warning banner")
	}
	if !strings.Contains(body, `title="Requires role: app-registry-admin"`) {
		t.Errorf("non-admin controls must name the missing app-registry-admin role")
	}
	rowCheckbox := archiveQueueInputTag(t, body, `value="cand-1"`)
	if !strings.Contains(rowCheckbox, "disabled") {
		t.Errorf("non-admin per-row selection checkbox must be disabled; tag = %s", rowCheckbox)
	}
	selectAll := archiveQueueInputTag(t, body, `name="select_all"`)
	if !strings.Contains(selectAll, "disabled") {
		t.Errorf("non-admin select-all checkbox must be disabled; tag = %s", selectAll)
	}
	approve := archiveQueueButtonContaining(t, body, "Approve deletion")
	if !strings.Contains(approve, "disabled") {
		t.Errorf("non-admin Approve deletion control must be disabled; tag = %s", approve)
	}
	preserve := archiveQueueButtonContaining(t, body, "Preserve selected")
	if !strings.Contains(preserve, "disabled") {
		t.Errorf("non-admin Preserve selected control must be disabled; tag = %s", preserve)
	}
	reason := archiveQueueInputTag(t, body, `name="reason"`)
	if !strings.Contains(reason, "disabled") {
		t.Errorf("non-admin reason textarea must be disabled; tag = %s", reason)
	}
}

// --- Run lockout wired to live Temporal status (FR-15) --------------------

func TestArchiveQueue_ActiveTemporalRunRendersLockoutAndDisablesTriggers(t *testing.T) {
	started := time.Date(2026, 12, 30, 8, 0, 0, 0, time.UTC)
	runCheck := archiveQueueRunChecker(temporallib.ActiveRunStatus{
		Active: true,
		Run: &temporallib.ActiveRunInfo{
			WorkflowID: archiveQueueExecutionWorkflowID,
			RunID:      "run-123",
			StartTime:  started,
		},
	}, nil)
	app := newArchiveQueueTestApp(archiveQueueFixture(), runCheck)

	w := archiveQueueAdminDo(t, app.handleArchiveQueue, http.MethodGet, "/archive-queue", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	body := w.Body.String()

	if !strings.Contains(body, `data-run-lockout="active"`) {
		t.Errorf("active Temporal run must render htmxui.RunLockout's active state")
	}
	if !strings.Contains(body, `data-archive-run-lockout="archive-queue"`) {
		t.Errorf("archive queue lockout must carry its data hook")
	}
	if !strings.Contains(body, "Archive run in progress") {
		t.Errorf("lockout banner must name the active archive run")
	}
	if !strings.Contains(body, "run-123") {
		t.Errorf("lockout banner must identify the active run")
	}
	if !strings.Contains(body, "Actions are locked out until the run completes.") {
		t.Errorf("lockout banner must explain the lockout")
	}
	approve := archiveQueueButtonContaining(t, body, "Approve deletion")
	if !strings.Contains(approve, "disabled") {
		t.Errorf("Approve deletion must be disabled during an active run; tag = %s", approve)
	}
	if !strings.Contains(approve, `title="A run is already in progress"`) {
		t.Errorf("locked-out Approve deletion must explain why; tag = %s", approve)
	}
}

func TestArchiveQueue_InactiveTemporalRunRendersNoLockout(t *testing.T) {
	app := newArchiveQueueTestApp(archiveQueueFixture(), archiveQueueRunChecker(temporallib.ActiveRunStatus{Active: false}, nil))

	w := archiveQueueAdminDo(t, app.handleArchiveQueue, http.MethodGet, "/archive-queue", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if strings.Contains(body, `data-run-lockout="active"`) {
		t.Errorf("inactive Temporal run must not render the lockout banner")
	}
	approve := archiveQueueButtonContaining(t, body, "Approve deletion")
	if strings.Contains(approve, "disabled") {
		t.Errorf("Approve deletion must be enabled when no run is active; tag = %s", approve)
	}
}

func TestArchiveQueueExecute_ActiveTemporalRunBlocksExecuteRPC(t *testing.T) {
	artifact := archiveQueueFixture()
	runCheck := archiveQueueRunChecker(temporallib.ActiveRunStatus{
		Active: true,
		Run: &temporallib.ActiveRunInfo{
			WorkflowID: archiveQueueExecutionWorkflowID,
			RunID:      "run-active",
			StartTime:  time.Date(2026, 12, 30, 8, 0, 0, 0, time.UTC),
		},
	}, nil)
	app := newArchiveQueueTestApp(artifact, runCheck)

	w := archiveQueueAdminDo(t, app.handleArchiveQueueExecute, http.MethodPost, "/archive-queue/execute", url.Values{
		"candidate_id": {"cand-1"},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 blocked re-render, body = %s", w.Code, w.Body.String())
	}
	if len(artifact.executeCalls) != 0 {
		t.Errorf("ExecuteArchivePlan must not be called while a run is active; calls = %d", len(artifact.executeCalls))
	}
	body := w.Body.String()
	if !strings.Contains(body, "Blocked: archive execution is already running") {
		t.Errorf("expected lockout block message; body = %s", body)
	}
	if !strings.Contains(body, `data-run-lockout="active"`) {
		t.Errorf("blocked re-render must show the active lockout banner")
	}
}

// --- Lockout status check error surfaces -----------------------------------

func TestArchiveQueue_RunLockoutErrorSurfacesErrorMessage(t *testing.T) {
	app := newArchiveQueueTestApp(archiveQueueFixture(), archiveQueueRunChecker(temporallib.ActiveRunStatus{}, context.DeadlineExceeded))

	w := archiveQueueAdminDo(t, app.handleArchiveQueue, http.MethodGet, "/archive-queue", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "Failed to check active archive run") {
		t.Errorf("lockout status lookup failure must surface an error on the page")
	}
}

func equalStrings(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}
