package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"

	"github.com/whale-net/everything/libs/go/logging"
	"github.com/whale-net/everything/libs/go/semver"
	"github.com/whale-net/everything/tools/app_registry/events"
	pb "github.com/whale-net/everything/tools/app_registry/protos"
	"github.com/whale-net/everything/tools/app_registry/server/auth"
	"github.com/whale-net/everything/tools/app_registry/server/repository"
	"github.com/whale-net/everything/tools/app_registry/worker/release"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/client"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// releaseLog is this file's logger name, matching this package's other
// *Log vars -- a release run's start is a durable business fact ("who
// triggered what, and under which workflow") the generic gRPC interceptor
// log doesn't carry.
var releaseLog = logging.Get("app-registry-handlers")

// releaseTriggerEnv is the environment key server/auth.RequirePromoter is
// checked against for ReleaseRegistry writes. TriggerRelease has no
// environment field of its own -- releasing builds/publishes artifacts, it
// does not deploy to an environment -- so FR4/NFR5's "reuse the exact
// permission Promote already requires, no new role" is applied against the
// lowest-rank promoter role every promoter principal (dev/stage/prod, human
// or service) is expected to hold. See ARCHITECTURE.md "Authorization" and
// issue #888's Auth scope note.
const releaseTriggerEnv = "dev"

// ReleaseServer implements pb.ReleaseRegistryServer, backed by
// repository.Registry's ReleaseRunRepository (release_run/
// release_run_target, migration 016, issue #887). See
// ARCHITECTURE.md "The API is the write path" -- this is the seam both the
// admin UI and the Temporal ReleaseWorkflow call through; neither talks to
// Postgres directly.
type ReleaseServer struct {
	pb.UnimplementedReleaseRegistryServer
	repo repository.Registry
	// temporal starts the ReleaseWorkflow TriggerRelease creates a
	// release_run row for -- see TriggerRelease's doc comment. May be nil
	// in tests that only exercise the repository-write half of
	// TriggerRelease (e.g. dedup-rejection paths that return before ever
	// reaching the ExecuteWorkflow call); a real deployment (server/main.go)
	// always provides one.
	temporal client.Client
	// pub is the optional, best-effort SSE event publisher TriggerRelease
	// uses to announce the QUEUED release_run_target rows it just created
	// (FR7, issue #1702) -- same events.PublisherInterface
	// PromotionServer.pub already holds, nil-checked at the one call site
	// below. Nil in any deployment with RABBITMQ_URL unset
	// (initializePublisher, server/main.go) or in tests that don't
	// construct one.
	pub events.PublisherInterface
	// github reads failed runs' jobs and logs for GetReleaseFailureLogs;
	// nil means no credential is wired.
	github GitHubActionsReader
}

// NewReleaseServer constructs a ReleaseServer over repo, starting
// ReleaseWorkflow executions via temporalClient (see TriggerRelease).
func NewReleaseServer(repo repository.Registry, temporalClient client.Client, pub events.PublisherInterface, opts ...ReleaseServerOption) *ReleaseServer {
	s := &ReleaseServer{repo: repo, temporal: temporalClient, pub: pub}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// TriggerRelease dedup-checks the batch against any already-non-terminal
// release covering the same targets (FR5), persists the release_run/
// release_run_target rows via repo.ReleaseRuns().CreateReleaseRun, starts
// the Temporal ReleaseWorkflow that owns the batch end to end (FR6, issue
// #889), and returns the persisted ids. It deliberately does NOT resolve
// `all`/domain/comma-list scope syntax (that's the caller's job, done
// before this RPC is called -- see ReleaseTargetInput's doc comment) and
// does NOT itself resolve a version plan (FR7/FR8's "resolved once, reused
// everywhere" happens inside ReleaseWorkflow, not here). Concretely: the
// repository.ReleaseRun{} below leaves ResolvedPlan unset (nil), which
// CreateReleaseRun writes as SQL NULL (migration 018) -- ReleaseWorkflow's
// ResolvePlan step stamps the real value in afterward via
// ReleaseRunRepository.SetResolvedPlan (issue #906, validation finding
// #903: resolving synchronously in this handler was considered and
// rejected as infeasible -- ResolvePlan shells out to `release_helper_go
// plan` against a full monorepo checkout only available in the
// app-registry-worker process, not this one).
//
// The workflow id is release.WorkflowID(targets) -- deterministic per the
// exact batch of targets (see that function's doc comment) -- used both as
// release_run.temporal_workflow_id (CreateReleaseRun's own uniqueness
// constraint on that column) and as the Temporal ExecuteWorkflow call's
// WorkflowID. This is the authoritative FR5/NFR2 "at most one non-terminal
// release per target" guarantee, not rejectIfAlreadyReleasing below (a
// UX-quality fast-fail only, which can race): a second TriggerRelease call
// for the identical batch fails at CreateReleaseRun's own uniqueness
// constraint before ever reaching ExecuteWorkflow (translated to
// codes.AlreadyExists by mapRepoErr), and -- as a second line of defense
// for the narrow window where CreateReleaseRun's row exists but
// ExecuteWorkflow has not yet been called (e.g. this process crashing
// between the two) -- a WorkflowExecutionAlreadyStarted error from
// ExecuteWorkflow itself is translated into the same FailedPrecondition
// "already releasing" shape rejectIfAlreadyReleasing returns, mirroring
// worker/outbox/drain.go's startWorkflow handling of the identical error.
//
// Known gap (not solved here, out of issue #889's listed scope): if
// ExecuteWorkflow fails with anything other than WorkflowExecutionAlready
// Started (e.g. Temporal itself unreachable) after CreateReleaseRun has
// already committed, the release_run row is left permanently orphaned in
// 'queued' -- WorkflowID's doc comment notes it is derived purely from the
// target batch, with no time component, so a retried TriggerRelease call
// for the same batch cannot create a second row either. A transactional-
// outbox pattern (mirroring AR-4b's writeback_outbox, so a worker-side
// drain loop retries the ExecuteWorkflow call instead of this RPC call
// doing it inline and best-effort) would close this gap; documented as
// follow-up rather than implemented here.
//
// With req.idempotency_key set, a call whose key a release_run already
// holds returns that run's response and starts nothing (migration 036);
// keyless calls take the path above unchanged.
func (s *ReleaseServer) TriggerRelease(ctx context.Context, req *pb.TriggerReleaseRequest) (*pb.TriggerReleaseResponse, error) {
	if err := auth.RequirePromoter(ctx, releaseTriggerEnv); err != nil {
		return nil, err
	}
	if len(req.GetTargets()) == 0 {
		return nil, status.Error(codes.InvalidArgument, "targets is required")
	}

	// A keyed retry returns the original run, in flight or finished, before
	// the in-flight checks below could reject it.
	idemKey := req.GetIdempotencyKey()
	if idemKey != "" {
		if resp, err := s.replayKeyedTrigger(ctx, idemKey); resp != nil || err != nil {
			return resp, err
		}
	}

	targets := make([]repository.ReleaseRunTarget, 0, len(req.GetTargets()))
	releaseTargets := make([]release.ReleaseTarget, 0, len(req.GetTargets()))
	digests := map[string]string{}
	// seen guards against the same owner+kind appearing twice within a
	// single TriggerRelease call. rejectIfAlreadyReleasing only checks
	// against already-*persisted* release_run_target rows, so two
	// occurrences of the same target within this one request would
	// otherwise both pass that check (neither is persisted yet) and
	// CreateReleaseRun would insert two 'queued' release_run_target rows
	// for the same owner+kind in the same release_run -- violating FR5's
	// "at most one non-terminal release per target" the instant the run is
	// created. Caught here as a request-shape error, not a repository
	// invariant, since no unique constraint enforces it at the DB layer
	// (see migration 016's release_run_target -- intentionally, per that
	// table's doc comment: CreateReleaseRun is trusted to insert at most
	// one row per target).
	seen := map[string]bool{}
	for _, t := range req.GetTargets() {
		if t.GetOwnerFullName() == "" {
			return nil, status.Error(codes.InvalidArgument, "targets[].owner_full_name is required")
		}
		kind := artifactKindFromPB(t.GetKind())
		if kind == repository.ArtifactKindImage {
			kind = s.normalizeAppKind(ctx, t.GetOwnerFullName(), kind)
		}
		if kind != repository.ArtifactKindImage && kind != repository.ArtifactKindChart && kind != repository.ArtifactKindFirmware {
			return nil, status.Errorf(codes.InvalidArgument, "targets[].kind must be IMAGE, CHART or FIRMWARE, got %v", t.GetKind())
		}
		if sel := t.GetVersionSelection(); sel != "" && !isValidVersionSelection(sel) {
			return nil, status.Errorf(codes.InvalidArgument, `targets[].version_selection for %s must be "major", "minor", "patch", or "vMAJOR.MINOR.PATCH", got %q`, t.GetOwnerFullName(), sel)
		}
		if t.GetDev() && kind != repository.ArtifactKindFirmware {
			return nil, status.Errorf(codes.InvalidArgument, "targets[].dev for %s is only valid for FIRMWARE targets", t.GetOwnerFullName())
		}
		if t.GetDigest() != "" && kind == repository.ArtifactKindFirmware {
			return nil, status.Errorf(codes.InvalidArgument, "targets[].digest for %s is not valid for FIRMWARE targets; firmware is built fresh and has no digest override", t.GetOwnerFullName())
		}
		key := t.GetOwnerFullName() + "\x00" + string(kind)
		if seen[key] {
			return nil, status.Errorf(codes.InvalidArgument, "targets[] contains %s (%s) more than once in the same request", t.GetOwnerFullName(), kind)
		}
		seen[key] = true

		if err := s.rejectIfAlreadyReleasing(ctx, t.GetOwnerFullName(), kind); err != nil {
			// A same-key trigger may have committed since the replay above.
			if idemKey != "" && status.Code(err) == codes.FailedPrecondition {
				if resp, rerr := s.replayKeyedTrigger(ctx, idemKey); resp != nil || rerr != nil {
					return resp, rerr
				}
			}
			return nil, err
		}

		targets = append(targets, repository.ReleaseRunTarget{
			OwnerFullName: t.GetOwnerFullName(),
			Kind:          kind,
		})
		releaseTargets = append(releaseTargets, release.ReleaseTarget{
			OwnerFullName:    t.GetOwnerFullName(),
			Kind:             kind,
			Digest:           t.GetDigest(),
			VersionSelection: t.GetVersionSelection(),
			Dev:              t.GetDev(),
		})
		if t.GetDigest() != "" {
			digests[t.GetOwnerFullName()] = t.GetDigest()
		}
	}

	var digestInput []byte
	if len(digests) > 0 {
		raw, err := json.Marshal(digests)
		if err != nil {
			return nil, status.Errorf(codes.Internal, "marshal digest input: %v", err)
		}
		digestInput = raw
	}

	workflowID := release.WorkflowID(releaseTargets)
	run := repository.ReleaseRun{
		TriggeredBy:        actorFromCtx(ctx),
		RequestedScope:     req.GetRequestedScope(),
		DigestInput:        digestInput,
		Dev:                anyDev(releaseTargets),
		TemporalWorkflowID: workflowID,
		IdempotencyKey:     idemKey,
	}

	var created *repository.ReleaseRun
	if err := s.repo.WithTx(ctx, func(ctx context.Context, r repository.Registry) error {
		out, _, cerr := r.ReleaseRuns().CreateReleaseRun(ctx, run, targets)
		if cerr != nil {
			return cerr
		}
		created = out
		return nil
	}); err != nil {
		// A concurrent same-key trigger committed first (surfacing as either
		// the key conflict or the in-progress conflict): replay its run.
		if idemKey != "" && errors.Is(err, repository.ErrAlreadyExists) {
			if resp, rerr := s.replayKeyedTrigger(ctx, idemKey); resp != nil || rerr != nil {
				return resp, rerr
			}
		}
		return nil, mapRepoErr(err)
	}

	// Publish after the write commits (FR7, issue #1702), same non-fatal
	// pattern as Promote's publish point: the QUEUED row(s) CreateReleaseRun
	// just created are real regardless of whether the workflow start below
	// succeeds, so this fires unconditionally on that success -- not
	// gated on s.temporal's outcome.
	for i := range releaseTargets {
		releaseTargets[i].ReleaseRunID = created.ReleaseRunID
	}
	if s.pub != nil {
		s.pub.PublishReleaseRun(ctx, created.ReleaseRunID, "release_target_queued", "pending")
	}

	if s.temporal != nil {
		_, werr := s.temporal.ExecuteWorkflow(ctx, client.StartWorkflowOptions{
			ID:        workflowID,
			TaskQueue: release.TaskQueue,
		}, release.ReleaseWorkflow, release.ReleaseWorkflowInput{
			ReleaseRunID: created.ReleaseRunID,
			Targets:      releaseTargets,
		})
		var alreadyStarted *serviceerror.WorkflowExecutionAlreadyStarted
		switch {
		case werr == nil:
			// Started (or, per Temporal's own dedup, already running under
			// this exact workflow id) -- see this method's doc comment. Info,
			// not Debug: "what release ran, on whose request, over which
			// targets" is exactly the audit trail an operator reaches for
			// when a release goes wrong later.
			releaseLog.Info("release triggered",
				slog.String("release_run_id", created.ReleaseRunID),
				slog.String("workflow_id", workflowID),
				slog.String("triggered_by", run.TriggeredBy),
				slog.String("requested_scope", req.GetRequestedScope()),
				slog.Int("target_count", len(releaseTargets)),
			)
		case errors.As(werr, &alreadyStarted):
			return nil, status.Errorf(codes.FailedPrecondition,
				"a release for these exact targets is already in progress (workflow %s)", workflowID)
		default:
			return nil, status.Errorf(codes.Internal, "start release workflow %s: %v", workflowID, werr)
		}
	}

	return &pb.TriggerReleaseResponse{
		ReleaseRunId:       created.ReleaseRunID,
		TemporalWorkflowId: created.TemporalWorkflowID,
	}, nil
}

// replayKeyedTrigger returns the original TriggerReleaseResponse for a
// release_run created with key, or (nil, nil) when no run holds it yet.
func (s *ReleaseServer) replayKeyedTrigger(ctx context.Context, key string) (*pb.TriggerReleaseResponse, error) {
	run, err := s.repo.ReleaseRuns().GetReleaseRunByIdempotencyKey(ctx, key)
	if errors.Is(err, repository.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, mapRepoErr(err)
	}
	releaseLog.Info("release trigger replayed by idempotency key",
		slog.String("release_run_id", run.ReleaseRunID),
		slog.String("workflow_id", run.TemporalWorkflowID),
		slog.String("triggered_by", actorFromCtx(ctx)),
	)
	return &pb.TriggerReleaseResponse{
		ReleaseRunId:       run.ReleaseRunID,
		TemporalWorkflowId: run.TemporalWorkflowID,
	}, nil
}

// NotifyBuildComplete delivers the build job's own terminal state onto the
// running ReleaseWorkflow (the notify half of the pipeline's notify-vs-poll
// split, see worker/release/awaitBuildCompletion): release-v2.yml's notify
// job calls release_helper notify-build with the app-registry-builder
// client credentials the build job already holds, and this handler signals
// the release run's Temporal workflow with release.SignalBuildCompleted so
// ReleaseWorkflow can proceed to FinalizePublish immediately instead of
// waiting for PollBuild's polling loop. Polling remains the fallback for a
// notification that never arrives, so a notify failure is never fatal to
// the release itself.
//
// Authorization mirrors every other build-job-side write (AssertApps,
// RecordBuild, BeginPublishBatch, ...): auth.Require(ctx, auth.RoleBuilder)
// -- the same app-registry-builder role, no new role (see ARCHITECTURE.md
// "Authorization"). The workflow-identity lookup deliberately goes through
// the API (not a direct DB read): the release run's TemporalWorkflowID was
// persisted by TriggerRelease on this same service, and repo reads here
// keep "the API is the write path" one-seam discipline of this server.
func (s *ReleaseServer) NotifyBuildComplete(ctx context.Context, req *pb.NotifyBuildCompleteRequest) (*pb.NotifyBuildCompleteResponse, error) {
	if err := auth.Require(ctx, auth.RoleBuilder); err != nil {
		return nil, err
	}
	if req.GetReleaseRunId() == "" {
		return nil, status.Error(codes.InvalidArgument, "release_run_id is required")
	}
	if s.temporal == nil {
		// Unreachable in a real deployment (server/main.go always provides
		// a client); tests that exercise this handler's signal path supply
		// a fake. Kept explicit rather than silently no-op-ing so a
		// misconfigured server can't strand notify-build's caller.
		return nil, status.Error(codes.FailedPrecondition, "temporal client not configured")
	}

	run, _, err := s.repo.ReleaseRuns().GetReleaseRun(ctx, req.GetReleaseRunId())
	if err != nil {
		return nil, mapRepoErr(err)
	}
	if run.TemporalWorkflowID == "" {
		return nil, status.Errorf(codes.FailedPrecondition, "release run %s has no Temporal workflow id", run.ReleaseRunID)
	}
	// Cross-check the notifier against the dispatch PersistBuildRef
	// recorded, when that stamp is present (it is on every machine-
	// dispatched run since the release_run_id dispatch input landed): a
	// notification claiming a different Actions run's outcome must not
	// decide this release. build_ref_run_id being empty (e.g. the
	// SetBuildRef write failed on an older revision) skips the check --
	// the workflow still ignores a mismatched run id on its own side (see
	// BuildCompletedSignal.GitHubRunID). github_run_id 0/absent means the
	// caller could not identify its run -- treated as unverifiable and
	// passed through rather than rejected, matching the workflow's own
	// empty-id stance.
	notifyRunID := ""
	if req.GetGithubRunId() != 0 {
		notifyRunID = strconv.FormatInt(req.GetGithubRunId(), 10)
	}
	if run.BuildRefRunID != "" && notifyRunID != "" && notifyRunID != run.BuildRefRunID {
		return nil, status.Errorf(codes.FailedPrecondition,
			"notify run id %s does not match release run %s's dispatched build run %s",
			notifyRunID, run.ReleaseRunID, run.BuildRefRunID)
	}

	detail := req.GetDetail()
	if detail == "" {
		detail = fmt.Sprintf("run %d notified build completion via NotifyBuildComplete", req.GetGithubRunId())
	}
	signal := release.BuildCompletedSignal{
		GitHubRunID: notifyRunID,
		Succeeded:   req.GetSucceeded(),
		Detail:      detail,
	}
	if serr := s.temporal.SignalWorkflow(ctx, run.TemporalWorkflowID, "", release.SignalBuildCompleted, signal); serr != nil {
		var notFound *serviceerror.NotFound
		if errors.As(serr, &notFound) {
			// The workflow execution is unknown to Temporal -- already
			// completed (a poll had already decided, or the run finished
			// between the build job and this call) or a stale id. Polling
			// remains the correctness fallback, so this is an informational
			// no-op for the notify job, not an error it should retry.
			releaseLog.Info("notify build complete: workflow execution not found; poll fallback owns the outcome",
				slog.String("release_run_id", run.ReleaseRunID),
				slog.String("workflow_id", run.TemporalWorkflowID),
				slog.String("github_run_id", notifyRunID),
			)
			return &pb.NotifyBuildCompleteResponse{Signaled: false}, nil
		}
		return nil, status.Errorf(codes.Internal, "signal release workflow %s: %v", run.TemporalWorkflowID, serr)
	}
	releaseLog.Info("notify build complete: signalled release workflow",
		slog.String("release_run_id", run.ReleaseRunID),
		slog.String("workflow_id", run.TemporalWorkflowID),
		slog.String("github_run_id", notifyRunID),
		slog.Bool("succeeded", req.GetSucceeded()),
	)
	return &pb.NotifyBuildCompleteResponse{Signaled: true}, nil
}

// ReportTargetProgress delivers one target's intra-build progress (BUILDING,
// BUILT, or PUSHED) onto the running ReleaseWorkflow, ahead of
// NotifyBuildComplete's batch-wide terminal signal -- release_helper_go
// calls this in-process from ExecuteBuildApp/ExecuteBuildCharts, holding the
// same app-registry-builder client credentials NotifyBuildComplete uses.
// Mirrors NotifyBuildComplete's structure closely: same auth, same run lookup, same
// github_run_id cross-check, same "workflow not found is an informational
// no-op" stance (the progress signal is advisory -- FinalizePublish's own
// walk-forward RecordTargetState call self-heals any target that never got
// a progress report at all, see worker/release/record.go).
//
// Role: builder (auth.RoleBuilder), same as NotifyBuildComplete.
func (s *ReleaseServer) ReportTargetProgress(ctx context.Context, req *pb.ReportTargetProgressRequest) (*pb.ReportTargetProgressResponse, error) {
	if err := auth.Require(ctx, auth.RoleBuilder); err != nil {
		return nil, err
	}
	if req.GetReleaseRunId() == "" {
		return nil, status.Error(codes.InvalidArgument, "release_run_id is required")
	}
	if req.GetOwnerFullName() == "" {
		return nil, status.Error(codes.InvalidArgument, "owner_full_name is required")
	}
	var state repository.ReleaseRunTargetState
	switch req.GetState() {
	case pb.ReleaseRunTargetState_RELEASE_RUN_TARGET_STATE_BUILDING:
		state = repository.ReleaseRunTargetStateBuilding
	case pb.ReleaseRunTargetState_RELEASE_RUN_TARGET_STATE_BUILT:
		state = repository.ReleaseRunTargetStateBuilt
	case pb.ReleaseRunTargetState_RELEASE_RUN_TARGET_STATE_PUSHED:
		state = repository.ReleaseRunTargetStatePushed
	case pb.ReleaseRunTargetState_RELEASE_RUN_TARGET_STATE_AWAITING_APPROVAL:
		state = repository.ReleaseRunTargetStateAwaitingApproval
	default:
		return nil, status.Errorf(codes.InvalidArgument, "state must be BUILDING, BUILT, PUSHED, or AWAITING_APPROVAL, got %s", req.GetState())
	}
	if s.temporal == nil {
		// Unreachable in a real deployment -- see NotifyBuildComplete's
		// identical check.
		return nil, status.Error(codes.FailedPrecondition, "temporal client not configured")
	}

	run, _, err := s.repo.ReleaseRuns().GetReleaseRun(ctx, req.GetReleaseRunId())
	if err != nil {
		return nil, mapRepoErr(err)
	}
	if run.TemporalWorkflowID == "" {
		return nil, status.Errorf(codes.FailedPrecondition, "release run %s has no Temporal workflow id", run.ReleaseRunID)
	}

	notifyRunID := ""
	if req.GetGithubRunId() != 0 {
		notifyRunID = strconv.FormatInt(req.GetGithubRunId(), 10)
	}
	if run.BuildRefRunID != "" && notifyRunID != "" && notifyRunID != run.BuildRefRunID {
		return nil, status.Errorf(codes.FailedPrecondition,
			"report run id %s does not match release run %s's dispatched build run %s",
			notifyRunID, run.ReleaseRunID, run.BuildRefRunID)
	}

	signal := release.TargetProgressSignal{
		GitHubRunID:   notifyRunID,
		OwnerFullName: req.GetOwnerFullName(),
		Kind:          artifactKindFromPB(req.GetKind()),
		State:         state,
		Detail:        req.GetDetail(),
	}
	if serr := s.temporal.SignalWorkflow(ctx, run.TemporalWorkflowID, "", release.SignalTargetProgress, signal); serr != nil {
		var notFound *serviceerror.NotFound
		if errors.As(serr, &notFound) {
			releaseLog.Info("report target progress: workflow execution not found; ignoring",
				slog.String("release_run_id", run.ReleaseRunID),
				slog.String("workflow_id", run.TemporalWorkflowID),
				slog.String("owner_full_name", req.GetOwnerFullName()),
				slog.String("state", string(state)),
			)
			return &pb.ReportTargetProgressResponse{Signaled: false}, nil
		}
		return nil, status.Errorf(codes.Internal, "signal release workflow %s: %v", run.TemporalWorkflowID, serr)
	}
	releaseLog.Info("report target progress: signalled release workflow",
		slog.String("release_run_id", run.ReleaseRunID),
		slog.String("workflow_id", run.TemporalWorkflowID),
		slog.String("owner_full_name", req.GetOwnerFullName()),
		slog.String("state", string(state)),
	)
	return &pb.ReportTargetProgressResponse{Signaled: true}, nil
}

// normalizeAppKind promotes an IMAGE-kind target to FIRMWARE when the named
// app's AppType is "firmware" (callers send IMAGE for every app). Unknown apps
// and lookup errors keep the given kind so downstream behavior is unchanged.
func (s *ReleaseServer) normalizeAppKind(ctx context.Context, ownerFullName string, kind repository.ArtifactKind) repository.ArtifactKind {
	app, err := s.repo.Apps().GetAppByFullName(ctx, ownerFullName)
	if err != nil || app == nil {
		return kind
	}
	if app.AppType == "firmware" {
		return repository.ArtifactKindFirmware
	}
	return kind
}

// rejectIfAlreadyReleasing implements FR5's fast-fail check: it returns
// codes.FailedPrecondition if ownerFullName+kind already has a
// release_run_target row in a non-terminal state on any release_run --
// ListReleaseRunsByTarget's doc comment is explicit that this method itself
// only narrows to "runs touching this owner"; filtering by target state is
// left to callers, which is what this does by re-reading each candidate
// run's targets via GetReleaseRun. This is a UX-quality check only (it can
// race under concurrent triggers) -- see this file's TODO(#889) for the
// authoritative guarantee.
func (s *ReleaseServer) rejectIfAlreadyReleasing(ctx context.Context, ownerFullName string, kind repository.ArtifactKind) error {
	runs, err := s.repo.ReleaseRuns().ListReleaseRunsByTarget(ctx, ownerFullName)
	if err != nil {
		return mapRepoErr(err)
	}
	for _, run := range runs {
		_, targets, gerr := s.repo.ReleaseRuns().GetReleaseRun(ctx, run.ReleaseRunID)
		if gerr != nil {
			return mapRepoErr(gerr)
		}
		for _, t := range targets {
			if t.OwnerFullName != ownerFullName || t.Kind != kind {
				continue
			}
			if !isTerminalReleaseRunTargetState(t.State) {
				return status.Errorf(codes.FailedPrecondition,
					"%s (%s) is already releasing under release_run %s (target state %q)",
					ownerFullName, kind, run.ReleaseRunID, t.State)
			}
		}
	}
	return nil
}

// isTerminalReleaseRunTargetState reports whether state is one of the two
// terminal states in ReleaseRunTargetState's legal-transition table
// (succeeded/failed) -- see repository/models.go's doc comment.
func isTerminalReleaseRunTargetState(state repository.ReleaseRunTargetState) bool {
	return state == repository.ReleaseRunTargetStateSucceeded || state == repository.ReleaseRunTargetStateFailed
}

// GetRelease reads straight from repo.ReleaseRuns().GetReleaseRun (FR10).
// Unauthenticated, matching every other read RPC in ARCHITECTURE.md's
// Authorization table (issue #853) -- no auth.Require* check here is
// deliberate, not an oversight.
func (s *ReleaseServer) GetRelease(ctx context.Context, req *pb.GetReleaseRequest) (*pb.GetReleaseResponse, error) {
	if req.GetReleaseRunId() == "" {
		return nil, status.Error(codes.InvalidArgument, "release_run_id is required")
	}
	run, targets, err := s.repo.ReleaseRuns().GetReleaseRun(ctx, req.GetReleaseRunId())
	if err != nil {
		return nil, mapRepoErr(err)
	}
	resp := releaseRunToPB(*run, targets)
	if err := s.fillTargetArtifactIDs(ctx, *run, targets, resp.Targets); err != nil {
		return nil, mapRepoErr(err)
	}
	return resp, nil
}

// fillTargetArtifactIDs sets each target's artifact_id to the published
// artifact it produced (owner/kind/build_id), falling back to the run's
// pinned digest for that owner. Left empty when neither resolves.
func (s *ReleaseServer) fillTargetArtifactIDs(ctx context.Context, run repository.ReleaseRun, targets []repository.ReleaseRunTarget, out []*pb.ReleaseRunTarget) error {
	var pinned map[string]string
	if len(run.DigestInput) > 0 {
		if err := json.Unmarshal(run.DigestInput, &pinned); err != nil {
			releaseLog.Warn("release run digest_input unreadable; skipping pinned artifact resolution",
				slog.String("release_run_id", run.ReleaseRunID), slog.Any("error", err))
			pinned = nil
		}
	}
	for i, t := range targets {
		id, err := s.publishedArtifactForBuild(ctx, t.OwnerFullName, t.Kind, t.BuildID)
		if err != nil {
			return err
		}
		if id == "" {
			if id, err = s.publishedArtifactForDigest(ctx, t.OwnerFullName, t.Kind, pinned[t.OwnerFullName]); err != nil {
				return err
			}
		}
		out[i].ArtifactId = id
	}
	return nil
}

// publishedArtifactForBuild returns the published artifact owner/kind
// produced under buildID, or "" when there is none.
func (s *ReleaseServer) publishedArtifactForBuild(ctx context.Context, owner string, kind repository.ArtifactKind, buildID string) (string, error) {
	if buildID == "" {
		return "", nil
	}
	arts, _, err := s.repo.Artifacts().ListArtifacts(ctx, repository.ArtifactListFilter{
		OwnerFullName: owner,
		Kind:          kind,
		BuildID:       buildID,
	}, 0, "")
	if err != nil {
		return "", err
	}
	for _, a := range arts {
		if a.State == repository.ArtifactStatePublished {
			return a.ArtifactID, nil
		}
	}
	return "", nil
}

// publishedArtifactForDigest resolves a pinned digest to its published
// artifact, provided it belongs to owner/kind; "" otherwise.
func (s *ReleaseServer) publishedArtifactForDigest(ctx context.Context, owner string, kind repository.ArtifactKind, digest string) (string, error) {
	if digest == "" {
		return "", nil
	}
	a, err := s.repo.Artifacts().GetArtifact(ctx, repository.ArtifactLookup{Digest: digest})
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return "", nil
		}
		return "", err
	}
	if a.Kind != kind || a.State != repository.ArtifactStatePublished {
		return "", nil
	}
	// The digest lookup carries no owner, so confirm it via the owner filter.
	arts, _, err := s.repo.Artifacts().ListArtifacts(ctx, repository.ArtifactListFilter{
		OwnerFullName: owner,
		Kind:          kind,
		BuildID:       a.BuildID,
	}, 0, "")
	if err != nil {
		return "", err
	}
	for _, o := range arts {
		if o.ArtifactID == a.ArtifactID {
			return a.ArtifactID, nil
		}
	}
	return "", nil
}

// ListReleases reads straight from
// repo.ReleaseRuns().ListReleaseRunsByTarget -- NFR4's full history,
// including prior (not just current) attempts per target. Unauthenticated,
// same reasoning as GetRelease above.
func (s *ReleaseServer) ListReleases(ctx context.Context, req *pb.ListReleasesRequest) (*pb.ListReleasesResponse, error) {
	if req.GetOwnerFullName() == "" {
		return nil, status.Error(codes.InvalidArgument, "owner_full_name is required")
	}
	runs, err := s.repo.ReleaseRuns().ListReleaseRunsByTarget(ctx, req.GetOwnerFullName())
	if err != nil {
		return nil, mapRepoErr(err)
	}
	out := make([]*pb.GetReleaseResponse, 0, len(runs))
	for _, run := range runs {
		_, targets, gerr := s.repo.ReleaseRuns().GetReleaseRun(ctx, run.ReleaseRunID)
		if gerr != nil {
			return nil, mapRepoErr(gerr)
		}
		out = append(out, releaseRunToPB(run, targets))
	}
	return &pb.ListReleasesResponse{Releases: out}, nil
}

// ListReleaseAttempts reads from repo.ReleaseRuns().ListReleaseRuns --
// the release-history admin page's query, across every owner (when
// owner_full_name is empty) or scoped to one, paginated. Unauthenticated,
// same reasoning as GetRelease/ListReleases above.
func (s *ReleaseServer) ListReleaseAttempts(ctx context.Context, req *pb.ListReleaseAttemptsRequest) (*pb.ListReleaseAttemptsResponse, error) {
	runs, nextToken, err := s.repo.ReleaseRuns().ListReleaseRuns(ctx, req.GetOwnerFullName(), req.GetPage().GetPageSize(), req.GetPage().GetPageToken())
	if err != nil {
		return nil, mapRepoErr(err)
	}
	out := make([]*pb.GetReleaseResponse, 0, len(runs))
	for _, run := range runs {
		_, targets, gerr := s.repo.ReleaseRuns().GetReleaseRun(ctx, run.ReleaseRunID)
		if gerr != nil {
			return nil, mapRepoErr(gerr)
		}
		out = append(out, releaseRunToPB(run, targets))
	}
	return &pb.ListReleaseAttemptsResponse{
		Releases: out,
		// total_size is a PAGE-LOCAL count, same tradeoff as ListArtifacts
		// (see ARCHITECTURE.md's pagination note).
		Page: &pb.PageResponse{NextPageToken: nextToken, TotalSize: int32(len(out))},
	}, nil
}

// releaseRunToPB assembles a GetReleaseResponse from a repository.ReleaseRun
// and its release_run_target rows. Shared by GetRelease and ListReleases so
// both read the exact same shape (NFR4).
func releaseRunToPB(run repository.ReleaseRun, targets []repository.ReleaseRunTarget) *pb.GetReleaseResponse {
	pbTargets := make([]*pb.ReleaseRunTarget, 0, len(targets))
	for _, t := range targets {
		pbTargets = append(pbTargets, releaseRunTargetToPB(t))
	}
	return &pb.GetReleaseResponse{
		ReleaseRunId:       run.ReleaseRunID,
		TriggeredBy:        run.TriggeredBy,
		RequestedScope:     run.RequestedScope,
		ResolvedPlanJson:   string(run.ResolvedPlan),
		Dev:                run.Dev,
		Targets:            pbTargets,
		TemporalWorkflowId: run.TemporalWorkflowID,
		BuildRefRunId:      run.BuildRefRunID,
	}
}

func releaseRunTargetToPB(t repository.ReleaseRunTarget) *pb.ReleaseRunTarget {
	return &pb.ReleaseRunTarget{
		OwnerFullName:  t.OwnerFullName,
		Kind:           artifactKindToPB(t.Kind),
		State:          releaseRunTargetStateToPB(t.State),
		StateChangedAt: timeToUnix(t.StateChangedAt),
		BuildId:        t.BuildID,
		ErrorDetail:    t.ErrorDetail,
	}
}

func releaseRunTargetStateToPB(s repository.ReleaseRunTargetState) pb.ReleaseRunTargetState {
	switch s {
	case repository.ReleaseRunTargetStateQueued:
		return pb.ReleaseRunTargetState_RELEASE_RUN_TARGET_STATE_QUEUED
	case repository.ReleaseRunTargetStateBuilding:
		return pb.ReleaseRunTargetState_RELEASE_RUN_TARGET_STATE_BUILDING
	case repository.ReleaseRunTargetStateBuilt:
		return pb.ReleaseRunTargetState_RELEASE_RUN_TARGET_STATE_BUILT
	case repository.ReleaseRunTargetStatePushed:
		return pb.ReleaseRunTargetState_RELEASE_RUN_TARGET_STATE_PUSHED
	case repository.ReleaseRunTargetStateAwaitingApproval:
		return pb.ReleaseRunTargetState_RELEASE_RUN_TARGET_STATE_AWAITING_APPROVAL
	case repository.ReleaseRunTargetStatePublishing:
		return pb.ReleaseRunTargetState_RELEASE_RUN_TARGET_STATE_PUBLISHING
	case repository.ReleaseRunTargetStateRecording:
		return pb.ReleaseRunTargetState_RELEASE_RUN_TARGET_STATE_RECORDING
	case repository.ReleaseRunTargetStateSucceeded:
		return pb.ReleaseRunTargetState_RELEASE_RUN_TARGET_STATE_SUCCEEDED
	case repository.ReleaseRunTargetStateFailed:
		return pb.ReleaseRunTargetState_RELEASE_RUN_TARGET_STATE_FAILED
	default:
		return pb.ReleaseRunTargetState_RELEASE_RUN_TARGET_STATE_UNSPECIFIED
	}
}

// isValidVersionSelection validates ReleaseTargetInput.version_selection
// (issue #889 follow-up): a bump keyword, or a literal "vMAJOR.MINOR.PATCH"
// version via the one shared libs/go/semver parser (see that package's doc
// comment on why it, not a second regex, is the parser every caller in this
// repo shares) -- mirrors tools/release_helper_go/cmd/plan.go's identical
// isValidVersionSelection for its own --version-selections CLI flag.
func isValidVersionSelection(sel string) bool {
	if sel == "major" || sel == "minor" || sel == "patch" {
		return true
	}
	// semver.Parse/ParseRelease treat the "v" prefix as optional on input;
	// require it here to match the "vMAJOR.MINOR.PATCH" shape this field's
	// doc comment (and the CLI's --version-selections validator) promises.
	if !strings.HasPrefix(sel, "v") {
		return false
	}
	_, err := semver.ParseRelease(sel)
	return err == nil
}

// anyDev reports whether any target selects the dev channel.
func anyDev(ts []release.ReleaseTarget) bool {
	for _, t := range ts {
		if t.Dev {
			return true
		}
	}
	return false
}
